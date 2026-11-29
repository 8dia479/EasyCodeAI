package tui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/mattn/go-runewidth"
)

// Colors use the 256-color palette so they degrade sanely on the limited
// terminals Termux usually hosts.
const (
	cAccent  = lipgloss.Color("81")  // cyan
	cAccent2 = lipgloss.Color("114") // green
	cDim     = lipgloss.Color("241")
	cDim2    = lipgloss.Color("244")
	cText    = lipgloss.Color("252")
	cWarn    = lipgloss.Color("214")
	cErr     = lipgloss.Color("203")
	cOK      = lipgloss.Color("114")
	cSel     = lipgloss.Color("212")
)

var (
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	mutedStyle = lipgloss.NewStyle().Foreground(cDim)
	dimStyle   = lipgloss.NewStyle().Foreground(cDim2)
	textStyle  = lipgloss.NewStyle().Foreground(cText)
	userStyle  = lipgloss.NewStyle().Bold(true).Foreground(cAccent2)
	agentStyle = lipgloss.NewStyle().Bold(true).Foreground(cAccent)
	warnStyle  = lipgloss.NewStyle().Foreground(cWarn)
	errStyle   = lipgloss.NewStyle().Foreground(cErr)
	okStyle    = lipgloss.NewStyle().Foreground(cOK)
	selStyle   = lipgloss.NewStyle().Bold(true).Foreground(cSel)
	toolStyle  = lipgloss.NewStyle().Foreground(cWarn)
	// cursorStyle matches the block cursor the chat input draws, so the text
	// modal looks like the same program.
	cursorStyle = lipgloss.NewStyle().Foreground(cAccent)
	boxStyle    = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(cDim).
			Padding(0, 1)
	popupStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(cAccent).
			Padding(0, 1)
)

func headerBanner() string {
	return titleStyle.Render("EasyCodeAI") +
		dimStyle.Render("  ·  터미널 코딩 에이전트")
}

// ── header ──────────────────────────────────────────────────────────────────

// header renders project · branch · model · effort · state, dropping the
// least important pieces first as the terminal narrows. A clipped word in the
// header looks like a rendering bug, so each candidate layout must fit.
func (m *Model) header() string {
	w := m.safeWidth()
	logo := " " + titleStyle.Render("◆ EasyCodeAI")

	name := m.proj.Name
	if name == "" {
		name = baseName(m.svc.Root)
	}
	modelLabel := m.currentModel().Label()

	state := okStyle.Render("○ 대기")
	if m.running {
		state = warnStyle.Render("● 작업 중")
	}
	if m.unattended {
		// Never let this be invisible: everything the agent asks for is being
		// approved without a human in the loop.
		state = state + " " + warnStyle.Render("🔓 무인")
	}

	candidates := [][]string{
		{mutedStyle.Render("📁 " + name), mutedStyle.Render("⎇ " + m.proj.GitBranch),
			mutedStyle.Render("model ") + textStyle.Render(modelLabel),
			mutedStyle.Render("effort ") + textStyle.Render(string(m.settings.Effort)), state},
		{mutedStyle.Render("📁 " + name), mutedStyle.Render("⎇ " + m.proj.GitBranch), textStyle.Render(modelLabel), state},
		{mutedStyle.Render("📁 " + name), textStyle.Render(modelLabel), state},
		{mutedStyle.Render("📁 " + name), state},
		{mutedStyle.Render("📁 " + name)},
	}
	for _, bits := range candidates {
		cleaned := bits[:0]
		for _, b := range bits {
			if b != "" && !strings.HasSuffix(b, "⎇ ") {
				cleaned = append(cleaned, b)
			}
		}
		if len(cleaned) == 0 {
			continue
		}
		line := logo + "  " + strings.Join(cleaned, dimStyle.Render(" · "))
		if lipgloss.Width(line) <= w {
			return fit(line, w)
		}
		// Last resort before dropping the model: keep it but shorten it.
		if len(bits) == 3 {
			limit := w - lipgloss.Width(logo) - 2 - lipgloss.Width(bits[0]) -
				lipgloss.Width(state) - 7
			if limit >= 8 {
				short := logo + "  " + bits[0] + dimStyle.Render(" · ") +
					textStyle.Render(truncate(modelLabel, limit)) +
					dimStyle.Render(" · ") + state
				if lipgloss.Width(short) <= w {
					return fit(short, w)
				}
			}
		}
	}
	return fit(logo, w)
}

func baseName(p string) string {
	p = strings.TrimRight(p, "/")
	if i := strings.LastIndexByte(p, '/'); i >= 0 && i < len(p)-1 {
		return p[i+1:]
	}
	return p
}

// ── transcript ──────────────────────────────────────────────────────────────

// viewport renders the scrollable conversation area of the given height.
func (m *Model) viewport(height int) string {
	w := m.safeWidth()
	avail := height
	if avail < 1 {
		avail = 1
	}
	// Word-wrap every line to the terminal width minus padding.
	wrapped := make([]string, 0, len(m.lines)+8)
	for _, l := range m.lines {
		wrapped = append(wrapped, wrapStyled(l, w-2)...)
	}

	end := len(wrapped) - m.scroll
	if end < 0 {
		end = 0
	}
	if end > len(wrapped) {
		end = len(wrapped)
	}
	start := end - avail
	if start < 0 {
		start = 0
	}
	out := wrapped[start:end]

	// Pad so the transcript does not jump when it is short.
	for len(out) < avail {
		out = append(out, "")
	}
	return strings.Join(out, "\n")
}

// ── activity steps ──────────────────────────────────────────────────────────

// Step is one line in the agent activity feed.
type Step struct {
	State string // running | done | todo | failed
	Text  string
}

// refreshSteps trims finished steps that have scrolled into the transcript.
func (m *Model) refreshSteps() {
	if m.scroll != 0 {
		return
	}
	if len(m.steps) > 6 {
		m.steps = m.steps[len(m.steps)-6:]
	}
}

func (m *Model) renderSteps(width int) string {
	if len(m.steps) == 0 {
		return ""
	}
	var b strings.Builder
	for _, s := range m.steps {
		var mark string
		switch s.State {
		case "running":
			mark = warnStyle.Render("●")
		case "done":
			mark = okStyle.Render("✓")
		case "failed":
			mark = errStyle.Render("✗")
		default:
			mark = dimStyle.Render("○")
		}
		b.WriteString("  " + mark + " " + dimStyle.Render(truncate(s.Text, width-6)) + "\n")
	}
	return b.String()
}

// ── input ───────────────────────────────────────────────────────────────────

func (m *Model) inputLine() string {
	w := m.safeWidth()
	if m.running {
		label := " 작업 중… (Ctrl+C 로 취소)"
		if m.stopping {
			label = " 취소 중…"
		}
		// While the model is being waited on, show how long: a still screen
		// with no number reads as a crash, which is exactly the complaint.
		if m.waiting != nil {
			label = " " + m.waiting.Describe() + "  ·  Ctrl+C 취소"
		}
		return warnStyle.Width(w).Render("›" + label)
	}

	// The cursor is clamped here as well as in update: rendering must never be
	// able to kill the program, whatever state an edit path left behind.
	cursor := m.cursor
	if cursor > len(m.input) {
		cursor = len(m.input)
	}
	if cursor < 0 {
		cursor = 0
	}
	before := string(m.input[:cursor])
	after := string(m.input[cursor:])

	// Draw an explicit block cursor. A terminal caret is invisible inside a
	// Bubble Tea frame, and Termux keyboards often move focus around, so the
	// block is the only reliable indication of where typing will land.
	caret := "▏"
	if after == "" {
		caret = "▌"
	}
	line := "› " + before + lipgloss.NewStyle().Foreground(cAccent).Render(caret) + after

	// Horizontal scroll inside the input when it exceeds the width.
	if lipgloss.Width(line) > w {
		cells := 0
		var b strings.Builder
		// Keep the visible tail, which is where the cursor is.
		rl := []rune(line)
		var keep []rune
		for i := len(rl) - 1; i >= 0; i-- {
			cw := runewidth.RuneWidth(rl[i])
			if cells+cw > w-2 {
				break
			}
			keep = append(keep, rl[i])
			cells += cw
		}
		b.WriteString("…")
		for i := len(keep) - 1; i >= 0; i-- {
			b.WriteRune(keep[i])
		}
		line = b.String()
	}
	return textStyle.Render(line)
}

// ── footer ──────────────────────────────────────────────────────────────────

func (m *Model) footer() string {
	w := m.safeWidth()
	hints := []string{"Ctrl+C 취소/종료", "Tab 자동완성", "PgUp/PgDn 스크롤", "/help"}
	line := mutedStyle.Render(" " + strings.Join(hints, "  ·  "))
	if lipgloss.Width(line) > w {
		line = mutedStyle.Render(" Ctrl+C · Tab · /help")
	}
	return fit(line, w)
}

// helpBar shows the context-sensitive key bindings at the bottom.
func (m *Model) helpBar() string {
	keys := "↑/↓ 이동   Enter 선택   Esc 닫기"
	if m.screen == screenPermissions {
		keys = "↑/↓ 이동   Enter 토글   Esc 닫기   /permissions ask off"
	} else if m.screen == screenModel || m.screen == screenEffort {
		keys = "↑/↓ 이동   Enter 적용   Esc 취소"
	} else if m.screen == screenConfirm {
		keys = "y 확인   n 취소   Esc 취소"
	} else if m.screen == screenApproval {
		keys = "y 허용   n 거부   Esc 거부"
	} else if m.screen == screenHelp || m.screen == screenSessions || m.screen == screenProject {
		keys = "Esc 닫기"
	}
	return dimStyle.Render(" " + keys)
}

// ── helpers ─────────────────────────────────────────────────────────────────

// truncate shortens by display cells, so Korean text (2 cells per glyph) is
// cut at the right point instead of overflowing the line.
func truncate(s string, n int) string {
	if n < 1 {
		return ""
	}
	if lipgloss.Width(s) <= n {
		return s
	}
	var b strings.Builder
	cells := 0
	for _, r := range s {
		w := runewidth.RuneWidth(r)
		if cells+w > n-1 {
			break
		}
		b.WriteRune(r)
		cells += w
	}
	return b.String() + "…"
}

// fit pads or truncates a rendered line to exactly n cells, ignoring escape
// sequences so colours are not cut in half.
func fit(s string, n int) string {
	vis := lipgloss.Width(s)
	if vis == n {
		return s
	}
	if vis > n {
		return truncateANSI(s, n)
	}
	return s + strings.Repeat(" ", n-vis)
}

// truncateANSI walks the string copying printable cells and preserving every
// escape sequence it passes, so the result keeps its colours.
func truncateANSI(s string, n int) string {
	var b strings.Builder
	cells := 0
	inEsc := false
	for _, r := range s {
		if inEsc {
			b.WriteRune(r)
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				inEsc = false
			}
			continue
		}
		if r == 0x1b {
			inEsc = true
			b.WriteRune(r)
			continue
		}
		w := runewidth.RuneWidth(r)
		if cells+w > n {
			break
		}
		b.WriteRune(r)
		cells += w
	}
	b.WriteString("\x1b[0m")
	return b.String()
}

// wrapStyled wraps a line that may contain ANSI codes and East Asian text.
// Escape sequences are zero-width and CJK glyphs are two cells wide, so a naive
// rune-count wrap would both split colours and overflow the terminal.
func wrapStyled(s string, width int) []string {
	if width < 4 {
		width = 4
	}
	if lipgloss.Width(s) <= width {
		return []string{s}
	}
	// Split into visual tokens (escape runs stay attached to the next glyph so
	// colours survive the break), then greedily fill each line.
	type token struct {
		text  string
		width int
		space bool
	}
	var tokens []token
	var pending strings.Builder // escape sequences awaiting their glyph
	inEsc := false
	var esc strings.Builder

	for _, r := range s {
		if inEsc {
			esc.WriteRune(r)
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				inEsc = false
				pending.WriteString(esc.String())
				esc.Reset()
			}
			continue
		}
		if r == 0x1b {
			inEsc = true
			esc.Reset()
			esc.WriteRune(r)
			continue
		}
		if r == '\n' {
			tokens = append(tokens, token{text: pending.String(), width: -1})
			pending.Reset()
			continue
		}
		tokens = append(tokens, token{
			text:  pending.String() + string(r),
			width: runewidth.RuneWidth(r),
			space: r == ' ',
		})
		pending.Reset()
	}
	if esc.Len() > 0 {
		pending.WriteString(esc.String())
	}

	var out []string
	var cur strings.Builder
	cells := 0
	flush := func() {
		out = append(out, cur.String())
		cur.Reset()
		cells = 0
	}
	for _, tk := range tokens {
		if tk.width < 0 { // hard newline
			flush()
			continue
		}
		if cells+tk.width > width && cells > 0 {
			// Do not start a line with a space that caused the break.
			if tk.space {
				flush()
				continue
			}
			flush()
		}
		cur.WriteString(tk.text)
		cells += tk.width
	}
	if cur.Len() > 0 || len(out) == 0 {
		flush()
	}
	return out
}

func percent(part, total int) string {
	if total <= 0 {
		return "0%"
	}
	return fmt.Sprintf("%d%%", part*100/total)
}
