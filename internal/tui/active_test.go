package tui

import (
	"strings"
	"testing"
)

func joinLines(l []string) string { return strings.Join(l, "\n") }
func contains(s, sub string) bool { return strings.Contains(s, sub) }

// TestStartupOpensTheMostRecentChat: with conversations on disk and no marker,
// the last one is on screen. This is the case a real project hits when the
// marker was never written.
func TestStartupOpensTheMostRecentChat(t *testing.T) {
	_, _, root := newTestModel(t)
	seedSession(t, root, "old-chat", "first question", []map[string]any{
		{"role": "user", "content": "first question"},
		{"role": "assistant", "content": "first answer"},
	})
	// A second, newer conversation.
	seedSession(t, root, "new-chat", "second question", []map[string]any{
		{"role": "user", "content": "second question"},
		{"role": "assistant", "content": "second answer"},
	})
	m2, _ := newTestModelIn(t, root)
	if m2.sessionKey != "new-chat" {
		t.Fatalf("startup opened %q, want the most recent chat", m2.sessionKey)
	}
	text := stripANSI(joinLines(m2.lines))
	if !contains(text, "second question") || !contains(text, "second answer") {
		t.Fatalf("the last chat's history is not on screen:\n%s", text)
	}
}
