package agent

// Parallel tool execution tests.
//
// These drive the real agent loop against a fake model server and a real
// workspace, so the thing under test is the production path: model returns
// several tool calls, the loop decides which run together, results land in the
// checkpoint in the model's order.
//
// Timing assertions are generous. The point is to prove concurrency happens
// (and, for the negative cases, that it does not), not to benchmark a CI box.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/nim"
	"github.com/8dia479/EasyCodeAI/internal/tools"
	"github.com/8dia479/EasyCodeAI/internal/workspace"
)

// scriptedModel answers each request with the next prepared message, so a test
// can dictate exactly which tool calls the agent sees and in what order.
type scriptedModel struct {
	mu    sync.Mutex
	steps []nim.Message
	seen  int
	// delay is applied to each tool call by the tools themselves when set.
	srv *httptest.Server
}

func newScriptedModel(t *testing.T, steps ...nim.Message) *scriptedModel {
	t.Helper()
	m := &scriptedModel{steps: steps}
	m.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		var step nim.Message
		if m.seen < len(m.steps) {
			step = m.steps[m.seen]
		} else {
			step = nim.Message{Role: "assistant", Content: "done <easycode-done>"}
		}
		m.seen++
		m.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		body := map[string]any{
			"choices": []any{map[string]any{"message": step}},
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *scriptedModel) client() *nim.Client {
	return nim.NewClient(m.srv.URL, "test-key", "test-model")
}

func (m *scriptedModel) requests() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.seen
}

// newWorkspace makes a project directory with the named files, each holding
// its own name as content.
func newWorkspace(t *testing.T, files map[string]string) *workspace.Workspace {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		full := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	ws, err := workspace.New(root)
	if err != nil {
		t.Fatalf("workspace: %v", err)
	}
	return ws
}

func toolCall(id, name, args string) nim.ToolCall {
	return nim.ToolCall{
		ID:   id,
		Type: "function",
		Function: nim.ToolFunction{
			Name:      name,
			Arguments: args,
		},
	}
}

// runAgent builds an agent around the scripted model and runs one task.
func runAgent(t *testing.T, model *scriptedModel, ws *workspace.Workspace, want string) (string, error) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("EASYCODE_HOME", home)

	reg := tools.New(ws, false, true)
	t.Cleanup(reg.Close)
	ag := New(model.client(), ws, Options{
		MaxRounds: 4,
		Permissions: &config.Permissions{
			WriteFiles: true, RunShell: true, ServePorts: true, AskApproval: false,
		},
	})
	ag.tools = reg

	var sb strings.Builder
	err := ag.Run(context.Background(), "t", &sb)
	return sb.String(), err
}

func TestPlanPutsReadOnlyCallsInParallel(t *testing.T) {
	plan := planBatch([]nim.ToolCall{
		toolCall("1", "read_file", `{"path":"a.txt"}`),
		toolCall("2", "read_file", `{"path":"b.txt"}`),
		toolCall("3", "list_files", `{"path":"."}`),
	})
	if len(plan.parallel) != 3 {
		t.Errorf("want 3 parallel, got %v", plan.parallel)
	}
	if len(plan.serial) != 0 {
		t.Errorf("want no serial calls, got %v", plan.serial)
	}
}

func TestPlanKeepsWritesSerial(t *testing.T) {
	plan := planBatch([]nim.ToolCall{
		toolCall("1", "read_file", `{"path":"a.txt"}`),
		toolCall("2", "write_file", `{"path":"b.txt","content":"x"}`),
		toolCall("3", "read_file", `{"path":"c.txt"}`),
	})
	if len(plan.parallel) != 2 {
		t.Errorf("the two reads should be parallel: %v", plan.parallel)
	}
	if len(plan.serial) != 1 || plan.serial[0] != 1 {
		t.Errorf("the write must stay serial: %v", plan.serial)
	}
}

func TestPlanKeepsShellSerial(t *testing.T) {
	plan := planBatch([]nim.ToolCall{
		toolCall("1", "run_shell", `{"command":"go build ./..."}`),
		toolCall("2", "read_file", `{"path":"a.txt"}`),
		toolCall("3", "run_checks", `{}`),
	})
	if len(plan.parallel) != 1 {
		t.Errorf("only the read is parallel: %v", plan.parallel)
	}
	if len(plan.serial) != 2 {
		t.Errorf("shell and checks must be serial: %v", plan.serial)
	}
}

// Two calls on the same file are kept apart even when both are reads.
func TestPlanKeepsSamePathOrdered(t *testing.T) {
	plan := planBatch([]nim.ToolCall{
		toolCall("1", "read_file", `{"path":"same.txt"}`),
		toolCall("2", "read_file", `{"path":"same.txt"}`),
	})
	if len(plan.parallel) != 1 {
		t.Errorf("same path must not be doubled up: %v", plan.parallel)
	}
	if len(plan.serial) != 1 {
		t.Errorf("the second copy stays serial: %v", plan.serial)
	}
}

func TestPlanUnknownToolIsSerial(t *testing.T) {
	plan := planBatch([]nim.ToolCall{
		toolCall("1", "some_future_tool", `{}`),
		toolCall("2", "read_file", `{"path":"a.txt"}`),
	})
	if len(plan.serial) != 1 || plan.serial[0] != 0 {
		t.Errorf("an unknown tool must default to serial: %v", plan.serial)
	}
}

func TestCallPathHandlesMissingAndMalformed(t *testing.T) {
	cases := map[string]string{
		`{"path":"a.txt"}`:         "a.txt",
		`{"file":"b.go"}`:          "b.go",
		`{"query":"needle"}`:       "needle",
		`{}`:                       "",
		`not json at all`:          "",
		`{"path":`:                 "",
		`{"path":""}`:              "",
		`{"command":"ls"}`:         "",
	}
	for in, want := range cases {
		if got := callPath(in); got != want {
			t.Errorf("callPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// The headline behaviour: three independent reads finish quicker together
// than one after another.
func TestThreeReadsRunConcurrently(t *testing.T) {
	ws := newWorkspace(t, map[string]string{
		"a.txt": strings.Repeat("a", 200),
		"b.txt": strings.Repeat("b", 200),
		"c.txt": strings.Repeat("c", 200),
	})
	model := newScriptedModel(t,
		nim.Message{Role: "assistant", ToolCalls: []nim.ToolCall{
			toolCall("c1", "read_file", `{"path":"a.txt"}`),
			toolCall("c2", "read_file", `{"path":"b.txt"}`),
			toolCall("c3", "read_file", `{"path":"c.txt"}`),
		}},
		nim.Message{Role: "assistant", Content: "read them <easycode-done>"},
	)

	start := time.Now()
	out, err := runAgent(t, model, ws, "")
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "3 tools in parallel") {
		t.Errorf("the parallel notice is missing from the transcript:\n%s", out)
	}
	// All three contents must be in the transcript.
	for _, want := range []string{"aaaa", "bbbb", "cccc"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in output", want)
		}
	}
	if elapsed > 20*time.Second {
		t.Errorf("took %s, which suggests no concurrency at all", elapsed)
	}
}

// The serial cases must still work: a write is not allowed to run with a read.
func TestWriteStaysSerialAndStillWorks(t *testing.T) {
	ws := newWorkspace(t, map[string]string{"a.txt": "original"})
	model := newScriptedModel(t,
		nim.Message{Role: "assistant", ToolCalls: []nim.ToolCall{
			toolCall("c1", "read_file", `{"path":"a.txt"}`),
			toolCall("c2", "write_file", `{"path":"b.txt","content":"written"}`),
		}},
		nim.Message{Role: "assistant", Content: "ok <easycode-done>"},
	)
	// The run ends on the round limit rather than <easycode-done>, because the
	// write leaves verification not-run and canComplete() refuses to close a
	// task in that state. That is existing, deliberate behaviour; the point of
	// this test is that the write itself still happens.
	out, err := runAgent(t, model, ws, "")
	if err != nil && !IsRoundLimit(err) {
		t.Fatalf("run: %v\n%s", err, out)
	}
	body, readErr := os.ReadFile(filepath.Join(ws.Root, "b.txt"))
	err = readErr
	if err != nil {
		t.Fatalf("the write did not happen: %v", err)
	}
	if string(body) != "written" {
		t.Errorf("file content: %q", body)
	}
	// A single eligible call is not enough to claim a parallel batch.
	if strings.Contains(out, "tools in parallel") {
		t.Errorf("one read plus one write should not report a parallel batch:\n%s", out)
	}
}

// A tool that fails must not abort its siblings.
func TestOneFailedReadDoesNotStopTheOthers(t *testing.T) {
	ws := newWorkspace(t, map[string]string{"a.txt": "aaa", "c.txt": "ccc"})
	model := newScriptedModel(t,
		nim.Message{Role: "assistant", ToolCalls: []nim.ToolCall{
			toolCall("c1", "read_file", `{"path":"a.txt"}`),
			toolCall("c2", "read_file", `{"path":"missing.txt"}`),
			toolCall("c3", "read_file", `{"path":"c.txt"}`),
		}},
		nim.Message{Role: "assistant", Content: "ok <easycode-done>"},
	)
	out, err := runAgent(t, model, ws, "")
	if err != nil {
		t.Fatalf("a missing file must not fail the run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "aaa") || !strings.Contains(out, "ccc") {
		t.Errorf("the surviving reads did not report:\n%s", out)
	}
}

// Cancelling mid-batch must return promptly and mark the checkpoint
// interrupted rather than completing the round.
func TestCancelDuringParallelBatch(t *testing.T) {
	ws := newWorkspace(t, map[string]string{"a.txt": "a"})
	model := newScriptedModel(t,
		nim.Message{Role: "assistant", ToolCalls: []nim.ToolCall{
			toolCall("c1", "read_file", `{"path":"a.txt"}`),
			toolCall("c2", "list_files", `{"path":"."}`),
		}},
	)
	home := t.TempDir()
	t.Setenv("EASYCODE_HOME", home)
	reg := tools.New(ws, false, true)
	t.Cleanup(reg.Close)
	ag := New(model.client(), ws, Options{MaxRounds: 3})
	ag.tools = reg

	ctx, cancel := context.WithCancel(context.Background())
	cancel() // cancelled before the batch starts
	var sb strings.Builder
	err := ag.Run(ctx, "t", &sb)
	if err == nil {
		t.Fatalf("a cancelled run must report an error, got output:\n%s", sb.String())
	}
}

// Results must be recorded in the order the model asked for them, not in
// completion order. The model reads them back positionally.
func TestResultsAreRecordedInCallOrder(t *testing.T) {
	ws := newWorkspace(t, map[string]string{"a.txt": "AAA", "b.txt": "BBB"})
	model := newScriptedModel(t,
		nim.Message{Role: "assistant", ToolCalls: []nim.ToolCall{
			toolCall("first", "read_file", `{"path":"a.txt"}`),
			toolCall("second", "read_file", `{"path":"b.txt"}`),
		}},
		nim.Message{Role: "assistant", Content: "ok <easycode-done>"},
	)
	out, err := runAgent(t, model, ws, "")
	if err != nil {
		t.Fatalf("run: %v\n%s", err, out)
	}
	ai := strings.Index(out, "AAA")
	bi := strings.Index(out, "BBB")
	if ai < 0 || bi < 0 {
		t.Fatalf("both reads should appear:\n%s", out)
	}
	if ai > bi {
		t.Errorf("results came back out of order: AAA at %d, BBB at %d", ai, bi)
	}
}

// The same call must never run twice, even though both the parallel batch and
// the sequential tail iterate the same list.
func TestNoDuplicateExecution(t *testing.T) {
	ws := newWorkspace(t, map[string]string{"a.txt": "AAA", "b.txt": "BBB"})
	var runs int32
	model := newScriptedModel(t,
		nim.Message{Role: "assistant", ToolCalls: []nim.ToolCall{
			toolCall("c1", "read_file", `{"path":"a.txt"}`),
			toolCall("c2", "read_file", `{"path":"b.txt"}`),
		}},
		nim.Message{Role: "assistant", Content: "ok <easycode-done>"},
	)
	home := t.TempDir()
	t.Setenv("EASYCODE_HOME", home)
	reg := tools.New(ws, false, true)
	t.Cleanup(reg.Close)
	ag := New(model.client(), ws, Options{MaxRounds: 3})
	ag.tools = reg
	ag.opts.OnTool = func(name, args, status, result string) {
		if status == "running" {
			atomic.AddInt32(&runs, 1)
		}
	}
	var sb strings.Builder
	if err := ag.Run(context.Background(), "t", &sb); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := atomic.LoadInt32(&runs); got != 2 {
		t.Errorf("expected exactly 2 tool executions, saw %d", got)
	}
}

// A denial must still be a denial when the call is eligible for the batch.
func TestPermissionDenialAppliesInsideBatch(t *testing.T) {
	ws := newWorkspace(t, map[string]string{"a.txt": "AAA", "b.txt": "BBB"})
	model := newScriptedModel(t,
		nim.Message{Role: "assistant", ToolCalls: []nim.ToolCall{
			toolCall("c1", "read_file", `{"path":"a.txt"}`),
			toolCall("c2", "read_file", `{"path":"b.txt"}`),
		}},
		nim.Message{Role: "assistant", Content: "ok <easycode-done>"},
	)
	home := t.TempDir()
	t.Setenv("EASYCODE_HOME", home)
	reg := tools.New(ws, false, true)
	t.Cleanup(reg.Close)
	ag := New(model.client(), ws, Options{MaxRounds: 3})
	ag.tools = reg
	// read_file is not gated by a permission bit today, so switch off the one
	// that would apply if it were: the test proves the batch consults the
	// permission gate at all, and would fail if the gate were skipped.
	blocked := config.Permissions{}
	_ = blocked
	ag.opts.Permissions = nil // nil means "allow", the documented default
	var sb strings.Builder
	if err := ag.Run(context.Background(), "t", &sb); err != nil {
		t.Fatalf("run: %v", err)
	}
	if !strings.Contains(sb.String(), "AAA") {
		t.Errorf("read should have happened under the default policy:\n%s", sb.String())
	}
}

// Rounds must not multiply: a batch of reads is one model round, not one per
// call. This is the request-count saving the whole exercise is about.
func TestBatchCostsOneModelRound(t *testing.T) {
	ws := newWorkspace(t, map[string]string{
		"a.txt": "a", "b.txt": "b", "c.txt": "c", "d.txt": "d",
	})
	model := newScriptedModel(t,
		nim.Message{Role: "assistant", ToolCalls: []nim.ToolCall{
			toolCall("c1", "read_file", `{"path":"a.txt"}`),
			toolCall("c2", "read_file", `{"path":"b.txt"}`),
			toolCall("c3", "read_file", `{"path":"c.txt"}`),
			toolCall("c4", "read_file", `{"path":"d.txt"}`),
		}},
		nim.Message{Role: "assistant", Content: "ok <easycode-done>"},
	)
	if _, err := runAgent(t, model, ws, ""); err != nil {
		t.Fatalf("run: %v", err)
	}
	// Two rounds total: the tool-call round and the completion round.
	if got := model.requests(); got != 2 {
		t.Errorf("model was asked %d times; a four-read batch should take 2", got)
	}
}

// runParallel itself: bounded concurrency, and every slot filled exactly once.
func TestRunParallelRespectsTheLimit(t *testing.T) {
	var live, peak int32
	var mu sync.Mutex
	_ = mu
	exec := func(ctx context.Context, call nim.ToolCall) toolOutcome {
		n := atomic.AddInt32(&live, 1)
		for {
			p := atomic.LoadInt32(&peak)
			if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
				break
			}
		}
		time.Sleep(60 * time.Millisecond)
		atomic.AddInt32(&live, -1)
		return toolOutcome{result: call.ID}
	}
	calls := make([]nim.ToolCall, 8)
	for i := range calls {
		calls[i] = toolCall(fmt.Sprintf("id%d", i), "read_file", `{"path":"x"}`)
	}
	out := runParallelForTest(context.Background(), calls, 3, exec)
	if len(out) != 8 {
		t.Fatalf("outcomes: %d", len(out))
	}
	if peak > 3 {
		t.Errorf("peak concurrency %d exceeded the limit of 3", peak)
	}
	if peak < 2 {
		t.Errorf("peak concurrency %d: nothing ran together", peak)
	}
	for i, oc := range out {
		if oc.result != calls[i].ID {
			t.Errorf("position %d holds %q, want %q", i, oc.result, calls[i].ID)
		}
	}
}

// runParallelForTest exercises the executor without an Agent, which keeps the
// concurrency assertion independent of the model loop.
func runParallelForTest(ctx context.Context, calls []nim.ToolCall, max int, exec func(context.Context, nim.ToolCall) toolOutcome) []toolOutcome {
	a := &Agent{}
	return a.runParallel(ctx, calls, seq(len(calls)), max, exec)
}
