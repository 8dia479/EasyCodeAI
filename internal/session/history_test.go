package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTranscriptSkipsToolOnlyEndings: old files end mid-tool-call. The chat view
// must still show every answer that exists instead of stopping at the last
// question with nothing under it.
func TestTranscriptSkipsToolOnlyEndings(t *testing.T) {
	dir := t.TempDir()
	body := `{"version":2,"task":"x","session":"s","workspace":"/w","phase":"interrupted",
	"updated_at":"2026-01-02T03:04:05Z","messages":[
	  {"role":"system","content":"sys"},
	  {"role":"user","content":"레이싱 게임 만들어줘"},
	  {"role":"assistant","content":"확인하겠습니다.","tool_calls":[{"id":"c1","type":"function"}]},
	  {"role":"tool","tool_call_id":"c1","content":"listed files"},
	  {"role":"assistant","content":"package.json 만 있습니다."},
	  {"role":"user","content":"이어서 만들어"},
	  {"role":"assistant","content":"","tool_calls":[{"id":"c2","type":"function"}]},
	  {"role":"tool","tool_call_id":"c2","content":"Wrote src/main.js"}
	]}`
	path := filepath.Join(dir, "x.json")
	os.WriteFile(path, []byte(body), 0o600)

	turns, err := Transcript(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 2 {
		t.Fatalf("turns = %d, want 2: %+v", len(turns), turns)
	}
	// Both answers belong to the same exchange; a chat shows one bubble.
	if !strings.Contains(turns[0].Assistant, "확인하겠습니다.") || !strings.Contains(turns[0].Assistant, "package.json") {
		t.Errorf("first answer = %q", turns[0].Assistant)
	}
	// The second question got no text answer, but it must not swallow the
	// first one or invent an empty bubble above it.
	if turns[1].User != "이어서 만들어" {
		t.Errorf("second turn = %+v", turns[1])
	}
}
