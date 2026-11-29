package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/sandbox"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/session"
)

// ── messages ────────────────────────────────────────────────────────────────

type outputMsg string
type taskDoneMsg struct{ err error }
type statusMsg string
type modelsMsg struct {
	ids []string
	err error
	// silent suppresses the transcript line when the refresh was automatic.
	silent bool
}
type sandboxMsg struct {
	sandbox *sandbox.Sandbox
	out     string
	code    int
	ran     string
	err     error
}
type pingMsg struct {
	detail string
	err    error
}
type refreshMsg struct {
	what string
}

// Init starts a background model refresh so the catalog is real before the
// user ever opens /model. The first frame renders from cache or the seed list
// and is corrected a moment later.
func (m *Model) Init() tea.Cmd {
	if m.svc.ListModels == nil {
		return nil
	}
	if !m.settings.ModelsFetchedAt.IsZero() &&
		time.Since(m.settings.ModelsFetchedAt) < config.ModelRefreshInterval {
		return nil
	}
	m.modelsFetching = true
	list := m.svc.ListModels
	return func() tea.Msg {
		ids, err := list(context.Background())
		return modelsMsg{ids: ids, err: err, silent: true}
	}
}

// ── update ──────────────────────────────────────────────────────────────────

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.width < 20 {
			m.width = 20
		}

	case outputMsg:
		m.appendEngineOutput(string(msg))

	case statusMsg:
		m.appendLine(dimStyle.Render("  " + string(msg)))

	case taskDoneMsg:
		m.running = false
		m.stopping = false
		if m.cancel != nil {
			m.cancel()
			m.cancel = nil
		}
		// Any step still marked running is finished now, regardless of how the
		// task ended; leaving it spinning would misreport the state.
		m.settleSteps()
		switch {
		case msg.err == nil:
			m.appendLine(okStyle.Render("✓ 작업 완료"))
		case errors.Is(msg.err, context.Canceled):
			m.pushStep("failed", "사용자 취소")
			m.appendLine(warnStyle.Render("⏹ 취소되었습니다. 이어서 말하면 그 지점부터 계속합니다."))
		default:
			title, hint := failHint(msg.err, m.settings.TimeoutsOrDefault())
			if title != "" {
				m.pushStep("failed", title)
				m.appendLine(errStyle.Render("✗ " + title))
				m.appendLine(dimStyle.Render("  " + msg.err.Error()))
				for _, line := range strings.Split(hint, "\n") {
					m.appendLine(dimStyle.Render(line))
				}
			} else {
				m.pushStep("failed", "오류: "+firstLine(msg.err.Error()))
				m.appendLine(errStyle.Render("✗ " + msg.err.Error()))
			}
		}
		m.waiting = nil
		m.appendLine("")

	case modelsMsg:
		if msg.err != nil {
			if !m.settings.ModelsFromAPI {
				// Nothing was ever fetched: say so plainly instead of
				// presenting the seed list as if it were the real catalog.
				m.appendLine(warnStyle.Render("! 모델 목록을 API에서 가져오지 못했습니다: " + msg.err.Error()))
				m.appendLine(dimStyle.Render("  아래 목록은 내장 기본값입니다. /model 을 다시 열면 재시도합니다."))
			} else if !msg.silent {
				m.appendLine(warnStyle.Render("! 최신 목록을 가져오지 못해 저장된 목록을 사용합니다: " + msg.err.Error()))
			}
			m.modelsFetching = false
			return m, nil
		}
		m.applyAPIModels(msg.ids)
		m.modelsFetching = false
		// If the picker is on screen, swap the rows underneath the user
		// instead of making them close and reopen it.
		if m.screen == screenModel {
			m.rebuildModelPicker()
		}
		if !msg.silent {
			m.appendLine(okStyle.Render("✓ 모델 목록을 API에서 가져왔습니다: ") +
				textStyle.Render(itoa(len(m.settings.Models))+"개 사용 가능") +
				dimStyle.Render("  (API 응답 "+itoa(len(msg.ids))+"개)"))
			if n := len(msg.ids) - len(m.settings.Models); n > 0 {
				m.appendLine(dimStyle.Render("  임베딩·안전필터·비전 인코더 등 채팅 불가 모델 " + itoa(n) + "개는 제외했습니다."))
			}
			m.appendLine("")
		}

	case sandboxMsg:
		if msg.err != nil {
			m.appendLine(errStyle.Render("! " + msg.err.Error()))
			m.appendLine("")
			break
		}
		if msg.sandbox != nil {
			sb := msg.sandbox
			m.appendLine(okStyle.Render("✓ 연결됨  ") + titleStyle.Render(sb.Name))
			m.appendLine(dimStyle.Render("  주소: ") + textStyle.Render(sb.Host+":"+itoa(sb.Port)))
			m.appendLine(dimStyle.Render("  아키텍쳐: ") + textStyle.Render(sb.Arch) +
				dimStyle.Render("  코어: ") + textStyle.Render(itoa(sb.CPUs)))
			m.appendLine(dimStyle.Render("  남은 메모리: ") + textStyle.Render(itoa(sb.RAMFreeM)+" MB") +
				dimStyle.Render(" / 남은 저장공간: ") + textStyle.Render(fmt.Sprintf("%.1f GB", sb.DiskFreeG)))
			m.appendLine("")
			break
		}
		for _, line := range strings.Split(strings.TrimRight(msg.out, "\n"), "\n") {
			if line == "" {
				continue
			}
			m.appendLine("  " + textStyle.Render(line))
		}
		if msg.code != 0 {
			m.appendLine(warnStyle.Render("  exit " + itoa(msg.code)))
		}
		m.appendLine("")

	case pingMsg:
		if msg.err != nil {
			m.appendLine(errStyle.Render("✗ 연결 실패: " + msg.err.Error()))
		} else {
			m.appendLine(okStyle.Render("✓ 연결 정상: " + msg.detail))
		}

	case approvalRequestMsg:
		return m.handleApprovalRequestMsg(msg)

	case toolMsg:
		m.applyToolEvent(msg)
		if msg.name == "write_file" && msg.status == "done" {
			m.noteWrite(msg.result)
		}

	case waitMsg:
		if msg.waited == 0 && msg.phase == "" {
			m.waiting = nil
			break
		}
		if m.waiting == nil || m.waiting.phase != msg.phase {
			m.waiting = &waitState{phase: msg.phase, started: time.Now().Add(-msg.waited)}
		}
		m.waiting.waited = msg.waited
		return m, m.tickWait()

	case waitTickMsg:
		if m.waiting == nil {
			break
		}
		m.waiting.waited = time.Since(m.waiting.started)
		return m, m.tickWait()

	case roundMsg:
		m.waiting = nil
		// Name the model in the round banner: when a model accepts a request
		// and then goes silent, the transcript is the only place to see which
		// one never answered.
		m.appendLine(dimStyle.Render("  ── 모델 응답 " + itoa(msg.round) + "/" + itoa(msg.max) +
			"  ·  " + m.currentModel().Label() + " ──"))

	case refreshMsg:
		if msg.what == "project" {
			m.proj = projectInspect(m.svc.Root)
		}

	case tea.KeyMsg:
		if msg.Type == tea.KeyCtrlY {
			// Toggle unattended mode without going through a dialog.
			m.unattended = !m.unattended
			if m.bridge != nil {
				m.bridge.mu.Lock()
				m.bridge.autoApprove = m.unattended
				m.bridge.mu.Unlock()
			}
			if m.unattended {
				m.appendLine(warnStyle.Render("🔓 무인 모드: 이번 작업의 모든 승인 요청에 자동으로 허용합니다."))
				m.appendLine(dimStyle.Render("  Ctrl+Y 로 끌 수 있습니다. 실행 중인 작업에만 적용됩니다."))
			} else {
				m.appendLine(dimStyle.Render("🔒 무인 모드 해제: 다시 승인을 묻습니다."))
			}
			m.appendLine("")
			return m, nil
		}
		return m.handleKey(msg)
	}
	return m, nil
}

// handleKey routes keys by screen so a picker never leaks input into the
// transcript and Ctrl+C always means the same thing.
func (m *Model) handleKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type == tea.KeyCtrlC {
		return m.handleCtrlC()
	}

	switch m.screen {
	case screenModel, screenEffort, screenProject, screenSessions, screenPermissions:
		return m.handlePickerKey(msg)
	case screenHelp:
		switch msg.Type {
		case tea.KeyEsc, tea.KeyEnter, tea.KeyRunes:
			m.screen = screenChat
		}
		return m, nil
	case screenConfirm:
		return m.handleConfirmKey(msg)
	case screenPrompt:
		return m.handlePromptKey(msg)
	case screenApproval:
		return m.handleApprovalKey(msg)
	}

	return m.handleChatKey(msg)
}

// isSubmitKey reports whether a key means "send this".
//
// Terminals do not agree on Enter. A local console sends CR (\r), which Bubble
// Tea maps to KeyEnter. An ssh client on Windows — and several serial consoles —
// sends LF (\n), which Bubble Tea reports as Ctrl+J. Treating only KeyEnter as
// Enter is why Enter appeared dead over cmd.exe ssh while the same app worked
// from a tablet. Ctrl+J is not used for anything else here, so accepting it is
// safe; Ctrl+N/Ctrl+P style bindings are untouched.
func isSubmitKey(msg tea.KeyMsg) bool {
	return msg.Type == tea.KeyEnter || msg.Type == tea.KeyCtrlJ
}

// handlePromptKey is the text-input modal: printable runes append, backspace
// deletes, Enter submits, Esc cancels with nothing created.
func (m *Model) handlePromptKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	p := m.prompt
	if p == nil {
		m.screen = screenChat
		return m, nil
	}
	if isSubmitKey(msg) && msg.Type != tea.KeyEnter {
		msg.Type = tea.KeyEnter
	}
	switch msg.Type {
	case tea.KeyEsc:
		m.prompt = nil
		m.screen = screenChat
		m.appendLine(dimStyle.Render("취소했습니다."))
		m.appendLine("")
		return m, nil
	case tea.KeyEnter:
		value := strings.TrimSpace(string(p.value))
		action := p.action
		if value == "" {
			return m, nil // an empty name is never useful; keep the box open
		}
		m.prompt = nil
		m.screen = screenChat
		if action != nil {
			return m, action(m, value)
		}
		return m, nil
	case tea.KeyBackspace:
		if n := len(p.value); n > 0 {
			p.value = p.value[:n-1]
		}
		return m, nil
	case tea.KeySpace:
		p.value = append(p.value, ' ')
		return m, nil
	case tea.KeyRunes:
		p.value = append(p.value, msg.Runes...)
		return m, nil
	}
	return m, nil
}

// handleCtrlC: cancel while working, otherwise ask before exiting.
func (m *Model) handleCtrlC() (tea.Model, tea.Cmd) {
	if m.screen == screenApproval {
		// Ctrl+C promises "cancel the work" while a task is running. Deny the
		// pending request (so the agent goroutine is released) and cancel the
		// task itself, matching the documented shortcut.
		deny := m.approval
		m.approval = nil
		m.screen = screenChat
		m.appendLine(warnStyle.Render("⏹ 승인 요청을 거부하고 작업을 취소합니다."))
		if deny != nil && deny.deny != nil {
			deny.deny(m)
		}
		if m.running {
			m.stopping = true
			if m.cancel != nil {
				m.cancel()
			}
		}
		return m, nil
	}
	if m.running && m.screen == screenConfirm {
		m.screen = screenChat
		m.confirm = nil
	}
	if m.running {
		if !m.stopping {
			m.stopping = true
			m.pushStep("running", "취소 요청…")
			if m.cancel != nil {
				m.cancel()
			}
		}
		return m, nil
	}
	if m.screen != screenChat {
		m.screen = screenChat
		return m, nil
	}
	m.confirmExit()
	return m, nil
}

func (m *Model) confirmExit() {
	m.screen = screenConfirm
	m.confirm = &confirmState{
		prompt: "종료할까요? 진행 중인 작업은 없습니다.",
		action: func(mm *Model) tea.Cmd {
			mm.quitting = true
			return tea.Quit
		},
	}
}

func (m *Model) handleConfirmKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch {
	case msg.Type == tea.KeyEsc, isRune(msg, 'n', 'N'):
		m.screen = screenChat
		m.confirm = nil
		m.appendLine(dimStyle.Render("종료를 취소했습니다."))
		return m, nil
	case isRune(msg, 'y', 'Y'), msg.Type == tea.KeyEnter:
		m.screen = screenChat
		action := m.confirm.action
		m.confirm = nil
		if action != nil {
			return m, action(m)
		}
	}
	return m, nil
}

func (m *Model) handleApprovalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	ap := m.approval
	if isSubmitKey(msg) && msg.Type != tea.KeyEnter {
		msg.Type = tea.KeyEnter
	}
	switch {
	case msg.Type == tea.KeyEsc, isRune(msg, 'n', 'N'):
		m.screen = screenChat
		m.approval = nil
		m.appendLine(warnStyle.Render("⏹ 작업이 거부되었습니다."))
		if ap != nil && ap.deny != nil {
			return m, ap.deny(m)
		}

	case isRune(msg, 'A'):
		// Unattended mode: stop asking for the rest of this task. Someone who
		// hands over a task and goes to bed cannot answer a dialog that only
		// appears at 3am; without this the agent waits forever at the first
		// write and the night is wasted.
		m.unattended = true
		if m.bridge != nil {
			m.bridge.mu.Lock()
			m.bridge.autoApprove = true
			m.bridge.mu.Unlock()
			if ap != nil {
				m.bridge.Remember(ap.tool)
			}
		}
		m.screen = screenChat
		m.approval = nil
		m.appendLine(warnStyle.Render("🔓 무인 모드: 이 작업의 남은 승인은 자동으로 허용합니다."))
		m.appendLine(dimStyle.Render("  Ctrl+Y 로 해제할 수 있습니다."))
		if ap != nil && ap.allow != nil {
			return m, ap.allow(m)
		}

	case isRune(msg, 'a'):
		// "Always this tool" for the rest of the task.
		if m.bridge != nil && ap != nil {
			m.bridge.Remember(ap.tool)
		}
		m.screen = screenChat
		m.approval = nil
		label := "이 도구"
		if ap != nil {
			label = toolLabel(ap.tool)
		}
		m.appendLine(okStyle.Render("✓ 허용되었습니다: ") + textStyle.Render(label+" — 이번 작업 동안 다시 묻지 않습니다"))
		if ap != nil && ap.allow != nil {
			return m, ap.allow(m)
		}

	case isRune(msg, 'y', 'Y'), isSubmitKey(msg):
		m.screen = screenChat
		m.approval = nil
		m.appendLine(okStyle.Render("✓ 허용되었습니다."))
		if ap != nil && ap.allow != nil {
			return m, ap.allow(m)
		}
	}
	return m, nil
}

// handleChatKey is the normal typing mode.
func (m *Model) handleChatKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	// LF arrives as Ctrl+J from ssh clients and consoles that send a newline
	// for Enter; it means the same as Enter here.
	if isSubmitKey(msg) && msg.Type != tea.KeyEnter {
		msg.Type = tea.KeyEnter
	}
	// Completion popup takes arrows, Tab, Enter and Esc first.
	if m.matching && len(m.matches) > 0 {
		switch msg.Type {
		case tea.KeyUp:
			m.matchIndex = (m.matchIndex - 1 + len(m.matches)) % len(m.matches)
			return m, nil
		case tea.KeyDown:
			m.matchIndex = (m.matchIndex + 1) % len(m.matches)
			return m, nil
		case tea.KeyTab:
			m.acceptCompletion()
			return m, nil
		case tea.KeyEnter:
			// Enter on a highlighted item must never run a half-typed
			// command. If the command takes no arguments and the user already
			// typed it in full, accept and run it in one keystroke.
			// Enter means "accept and run". Choosing from the list is not a
			// separate confirmation step; Tab is the "just complete it" key.
			m.acceptCompletion()
			line := strings.TrimSpace(string(m.input))
			// Clear before running: leaving the text behind made the next
			// keystroke append to it ("/undo" + "/redo" = "/undo /redo"),
			// which silently ran the wrong command.
			m.clearInput()
			return m.submit(line)
		case tea.KeyEsc:
			m.matching = false
			m.matches = nil
			return m, nil
		}
	}

	switch msg.Type {
	case tea.KeyEsc:
		m.clearInput()
		return m, nil

	case tea.KeyCtrlD:
		if !m.running && len(m.input) == 0 {
			m.confirmExit()
		}
		return m, nil

	case tea.KeyCtrlO:
		m.openCompletion()
		return m, nil

	case tea.KeyCtrlL:
		m.lines = nil
		m.appendLine(mutedStyle.Render("화면을 지웠습니다. 세션 기록은 유지됩니다."))
		return m, nil

	case tea.KeyEnter:
		if m.running {
			return m, nil
		}
		line := strings.TrimSpace(string(m.input))
		m.clearInput()
		if line == "" {
			return m, nil
		}
		if item, ok := m.lastCompletionItem(); ok && m.matchKind == "arg" {
			_ = item
		}
		return m.submit(line)

	case tea.KeyUp:
		m.scroll += 1
		return m, nil
	case tea.KeyDown:
		if m.scroll > 0 {
			m.scroll--
		}
		return m, nil
	case tea.KeyPgUp:
		m.scroll += max(1, m.safeHeight()/2)
		return m, nil
	case tea.KeyPgDown:
		m.scroll = max(0, m.scroll-max(1, m.safeHeight()/2))
		return m, nil
	case tea.KeyHome:
		if len(m.input) == 0 {
			m.scroll = len(m.lines)
			return m, nil
		}
		m.cursor = 0
	case tea.KeyEnd:
		m.cursor = len(m.input)

	case tea.KeyBackspace:
		m.clampCursor()
		if m.cursor > 0 {
			m.input = append(m.input[:m.cursor-1], m.input[m.cursor:]...)
			m.cursor--
		}
		m.refreshCompletion()
	case tea.KeyDelete:
		m.clampCursor()
		if m.cursor < len(m.input) {
			m.input = append(m.input[:m.cursor], m.input[m.cursor+1:]...)
		}
		m.refreshCompletion()
	case tea.KeyLeft:
		if m.cursor > 0 {
			m.cursor--
		}
		m.refreshCompletion()
	case tea.KeyRight:
		if m.cursor < len(m.input) {
			m.cursor++
		}
		m.refreshCompletion()
	case tea.KeyCtrlA:
		m.cursor = 0
	case tea.KeyCtrlE:
		m.cursor = len(m.input)
	case tea.KeyCtrlU:
		m.clampCursor()
		m.input = append([]rune(nil), m.input[m.cursor:]...)
		m.cursor = 0
		m.refreshCompletion()
	case tea.KeyCtrlK:
		m.clampCursor()
		// Copy instead of reslicing: m.input[:cursor] keeps capacity == cursor,
		// and a later append into that leftover capacity writes into the part of
		// the buffer the user just deleted.
		m.input = append([]rune(nil), m.input[:m.cursor]...)
		m.refreshCompletion()
	case tea.KeyCtrlW:
		m.deleteWord()
		m.refreshCompletion()
	case tea.KeySpace:
		if !m.running {
			m.insertRunes([]rune{' '})
			m.suppressCompletion = false
			m.refreshCompletion()
		}
	case tea.KeyRunes:
		if !m.running && len(msg.Runes) > 0 {
			m.insertRunes(msg.Runes)
		}
	}
	return m, nil
}

// clampCursor keeps the cursor inside the input.
//
// Every edit path used to assume the two stayed in step. They do not: cutting
// the input with m.input[:cursor] also cuts its capacity, and a completion that
// rewrites the buffer moves the end without moving the cursor. One frame later
// inputLine slices past the end and the whole program dies with
// "slice bounds out of range", which is exactly what a user sees as a crash
// after typing /serve 중지.
func (m *Model) clampCursor() {
	if m.cursor > len(m.input) {
		m.cursor = len(m.input)
	}
	if m.cursor < 0 {
		m.cursor = 0
	}
}

func (m *Model) insertRunes(runes []rune) {
	m.clampCursor()
	m.suppressCompletion = false
	next := make([]rune, 0, len(m.input)+len(runes))
	next = append(next, m.input[:m.cursor]...)
	next = append(next, runes...)
	next = append(next, m.input[m.cursor:]...)
	m.input = next
	m.cursor += len(runes)
	m.refreshCompletion()
}

func (m *Model) deleteWord() {
	m.clampCursor()
	i := m.cursor
	for i > 0 && m.input[i-1] == ' ' {
		i--
	}
	for i > 0 && m.input[i-1] != ' ' {
		i--
	}
	m.input = append(m.input[:i], m.input[m.cursor:]...)
	m.cursor = i
}

func (m *Model) acceptCompletion() {
	if m.matchIndex < 0 || m.matchIndex >= len(m.matches) {
		return
	}
	chosen := m.matches[m.matchIndex]
	input, cursor := acceptedInput(string(m.input), m.cursor, chosen.Label, m.matchKind)
	m.input = []rune(input)
	m.cursor = cursor
	m.clampCursor()
	m.matching = false
	m.matches = nil
	m.matchIndex = 0
	// Reopening right away would make Tab feel like it did nothing; the popup
	// only comes back on the next keystroke (or Ctrl+O).
	m.suppressCompletion = true
}

func (m *Model) lastCompletionItem() (Match, bool) { return Match{}, false }

// openCompletion forces the popup open (Ctrl+O), which is the escape hatch
// when a user dismissed it with Esc but still wants the list.
func (m *Model) openCompletion() {
	if !strings.HasPrefix(string(m.input), "/") {
		m.input = []rune{'/'}
		m.cursor = 1
	}
	m.matchIndex = 0
	m.matching = true
	m.refreshCompletion()
	m.matching = len(m.matches) > 0
}

// settleSteps closes out any step still shown as running.
func (m *Model) settleSteps() {
	for i := range m.steps {
		if m.steps[i].State == "running" {
			m.steps[i].State = "done"
		}
	}
	// Collapse the ephemeral "analysing request" step once real work is done.
	if len(m.steps) == 1 && (m.steps[0].Text == "요청 분석 중" || m.steps[0].Text == "대화 불러오는 중") {
		m.steps = nil
	}
}

// syncEngineModel makes the request path use whatever the header shows. Every
// code path that changes the selected model must end here, otherwise the
// header and the actual request drift apart.
func (m *Model) syncEngineModel() {
	if m.svc.Engine != nil && m.settings.Model != "" {
		m.svc.Engine.SetModel(m.settings.Model)
	}
}

func (m *Model) pushStep(state, text string) {
	m.steps = append(m.steps, Step{State: state, Text: text})
	if len(m.steps) > 8 {
		m.steps = m.steps[len(m.steps)-8:]
	}
}

// applyAPIModels replaces the catalog with what the endpoint actually serves.
// The old "merge only, never remove" behaviour is exactly why a stale,
// hand-written list survived forever; the API is the authority now, and only
// per-model preferences (display name, description, effort support) are kept.
func (m *Model) applyAPIModels(ids []string) {
	chatModels, skipped := config.BuildCatalog(ids)
	if len(chatModels) == 0 {
		// Never wipe a working list because the endpoint answered oddly.
		return
	}
	merged := config.MergeKnownPreferences(chatModels, m.settings.Models)
	m.settings.Models = merged
	m.settings.ModelsFromAPI = true
	m.settings.ModelsSkipped = len(skipped)
	m.settings.ModelsFetchedAt = time.Now()

	// Keep the user's chosen model if it still exists; otherwise fall back to
	// the replacement the endpoint's own ordering suggests, so a dropped model
	// does not quietly hand the user a code-completion model.
	if _, ok := config.FindModel(merged, m.settings.Model); !ok {
		if m.settings.Model != "" {
			m.appendLine(warnStyle.Render("! 선택했던 모델이 API 목록에 없습니다: " + m.settings.Model))
		}
		m.settings.Model = config.SuggestReplacement(m.settings.Model, merged)
		m.syncEngineModel()
		m.appendLine(dimStyle.Render("  → 다음 모델로 계속합니다: ") + textStyle.Render(m.currentModel().Label()))
		_ = m.saveScope(true)
	} else if m.settings.Model != "" {
		// The model survived the refresh; make sure the engine agrees.
		m.syncEngineModel()
	}

	// Cache next to the project so a restart with no network still works.
	// Only ids are persisted; labels are rebuilt on load so a naming fix
	// reaches caches that already exist.
	cache := config.NewModelCache(m.svc.BaseURL, ids, m.settings.ModelsFetchedAt)
	cache.Models = merged
	_ = config.SaveModelCache(m.svc.Root, cache)
}

// appendEngineOutput rewrites the agent's plain-text markers into styled
// transcript lines so a tool call is visually distinct from model prose.
func (m *Model) appendEngineOutput(chunk string) {
	if chunk == "" {
		return
	}
	// The engine emits one marker per line; split on newlines and restyle the
	// lines that start with a known marker.
	for len(chunk) > 0 {
		idx := strings.IndexByte(chunk, '\n')
		var line string
		if idx < 0 {
			line, chunk = chunk, ""
		} else {
			line, chunk = chunk[:idx+1], chunk[idx+1:]
		}
		m.appendEngineLine(line)
	}
}

func (m *Model) appendEngineLine(line string) {
	trimmed := strings.TrimRight(line, "\n")
	plain := strings.TrimSpace(stripANSI(trimmed))
	switch {
	case strings.HasPrefix(plain, "[tool]"):
		m.appendText("\n" + toolStyle.Render("🔧 "+trimmed[strings.Index(trimmed, "[tool]")+6:]) + "\n")
	case strings.HasPrefix(plain, "[EasyCodeAI · round"):
		m.appendText("\n" + dimStyle.Render(plain) + "\n")
	default:
		m.appendText(line)
	}
}

// stripANSI removes escape sequences so markers can be matched.
func stripANSI(s string) string {
	var b strings.Builder
	inEsc := false
	for _, r := range s {
		if inEsc {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
				inEsc = false
			}
			continue
		}
		if r == 0x1b {
			inEsc = true
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ── task execution ──────────────────────────────────────────────────────────

func (m *Model) startTask(prompt string, resume bool) tea.Cmd {
	if m.running {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.running = true
	m.stopping = false
	m.steps = nil

	// A message belongs to the session that is already open. Only /new
	// changes the session; sending two messages must never split a
	// conversation in two.
	if resume {
		m.pushStep("running", "대화 불러오는 중")
	} else {
		m.pushStep("running", "요청 분석 중")
	}
	m.pointStateAt()
	m.appendLine("")
	m.appendLine(userStyle.Render("❯ ") + textStyle.Render(prompt))
	m.appendLine("")

	m.lastPrompt, m.lastResume = prompt, resume
	m.applyTimeouts()

	engine := m.svc.Engine
	sender := m.sender
	return func() tea.Msg {
		w := &streamWriter{send: func(s string) { sender.send(outputMsg(s)) }}
		var err error
		if resume {
			err = engine.Resume(ctx, w)
		} else {
			err = engine.Run(ctx, prompt, w)
		}
		return taskDoneMsg{err: err}
	}
}

// beginSession switches to a fresh session key. Only /new calls this: a session
// is a conversation, and conversations are not created per message.
func (m *Model) beginSession() {
	dir, err := projectDataDir(m.svc.Root)
	if err != nil {
		return
	}
	if _, err := projectSessionsStoreDir(m.svc.Root, true); err != nil {
		return
	}
	key := session.NewKey(time.Now())
	// Two tasks in the same second would collide; add a suffix if needed.
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(dir, "sessions", session.FileName(key))); err != nil {
			break
		}
		key = session.NewKey(time.Now()) + "-" + itoa(i)
	}
	m.sessionKey = key
	os.Setenv("EASYCODE_SESSION", key)
	// The agent appends "sessions" to the state dir itself.
	os.Setenv("EASYCODE_STATE_DIR", dir)
}

// runInline runs a quick engine command (e.g. /status) inside the task slot.
func (m *Model) runInline(fn func(context.Context, io.Writer) error) tea.Cmd {
	if m.running {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.running = true
	sender := m.sender
	return func() tea.Msg {
		w := &streamWriter{send: func(s string) { sender.send(outputMsg(s)) }}
		err := fn(ctx, w)
		return taskDoneMsg{err: err}
	}
}

type streamWriter struct {
	send func(string)
}

func (w *streamWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		w.send(string(p))
	}
	return len(p), nil
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func isRune(msg tea.KeyMsg, rs ...rune) bool {
	if msg.Type != tea.KeyRunes || len(msg.Runes) != 1 {
		return false
	}
	for _, r := range rs {
		if msg.Runes[0] == r {
			return true
		}
	}
	return false
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
