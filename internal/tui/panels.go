package tui

import (
	"strings"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/8dia479/EasyCodeAI/internal/config"
)

// handlePickerKey drives every list screen. Keeping one implementation means
// Up/Down/Enter/Esc behave identically in all of them.
func (m *Model) handlePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// The permissions screen has its own toggle semantics.
	if m.screen == screenPermissions {
		return m.handlePermissionKey(msg)
	}
	// Enter can arrive as LF over ssh (Ctrl+J); accept it everywhere.
	if isSubmitKey(msg) && msg.Type != tea.KeyEnter {
		msg.Type = tea.KeyEnter
	}

	items := m.picker.items
	if isSubmitKey(msg) && msg.Type != tea.KeyEnter {
		msg.Type = tea.KeyEnter
	}
	switch msg.Type {
	case tea.KeyEsc, tea.KeyCtrlD:
		m.screen = screenChat
		m.picker = picker{}
		return m, nil
	case tea.KeyUp:
		if len(items) > 0 {
			m.picker.index = (m.picker.index - 1 + len(items)) % len(items)
		}
		return m, nil
	case tea.KeyDown:
		if len(items) > 0 {
			m.picker.index = (m.picker.index + 1) % len(items)
		}
		return m, nil
	case tea.KeyHome:
		m.picker.index = 0
		return m, nil
	case tea.KeyEnd:
		m.picker.index = max(0, len(items)-1)
		return m, nil
	case tea.KeyEnter:
		if m.picker.index < 0 || m.picker.index >= len(items) {
			return m, nil
		}
		return m.choose(items[m.picker.index])
	}
	return m, nil
}

// choose applies the selected item from whichever picker is open.
func (m *Model) choose(item Match) (tea.Model, tea.Cmd) {
	switch m.screen {
	case screenModel:
		name := strings.TrimPrefix(item.Label, "● ")
		mod, ok := findModelByDisplay(m.settings.Models, name)
		if !ok {
			m.appendLine(errStyle.Render("모델을 찾지 못했습니다: " + name))
			m.screen = screenChat
			return m, nil
		}
		return m.applyModelChoice(mod)

	case screenEffort:
		name := strings.TrimPrefix(item.Label, "● ")
		level, ok := config.ValidEffort(name)
		if !ok {
			m.screen = screenChat
			return m, nil
		}
		return m.applyEffort(level)

	case screenProject:
		if item.Kind == "project-new" {
			// Ask for the name right here. Sending the user back to the chat
			// with a usage hint is not a feature.
			m.startProjectCreate()
			return m, nil
		}
		root := item.Label
		if i := strings.IndexByte(root, '\x00'); i >= 0 {
			root = root[i+1:]
		}
		return m.switchTo(root)

	case screenSessions:
		if item.Kind == "session-none" {
			m.screen = screenChat
			return m, nil
		}
		key := item.Value
		if key == "" {
			key = strings.TrimPrefix(item.Label, "● ")
			key = strings.TrimSuffix(key, "  (현재)")
		}
		return m.openChat(key)
	}
	m.screen = screenChat
	return m, nil
}

func findModelByDisplay(models []config.Model, name string) (config.Model, bool) {
	for _, mod := range models {
		if mod.Name == name {
			return mod, true
		}
	}
	// Fall back to ID match for entries whose name equals their id.
	return config.FindModel(models, name)
}

func (m *Model) handlePermissionKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	items := m.picker.items
	if isSubmitKey(msg) && msg.Type != tea.KeyEnter {
		msg.Type = tea.KeyEnter
	}
	switch msg.Type {
	case tea.KeyEsc:
		m.screen = screenChat
		m.picker = picker{}
		return m, nil
	case tea.KeyUp:
		if len(items) > 0 {
			m.picker.index = (m.picker.index - 1 + len(items)) % len(items)
		}
		return m, nil
	case tea.KeyDown:
		if len(items) > 0 {
			m.picker.index = (m.picker.index + 1) % len(items)
		}
		return m, nil
	case tea.KeyEnter, tea.KeySpace:
		if m.picker.index < 0 || m.picker.index >= len(items) {
			return m, nil
		}
		raw := items[m.picker.index].Label
		key := raw
		if i := strings.IndexByte(raw, '\x00'); i >= 0 {
			key = raw[i+1:]
		}
		cur := m.settings.Permissions.Get(key)
		next := !cur
		m.settings.Permissions.Set(key, next)
		if err := m.saveScope(true); err != nil {
			// The panel is full-screen, so the transcript line would be
			// invisible; say it where the user is looking.
			m.picker.err = "저장 실패: " + err.Error()
		} else {
			m.picker.err = ""
		}
		// Rebuild labels so the checkbox reflects the new state.
		m.refreshPermissionLabels()
		// Turning a tool on while "ask first" is on is the exact moment people
		// discover the dialog; name the way out instead of letting them hunt
		// for it.
		if next && key == "run_shell" && m.settings.Permissions.AskApproval {
			m.picker.note = "터미널을 켰습니다. 명령마다 허락을 묻지 않게 하려면: /permissions ask off"
		} else if next && key == "serve_ports" && m.settings.Permissions.AskApproval {
			m.picker.note = "포트 열기를 켰습니다. 묻지 않고 열게 하려면: /permissions ask off"
		} else if key == "ask_approval" && !next {
			m.picker.note = "이제 허용한 도구는 묻지 않고 바로 실행합니다."
		} else if key == "ask_approval" && next {
			m.picker.note = "도구를 쓰기 전에 매번 허락을 묻습니다."
		} else {
			m.picker.note = ""
		}
		return m, nil
	}
	return m, nil
}

func (m *Model) refreshPermissionLabels() {
	for i, item := range m.picker.items {
		raw := item.Label
		key := raw
		if j := strings.IndexByte(raw, '\x00'); j >= 0 {
			key = raw[j+1:]
		}
		for _, p := range config.PermissionList() {
			if p.Key != key {
				continue
			}
			state := "[ ]"
			if m.settings.Permissions.Get(key) {
				state = okStyle.Render("[✓]")
			}
			m.picker.items[i].Label = state + " " + p.Label + "\x00" + p.Key
		}
	}
}

// ── panel rendering ─────────────────────────────────────────────────────────

// panel renders a full-screen list, scrolling the window so the selection is
// always visible even on a 12-row terminal.
func (m *Model) panel() string {
	w := m.safeWidth()
	h := m.safeHeight()
	budget := h - 4 // header, rule, rule, footer are drawn by frame()
	if budget < 3 {
		budget = 3
	}
	// Title + hint + blank line consume three rows; the rest is the list.
	listRows := budget - 3
	if listRows < 1 {
		listRows = 1
	}

	// Build display rows first. An entry can occupy one or two rows, so the
	// window must count rows, not entries, or selecting an item near the end
	// would scroll it off-screen.
	type row struct {
		text    string
		itemIdx int // -1 for group headers and blanks
	}
	var rows []row
	lastGroup := ""
	for i, item := range m.picker.items {
		if item.Group != "" && item.Group != lastGroup && !m.picker.multi {
			rows = append(rows, row{text: " " + dimStyle.Render("── "+item.Group+" "), itemIdx: -1})
			lastGroup = item.Group
		}
		label := item.Label
		if j := strings.IndexByte(label, '\x00'); j >= 0 {
			label = label[:j]
		}
		desc := item.Desc
		selected := i == m.picker.index
		if selected {
			rows = append(rows, row{text: selStyle.Render(" ❯ " + truncate(label, w-5)), itemIdx: i})
			if desc != "" {
				rows = append(rows, row{text: "   " + textStyle.Render(truncate(desc, w-6)), itemIdx: i})
			}
		} else {
			rows = append(rows, row{text: "   " + textStyle.Render(truncate(label, w-6)), itemIdx: i})
			if desc != "" {
				rows = append(rows, row{text: "   " + dimStyle.Render(truncate(desc, w-6)), itemIdx: i})
			}
		}
	}
	if len(rows) == 0 {
		rows = append(rows, row{text: "   " + dimStyle.Render("항목이 없습니다"), itemIdx: -1})
	}

	// Reserve the last row for the position indicator on long lists.
	indicator := ""
	if len(rows) > listRows {
		indicator = " " + dimStyle.Render("▲▼ "+itoa(m.picker.index+1)+"/"+
			itoa(len(m.picker.items))+"  ("+
			percent(m.picker.index+1, len(m.picker.items))+")")
		listRows--
	}
	if listRows < 1 {
		listRows = 1
	}

	// Scroll so the selected entry's first row is visible.
	selRow := 0
	for i, r := range rows {
		if r.itemIdx == m.picker.index {
			selRow = i
			break
		}
	}
	offset := m.picker.offset
	if selRow < offset {
		offset = selRow
	}
	if selRow >= offset+listRows {
		offset = selRow - listRows + 1
	}
	if offset > len(rows)-listRows {
		offset = len(rows) - listRows
	}
	if offset < 0 {
		offset = 0
	}
	m.picker.offset = offset

	end := offset + listRows
	if end > len(rows) {
		end = len(rows)
	}

	var b strings.Builder
	b.WriteString(" " + titleStyle.Render(m.picker.title) + "\n")
	if m.picker.multi {
		b.WriteString(" " + dimStyle.Render("Enter 로 켜고 끕니다 · 변경은 즉시 저장됩니다") + "\n")
	} else {
		b.WriteString(" " + dimStyle.Render("↑/↓ 이동 · Enter 선택 · Esc 뒤로") + "\n")
	}
	b.WriteString("\n")
	for _, r := range rows[offset:end] {
		b.WriteString(r.text + "\n")
	}
	if indicator != "" {
		b.WriteString(indicator + "\n")
	}
	// A note lives inside the list budget: losing a row off the bottom of a
	// 12-row terminal is worse than a slightly shorter list.
	if m.picker.err != "" {
		b.WriteString(" " + errStyle.Render(truncate(m.picker.err, w-2)) + "\n")
	} else if m.picker.note != "" {
		b.WriteString(" " + warnStyle.Render(truncate(m.picker.note, w-2)) + "\n")
	}
	return b.String()
}

// completionPopup renders the dropdown under the input. Only the visible
// window is built, so a thousand models cannot stall a phone.
func (m *Model) completionPopup() string {
	if !m.matching || len(m.matches) == 0 {
		return ""
	}
	w := m.safeWidth()
	maxRows := 7
	if m.safeHeight() < 20 {
		maxRows = 4
	}
	start := 0
	if m.matchIndex >= maxRows {
		start = m.matchIndex - maxRows + 1
	}
	end := min(len(m.matches), start+maxRows)

	var b strings.Builder
	for i := start; i < end; i++ {
		item := m.matches[i]
		mark := "  "
		label := truncate(item.Label, 24)
		desc := truncate(item.Desc, w-34)
		row := padRight(label, max(24, min(24, w/3))) + "  " + desc
		if i == m.matchIndex {
			b.WriteString(" " + selStyle.Render("❯ "+truncate(row, w-4)) + "\n")
		} else {
			b.WriteString(" " + mutedStyle.Render(" "+label) + "  " + dimStyle.Render(desc) + "\n")
		}
		_ = mark
	}
	if len(m.matches) > maxRows {
		b.WriteString(" " + dimStyle.Render("⋯ "+itoa(len(m.matches))+"개 중 "+
			itoa(start+1)+"-"+itoa(end)) + "\n")
	}
	return popupStyle.Width(min(w-2, 80)).Render(strings.TrimRight(b.String(), "\n"))
}

// confirmView renders the yes/no modal.
func (m *Model) confirmView() string {
	w := m.safeWidth()
	prompt := "종료할까요?"
	if m.confirm != nil {
		prompt = m.confirm.prompt
	}
	var b strings.Builder
	b.WriteString(titleStyle.Render("확인") + "\n\n")
	for _, line := range wrapStyled(textStyle.Render(prompt), w-8) {
		b.WriteString(line + "\n")
	}
	b.WriteString("\n" + okStyle.Render("[y] 예") + "   " + dimStyle.Render("[n] 아니오"))
	return boxStyle.Width(min(w-2, 70)).Render(b.String())
}

// promptView renders the one-line input modal.
func (m *Model) promptView() string {
	w := m.safeWidth()
	p := m.prompt
	if p == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(titleStyle.Render(p.title) + "\n")
	if p.hint != "" {
		b.WriteString(dimStyle.Render(p.hint) + "\n")
	}
	b.WriteString("\n")
	value := string(p.value)
	if value == "" {
		value = dimStyle.Render("이름을 입력하세요")
	}
	b.WriteString(textStyle.Render("› ") + value + cursorStyle.Render("▌") + "\n")
	b.WriteString("\n" + dimStyle.Render("Enter 만들기   ·   Esc 취소"))
	return boxStyle.Width(min(w-2, 70)).Render(b.String())
}

// approvalView renders the dangerous-action prompt.
func (m *Model) approvalView() string {
	w := m.safeWidth()
	ap := m.approval
	if ap == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(warnStyle.Bold(true).Render("⚠ 승인이 필요한 작업") + "\n\n")
	b.WriteString(textStyle.Render(ap.title) + "\n")
	if ap.detail != "" {
		b.WriteString("\n")
		for _, line := range wrapStyled(dimStyle.Render(ap.detail), w-8) {
			b.WriteString(line + "\n")
		}
	}
	b.WriteString("\n" + okStyle.Render("[y] 허용") + "   " + errStyle.Render("[n] 거부") +
		"   " + dimStyle.Render("[a] 이 도구는 계속 허용") + "   " + dimStyle.Render("[A] 남은 작업 모두 허용"))
	return boxStyle.BorderForeground(cWarn).Width(min(w-2, 70)).Render(b.String())
}

// helpView is the full command reference and the key map. It must fit the
// terminal: the shortcuts are the part people open this screen for, so when
// space is short the command list is compressed rather than truncated.
func (m *Model) helpView() string {
	w := m.safeWidth()
	h := m.safeHeight()
	budget := h - 4 // header, rule, rule, footer

	var b strings.Builder
	lines := 0
	add := func(s string) bool {
		if lines >= budget {
			return false
		}
		b.WriteString(s + "\n")
		lines++
		return true
	}

	add(" " + titleStyle.Render("도움말"))
	add("")

	// Reserve room for the shortcut list; the commands can scroll, the keys
	// are the reason people open this screen.
	keys := [][2]string{
		{"Tab / Enter", "자동완성 선택"},
		{"Ctrl+O", "자동완성 열기"},
		{"↑ / ↓", "목록 이동"},
		{"PgUp / PgDn", "대화 스크롤"},
		{"Ctrl+C", "취소 · 종료 확인"},
		{"Ctrl+L", "화면 지우기"},
		{"Ctrl+W", "단어 삭제"},
		{"Esc", "입력 지우기 · 닫기"},
	}
	keyRows := len(keys) + 2 // blank separator + heading
	if keyRows > budget/2 {
		keyRows = budget / 2
	}
	commandBudget := budget - keyRows
	if commandBudget < 4 {
		commandBudget = 4
	}

	// Two-column layout keeps every command on screen on an 80x24 terminal.
	nameW := 24
	if w < 60 {
		nameW = 18
	}
	commandRows := 0
	for _, c := range commands {
		if commandRows >= commandBudget {
			break
		}
		commandRows++
		name := c.Name
		if c.Args != "" {
			name += " " + c.Args
		}
		if lipgloss.Width(name) > nameW-1 {
			name = truncate(name, nameW-2)
		}
		descW := w - nameW - 4
		if descW < 10 {
			descW = 10
		}
		row := "  " + textStyle.Render(padRight(name, nameW)) + dimStyle.Render(truncate(c.Desc, descW))
		if !add(row) {
			break
		}
	}

	if len(commands) > commandRows {
		add("  " + dimStyle.Render("⋯ "+itoa(len(commands)-commandRows)+"개 명령은 / 를 입력하면 자동완성으로 표시됩니다"))
	}

	add("")
	add(" " + textStyle.Render("단축키"))
	for _, k := range keys {
		if !add("  " + textStyle.Render(padRight(k[0], 18)) + dimStyle.Render(k[1])) {
			break
		}
	}
	return b.String()
}
