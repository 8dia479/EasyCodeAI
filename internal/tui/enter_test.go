package tui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// TestLFEntersLikeEnter: ssh clients on Windows send LF (Ctrl+J) for Enter.
// Before this, Enter looked dead there while the same build worked from a
// tablet, because only CR was mapped to KeyEnter.
func TestLFEntersLikeEnter(t *testing.T) {
	m, engine, _ := newTestModel(t)
	m.input = []rune("/ports")
	m.cursor = len(m.input)
	lineFeed := tea.KeyMsg{Type: tea.KeyCtrlJ}
	_, _ = m.handleChatKey(lineFeed)
	joined := strings.Join(m.lines, "\n")
	if !strings.Contains(joined, "사용 중인 포트") {
		t.Fatalf("LF did not submit the command:\n%s", joined)
	}
	if len(engine.ran) != 0 {
		t.Fatalf("a command was sent to the model: %v", engine.ran)
	}
	if len(m.input) != 0 {
		t.Fatalf("input was not cleared: %q", string(m.input))
	}
}

// TestCarriageReturnStillEnters: don't regress the normal path.
func TestCarriageReturnStillEnters(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.input = []rune("/ports")
	m.cursor = len(m.input)
	_, _ = m.handleChatKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !strings.Contains(strings.Join(m.lines, "\n"), "사용 중인 포트") {
		t.Fatal("Enter stopped submitting")
	}
}
