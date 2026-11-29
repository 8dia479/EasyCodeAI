package tui

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/8dia479/EasyCodeAI/internal/config"
)

// projectInspect is a seam so tests can stub the filesystem walk.
var projectInspect = func(root string) projectInfo { return inspectProject(root) }

// submit routes a line from the input box.
func (m *Model) submit(line string) (tea.Model, tea.Cmd) {
	if strings.HasPrefix(line, "/") {
		return m.runCommand(line)
	}
	return m, m.startTask(line, false)
}

// runCommand dispatches slash commands. An unknown command reports the closest
// suggestions instead of silently doing nothing.
func (m *Model) runCommand(line string) (tea.Model, tea.Cmd) {
	fields := strings.Fields(line)
	name := fields[0]
	args := fields[1:]

	// Allow "/model" style abbreviations only when unambiguous.
	if cmd, ok := findCommand(name); !ok {
		suggestions := suggestCommands(name)
		m.appendLine(errStyle.Render("알 수 없는 명령어: " + name))
		if len(suggestions) > 0 {
			m.appendLine(dimStyle.Render("  비슷한 명령: " + strings.Join(suggestions, "  ")))
		} else {
			m.appendLine(dimStyle.Render("  /help 로 전체 목록을 볼 수 있습니다."))
		}
		m.appendLine("")
		return m, nil
	} else if cmd.Name == "" {
		return m, nil
	}

	switch name {
	case "/help":
		m.screen = screenHelp
		return m, nil

	case "/exit", "/quit":
		m.confirmExit()
		return m, nil

	case "/model":
		return m.openModelPicker(args)

	case "/models":
		return m.listModels(args)

	case "/effort":
		return m.openEffortPicker(args)

	case "/permissions":
		return m.openPermissions(args)

	case "/timeout":
		return m.timeoutCommand(args)

	case "/retry":
		return m.retryLast()

	case "/config":
		return m.showConfig(args)

	case "/project":
		return m.projectCommand(args)

	case "/init":
		return m.initProject()

	case "/chats":
		if len(args) > 0 && args[0] == "delete" {
			if len(args) < 2 {
				m.appendLine(dimStyle.Render("삭제할 대화를 고르세요: /chats"))
				m.appendLine("")
				return m, nil
			}
			return m.deleteChat(args[1])
		}
		return m.openChats()

	case "/sessions":
		// Kept as an alias: older habits and transcripts reference it.
		if len(args) > 0 && args[0] == "delete" {
			if len(args) < 2 {
				m.appendLine(dimStyle.Render("삭제할 대화를 고르세요: /chats"))
				m.appendLine("")
				return m, nil
			}
			return m.deleteChat(args[1])
		}
		return m.openChats()

	case "/resume":
		return m.resumeSession(args)

	case "/new":
		return m.newSession(args)

	case "/clear":
		// Clearing asks first, and it clears the conversation inside the
		// current session: the session itself, its id and its file stay.
		return m.clearConversation()

	case "/compact":
		return m.compact()

	case "/status":
		engine := m.svc.Engine
		return m, m.runInline(func(_ context.Context, w io.Writer) error {
			return engine.ShowCheckpoint(w)
		})

	case "/connect":
		return m.handleConnect(args)

	case "/list":
		return m.handleSandboxList()

	case "/run":
		return m.handleRun(args)

	case "/agents":
		return m.showAgents()

	case "/ports":
		return m.handlePorts()

	case "/serve":
		// "/serve sandbox [port]" still works: it is the name people already typed.
		// Everything else here is the project web server.
		if len(args) > 0 && strings.EqualFold(args[0], "sandbox") {
			return m.handleServeSandbox(args[1:])
		}
		return m.handleServe(args)

	case "/sandbox":
		return m.handleSandboxCommand(args)

	case "/undo":
		return m.undo()

	case "/redo":
		return m.redo()
	}
	return m, nil
}

// backupsRoot is where the agent keeps pre-write copies.
func (m *Model) backupsRoot() string {
	return filepath.Join(m.svc.Root, ".easycode", "backups")
}

// ── /model ──────────────────────────────────────────────────────────────────

// openModelPicker shows the real catalog and refreshes it from the API.
//
// The picker is built from whatever is known *now* (API cache, then settings),
// so it opens instantly, and a background fetch then replaces the list in
// place. That is the difference between "4 hardcoded models" and "whatever this
// key can actually call".
func (m *Model) openModelPicker(args []string) (tea.Model, tea.Cmd) {
	// "/model <id>" still works for scripting and for ids the picker hides.
	if len(args) > 0 {
		target := strings.Join(args, " ")
		mod, ok := config.FindModel(m.settings.Models, target)
		if !ok {
			mod = config.ModelFor(m.settings.Models, target)
		}
		return m.applyModelChoice(mod)
	}

	// Fresh cache for this project? Use it before anything else, so a restart
	// without network still shows the real list.
	if cache, ok := config.LoadModelCache(m.svc.Root); ok && cache.Stale(time.Now()) == false {
		if len(cache.Models) > len(m.settings.Models) || !m.settings.ModelsFromAPI {
			m.settings.Models = config.MergeKnownPreferences(cache.Models, m.settings.Models)
			m.settings.ModelsFromAPI = true
			m.settings.ModelsFetchedAt = cache.FetchedAt
		}
	}

	m.rebuildModelPicker()
	m.screen = screenModel

	// Refresh from the endpoint unless we did so very recently.
	if m.svc.ListModels != nil && !m.modelsFetching &&
		time.Since(m.settings.ModelsFetchedAt) > config.ModelRefreshInterval {
		m.modelsFetching = true
		list := m.svc.ListModels
		return m, func() tea.Msg {
			ids, err := list(context.Background())
			return modelsMsg{ids: ids, err: err, silent: true}
		}
	}
	return m, nil
}

// rebuildModelPicker (re)builds the list rows from the current catalog without
// changing which screen is showing, so a background refresh can update a picker
// the user is already looking at.
func (m *Model) rebuildModelPicker() {
	previous := ""
	if m.screen == screenModel && m.picker.index >= 0 && m.picker.index < len(m.picker.items) {
		previous = strings.TrimPrefix(m.picker.items[m.picker.index].Label, "● ")
	}

	m.picker = picker{title: "모델 선택"}
	models := config.SortModels(m.settings.Models)
	for _, mod := range models {
		label := mod.Name
		if mod.ID == m.settings.Model {
			label = "● " + label
		}
		desc := mod.Description
		if desc == "" {
			desc = mod.ID
		}
		m.picker.items = append(m.picker.items, Match{
			Kind:  "model",
			Label: label,
			Desc:  desc + "  ·  " + mod.Provider,
			Group: mod.Provider,
		})
	}
	if m.settings.ModelsFromAPI {
		m.picker.title = "모델 선택  ·  API " + itoa(len(models)) + "개  ·  " +
			config.ModelCache{FetchedAt: m.settings.ModelsFetchedAt}.Age(time.Now())
	} else {
		m.picker.title = "모델 선택  ·  내장 기본값 (API 미연결)"
	}

	// Restore the cursor: the active model by default, otherwise whatever row
	// the user was on before a refresh.
	target := "● " + m.currentModel().Name
	restored := false
	for i, it := range m.picker.items {
		if it.Label == target {
			m.picker.index = i
			restored = true
			break
		}
	}
	if !restored && previous != "" {
		for i, it := range m.picker.items {
			if strings.TrimPrefix(it.Label, "● ") == previous {
				m.picker.index = i
				break
			}
		}
	}
	if m.picker.index >= len(m.picker.items) {
		m.picker.index = max(0, len(m.picker.items)-1)
	}
}

func (m *Model) applyModelChoice(mod config.Model) (tea.Model, tea.Cmd) {
	if err := m.applyModel(mod.ID, true); err != nil {
		m.appendLine(errStyle.Render("설정을 저장하지 못했습니다: " + err.Error()))
		m.appendLine(dimStyle.Render("  지금부터 적용됩니다."))
	}
	m.screen = screenChat
	if !mod.SupportsEffort(m.settings.Effort) {
		fallback := firstSupportedEffort(mod)
		if fallback != "" {
			m.appendLine(warnStyle.Render(fmt.Sprintf(
				"! %s 모델은 '%s' 노력을 지원하지 않아 '%s' 로 조정했습니다.",
				mod.Label(), m.settings.Effort, fallback)))
			m.settings.Effort = fallback
			m.svc.Engine.SetEffort(fallback)
			_ = m.saveScope(true)
		}
	}
	m.appendLine(okStyle.Render("✓ 모델: ") + textStyle.Render(mod.Label()) +
		dimStyle.Render("  ("+mod.Provider+")"))
	m.appendLine(dimStyle.Render("  API ID: " + mod.ID))
	m.appendLine("")
	return m, nil
}

func firstSupportedEffort(mod config.Model) config.Effort {
	for _, e := range config.EffortLevels {
		if mod.SupportsEffort(e) {
			return e
		}
	}
	return ""
}

func (m *Model) listModels(args []string) (tea.Model, tea.Cmd) {
	// "/models sync" forces a refresh regardless of cache age.
	fetch := len(args) > 0 && (args[0] == "sync" || args[0] == "refresh" || args[0] == "동기화")
	if fetch {
		if m.svc.ListModels == nil {
			m.appendLine(errStyle.Render("모델 동기화가 구성되지 않았습니다."))
			m.appendLine("")
			return m, nil
		}
		m.appendLine(dimStyle.Render("모델 목록을 API에서 가져오는 중…"))
		list := m.svc.ListModels
		return m, func() tea.Msg {
			ids, err := list(context.Background())
			return modelsMsg{ids: ids, err: err}
		}
	}

	if len(m.settings.Models) == 0 {
		m.appendLine(dimStyle.Render("모델 목록이 비어 있습니다. /models sync 로 API에서 가져오세요."))
		m.appendLine("")
		return m, nil
	}

	if m.settings.ModelsFromAPI {
		m.appendLine(titleStyle.Render("모델") + dimStyle.Render(
			"  ·  API에서 "+config.ModelCache{FetchedAt: m.settings.ModelsFetchedAt}.Age(time.Now())+" 동기화"))
	} else {
		m.appendLine(titleStyle.Render("모델") + warnStyle.Render("  ·  내장 기본값 (API 미연결)"))
		m.appendLine(dimStyle.Render("  /models sync 로 실제 목록을 가져오세요."))
	}
	m.appendLine(dimStyle.Render("  "+itoa(len(m.settings.Models))+"개 사용 가능") +
		dimStyle.Render("  ·  사용 중: ") + textStyle.Render(m.currentModel().Label()))
	m.appendLine("")

	// Providers are ordered by the group list, and inside a group the model in
	// use comes first so a long catalog is usable at a glance.
	for _, provider := range config.SortProviderGroups(m.settings.Models) {
		m.appendLine(dimStyle.Render("  ── " + provider))
		group := make([]config.Model, 0, 4)
		for _, mod := range config.SortModels(m.settings.Models) {
			if mod.Provider == provider {
				group = append(group, mod)
			}
		}
		for i, mod := range group {
			if mod.ID == m.settings.Model && i > 0 {
				copy(group[1:i+1], group[0:i])
				group[0] = mod
				break
			}
		}
		for _, mod := range group {
			mark := "  "
			if mod.ID == m.settings.Model {
				mark = okStyle.Render("● ")
			}
			m.appendLine(mark + textStyle.Render(mod.Label()) + dimStyle.Render("  ·  "+mod.Description))
		}
	}
	m.appendLine("")
	m.appendLine(dimStyle.Render("  /model 로 선택   ·   /models sync 로 새로고침"))
	m.appendLine("")
	return m, nil
}

// ── /effort ─────────────────────────────────────────────────────────────────

func (m *Model) openEffortPicker(args []string) (tea.Model, tea.Cmd) {
	active := m.currentModel()

	if len(args) > 0 {
		level, ok := config.ValidEffort(args[0])
		if !ok {
			m.appendLine(errStyle.Render("알 수 없는 노력 수준: " + args[0]))
			m.appendLine(dimStyle.Render("  사용 가능: minimal low medium high maximum"))
			return m, nil
		}
		return m.applyEffort(level)
	}

	m.screen = screenEffort
	m.picker = picker{title: "작업 노력 (effort) — " + active.Label()}
	for _, level := range config.EffortLevels {
		supported := active.SupportsEffort(level)
		label := string(level)
		if level == m.settings.Effort {
			label = "● " + label
		}
		desc := config.EffortDescription[level]
		if !supported {
			desc += "  (이 모델은 지원하지 않음)"
		}
		m.picker.items = append(m.picker.items, Match{
			Kind:  "effort",
			Label: label,
			Desc:  desc,
			Group: groupForSupport(supported),
		})
		if level == m.settings.Effort {
			m.picker.index = len(m.picker.items) - 1
		}
	}
	return m, nil
}

func groupForSupport(supported bool) string {
	if supported {
		return "지원"
	}
	return "미지원"
}

func (m *Model) applyEffort(level config.Effort) (tea.Model, tea.Cmd) {
	active := m.currentModel()
	if !active.SupportsEffort(level) {
		// Do not pretend it worked.
		m.appendLine(errStyle.Render(fmt.Sprintf(
			"'%s' 은(는) %s 모델이 지원하지 않습니다.", level, active.Label())))
		m.appendLine(dimStyle.Render("  현재 값: ") + textStyle.Render(string(m.settings.Effort)))
		m.appendLine(dimStyle.Render("  지원 수준: ") + textStyle.Render(supportedList(active)))
		m.appendLine("")
		return m, nil
	}
	m.settings.Effort = level
	m.svc.Engine.SetEffort(level)
	if err := m.saveScope(true); err != nil {
		m.appendLine(warnStyle.Render("! 설정 저장 실패: " + err.Error()))
	}
	m.screen = screenChat
	m.appendLine(okStyle.Render("✓ 노력 수준: ") + textStyle.Render(string(level)) +
		dimStyle.Render("  — "+config.EffortDescription[level]))
	m.appendLine(dimStyle.Render("  프로젝트 설정에 저장되었습니다."))
	m.appendLine("")
	return m, nil
}

func supportedList(mod config.Model) string {
	if len(mod.Effort) == 0 {
		return "전체"
	}
	var out []string
	for _, e := range mod.Effort {
		out = append(out, string(e))
	}
	return strings.Join(out, ", ")
}

// ── /permissions ────────────────────────────────────────────────────────────

func (m *Model) openPermissions(args []string) (tea.Model, tea.Cmd) {
	// /permissions ask off — the one thing people ask for right after they
	// turn a tool on and discover it still stops for a dialog every call.
	if len(args) >= 1 && (strings.EqualFold(args[0], "ask") || strings.EqualFold(args[0], "confirm")) {
		value := true
		if len(args) >= 2 {
			value = strings.EqualFold(args[1], "on") || strings.EqualFold(args[1], "true") || strings.EqualFold(args[1], "yes")
		}
		m.settings.Permissions.AskApproval = value
		if err := m.saveScope(true); err != nil {
			m.appendLine(warnStyle.Render("! 저장 실패: " + err.Error()))
			return m, nil
		}
		if m.bridge != nil {
			// The bridge is what actually shows the dialog; clear any
			// remembered tool so the new setting is not shadowed by a stale
			// "always allow" left over from an earlier answer.
			m.bridge.mu.Lock()
			m.bridge.remember = map[string]bool{}
			m.bridge.mu.Unlock()
		}
		if value {
			m.appendLine(okStyle.Render("✓ 실행 전 확인: 켜짐") + dimStyle.Render(" — 도구를 쓰기 전에 허락을 묻습니다"))
		} else {
			m.appendLine(okStyle.Render("✓ 실행 전 확인: 꺼짐") + dimStyle.Render(" — 허용한 도구는 묻지 않고 바로 실행합니다"))
		}
		m.appendLine("")
		return m, nil
	}
	if len(args) >= 2 {
		key := args[0]
		value := strings.EqualFold(args[1], "on") || strings.EqualFold(args[1], "true")
		valid := false
		for _, p := range config.PermissionList() {
			if p.Key == key {
				valid = true
			}
		}
		if !valid {
			m.appendLine(errStyle.Render("알 수 없는 권한: " + key))
			return m, nil
		}
		m.settings.Permissions.Set(key, value)
		_ = m.saveScope(true)
		m.appendLine(okStyle.Render("✓ " + key + " = " + args[1]))
		if key == "run_shell" && value && m.settings.Permissions.AskApproval {
			m.appendLine(dimStyle.Render("  명령마다 허락을 묻습니다. 묻지 않게 하려면: /permissions ask off"))
		}
		return m, nil
	}

	m.screen = screenPermissions
	m.picker = picker{title: "권한 설정", multi: true}
	for _, p := range config.PermissionList() {
		state := "[ ]"
		if m.settings.Permissions.Get(p.Key) {
			state = okStyle.Render("[✓]")
		}
		m.picker.items = append(m.picker.items, Match{
			Kind:  "permission",
			Label: state + " " + p.Label + "\x00" + p.Key,
			Desc:  p.Hint,
		})
	}
	return m, nil
}

// ── /config ─────────────────────────────────────────────────────────────────

func (m *Model) showConfig(args []string) (tea.Model, tea.Cmd) {
	if len(args) > 0 && args[0] == "reset" {
		if err := m.svc.Config.ResetProject(); err != nil {
			m.appendLine(errStyle.Render("설정 초기화 실패: " + err.Error()))
			return m, nil
		}
		settings, _ := m.svc.Config.Load()
		m.settings = settings
		m.svc.Engine.SetModel(settings.Model)
		m.svc.Engine.SetEffort(settings.Effort)
		m.appendLine(okStyle.Render("✓ 프로젝트 설정을 초기화했습니다. 기본값을 사용합니다."))
		m.appendLine("")
		return m, nil
	}

	model := m.currentModel()
	m.appendLine(titleStyle.Render("설정"))
	m.appendLine(dimStyle.Render("  전역: ") + textStyle.Render(m.svc.Config.GlobalPath))
	m.appendLine(dimStyle.Render("  프로젝트: ") + textStyle.Render(m.svc.Config.ProjectPath))
	m.appendLine("")
	m.appendLine(dimStyle.Render("  모델: ") + textStyle.Render(model.Label()) +
		dimStyle.Render(" ("+model.Provider+")"))
	m.appendLine(dimStyle.Render("  노력: ") + textStyle.Render(string(m.settings.Effort)))
	m.appendLine(dimStyle.Render("  프로젝트: ") + textStyle.Render(m.svc.Root))
	m.appendLine("")
	for _, p := range config.PermissionList() {
		mark := errStyle.Render("꺼짐")
		if m.settings.Permissions.Get(p.Key) {
			mark = okStyle.Render("켜짐")
		}
		m.appendLine("  " + textStyle.Render(padRight(p.Label, 16)) + mark)
	}
	m.appendLine("")
	m.appendLine(dimStyle.Render("  변경: /model  /effort  /permissions"))
	m.appendLine(dimStyle.Render("  프로젝트 설정 초기화: /config reset"))
	m.appendLine("")
	return m, nil
}

// ── /connect ────────────────────────────────────────────────────────────────

func (m *Model) connect() (tea.Model, tea.Cmd) {
	keyState := errStyle.Render("없음")
	if m.svc.APIKeySet {
		keyState = okStyle.Render("설정됨 (값은 표시하지 않습니다)")
	}
	m.appendLine(titleStyle.Render("연결"))
	m.appendLine(dimStyle.Render("  엔드포인트: ") + textStyle.Render(m.svc.BaseURL))
	m.appendLine(dimStyle.Render("  API 키: ") + keyState)
	m.appendLine("")
	if m.svc.Ping == nil {
		m.appendLine(dimStyle.Render("  연결 확인 기능이 구성되지 않았습니다."))
		return m, nil
	}
	m.appendLine(dimStyle.Render("연결을 확인하는 중…"))
	ping := m.svc.Ping
	return m, func() tea.Msg {
		detail, err := ping(context.Background())
		return pingMsg{detail: detail, err: err}
	}
}

// ── /agents ─────────────────────────────────────────────────────────────────

func (m *Model) showAgents() (tea.Model, tea.Cmd) {
	m.appendLine(titleStyle.Render("에이전트"))
	rows := [][2]string{
		{"build", "코드 작성·수정 메인 에이전트 (기본)"},
		{"plan", "읽기 전용 계획 수립"},
		{"explore", "파일 탐색·검색 전용"},
		{"review", "변경 사항 검토·설명"},
	}
	for _, r := range rows {
		active := ""
		if r[0] == "build" {
			active = okStyle.Render("  ← 현재")
		}
		m.appendLine("  " + textStyle.Render(padRight(r[0], 10)) + dimStyle.Render(r[1]) + active)
	}
	m.appendLine("")
	m.appendLine(dimStyle.Render("  작업은 현재 build 에이전트로 실행됩니다."))
	m.appendLine("")
	return m, nil
}

// ── /compact ────────────────────────────────────────────────────────────────

func (m *Model) compact() (tea.Model, tea.Cmd) {
	before := len(m.lines)
	keep := 40
	if before <= keep {
		m.appendLine(dimStyle.Render("압축할 내용이 충분하지 않습니다. (" + itoa(before) + "줄)"))
		m.appendLine("")
		return m, nil
	}
	head := append([]string(nil), m.lines[:2]...)
	tail := append([]string(nil), m.lines[before-keep:]...)
	m.lines = append(head, dimStyle.Render(
		fmt.Sprintf("⋯ 이전 대화 %d줄을 화면에서 접었습니다 (기록은 그대로)⋯", before-keep-2)))
	m.lines = append(m.lines, tail...)
	m.appendLine("")
	m.appendLine(okStyle.Render("✓ 대화를 압축했습니다."))
	m.appendLine("")
	return m, nil
}

func padRight(s string, n int) string {
	r := []rune(s)
	if len(r) >= n {
		return s
	}
	return s + strings.Repeat(" ", n-len(r))
}
