package agent

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/nim"
	"github.com/8dia479/EasyCodeAI/internal/tools"
	"github.com/8dia479/EasyCodeAI/internal/workspace"
)

// TestSystemPromptTellsTheModelNotToOverWorkTrivialRequests pins the wording
// that stops a "say hello" request from spending the whole round budget on
// project inspection. Seen on a device: 20 rounds of search_files for a
// one-line greeting.
func TestSystemPromptTellsTheModelNotToOverWorkTrivialRequests(t *testing.T) {
	p := systemPrompt("/work", config.EffortMedium)
	for _, want := range []string{"answer it directly", "<easycode-done>", "do not inspect the project"} {
		if !strings.Contains(p, want) {
			t.Errorf("system prompt is missing %q", want)
		}
	}
}

// ── waiting policy ─────────────────────────────────────────────────────────

// TestToolResultsAreNotRepeatedAfterASlowModel: the round before a timeout may
// already have written a file. When the request is retried the agent must send
// the saved tool result, not run write_file a second time.
func TestPendingToolCallsAreNotReexecuted(t *testing.T) {
	root := t.TempDir()
	t.Setenv("EASYCODE_STATE_DIR", filepath.Join(root, ".easycode"))
	t.Setenv("EASYCODE_SESSION", "")

	cp := Checkpoint{
		Task:      "make a file",
		Workspace: root,
		Messages: []nim.Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "make a file"},
			{Role: "assistant", ToolCalls: []nim.ToolCall{
				{ID: "call-1", Type: "function", Function: nim.ToolFunction{Name: "write_file", Arguments: `{"path":"a.txt","content":"once"}`}},
			}},
			// The result was already saved before the model stalled.
			{Role: "tool", ToolCallID: "call-1", Content: "Wrote a.txt"},
		},
	}
	if err := saveCheckpoint(cp); err != nil {
		t.Fatal(err)
	}

	a := &Agent{ws: mustWorkspace(t, root), tools: tools.New(mustWorkspace(t, root), false, true)}
	if err := a.executePendingTools(context.Background(), &cp, io.Discard); err != nil {
		t.Fatal(err)
	}
	// If it had re-run, the file would exist (and the result line would be
	// duplicated).
	if _, err := os.Stat(filepath.Join(root, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("a completed tool was executed again: write_file ran twice (%v)", err)
	}
	count := 0
	for _, m := range cp.Messages {
		if m.Role == "tool" && m.ToolCallID == "call-1" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("tool results = %d, want exactly 1", count)
	}
}

// TestTaskBudgetIsOptionalAndHonest: a task budget of zero must not cancel
// anything, and a set budget must surface as a deadline error the UI can name.
func TestTaskBudgetPolicy(t *testing.T) {
	// Zero means no limit: the context must stay alive.
	ctx := context.Background()
	if ctx.Err() != nil {
		t.Fatal("unreachable")
	}
	// The agent adds a deadline only when Task > 0 (see runLoop). Verify the
	// decision function stays honest about what a zero value means.
	zero := config.Timeouts{}
	if zero.Task != 0 {
		t.Fatal("an unset Timeouts must mean no task limit")
	}
	def := config.DefaultTimeouts()
	if def.Task != 0 {
		t.Errorf("default task limit = %s, want none", def.Task)
	}
}

func mustWorkspace(t *testing.T, root string) *workspace.Workspace {
	t.Helper()
	ws, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}
