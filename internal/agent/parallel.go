package agent

// Parallel tool execution.
//
// The agent loop used to run every tool call in a batch one after another.
// That is correct but wasteful: when the model asks for four unrelated file
// reads, the wall-clock cost is four round trips through the tool registry for
// no reason. This file runs the independent ones together and leaves
// everything else strictly ordered.
//
// The rule is deliberately conservative. A tool runs in parallel only when it
// is known to be a pure read of the project - it does not write the workspace,
// does not spawn a build, does not touch the network, and does not depend on
// another call in the same batch. Anything unrecognised, anything that
// mutates, and anything with a shared resource falls back to the sequential
// path, which is exactly what ran before this file existed.

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/nim"
)

// readOnlyTools are the calls that can run concurrently with anything,
// including another copy of themselves. Each is a pure read of the project
// tree or of the host: it takes a path or a pattern, returns text, and has no
// side effect on disk.
var readOnlyTools = map[string]bool{
	"list_files":      true,
	"read_file":       true,
	"search_files":    true,
	"inspect_project": true,
	// scad_check parses source that is already on disk and returns a report.
	"scad_check": true,
	"fit_check":  true,
}

// toolOutcome is one finished call. The index is the position in the batch,
// which is what keeps results in the order the model asked for them.
type toolOutcome struct {
	index  int
	result string
	err    error
}

// parallelBatch holds the calls of one assistant message that are eligible to
// run together, plus the rest, which are handled in order.
type batchPlan struct {
	parallel []int // indices into the original ToolCalls slice
	serial   []int
}

// planBatch decides which calls may run concurrently.
//
// Two calls are allowed together only when both are read-only AND they do not
// target the same path. Same-path reads are harmless as reads, but keeping
// them ordered means the trace shows a single, predictable access order,
// which matters when a user is reading the transcript to see what happened.
func planBatch(calls []nim.ToolCall) batchPlan {
	var plan batchPlan
	seenPath := map[string]int{}

	for i, call := range calls {
		if !readOnlyTools[call.Function.Name] {
			continue
		}
		path := callPath(call.Function.Arguments)
		if path != "" {
			if _, clash := seenPath[path]; clash {
				continue
			}
		}
		plan.parallel = append(plan.parallel, i)
		if path != "" {
			seenPath[path] = i
		}
	}

	inParallel := map[int]bool{}
	for _, i := range plan.parallel {
		inParallel[i] = true
	}
	for i := range calls {
		if !inParallel[i] {
			plan.serial = append(plan.serial, i)
		}
	}
	return plan
}

// callPath pulls the file-ish argument out of a tool call so two calls that
// touch the same file can be kept apart. Unrecognised arguments yield "".
func callPath(args string) string {
	// The arguments arrive as JSON produced by the model. A full parse is
	// overkill for a grouping hint, but a malformed blob must not panic, so
	// the keys are found by hand and the value taken between quotes.
	for _, key := range []string{`"path"`, `"file"`, `"query"`} {
		idx := strings.Index(args, key)
		if idx < 0 {
			continue
		}
		rest := args[idx+len(key):]
		colon := strings.Index(rest, ":")
		if colon < 0 {
			continue
		}
		rest = rest[colon+1:]
		start := strings.Index(rest, `"`)
		if start < 0 {
			continue
		}
		rest = rest[start+1:]
		end := strings.Index(rest, `"`)
		if end < 0 {
			continue
		}
		if v := rest[:end]; v != "" {
			return v
		}
	}
	return ""
}

// runParallel executes the given indices concurrently and returns outcomes in
// the same order as the indices.
//
// maxParallel bounds the number of goroutines. The default is deliberately
// small: these calls do filesystem work, and the point is to stop paying
// round-trip latency, not to saturate the disk.
func (a *Agent) runParallel(ctx context.Context, calls []nim.ToolCall, indices []int, maxParallel int, exec func(context.Context, nim.ToolCall) toolOutcome) []toolOutcome {
	if maxParallel <= 0 {
		maxParallel = 4
	}
	results := make([]toolOutcome, len(indices))
	sem := make(chan struct{}, maxParallel)
	var wg sync.WaitGroup

	for pos, idx := range indices {
		pos, idx := pos, idx
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
			case <-ctx.Done():
				results[pos] = toolOutcome{index: idx, err: ctx.Err()}
				return
			}
			defer func() { <-sem }()
			if err := ctx.Err(); err != nil {
				results[pos] = toolOutcome{index: idx, err: err}
				return
			}
			// A panicking tool must not take the batch down with it.
			func() {
				defer func() {
					if r := recover(); r != nil {
						results[pos] = toolOutcome{index: idx, err: fmt.Errorf("tool panicked: %v", r)}
					}
				}()
				results[pos] = exec(ctx, calls[idx])
			}()
		}()
	}
	wg.Wait()
	return results
}

// sortedByIndex orders outcomes by their original position.
func sortedByIndex(in []toolOutcome) []toolOutcome {
	out := make([]toolOutcome, len(in))
	copy(out, in)
	sort.Slice(out, func(i, j int) bool { return out[i].index < out[j].index })
	return out
}

// parallelBudget is how long a whole parallel batch may take before the
// individual calls are considered stuck. Each tool enforces its own limit;
// this is the outer stop for a filesystem that has hung.
const parallelBudget = 90 * time.Second

// executeParallel runs the read-only calls of one batch concurrently and
// records their results in the checkpoint.
//
// It honours the same permission gate as the sequential path: a read-only tool
// can still be switched off, and a denial is recorded as a tool message rather
// than silently skipped. Checkpoints are saved once at the end of the batch,
// under the agent mutex, because a checkpoint write is not safe to interleave
// with itself.
func (a *Agent) executeParallel(ctx context.Context, cp *Checkpoint, out io.Writer, calls []nim.ToolCall, indices []int, plan batchPlan) error {
	if len(plan.parallel) < 2 {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	batchCtx, cancel := context.WithTimeout(ctx, parallelBudget)
	defer cancel()

	exec := func(one context.Context, call nim.ToolCall) toolOutcome {
		if key, _ := permissionFor(call.Function.Name); key != "" {
			if perms := a.permissions(); perms != nil && !perms.Get(key) {
				return toolOutcome{
					result: fmt.Sprintf("TOOL DENIED: the %q permission is off. Ask the user to enable it with /permissions.", key),
					err:    errBlockedByPermission,
				}
			}
		}
		if a.opts.OnTool != nil {
			a.opts.OnTool(call.Function.Name, call.Function.Arguments, "running", "")
		}
		result, err := a.tools.Execute(one, call.Function.Name, call.Function.Arguments)
		if err != nil {
			result = "TOOL ERROR: " + err.Error()
		}
		return toolOutcome{result: result, err: err}
	}

	// Positions in the original call slice are what the outcomes carry.
	sub := make([]nim.ToolCall, len(plan.parallel))
	for i, idx := range plan.parallel {
		sub[i] = calls[idx]
	}
	start := time.Now()
	outcomes := a.runParallel(batchCtx, sub, seq(len(sub)), 4, exec)
	outcomes = sortedByIndex(outcomes)
	fmt.Fprintf(out, "\n\x1b[2m[%d tools in parallel, %.2fs]\x1b[0m\n", len(outcomes), time.Since(start).Seconds())

	// Record in the model's own order: tool results must appear after the
	// assistant message in the order the calls were made, or the conversation
	// reads as answers to questions that were never asked.
	for pos, oc := range outcomes {
		idx := plan.parallel[pos]
		call := calls[idx]
		status := "done"
		if oc.err != nil {
			status = "failed"
		}
		if a.opts.OnTool != nil {
			a.opts.OnTool(call.Function.Name, call.Function.Arguments, status, truncate(oc.result, 160))
		}
		cp.Messages = append(cp.Messages, nim.Message{
			Role:       "tool",
			ToolCallID: call.ID,
			Content:    oc.result,
		})
		cp.History = append(cp.History, "tool "+call.Function.Name+" (parallel): "+truncate(oc.result, 250))
		// The sequential path refreshes verification state per tool; a read has
		// no effect on it, so nothing is copied here on purpose.
		//
		// The result goes to the transcript in the same shape the sequential
		// path prints it. Leaving it out would make the panel show a batch that
		// ran with no visible output, which reads as a hang.
		fmt.Fprintf(out, "\n\x1b[33m[tool] %s\x1b[0m\n", call.Function.Name)
		fmt.Fprintln(out, oc.result)
	}
	return saveCheckpoint(*cp)
}

// seq is the identity index list, kept as a named helper so runParallel's
// signature reads the same whether the caller has its own mapping or not.
func seq(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}
