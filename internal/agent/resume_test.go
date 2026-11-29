package agent

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/8dia479/EasyCodeAI/internal/nim"
	"github.com/8dia479/EasyCodeAI/internal/workspace"
)

func TestResumeRejectsDifferentWorkspace(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("EASYCODE_STATE_DIR", stateDir)
	t.Setenv("EASYCODE_SESSION", "default")
	projectDir := t.TempDir()
	ws, err := workspace.New(projectDir)
	if err != nil {
		t.Fatal(err)
	}
	otherWorkspace := filepath.Join(stateDir, "another-project")
	cp := Checkpoint{
		Task:      "continue work",
		Workspace: otherWorkspace,
		Phase:     "interrupted",
		Messages: []nim.Message{
			{Role: "system", Content: "system"},
			{Role: "user", Content: "continue work"},
		},
	}
	if err := saveCheckpoint(cp); err != nil {
		t.Fatal(err)
	}

	engine := New(nil, ws, Options{})
	err = engine.Resume(context.Background(), &strings.Builder{})
	if err == nil || !strings.Contains(err.Error(), "belongs to workspace") {
		t.Fatalf("Resume() error = %v, want workspace mismatch", err)
	}
}

// TestResumeContinuesACompletedSession: finishing a task ends the request, not
// the conversation. /resume on a completed session continues it, which is what
// makes a session a session.
func TestResumeContinuesACompletedSession(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv("EASYCODE_STATE_DIR", stateDir)
	t.Setenv("EASYCODE_SESSION", "default")
	projectDir := t.TempDir()
	ws, err := workspace.New(projectDir)
	if err != nil {
		t.Fatal(err)
	}
	cp := Checkpoint{
		Task:      "finished task",
		Workspace: ws.Root,
		Phase:     "completed",
		Messages: []nim.Message{
			{Role: "system", Content: "system"},
			{Role: "user", Content: "finished task"},
			{Role: "assistant", Content: "done"},
		},
	}
	if err := saveCheckpoint(cp); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	engine := New(nil, ws, Options{})
	err = engine.Resume(context.Background(), &out)
	if err != nil && strings.Contains(err.Error(), "already completed") {
		t.Fatalf("a completed session must be continuable: %v", err)
	}
	// Whatever the run did, the conversation must still be the one on disk.
	saved, loadErr := loadCheckpoint()
	if loadErr != nil {
		t.Fatal(loadErr)
	}
	// "" and "default" name the same checkpoint file.
	if saved.Session != "" && saved.Session != "default" {
		t.Fatalf("resume moved the checkpoint to session %q", saved.Session)
	}
}

func TestCanCompleteRequiresChecksAfterModifications(t *testing.T) {
	cases := []struct {
		name string
		cp   Checkpoint
		want bool
	}{
		{name: "no changes", cp: Checkpoint{}, want: true},
		{name: "modified but not checked", cp: Checkpoint{Modified: true, Verification: "not-run"}, want: false},
		{name: "checks failed", cp: Checkpoint{Modified: true, Verification: "failed"}, want: false},
		{name: "checks passed", cp: Checkpoint{Modified: true, Verification: "passed"}, want: true},
		{name: "checker unavailable", cp: Checkpoint{Modified: true, Verification: "unavailable"}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := canComplete(tc.cp); got != tc.want {
				t.Fatalf("canComplete() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestRunArchivesUnfinishedSession changed contract: starting a new task must
// not dead-end on a leftover interrupted run. The old task is archived to its
// own file so it stays recoverable, and the new task proceeds.
func TestRunArchivesUnfinishedSession(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EASYCODE_STATE_DIR", dir)
	t.Setenv("EASYCODE_SESSION", "default")
	projectDir := t.TempDir()
	ws, err := workspace.New(projectDir)
	if err != nil {
		t.Fatal(err)
	}
	cp := Checkpoint{
		Task:      "important unfinished task",
		Workspace: ws.Root,
		Phase:     "interrupted",
		Messages: []nim.Message{
			{Role: "system", Content: "system"},
			{Role: "user", Content: "important unfinished task"},
		},
	}
	if err := saveCheckpoint(cp); err != nil {
		t.Fatal(err)
	}
	engine := New(nil, ws, Options{})
	// The nil client is a stand-in here; we only care what happened to the
	// checkpoints before the first model call, so a panic is expected and the
	// assertions below still run.
	func() {
		defer func() { _ = recover() }()
		_ = engine.Run(context.Background(), "new task", &strings.Builder{})
	}()

	saved, err := loadCheckpoint()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Task != "new task" {
		t.Fatalf("new task was not started: %q", saved.Task)
	}

	// The interrupted task must still exist somewhere under a distinct name.
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if !strings.Contains(e.Name(), "archived") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var archived Checkpoint
		if err := json.Unmarshal(data, &archived); err != nil {
			continue
		}
		if archived.Task == "important unfinished task" {
			found = true
		}
	}
	if !found {
		t.Fatal("the interrupted task must be archived, not destroyed")
	}
}

// TestPermissionDeniedCheckIsUnavailableNotFailed: when run_checks is refused by
// permissions, recording "failed" made the model retry a tool that can never
// run until the round budget was gone (seen on a device: 20 rounds for
// "write hello.txt").
func TestVerificationAfterCheckError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"check actually failed", errors.New("TOOL ERROR: python syntax error"), "failed"},
		{"permission off", errors.New(`TOOL DENIED: the "run_shell" permission is off. Ask the user`), "unavailable"},
		{"user declined", errors.New("TOOL DENIED: the user declined this action."), "unavailable"},
		{"project execution disabled", errors.New("Go tests/build can execute code; rerun with --allow-project-execution"), "unavailable"},
	}
	for _, tc := range cases {
		if got := verificationAfterCheckError(tc.err); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
	// A completed modified task with an unavailable check can finish; a failed
	// one cannot.
	if !canComplete(Checkpoint{Modified: true, Verification: "unavailable"}) {
		t.Error("unavailable checks must allow completion")
	}
	if canComplete(Checkpoint{Modified: true, Verification: "failed"}) {
		t.Error("failed checks must block completion")
	}
}
