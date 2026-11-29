package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestFileNameMatchesAgentHash(t *testing.T) {
	// The agent hashes the session key with SHA-256 and appends .json; a
	// mismatch here would make /resume open the wrong file.
	if got := FileName(""); got != "checkpoint.json" {
		t.Fatalf("empty key = %q", got)
	}
	if got := FileName("default"); got != "checkpoint.json" {
		t.Fatalf("default key = %q", got)
	}
	got := FileName("my-session")
	if len(got) != 64+5 || !strings.HasSuffix(got, ".json") {
		t.Fatalf("named key = %q", got)
	}
	// Deterministic.
	if FileName("my-session") != got {
		t.Fatal("FileNames must be deterministic")
	}
	if FileName("other") == got {
		t.Fatal("different keys must map to different files")
	}
}

func TestKeyFromFile(t *testing.T) {
	if got := KeyFromFile("checkpoint.json"); got != "default" {
		t.Fatalf("got %q", got)
	}
	if got := KeyFromFile("abc.json"); got != "abc" {
		t.Fatalf("got %q", got)
	}
}

func TestListReadsAndSortsCheckpoints(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("a.json", `{"task":"older task","session":"s1","phase":"completed","round":2,"updated_at":"2026-01-01T00:00:00Z"}`)
	write("b.json", `{"task":"newer task","session":"s2","phase":"interrupted","round":5,"updated_at":"2026-02-01T00:00:00Z"}`)
	write("notes.txt", "ignored")
	write("broken.json", "{{{")

	records, err := List(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("got %d records, want 2 (broken files skipped)", len(records))
	}
	if records[0].Key != "s2" {
		t.Fatalf("newest first expected, got %+v", records)
	}
	if records[0].Finished() {
		t.Fatal("interrupted session must not report finished")
	}
	if !records[1].Finished() {
		t.Fatal("completed session must report finished")
	}
}

func TestListMissingDirectoryIsNotAnError(t *testing.T) {
	records, err := List(filepath.Join(t.TempDir(), "nope"))
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if len(records) != 0 {
		t.Fatal("expected no records")
	}
}

func TestListTruncatesLongTaskText(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("가", 200)
	body := `{"task":"` + long + `\nsecond line","session":"s","phase":"completed","updated_at":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "c.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	records, _ := List(dir)
	if len(records) != 1 {
		t.Fatal("record missing")
	}
	if strings.Contains(records[0].Task, "second line") {
		t.Fatal("only the first line belongs in the summary")
	}
	if len([]rune(records[0].Task)) > 90 {
		t.Fatalf("summary too long: %d runes", len([]rune(records[0].Task)))
	}
}

func TestListFallsBackToDefaultKey(t *testing.T) {
	dir := t.TempDir()
	body := `{"task":"t","phase":"completed","updated_at":"2026-01-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(dir, "checkpoint.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	records, _ := List(dir)
	if len(records) != 1 || records[0].Key != "default" {
		t.Fatalf("records = %+v", records)
	}
}

func TestValidateKey(t *testing.T) {
	valid := []string{"a", "abc-123", "A.b_c", strings.Repeat("a", 64)}
	for _, k := range valid {
		if err := ValidateKey(k); err != nil {
			t.Fatalf("%q rejected: %v", k, err)
		}
	}
	invalid := []string{"", "a b", "a/b", strings.Repeat("a", 65), "한글"}
	for _, k := range invalid {
		if err := ValidateKey(k); err == nil {
			t.Fatalf("%q accepted", k)
		}
	}
}

func TestNewKeyFormat(t *testing.T) {
	key := NewKey(time.Date(2026, 11, 9, 7, 30, 5, 0, time.UTC))
	if key != "20261109-073005" {
		t.Fatalf("key = %q", key)
	}
	if err := ValidateKey(key); err != nil {
		t.Fatalf("generated key is invalid: %v", err)
	}
}

// TestTranscriptIsJustTheConversation: a chat view shows what was asked and
// what came back. Program nudges, the end marker and tool rows never appear,
// including in files written before they were flagged.
func TestTranscriptIsJustTheConversation(t *testing.T) {
	dir := t.TempDir()
	body := `{"version":2,"task":"first","session":"s","workspace":"/w","phase":"completed",
	"updated_at":"2026-01-02T03:04:05Z","messages":[
	  {"role":"system","content":"sys"},
	  {"role":"user","content":"레이싱 게임 만들어줘"},
	  {"role":"assistant","content":"만들었습니다.<easycode-done>"},
	  {"role":"user","content":"Continue the task. Use available tools to inspect, edit, and verify."},
	  {"role":"assistant","content":"","tool_calls":[{"id":"c1","type":"function"}]},
	  {"role":"tool","tool_call_id":"c1","content":"wrote src/main.js"},
	  {"role":"user","content":"조향이 반대로 되는데?"},
	  {"role":"assistant","content":"부호를 고쳤습니다."},
	  {"role":"user","content":"계속","internal":true}
	]}`
	path := filepath.Join(dir, "x.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	turns, err := Transcript(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want 2: %+v", len(turns), turns)
	}
	if turns[0].User != "레이싱 게임 만들어줘" || turns[0].Assistant != "만들었습니다." {
		t.Errorf("turn 1 = %+v", turns[0])
	}
	if turns[1].Assistant != "부호를 고쳤습니다." {
		t.Errorf("turn 2 = %+v", turns[1])
	}
	for _, tr := range turns {
		if strings.Contains(tr.Assistant, "<easycode-done>") || strings.Contains(tr.User, "Continue the task") {
			t.Errorf("internal text leaked: %+v", tr)
		}
	}
}
