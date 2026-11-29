package agent

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/nim"
	"github.com/8dia479/EasyCodeAI/internal/tools"
)

// runOneTool drives one tool call through the same path a model response takes,
// with a permission set and an approval answer chosen by the test.
func runOneTool(t *testing.T, tool, args string, perms config.Permissions, approveAnswer *bool) (string, bool) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("EASYCODE_STATE_DIR", filepath.Join(root, ".easycode"))
	t.Setenv("EASYCODE_SESSION", "")

	cp := Checkpoint{
		Task:      "do the thing",
		Workspace: root,
		Messages: []nim.Message{
			{Role: "system", Content: "sys"},
			{Role: "user", Content: "do the thing"},
			{Role: "assistant", ToolCalls: []nim.ToolCall{
				{ID: "c1", Type: "function", Function: nim.ToolFunction{Name: tool, Arguments: args}},
			}},
		},
	}
	if err := saveCheckpoint(cp); err != nil {
		t.Fatal(err)
	}
	asked := false
	a := &Agent{
		ws:    mustWorkspace(t, root),
		tools: tools.New(mustWorkspace(t, root), false, true),
		opts: Options{
			Permissions: &perms,
			Approve: func(ApprovalRequest) bool {
				asked = true
				return approveAnswer != nil && *approveAnswer
			},
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := a.executePendingTools(ctx, &cp, io.Discard); err != nil {
		t.Fatal(err)
	}
	for _, m := range cp.Messages {
		if m.Role == "tool" && m.ToolCallID == "c1" {
			return m.Content, asked
		}
	}
	t.Fatal("no tool result recorded")
	return "", asked
}

// TestRunShellNeedsThePermission: with the toggle off the model is told so and
// nothing runs.
func TestRunShellNeedsThePermission(t *testing.T) {
	perms := config.DefaultPermissions()
	perms.RunShell = false
	out, _ := runOneTool(t, "run_shell", `{"command":"echo hi"}`, perms, nil)
	if !strings.Contains(out, "TOOL DENIED") {
		t.Fatalf("permission off did not deny: %q", out)
	}
}

// TestRunShellAsksWhenAskApprovalIsOn: the dialog is the default.
func TestRunShellAsksWhenAskApprovalIsOn(t *testing.T) {
	perms := config.DefaultPermissions()
	perms.RunShell = true
	perms.AskApproval = true
	yes := false
	out, asked := runOneTool(t, "run_shell", `{"command":"echo hi"}`, perms, &yes)
	if !asked {
		t.Fatal("no approval was requested although ask_approval is on")
	}
	if !strings.Contains(out, "declined") {
		t.Fatalf("declining did not stop the tool: %q", out)
	}
}

// TestAskOffRunsWithoutADialog: the whole point of /permissions ask off.
func TestAskOffRunsWithoutADialog(t *testing.T) {
	perms := config.DefaultPermissions()
	perms.RunShell = true
	perms.AskApproval = false
	out, asked := runOneTool(t, "run_shell", `{"command":"echo ran-without-asking"}`, perms, nil)
	if asked {
		t.Fatal("a dialog was shown although ask_approval is off")
	}
	if !strings.Contains(out, "ran-without-asking") {
		t.Fatalf("the command did not run: %q", out)
	}
}

// TestServePortsNeedsItsOwnPermission: ports are their own switch, not a side
// effect of allowing the shell.
func TestServePortsNeedsItsOwnPermission(t *testing.T) {
	perms := config.DefaultPermissions()
	perms.ServePorts = false
	out, _ := runOneTool(t, "serve_ports", `{}`, perms, nil)
	if !strings.Contains(out, "TOOL DENIED") || !strings.Contains(out, "serve_ports") {
		t.Fatalf("serve_ports was not gated: %q", out)
	}
}
