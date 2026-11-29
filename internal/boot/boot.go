// Package boot makes the program's first terminal interaction safe.
//
// Bubble Tea's package initialiser calls lipgloss.HasDarkBackground(), which
// sends an OSC 11 query and then blocks reading the reply. Its timeout is five
// seconds per byte, and some terminals never answer: cmd.exe's console, a plain
// Windows ssh session, anything behind a serial or dumb emulator. On those the
// program appears to start and then ignores every key for the first five
// seconds — typed characters, Tab and Enter all vanish — which is exactly what
// it looked like from a Windows CMD shell.
//
// By installing our own never-blocking renderer before bubbletea's init runs,
// the query never leaves the process. The import of this package must come
// before any import that reaches bubbletea.
package boot

import (
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"
)

// Quiet disables terminal interrogation. Exported so tests can call it too.
func Quiet() {
	// io.Discard is the key part: a renderer over a real tty would ask the
	// terminal for its background colour and wait for an answer.
	output := termenv.NewOutput(devNull{},
		termenv.WithProfile(termenv.ANSI256),
		termenv.WithTTY(true),
		termenv.WithUnsafe(),
	)
	renderer := lipgloss.NewRenderer(devNull{})
	renderer.SetOutput(output)
	renderer.SetColorProfile(termenv.ANSI256)
	renderer.SetHasDarkBackground(true)
	lipgloss.SetDefaultRenderer(renderer)
}

// devNull is an io.Writer that goes nowhere. termenv writes its queries to
// this handle, so nothing is sent and nothing can block waiting for a reply.
type devNull struct{}

func (devNull) Write(p []byte) (int, error) { return len(p), nil }

func init() { Quiet() }
