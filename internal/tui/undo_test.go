package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUndoRestoresNewFile: a file the agent created is removed by /undo.
func TestUndoRestoresNewFile(t *testing.T) {
	m, _, root := newTestModel(t)
	path := "generated.go"
	if err := os.WriteFile(filepath.Join(root, path), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.noteWrite("Wrote " + path)

	submit(m, "/undo")
	if _, err := os.Stat(filepath.Join(root, path)); !os.IsNotExist(err) {
		t.Fatal("undo must delete a file the agent created")
	}
	text := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "되돌렸습니다") {
		t.Fatalf("undo must report what it did:\n%s", text)
	}
}

// TestUndoRestoresPreviousContent: for an edited file the backup content comes
// back byte for byte.
func TestUndoRestoresPreviousContent(t *testing.T) {
	m, _, root := newTestModel(t)
	original := "package main\n\nfunc old() {}\n"
	target := filepath.Join(root, "main.go")
	if err := os.WriteFile(target, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	backupDir := filepath.Join(root, ".easycode", "backups", "abc")
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(backupDir, "before-write-1.bak")
	if err := os.WriteFile(backup, []byte(original), 0o600); err != nil {
		t.Fatal(err)
	}
	// The agent already replaced the file.
	if err := os.WriteFile(target, []byte("package main\n\nfunc new_() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.noteWrite("Wrote main.go\nprevious version backed up to " + backup)

	submit(m, "/undo")
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != original {
		t.Fatalf("restored content = %q, want %q", got, original)
	}
}

// TestUndoThenRedoRoundTrips: redo puts the agent's write back.
func TestUndoThenRedoRoundTrips(t *testing.T) {
	m, _, root := newTestModel(t)
	written := "package main\n\nfunc generated() {}\n"
	target := filepath.Join(root, "new.go")
	if err := os.WriteFile(target, []byte(written), 0o644); err != nil {
		t.Fatal(err)
	}
	m.noteWrite("Wrote new.go")

	submit(m, "/undo")
	submit(m, "/redo")
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("redo did not recreate the file: %v", err)
	}
	if string(got) != written {
		t.Fatalf("redo content = %q, want %q", got, written)
	}
}

// TestUndoWithNothingToUndoIsHonest: no invented success.
func TestUndoWithNothingToUndoIsHonest(t *testing.T) {
	m, _, _ := newTestModel(t)
	submit(m, "/undo")
	submit(m, "/redo")
	text := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "되돌릴 변경이 없습니다") {
		t.Fatalf("undo must say there is nothing to undo:\n%s", text)
	}
	if !strings.Contains(text, "복구할 변경이 없습니다") {
		t.Fatalf("redo must say there is nothing to redo:\n%s", text)
	}
}

// TestUndoRefusedWhileRunning keeps the journal consistent during a task.
func TestUndoRefusedWhileRunning(t *testing.T) {
	m, _, root := newTestModel(t)
	path := filepath.Join(root, "keep.go")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.noteWrite("Wrote keep.go")
	m.running = true
	// While running the text box is inert, so drive the dispatcher directly.
	m.runCommand("/undo")
	if _, err := os.Stat(path); err != nil {
		t.Fatal("undo must not run while a task is active")
	}
	if !strings.Contains(stripANSI(strings.Join(m.lines, "\n")), "작업 중에는") {
		t.Fatal("refusal must be explained")
	}
}

// TestJournalCorruptionDoesNotBreakUndo: a bad journal reads as empty.
func TestJournalCorruptionDoesNotBreakUndo(t *testing.T) {
	m, _, _ := newTestModel(t)
	path := m.journalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{{{"), 0o600); err != nil {
		t.Fatal(err)
	}
	submit(m, "/undo") // must not panic
	if !strings.Contains(stripANSI(strings.Join(m.lines, "\n")), "되돌릴 변경이 없습니다") {
		t.Fatal("corrupt journal must behave like an empty one")
	}
}

// TestNoteWriteParsesAgentOutput covers both shapes the registry returns.
func TestNoteWriteParsesAgentOutput(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.noteWrite("Wrote a.go")
	j := m.loadJournal()
	if len(j.Entries) != 1 || j.Entries[0].Path != "a.go" || j.Entries[0].Existed {
		t.Fatalf("journal = %+v", j.Entries)
	}
	m.noteWrite("Wrote b.go\nprevious version backed up to /tmp/x.bak")
	j = m.loadJournal()
	if len(j.Entries) != 2 {
		t.Fatalf("entries = %d", len(j.Entries))
	}
	if !j.Entries[1].Existed || j.Entries[1].Backup != "/tmp/x.bak" {
		t.Fatalf("entry = %+v", j.Entries[1])
	}
	// Unrelated output must not create entries.
	m.noteWrite("dir .\nfile x")
	if len(m.loadJournal().Entries) != 2 {
		t.Fatal("non-write output must not be journaled")
	}
}
