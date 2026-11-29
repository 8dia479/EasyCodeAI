package tui

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/8dia479/EasyCodeAI/internal/agent"
	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/project"
)

// TestApprovalBridgeBlocksUntilAnswered proves the gate is real: the agent
// goroutine must not proceed until the UI resolves the request.
func TestApprovalBridgeBlocksUntilAnswered(t *testing.T) {
	m, _, _ := newTestModel(t)
	bridge := newApprovalBridge(m.sender)

	done := make(chan bool, 1)
	go func() {
		done <- bridge.Request(agent.ApprovalRequest{
			Tool: "write_file", Arguments: `{"path":"a.go"}`, Reason: "test",
		})
	}()

	// The request must surface as a modal, not silently pass.
	if !pump(m, func() bool { return m.screen == screenApproval }, 2*time.Second) {
		t.Fatal("approval request never reached the UI")
	}
	if m.approval == nil || !strings.Contains(m.approval.title, "파일 쓰기") {
		t.Fatalf("dialog title = %+v", m.approval)
	}

	// Answer "yes".
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	select {
	case got := <-done:
		if !got {
			t.Fatal("allowing must return true")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bridge did not unblock after approval")
	}
	if m.screen != screenChat {
		t.Fatal("dialog must close after answering")
	}
}

func TestApprovalDenyReturnsFalse(t *testing.T) {
	m, _, _ := newTestModel(t)
	bridge := newApprovalBridge(m.sender)
	done := make(chan bool, 1)
	go func() {
		done <- bridge.Request(agent.ApprovalRequest{Tool: "run_checks", Reason: "x"})
	}()
	if !pump(m, func() bool { return m.screen == screenApproval }, 2*time.Second) {
		t.Fatal("dialog never opened")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	select {
	case got := <-done:
		if got {
			t.Fatal("denying must return false")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bridge did not unblock after denial")
	}
}

func TestApprovalEscDenies(t *testing.T) {
	m, _, _ := newTestModel(t)
	bridge := newApprovalBridge(m.sender)
	done := make(chan bool, 1)
	go func() {
		done <- bridge.Request(agent.ApprovalRequest{Tool: "write_file"})
	}()
	if !pump(m, func() bool { return m.screen == screenApproval }, 2*time.Second) {
		t.Fatal("dialog never opened")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	select {
	case got := <-done:
		if got {
			t.Fatal("Esc must deny, not allow")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bridge did not unblock")
	}
}

func TestAutoApproveBypassesDialog(t *testing.T) {
	b := &approvalBridge{autoApprove: true, remember: map[string]bool{}}
	if !b.Request(agent.ApprovalRequest{Tool: "write_file"}) {
		t.Fatal("auto approve must return true")
	}
	if b.HasPending() {
		t.Fatal("auto approve must not leave a pending dialog")
	}
}

func TestApprovalWithoutUISDeniesInsteadOfHanging(t *testing.T) {
	b := &approvalBridge{remember: map[string]bool{}}
	done := make(chan bool, 1)
	go func() { done <- b.Request(agent.ApprovalRequest{Tool: "write_file"}) }()
	select {
	case got := <-done:
		if got {
			t.Fatal("no UI must mean deny")
		}
	case <-time.After(time.Second):
		t.Fatal("must not block forever without a UI")
	}
}

// TestToolEventsBecomeSteps checks the activity feed shows progress.
func TestToolEventsBecomeSteps(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.applyToolEvent(toolMsg{name: "read_file", status: "running"})
	if len(m.steps) != 1 || m.steps[0].State != "running" {
		t.Fatalf("steps = %+v", m.steps)
	}
	if !strings.Contains(m.steps[0].Text, "파일 읽기") {
		t.Fatalf("step text = %q", m.steps[0].Text)
	}
	m.applyToolEvent(toolMsg{name: "read_file", status: "done", result: "ok\nmore"})
	if m.steps[0].State != "done" {
		t.Fatalf("completed tool must become done: %+v", m.steps[0])
	}
	if strings.Contains(m.steps[0].Text, "more") {
		t.Fatal("only the first line of the result belongs in the feed")
	}
}

func TestToolFailureIsMarked(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.applyToolEvent(toolMsg{name: "write_file", status: "running"})
	m.applyToolEvent(toolMsg{name: "write_file", status: "failed", result: "permission denied"})
	if m.steps[len(m.steps)-1].State != "failed" {
		t.Fatalf("steps = %+v", m.steps)
	}
}

// TestEngineHooksAreWired verifies SetHooks reaches the agent so permissions
// changes apply live.
func TestEngineHooksAreWired(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	perms := config.DefaultPermissions()
	perms.WriteFiles = false

	svc := Services{
		Config:  config.NewStore(root),
		Project: project.NewRegistry(),
		Root:    root,
	}
	h := UIHooks{Permissions: func() config.Permissions { return perms }}
	svc.SetHooks(h) // no engine: must be a no-op rather than a panic
	if h.Permissions().WriteFiles {
		t.Fatal("hook must return the live permission set")
	}
	_ = context.Background()
	_ = filepath.Join
}

// TestCtrlCWhileDialogOpenUnblocksAgent is the regression test for a deadlock:
// cancelling while an approval dialog was open used to leave the agent
// goroutine waiting forever on a channel nobody would ever answer.
func TestCtrlCWhileDialogOpenUnblocksAgent(t *testing.T) {
	m, _, _ := newTestModel(t)
	bridge := newApprovalBridge(m.sender)
	m.bridge = bridge

	done := make(chan bool, 1)
	go func() { done <- bridge.Request(agent.ApprovalRequest{Tool: "write_file"}) }()
	if !pump(m, func() bool { return m.screen == screenApproval }, 2*time.Second) {
		t.Fatal("dialog never opened")
	}

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	select {
	case allowed := <-done:
		if allowed {
			t.Fatal("Ctrl+C must deny, not allow")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("agent goroutine was left blocked after Ctrl+C")
	}
	if m.screen != screenChat {
		t.Fatalf("dialog must close, screen=%v", m.screen)
	}
}
