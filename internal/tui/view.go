package tui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
)

// View composes one frame sized to the live terminal. Every branch clamps its
// own height, because Bubble Tea draws whatever it is given: a frame taller
// than the window scrolls the screen and mangles the layout on a phone.
func (m *Model) View() string {
	if m.quitting {
		return ""
	}
	w := m.safeWidth()

	header := m.header()
	rule := dimStyle.Render(strings.Repeat("─", w))

	// Modal panels replace the transcript but keep the header, so the user
	// never loses track of which project they are in.
	switch m.screen {
	case screenModel, screenEffort, screenPermissions, screenProject, screenSessions:
		return m.frame(header, rule, m.panel(), m.helpBar())
	case screenHelp:
		return m.frame(header, rule, m.helpView(), m.helpBar())
	case screenConfirm:
		return m.modalFrame(header, rule, m.confirmView())
	case screenApproval:
		return m.modalFrame(header, rule, m.approvalView())
	case screenPrompt:
		return m.modalFrame(header, rule, m.promptView())
	}

	return m.chatFrame(header, rule)
}

// frame assembles header / rule / body / rule / footer, clipping the body so
// the total is exactly the terminal height.
func (m *Model) frame(header, rule, body, footer string) string {
	h := m.safeHeight()
	bodyLines := strings.Split(strings.TrimRight(body, "\n"), "\n")
	budget := h - 4 // header, rule, rule, footer
	if budget < 1 {
		budget = 1
	}
	if len(bodyLines) > budget {
		bodyLines = bodyLines[:budget]
	}
	out := make([]string, 0, h)
	out = append(out, header, rule)
	out = append(out, bodyLines...)
	out = append(out, rule, footer)
	return strings.Join(out, "\n")
}

// chatFrame is the main screen: header / rule / transcript / steps / popup /
// rule / input / footer.
func (m *Model) chatFrame(header, rule string) string {
	w := m.safeWidth()
	h := m.safeHeight()

	footer := m.footer()
	steps := m.renderSteps(w)
	popup := ""
	if m.matching && len(m.matches) > 0 {
		popup = m.completionPopup()
	}

	stepsHeight := 0
	if steps != "" {
		stepsHeight = lipgloss.Height(steps)
	}
	popupHeight := 0
	if popup != "" {
		popupHeight = lipgloss.Height(popup)
	}
	// On a short terminal the popup is what the user is looking at, so the
	// transcript shrinks first; steps are dropped before the popup.
	for h-(5+stepsHeight+popupHeight) < 3 && stepsHeight > 0 {
		steps = ""
		stepsHeight = 0
	}

	bodyHeight := h - (5 + stepsHeight + popupHeight)
	if bodyHeight < 3 {
		bodyHeight = 3
	}
	body := m.viewport(bodyHeight)

	parts := []string{header, rule, body}
	if steps != "" {
		parts = append(parts, strings.TrimRight(steps, "\n"))
	}
	if popup != "" {
		parts = append(parts, popup)
	}
	parts = append(parts, rule, m.inputLine(), footer)
	return strings.Join(parts, "\n")
}

// modalFrame centres a modal box over a dim backdrop.
func (m *Model) modalFrame(header, rule, box string) string {
	h := m.safeHeight()
	boxLines := strings.Split(strings.TrimRight(box, "\n"), "\n")
	padTop := (h - 4 - len(boxLines)) / 2
	if padTop < 0 {
		padTop = 0
	}
	out := []string{header, rule}
	for i := 0; i < padTop; i++ {
		out = append(out, "")
	}
	for _, line := range boxLines {
		out = append(out, " "+line)
	}
	if len(out) < h-1 {
		out = append(out, m.helpBar())
	}
	if len(out) > h {
		out = out[:h]
	}
	return strings.Join(out, "\n")
}
