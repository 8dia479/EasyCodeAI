package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/nim"
	"github.com/8dia479/EasyCodeAI/internal/tools"
	"github.com/8dia479/EasyCodeAI/internal/workspace"
)

type Options struct {
	MaxRounds             int
	AllowProjectExecution bool
	AllowFileOverwrite    bool
	// Effort tunes how thorough the agent is. It is injected into the system
	// prompt so the setting changes behaviour instead of only the label.
	Effort config.Effort
	// OnRound and OnTool let a front end show live progress. Both are
	// optional; a plain CLI leaves them nil.
	OnRound func(round, max int)
	OnTool  func(name, arguments string, status string, result string)
	// Permissions gates what the tools may do. A nil value means "allow
	// everything the runner already allows", which keeps CLI behaviour.
	Permissions *config.Permissions
	// Approve is asked before a destructive or networked action. Returning
	// false denies it and the agent is told the tool was refused.
	Approve func(request ApprovalRequest) bool
	// Timeouts is the per-phase waiting policy. Zero values fall back to the
	// config defaults; a zero Task means no wall-clock limit on the task.
	Timeouts config.Timeouts
	// OnWait reports that the agent is still waiting for the model, with the
	// phase and how long it has been. The TUI draws a live clock from it; a
	// silent screen is what made users think the program had hung.
	OnWait func(phase string, waited time.Duration)
}

// ApprovalRequest describes an action that needs a human decision.
type ApprovalRequest struct {
	Tool      string
	Arguments string
	Reason    string
}

// permissionFor maps a tool name to the permission bit it needs, and whether
// the action is destructive enough to ask about every time.
// RoundLimitError means the turn stopped because the round budget ran out, not
// because anything failed. A client should show the answer and offer to
// continue, not claim an error.
type RoundLimitError struct{ Message string }

func (e *RoundLimitError) Error() string { return e.Message }

// IsRoundLimit reports whether a turn merely ran out of rounds.
func IsRoundLimit(err error) bool {
	var rl *RoundLimitError
	return errors.As(err, &rl)
}

func permissionFor(tool string) (key string, destructive bool) {
	switch tool {
	case "write_file":
		return "write_files", true
	case "run_checks", "run_shell":
		return "run_shell", true
	case "serve_ports":
		return "serve_ports", true
	case "list_ports":
		return "serve_ports", false
	case "cad_model", "cad_export", "scad_render":
		return "write_files", false
	case "fit_check":
		return "", false
	case "scad_check":
		// A static review reads nothing and changes nothing.
		return "", false
	}
	return "", false
}

type Agent struct {
	client *nim.Client
	ws     *workspace.Workspace
	opts   Options
	tools  *tools.Registry
	mu     sync.Mutex
	effort config.Effort
	// permsFn supplies the live permission set from the UI.
	permsFn func() config.Permissions
	// sessionCache holds the conversation of the active session between
	// messages. A session is a conversation, not a run: sending a second
	// message must append to it, not start over.
	sessionCache *Checkpoint
}

// SetHooks installs UI callbacks after construction, which is how the TUI
// connects a live agent to an already-running program.
func (a *Agent) SetHooks(
	approve func(ApprovalRequest) bool,
	onTool func(name, args, status, result string),
	onRound func(round, max int),
	perms func() config.Permissions,
) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.opts.Approve = approve
	a.opts.OnTool = onTool
	a.opts.OnRound = onRound
	a.permsFn = perms
}

// permissions returns the live permission set. A callback wins over the
// static Options value so toggling /permissions takes effect immediately
// without restarting the agent.
func (a *Agent) permissions() *config.Permissions {
	a.mu.Lock()
	fn := a.permsFn
	static := a.opts.Permissions
	a.mu.Unlock()
	if fn != nil {
		p := fn()
		return &p
	}
	return static
}

// SetServeOptions tells the web-server tool where to bind.
func (a *Agent) SetServeOptions(host string, base int) {
	a.mu.Lock()
	reg := a.tools
	a.mu.Unlock()
	reg.SetServeOptions(host, base)
}

// RunTool executes one tool by name, for UI commands such as /serve that need
// the same registry the model uses.
func (a *Agent) RunTool(name, args string) (string, error) {
	return a.tools.Execute(context.Background(), name, args)
}

// ServeStatus reports the web server the tools hold open, if any.
func (a *Agent) ServeStatus() string { return a.tools.ServeStatus() }

// Close releases resources the agent keeps outside the conversation, such as a
// port held open by serve_ports.
func (a *Agent) Close() {
	a.mu.Lock()
	reg := a.tools
	a.mu.Unlock()
	reg.Close()
}

// SetEffort changes the thoroughness for subsequent rounds.
func (a *Agent) SetEffort(e config.Effort) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.effort = e
}

// Effort reports the active level.
func (a *Agent) Effort() config.Effort {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.effort == "" {
		return config.EffortMedium
	}
	return a.effort
}

// SessionKey exposes the effective session name so a front end can show it.
func (a *Agent) SessionKey() string {
	if k := strings.TrimSpace(os.Getenv("EASYCODE_SESSION")); k != "" {
		return k
	}
	return "default"
}

// CheckpointPath reports where the active session is stored.
func (a *Agent) CheckpointPath() string { return statePath() }

func New(client *nim.Client, ws *workspace.Workspace, opts Options) *Agent {
	if opts.MaxRounds <= 0 {
		opts.MaxRounds = 20
	}
	effort := opts.Effort
	if effort == "" {
		effort = config.EffortMedium
	}
	return &Agent{client: client, ws: ws, opts: opts, effort: effort,
		tools: tools.New(ws, opts.AllowProjectExecution, opts.AllowFileOverwrite)}
}

// BindState makes the agent keep its checkpoints under this project from the
// first task onward. Without it a TUI task could write its checkpoint through
// the environment while the agent read a different directory when restoring.
func (a *Agent) BindState() {
	SetStateDir(filepath.Join(a.ws.Root, ".easycode"))
}

// Run adds a user message to the active session and works out the reply.
//
// This is the heart of "one conversation, many messages". The previous message
// history is kept, the system prompt is refreshed (effort and workspace may have
// changed), and the new task is appended. Nothing is archived: an unfinished
// earlier run is not a failed session, it is simply the conversation so far.
func (a *Agent) Run(ctx context.Context, task string, out io.Writer) error {
	if strings.TrimSpace(task) == "" {
		return fmt.Errorf("task cannot be empty")
	}
	if len(task) > 1<<20 {
		return fmt.Errorf("task prompt exceeds the 1 MiB limit")
	}

	cp, err := a.continueSession()
	if err != nil {
		return err
	}
	// One system prompt, always first, always current.
	cp.Messages = replaceSystemPrompt(cp.Messages, systemPrompt(a.ws.Root, a.Effort()))
	cp.Messages = append(cp.Messages, nim.Message{Role: "user", Content: task})
	cp.Task = task
	cp.Session = os.Getenv("EASYCODE_SESSION")
	cp.Workspace = a.ws.Root
	cp.Phase = "starting"
	cp.Round = 0
	cp.Modified = false
	cp.Verification = ""
	cp.History = append(cp.History, "사용자 요청: "+firstLineOf(task))
	if err := saveCheckpoint(*cp); err != nil {
		return err
	}
	return a.runLoop(ctx, *cp, out)
}

// ClearConversation forgets the messages of the active session in memory and
// on disk, keeping the session itself. The previous checkpoint is archived so
// the record survives.
func (a *Agent) ClearConversation() error {
	key := os.Getenv("EASYCODE_SESSION")
	a.mu.Lock()
	a.sessionCache = nil
	a.mu.Unlock()

	cp, err := loadCheckpoint()
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if err == nil && len(cp.Messages) > 0 {
		if parkErr := archiveCheckpoint(cp); parkErr != nil {
			return fmt.Errorf("could not archive the previous conversation: %w", parkErr)
		}
	}
	fresh := Checkpoint{
		Task:      "",
		Session:   key,
		Workspace: a.ws.Root,
		Phase:     "cleared",
		Messages:  []nim.Message{{Role: "system", Content: systemPrompt(a.ws.Root, a.Effort())}},
	}
	return saveCheckpoint(fresh)
}

// continueSession returns the session conversation to append to: the in-memory
// copy when it is the same session and project, otherwise whatever is on disk.
// A completed task is not a reason to forget the conversation.
func (a *Agent) continueSession() (*Checkpoint, error) {
	key := os.Getenv("EASYCODE_SESSION")
	a.mu.Lock()
	cached := a.sessionCache
	a.mu.Unlock()

	if cached != nil && cached.Session == key && filepath.Clean(cached.Workspace) == filepath.Clean(a.ws.Root) {
		return cached, nil
	}

	if onDisk, err := loadCheckpoint(); err == nil {
		if filepath.Clean(onDisk.Workspace) == filepath.Clean(a.ws.Root) && onDisk.Session == key {
			return &onDisk, nil
		}
		// A checkpoint for another session or project must not be consumed;
		// park it so /sessions still lists it, exactly as before.
		if parkErr := archiveCheckpoint(onDisk); parkErr != nil {
			return nil, fmt.Errorf("another session's task is saved here (%s) and it could not be archived: %w", onDisk.Phase, parkErr)
		}
	} else if !os.IsNotExist(err) {
		return nil, fmt.Errorf("refusing to replace an unreadable checkpoint: %w", err)
	}
	return &Checkpoint{
		Session:   key,
		Workspace: a.ws.Root,
		Phase:     "starting",
		Messages:  nil,
	}, nil
}

// replaceSystemPrompt keeps exactly one leading system message, rebuilt from
// the current settings.
func replaceSystemPrompt(msgs []nim.Message, prompt string) []nim.Message {
	out := make([]nim.Message, 0, len(msgs)+1)
	out = append(out, nim.Message{Role: "system", Content: prompt})
	for _, m := range msgs {
		if m.Role == "system" {
			continue
		}
		out = append(out, m)
	}
	return out
}

func firstLineOf(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if len(s) > 120 {
		s = s[:120] + "…"
	}
	return s
}

// Resume carries on with the conversation that is saved for this workspace.
// The user's last message is re-sent, so the model continues from it with its
// history intact. This is the plain "keep going" path; there is no separate
// restore step a user has to understand.
func (a *Agent) Resume(ctx context.Context, out io.Writer) error {
	cp, err := loadCheckpoint()
	if err != nil {
		return fmt.Errorf("load resumable task: %w", err)
	}
	if filepath.Clean(cp.Workspace) != filepath.Clean(a.ws.Root) {
		return fmt.Errorf("saved task belongs to workspace %q, not %q", cp.Workspace, a.ws.Root)
	}
	cp.Messages = replaceSystemPrompt(cp.Messages, systemPrompt(a.ws.Root, a.Effort()))
	if cp.Task != "" {
		fmt.Fprintln(out, cp.Task)
	}
	// The checkpoint's own session is the truth: resuming must not relabel a
	// conversation with whatever the environment happens to say.
	if key := os.Getenv("EASYCODE_SESSION"); cp.Session == "" && key != "" && key != "default" {
		cp.Session = key
	}
	cp.Phase = "resuming"
	cp.Round = 0
	if err := saveCheckpoint(cp); err != nil {
		return err
	}
	return a.runLoop(ctx, cp, out)
}

func (a *Agent) runLoop(ctx context.Context, cp Checkpoint, out io.Writer) error {
	if a.client == nil {
		// A bare agent (tests, and any front end that has not wired a client
		// yet) has nothing to ask. Say so instead of panicking.
		return fmt.Errorf("no model client configured")
	}
	// Whatever happens in this loop belongs to the active session; keep the
	// conversation in memory so the next message continues from it even
	// before the file is written back.
	defer func() {
		final := cp
		a.mu.Lock()
		a.sessionCache = &final
		a.mu.Unlock()
	}()

	specs := a.tools.Specs()

	// Per-phase waiting policy, applied here so a settings change takes effect
	// on the next request without restarting anything.
	t := a.opts.Timeouts
	a.client.SetWaits(t.FirstToken, t.StreamIdle, a.opts.OnWait)

	// Whole-task budget, if the user set one. Zero means no limit: an agent
	// doing real work should be bounded by rounds, not by a wall clock.
	if t.Task > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, t.Task)
		defer cancel()
	}

	// A process may have stopped after the model returned tool calls but before
	// all results were saved. Complete any missing calls before asking the model
	// for another response.
	if err := a.executePendingTools(ctx, &cp, out); err != nil {
		return err
	}

	maxRound := cp.Round + a.opts.MaxRounds
	for round := cp.Round + 1; round <= maxRound; round++ {
		cp.Round = round
		cp.Phase = fmt.Sprintf("model_round_%d", round)
		cp.History = append(cp.History, cp.Phase)
		if err := saveCheckpoint(cp); err != nil {
			return err
		}

		beforeCompaction := cp.Messages
		cp.Messages = compactMessages(cp.Messages)
		compacted := len(cp.Messages) != len(beforeCompaction)
		if !compacted && len(cp.Messages) > 2 {
			compacted = cp.Messages[2].Content != beforeCompaction[2].Content
		}
		if compacted {
			// Compaction only changes what is sent to the model. The full
			// conversation is preserved beside the checkpoint first, so no
			// message a user wrote is ever lost.
			if err := archiveTranscript(cp.Session, beforeCompaction); err != nil {
				return fmt.Errorf("could not preserve the full transcript before compacting: %w", err)
			}
			cp.History = append(cp.History, "conversation context compacted (full transcript kept)")
			if err := saveCheckpoint(cp); err != nil {
				return err
			}
		}
		if a.opts.OnRound != nil {
			a.opts.OnRound(round, maxRound)
		}
		fmt.Fprintf(out, "\n\x1b[36m[EasyCodeAI · round %d/%d]\x1b[0m\n", round, maxRound)
		reply, err := a.client.Complete(ctx, cp.Messages, specs, func(s string) {
			_, _ = io.WriteString(out, s)
		})
		if err != nil {
			cp.Phase = "interrupted"
			cp.History = append(cp.History, "request failed: "+err.Error())
			_ = saveCheckpoint(cp)
			return err
		}

		cp.Messages = append(cp.Messages, reply)
		if err := saveCheckpoint(cp); err != nil {
			return err
		}

		if len(reply.ToolCalls) > 0 {
			if err := a.executePendingTools(ctx, &cp, out); err != nil {
				return err
			}
			continue
		}

		if strings.Contains(reply.Content, "<easycode-done>") {
			if !canComplete(cp) {
				cp.Messages = append(cp.Messages, nim.Message{
					Role:    "user",
					Content: "You modified project files but no successful check was recorded. Call run_checks once. If it is refused by permissions or the project has no supported checks, say so plainly and finish with <easycode-done>; do not retry a refused tool and do not claim tests passed.",
				})
				if err := saveCheckpoint(cp); err != nil {
					return err
				}
				continue
			}
			cp.Phase = "completed"
			cp.History = append(cp.History, "completed")
			return saveCheckpoint(cp)
		}

		// A round budget that runs out is not a question the user asked. This
		// nudge keeps the model working without polluting the saved
		// conversation with messages that never existed.
		cp.Messages = append(cp.Messages, nim.Message{
			Role:     "user",
			Content:  "Continue the task. Use available tools to inspect, edit, and verify. Do not claim completion until checks pass. Finish with <easycode-done> only when complete.",
			Internal: true,
		})
		if err := saveCheckpoint(cp); err != nil {
			return err
		}
	}

	cp.Phase = "round_limit"
	_ = saveCheckpoint(cp)
	return &RoundLimitError{Message: "이 메시지에서 할 수 있는 만큼 진행했습니다. 이어서 말하면 계속합니다"}
}

func (a *Agent) executePendingTools(ctx context.Context, cp *Checkpoint, out io.Writer) error {
	lastAssistant := -1
	for i := len(cp.Messages) - 1; i >= 0; i-- {
		if cp.Messages[i].Role == "assistant" {
			lastAssistant = i
			break
		}
	}
	if lastAssistant < 0 || len(cp.Messages[lastAssistant].ToolCalls) == 0 {
		return nil
	}

	completed := make(map[string]bool)
	for _, msg := range cp.Messages[lastAssistant+1:] {
		if msg.Role == "tool" && msg.ToolCallID != "" {
			completed[msg.ToolCallID] = true
		}
	}

	calls := cp.Messages[lastAssistant].ToolCalls

	// Decide up front which calls can run together. Anything that writes, any
	// unknown tool, and any repeated path stays in the sequential tail, so the
	// behaviour for mutating work is exactly what it was before parallel
	// execution existed.
	var runnable []nim.ToolCall
	var runnableIdx []int
	for i, call := range calls {
		if call.ID == "" {
			return fmt.Errorf("model returned a tool call without an ID")
		}
		if !completed[call.ID] {
			runnable = append(runnable, call)
			runnableIdx = append(runnableIdx, i)
		}
	}
	plan := planBatch(runnable)
	if len(plan.parallel) > 1 {
		if err := a.executeParallel(ctx, cp, out, runnable, runnableIdx, plan); err != nil {
			return err
		}
		// Refresh the completed set: the parallel batch just answered some of
		// these calls, and the loop below must not run them a second time.
		completed = make(map[string]bool)
		for _, msg := range cp.Messages[lastAssistant+1:] {
			if msg.Role == "tool" && msg.ToolCallID != "" {
				completed[msg.ToolCallID] = true
			}
		}
	}

	for _, call := range calls {
		if call.ID == "" {
			return fmt.Errorf("model returned a tool call without an ID")
		}
		if completed[call.ID] {
			continue
		}
		if err := ctx.Err(); err != nil {
			cp.Phase = "interrupted"
			cp.History = append(cp.History, "tool execution interrupted: "+err.Error())
			_ = saveCheckpoint(*cp)
			return err
		}

		if key, destructive := permissionFor(call.Function.Name); key != "" {
			if perms := a.permissions(); perms != nil && !perms.Get(key) {
				result := fmt.Sprintf("TOOL DENIED: the %q permission is off. Ask the user to enable it with /permissions.", key)
				cp.Messages = append(cp.Messages, nim.Message{
					Role: "tool", ToolCallID: call.ID, Content: result,
				})
				cp.History = append(cp.History, "tool "+call.Function.Name+": denied by permissions")
				// A check blocked by a permission is unavailable, not failed. Left
				// as "not-run" the model retries it every round and the task can
				// never finish.
				if call.Function.Name == "run_checks" {
					cp.Verification = verificationAfterCheckError(errBlockedByPermission)
				}
				if err := saveCheckpoint(*cp); err != nil {
					return err
				}
				fmt.Fprintln(out, result)
				if a.opts.OnTool != nil {
					a.opts.OnTool(call.Function.Name, call.Function.Arguments, "failed", result)
				}
				continue
			}
			// The dialog is a separate decision from the permission. A user who
			// turned the permission on and then turned asking off gets a tool
			// that just runs; otherwise every npm call stops the task.
			ask := true
			if perms := a.permissions(); perms != nil {
				ask = perms.AskApproval
			}
			if destructive && ask && a.opts.Approve != nil {
				if !a.opts.Approve(ApprovalRequest{
					Tool:      call.Function.Name,
					Arguments: call.Function.Arguments,
					Reason:    approvalReason(call.Function.Name),
				}) {
					result := "TOOL DENIED: the user declined this action."
					cp.Messages = append(cp.Messages, nim.Message{
						Role: "tool", ToolCallID: call.ID, Content: result,
					})
					cp.History = append(cp.History, "tool "+call.Function.Name+": denied by user")
					if err := saveCheckpoint(*cp); err != nil {
						return err
					}
					fmt.Fprintln(out, result)
					if a.opts.OnTool != nil {
						a.opts.OnTool(call.Function.Name, call.Function.Arguments, "failed", result)
					}
					continue
				}
			}
		}

		if a.opts.OnTool != nil {
			a.opts.OnTool(call.Function.Name, call.Function.Arguments, "running", "")
		}
		fmt.Fprintf(out, "\n\x1b[33m[tool] %s\x1b[0m\n", call.Function.Name)
		result, toolErr := a.tools.Execute(ctx, call.Function.Name, call.Function.Arguments)
		if toolErr != nil {
			result = "TOOL ERROR: " + toolErr.Error()
		}
		if a.opts.OnTool != nil {
			status := "done"
			if toolErr != nil {
				status = "failed"
			}
			a.opts.OnTool(call.Function.Name, call.Function.Arguments, status, truncate(result, 160))
		}
		if call.Function.Name == "run_checks" && toolErr != nil {
			cp.Verification = verificationAfterCheckError(toolErr)
		}
		if toolErr == nil {
			switch call.Function.Name {
			case "write_file":
				cp.Modified = true
				cp.Verification = "not-run"
			case "run_checks":
				switch {
				case strings.HasPrefix(result, "[checks-passed]"):
					cp.Verification = "passed"
				case strings.HasPrefix(result, "[checks-unavailable]"):
					cp.Verification = "unavailable"
				default:
					cp.Verification = "failed"
				}
			}
		}
		cp.Messages = append(cp.Messages, nim.Message{
			Role:       "tool",
			ToolCallID: call.ID,
			Content:    result,
		})
		cp.History = append(cp.History, "tool "+call.Function.Name+": "+truncate(result, 250))
		if err := saveCheckpoint(*cp); err != nil {
			return err
		}
		fmt.Fprintln(out, result)
	}
	return nil
}

func compactMessages(messages []nim.Message) []nim.Message {
	const (
		maxMessages = 100
		keepRecent  = 80
		maxBytes    = 1 << 20
	)
	if len(messages) <= 2 {
		return messages
	}
	total := 0
	for _, message := range messages {
		total += len(message.Role) + len(message.Content) + len(message.ToolCallID)
		for _, call := range message.ToolCalls {
			total += len(call.ID) + len(call.Type) + len(call.Function.Name) + len(call.Function.Arguments)
		}
	}
	if len(messages) <= maxMessages && total <= maxBytes {
		return messages
	}

	candidate := len(messages) - keepRecent
	if candidate < 2 {
		candidate = 2
	}
	if total > maxBytes {
		recentBytes := 0
		for i := len(messages) - 1; i >= 2; i-- {
			message := messages[i]
			size := len(message.Role) + len(message.Content) + len(message.ToolCallID)
			for _, call := range message.ToolCalls {
				size += len(call.ID) + len(call.Type) + len(call.Function.Name) + len(call.Function.Arguments)
			}
			recentBytes += size
			if recentBytes > maxBytes*3/4 {
				candidate = i
				break
			}
		}
	}
	start := -1
	for i := candidate; i < len(messages); i++ {
		if messages[i].Role == "user" || (messages[i].Role == "assistant" && len(messages[i].ToolCalls) == 0) {
			start = i
			break
		}
	}
	if start <= 2 {
		return messages
	}

	compacted := make([]nim.Message, 0, len(messages)-start+3)
	compacted = append(compacted, messages[0], messages[1])
	compacted = append(compacted, nim.Message{
		Role:    "user",
		Content: "[Context note: older conversation messages were compacted to fit the model context. The original task is preserved above. Re-inspect current workspace files and rely on the current source state rather than assuming omitted conversation details.]",
	})
	compacted = append(compacted, messages[start:]...)
	return compacted
}

// archiveTranscript keeps the complete conversation on disk next to the
// checkpoint. Compaction is a view for the model; the record stays complete.
func archiveTranscript(session string, messages []nim.Message) error {
	path := statePath()
	dir := filepath.Dir(path)
	base := strings.TrimSuffix(filepath.Base(path), ".json")
	name := filepath.Join(dir, base+"-transcript.json")
	data, err := json.MarshalIndent(map[string]any{
		"session":     sessionLabel(session),
		"archived_at": time.Now().UTC(),
		"messages":    messages,
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(name, data, 0o600)
}

func sessionLabel(value string) string {
	if value == "" {
		return "default"
	}
	return value
}

// errBlockedByPermission stands in for the "this tool may not run" case when
// recording verification state.
var errBlockedByPermission = errors.New(`TOOL DENIED: the "run_shell" permission is off`)

// verificationAfterCheckError decides what a failed run_checks means. "failed"
// is reserved for a check that actually ran and found problems: only that
// deserves another attempt. A check that could not run at all is "unavailable".
func verificationAfterCheckError(err error) string {
	if err == nil {
		return "failed"
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "--allow-project-execution"),
		strings.Contains(msg, "TOOL DENIED"),
		strings.Contains(msg, "permission"):
		return "unavailable"
	}
	return "failed"
}

func canComplete(cp Checkpoint) bool {
	return !cp.Modified || cp.Verification == "passed" || cp.Verification == "unavailable"
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func (a *Agent) ShowCheckpoint(out io.Writer) error {
	cp, err := loadCheckpoint()
	if err != nil {
		return fmt.Errorf("no saved checkpoint: %w", err)
	}
	fmt.Fprintf(out, "Task: %s\nSession: %s\nWorkspace: %s\nPhase: %s\nRound: %d\nVerification: %s\nUpdated: %s\n",
		cp.Task, sessionLabel(cp.Session), cp.Workspace, cp.Phase, cp.Round, cp.Verification, cp.UpdatedAt.Format("2006-01-02 15:04:05 MST"))
	for _, item := range cp.History {
		fmt.Fprintln(out, " -", item)
	}
	return nil
}

func systemPrompt(root string, effort config.Effort) string {
	return "You are EasyCodeAI, an autonomous coding agent in Termux. " +
		config.EffortHint(effort) + " Workspace: " + root +
		". First decide what the user actually asked for. If it is a question, an explanation, or a conversational reply (a greeting, a short answer, an opinion), answer it directly in your own words and finish with <easycode-done> — do not inspect the project, search for files, or call run_checks just to have something to do. Inspect only when the task needs the project: then start with inspect_project and targeted search_files/read_file calls. Never assume a language, framework, command, or file that you have not inspected. Use only the provided tools. run_shell runs a real command in the workspace: use it for builds, tests, git, package managers and any CLI the project needs, instead of telling the user you cannot use the terminal. To show a web app, write the files, then call serve_ports (and list_ports first if a port may be taken) and give the user the URL it returns; never claim a page is reachable without a server. Prefer run_checks for the built-in syntax pass. For 3D parts use cad_model (millimetres, box/cylinder/sphere/torus) which also writes an editable OpenSCAD program, and cad_export to check an existing STL/OBJ: never state a model's size or that it will print correctly without reading those numbers back. Stay inside the workspace. Before changing existing files, inspect their complete relevant contents and preserve unrelated behavior. Use small coherent edits, then run_checks. Python and JavaScript checks are syntax-only; Go tests/build execute project code and are available only when the user explicitly enabled them. If a required tool is denied, explain the limitation and do not pretend it ran. Continue iteratively: inspect, plan, edit, test, diagnose, fix, retest. Do not claim success without evidence. Finish with <easycode-done> only after the task is actually complete and the available checks pass."
}

// approvalReason explains in one line why an action needs consent.
func approvalReason(tool string) string {
	switch tool {
	case "write_file":
		return "workspace 파일을 만들거나 덮어씁니다 (덮어쓸 때는 백업이 생성됩니다)"
	case "run_checks":
		return "프로젝트 코드를 실행하는 검사 명령을 수행합니다"
	case "run_shell":
		return "프로젝트 안에서 터미널 명령을 실행합니다"
	case "serve_ports":
		return "이 컴퓨터의 포트를 열어 웹 앱을 외부에서 접속할 수 있게 합니다"
	case "cad_model":
		return "3D 모델 파일을 만듭니다 (STL + 편집 가능한 SCAD)"
	case "scad_render":
		return "OpenSCAD로 3D 형상을 계산해 STL로 출력합니다"
	}
	return "되돌릴 수 없는 작업입니다"
}

// SetModel selects the model used by future agent requests.
func (a *Agent) SetModel(model string) { a.client.SetModel(model) }

// SetTimeouts applies the waiting policy to all later requests.
func (a *Agent) SetTimeouts(t config.Timeouts) {
	a.mu.Lock()
	a.opts.Timeouts = t
	a.mu.Unlock()
	// Take effect immediately, including for a request already running: the
	// client reads the plan per request and the next one sees the new values.
	a.client.SetWaits(t.FirstToken, t.StreamIdle, a.opts.OnWait)
}

// SetWaitHook installs the "still waiting" reporter used by the TUI clock.
func (a *Agent) SetWaitHook(fn func(string, time.Duration)) {
	a.mu.Lock()
	a.opts.OnWait = fn
	t := a.opts.Timeouts
	a.mu.Unlock()
	a.client.SetWaits(t.FirstToken, t.StreamIdle, fn)
}

// SetWorkspace moves the agent to another project: tools, containment checks,
// the system prompt, and the session checkpoint all follow. Without this a
// project switch in the TUI changed only what the header said.
func (a *Agent) SetWorkspace(root string) error {
	ws, err := workspace.New(root)
	if err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ws = ws
	a.tools.SetWorkspace(ws)
	// Checkpoints live under EASYCODE_STATE_DIR; point it at the new project so
	// /resume and /sessions do not mix two projects' conversations. Setting the
	// package variable rather than the environment keeps two concurrent agents
	// (the TUI plus a test) from fighting over one process-wide value.
	SetStateDir(filepath.Join(ws.Root, ".easycode"))
	return nil
}

// Workspace reports the project root the agent is actually working in.
func (a *Agent) Workspace() string { return a.ws.Root }
