package tui

import (
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

// The cursor may never point past the input. Rendering used to slice with it and
// die: "slice bounds out of range [:13] with capacity 12" was a crash a user hit
// after typing /serve 중지 and deleting part of it.
func TestInputLineSurvivesCursorPastEnd(t *testing.T) {
	m := &Model{}
	m.width, m.height = 80, 24
	m.input = []rune("/serve 중지")
	m.cursor = 13

	if got := m.inputLine(); got == "" {
		t.Fatal("inputLine rendered nothing")
	}
}

func TestEditsKeepCursorInsideInput(t *testing.T) {
	cases := []struct {
		name string
		keys []tea.KeyMsg
	}{
		{"ctrl+k", []tea.KeyMsg{{Type: tea.KeyCtrlK}}},
		{"ctrl+u", []tea.KeyMsg{{Type: tea.KeyCtrlU}}},
		{"ctrl+w", []tea.KeyMsg{{Type: tea.KeyCtrlW}}},
		{"backspace", []tea.KeyMsg{{Type: tea.KeyBackspace}}},
		{"delete", []tea.KeyMsg{{Type: tea.KeyDelete}}},
		{"end then delete word", []tea.KeyMsg{{Type: tea.KeyEnd}, {Type: tea.KeyCtrlW}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := &Model{}
			m.width, m.height = 80, 24
			m.input = []rune("/serve 중지")
			m.cursor = len(m.input)
			for _, k := range c.keys {
				next, _ := m.Update(k)
				m = next.(*Model)
				if m.cursor > len(m.input) || m.cursor < 0 {
					t.Fatalf("after %v: cursor %d, len %d", k, m.cursor, len(m.input))
				}
			}
			_ = m.inputLine()
		})
	}
}
