package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/project"
	"github.com/8dia479/EasyCodeAI/internal/session"
)

// projectInfo is the subset the TUI renders; it is a struct rather than the
// project.Info alias so tests can build one without touching disk.
type projectInfo = project.Info

func inspectProject(root string) project.Info { return project.Inspect(root) }

// projectDataDir ensures <root>/.easycode exists and returns it.
func projectDataDir(root string) (string, error) { return project.DataDir(root, true) }

func projectSessionsStoreDir(root string, create bool) (string, error) {
	return project.SessionsStoreDir(root, create)
}

// projectCommand implements /project [open|new|list|info|reset|name].
func (m *Model) projectCommand(args []string) (tea.Model, tea.Cmd) {
	sub := ""
	if len(args) > 0 {
		sub = args[0]
	}
	switch sub {
	case "":
		m.openProjectPicker()
		return m, nil
	case "list", "ls":
		return m.listProjects()
	case "info":
		return m.showProjectInfo()
	case "new":
		return m.createProject(args[1:])
	case "open", "switch":
		return m.openProjectPath(args[1:])
	case "reset":
		return m.resetProject()
	case "name":
		return m.renameProject(args[1:])
	default:
		// "/project ~/RacingGame" is the obvious way to type a project, and
		// answering it with "unknown subcommand" makes no sense. Anything that
		// looks like a path is an open.
		if looksLikePath(sub) {
			return m.openProjectPath(args)
		}
		m.appendLine(errStyle.Render("알 수 없는 하위 명령: " + sub))
		m.appendLine(dimStyle.Render("  사용법: /project [open|new|list|info|reset|name] 또는 /project <경로>"))
		m.appendLine("")
		return m, nil
	}
}

func (m *Model) openProjectPicker() {
	entries, err := m.svc.Project.List()
	if err != nil {
		m.appendLine(warnStyle.Render("! " + err.Error()))
	}
	m.screen = screenProject
	m.picker = picker{title: "프로젝트"}
	cur, _ := filepath.Abs(m.svc.Root)
	for _, e := range entries {
		label := e.Name
		if e.Root == cur {
			label = "● " + label
			m.picker.index = len(m.picker.items)
		}
		m.picker.items = append(m.picker.items, Match{
			Kind:  "project",
			Label: label + "\x00" + e.Root,
			Desc:  e.Root,
			Group: relativeTime(e.LastOpened),
		})
	}
	// The create row is always last and always there: it is the only way to
	// add a project from inside the TUI, and hiding it once one project exists
	// made it undiscoverable.
	m.picker.items = append(m.picker.items, Match{
		Kind:  "project-new",
		Label: "＋ 새 프로젝트 만들기",
		Desc:  "이름을 입력해 새 폴더를 만듭니다",
	})
}

func (m *Model) listProjects() (tea.Model, tea.Cmd) {
	entries, err := m.svc.Project.List()
	if err != nil {
		m.appendLine(errStyle.Render(err.Error()))
		return m, nil
	}
	if len(entries) == 0 {
		m.appendLine(dimStyle.Render("등록된 프로젝트가 없습니다. /project new <이름>"))
		m.appendLine("")
		return m, nil
	}
	m.appendLine(titleStyle.Render("프로젝트"))
	cur, _ := filepath.Abs(m.svc.Root)
	for _, e := range entries {
		mark := "  "
		if e.Root == cur {
			mark = okStyle.Render("● ")
		}
		m.appendLine(mark + textStyle.Render(e.Name) + dimStyle.Render("  "+relativeTime(e.LastOpened)))
		m.appendLine(dimStyle.Render("     " + e.Root))
	}
	m.appendLine("")
	return m, nil
}

func (m *Model) showProjectInfo() (tea.Model, tea.Cmd) {
	info := project.Inspect(m.svc.Root)
	m.appendLine(titleStyle.Render("프로젝트 정보"))
	m.appendLine(dimStyle.Render("  이름: ") + textStyle.Render(info.Name))
	m.appendLine(dimStyle.Render("  경로: ") + textStyle.Render(info.Root))
	if info.GitBranch != "" {
		m.appendLine(dimStyle.Render("  브랜치: ") + textStyle.Render(info.GitBranch))
	} else {
		m.appendLine(dimStyle.Render("  브랜치: ") + dimStyle.Render("(git 저장소 아님)"))
	}
	langs := "없음"
	if len(info.Languages) > 0 {
		langs = strings.Join(info.Languages, ", ")
	}
	m.appendLine(dimStyle.Render("  언어: ") + textStyle.Render(langs))
	mans := "없음"
	if len(info.Manifests) > 0 {
		mans = strings.Join(info.Manifests, ", ")
	}
	m.appendLine(dimStyle.Render("  프레임워크: ") + textStyle.Render(mans))
	m.appendLine(dimStyle.Render("  파일 수: ") + textStyle.Render(itoa(info.FileCount)))
	m.appendLine(dimStyle.Render("  세션 수: ") + textStyle.Render(itoa(info.SessionCnt)))
	dataDir := filepath.Join(info.Root, ".easycode")
	m.appendLine(dimStyle.Render("  설정 폴더: ") + textStyle.Render(dataDir))
	m.appendLine("")
	return m, nil
}

func (m *Model) createProject(args []string) (tea.Model, tea.Cmd) {
	name := ""
	if len(args) > 0 {
		name = strings.Join(args, " ")
	}
	if strings.TrimSpace(name) == "" {
		// No name on the command line: open the input box instead of printing
		// usage and leaving the user to start over.
		m.startProjectCreate()
		return m, nil
	}
	parent := m.svc.Root
	if len(args) > 1 {
		parent = strings.Join(args[1:], " ")
		if !filepath.IsAbs(parent) {
			parent = filepath.Join(m.svc.Root, parent)
		}
	}
	if entries, err := m.svc.Project.List(); err == nil {
		for _, e := range entries {
			if strings.EqualFold(e.Name, name) {
				m.appendLine(errStyle.Render("이미 등록된 프로젝트입니다: " + e.Name))
				m.appendLine(dimStyle.Render("  " + e.Root))
				m.appendLine(dimStyle.Render("  /project 로 전환하거나 다른 이름을 사용하세요."))
				m.appendLine("")
				return m, nil
			}
		}
	}
	root, err := project.Create(parent, name)
	if err != nil {
		m.appendLine(errStyle.Render("프로젝트 생성 실패: " + err.Error()))
		m.appendLine("")
		return m, nil
	}
	_ = m.svc.Project.Touch(root, name)
	m.appendLine(okStyle.Render("✓ 프로젝트를 만들었습니다: ") + textStyle.Render(root))
	m.appendLine(dimStyle.Render("  .easycode/ 폴더를 생성했습니다. 기존 파일은 건드리지 않았습니다."))
	m.appendLine("")
	return m.switchTo(root)
}

// startProjectCreate opens the name input for a new project under the current
// workspace, which is where every other project operation is rooted.
func (m *Model) startProjectCreate() {
	m.screen = screenPrompt
	m.prompt = &promptState{
		title: "새 프로젝트",
		hint:  m.svc.Root + " 안에 폴더를 만듭니다  ·  기존 파일은 건드리지 않습니다",
		action: func(mm *Model, name string) tea.Cmd {
			return mm.finishProjectCreate(name)
		},
	}
}

// finishProjectCreate validates the name, creates the directory, and switches
// to it in one step so the agent actually moves there.
func (m *Model) finishProjectCreate(name string) tea.Cmd {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	if strings.ContainsAny(name, `/\:*?"<>|`) {
		m.appendLine(errStyle.Render("이름에 쓸 수 없는 문자가 있습니다: " + name))
		m.appendLine(dimStyle.Render("  / \\ : * ? \" < > | 는 폴더 이름에 쓸 수 없습니다."))
		m.appendLine("")
		return nil
	}
	if entries, err := m.svc.Project.List(); err == nil {
		for _, e := range entries {
			if strings.EqualFold(e.Name, name) {
				m.appendLine(warnStyle.Render("이미 등록된 프로젝트입니다: " + e.Name))
				m.appendLine(dimStyle.Render("  " + e.Root))
				m.appendLine(dimStyle.Render("  /project 로 전환합니다."))
				m.appendLine("")
				return nil
			}
		}
	}
	root, err := project.Create(m.svc.Root, name)
	if err != nil {
		m.appendLine(errStyle.Render("프로젝트 생성 실패: " + err.Error()))
		m.appendLine("")
		return nil
	}
	_ = m.svc.Project.Touch(root, name)
	m.appendLine(okStyle.Render("✓ 프로젝트를 만들었습니다: ") + textStyle.Render(root))
	m.appendLine(dimStyle.Render("  .easycode/ 폴더를 생성했습니다. 기존 파일은 건드리지 않았습니다."))
	_, cmd := m.switchTo(root)
	return cmd
}

func (m *Model) openProjectPath(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		m.openProjectPicker()
		return m, nil
	}
	root := strings.Join(args, " ")
	if !filepath.IsAbs(root) {
		root = filepath.Join(m.svc.Root, root)
	}
	return m.switchTo(root)
}

// switchTo changes the working project: settings, sessions and header all
// follow. The engine's workspace is process-wide, so this rebuilds state and
// tells the user plainly rather than pretending the agent switched.
func (m *Model) switchTo(root string) (tea.Model, tea.Cmd) {
	info := project.Inspect(root)
	if !info.Exists {
		m.appendLine(errStyle.Render("디렉터리가 없습니다: " + root))
		m.appendLine("")
		return m, nil
	}
	if _, err := project.DataDir(root, true); err != nil {
		m.appendLine(errStyle.Render(".easycode 폴더를 만들 수 없습니다: " + err.Error()))
		return m, nil
	}
	_ = m.svc.Project.Touch(root, info.Name)

	// Move the agent itself, not just the labels the header shows. A project
	// switch that leaves the tools pointing at the old folder is a lie, and it
	// would let the agent write into the project it claims to have left.
	workspaceMoved := true
	if m.svc.Engine != nil {
		if err := m.svc.Engine.SetWorkspace(root); err != nil {
			workspaceMoved = false
			m.appendLine(warnStyle.Render("! 에이전트 작업 폴더를 옮기지 못했습니다: " + err.Error()))
		}
	}

	// Reload settings for the new project scope. A brand new project has no
	// config yet, so the previous choices carry over instead of resetting to
	// nothing (which rendered as an empty model name).
	previousModel, previousEffort := m.settings.Model, m.settings.Effort
	m.svc.Config = config.NewStore(root)
	m.svc.Root = root
	settings, _ := m.svc.Config.Load()
	if settings.Model == "" {
		settings.Model = previousModel
	}
	if settings.Effort == "" {
		settings.Effort = previousEffort
	}
	m.settings = settings
	m.svc.Engine.SetModel(settings.Model)
	m.svc.Engine.SetEffort(settings.Effort)

	m.proj = info
	// Sessions are per project: never keep pointing at the old project's key.
	m.sessionKey = ""
	os.Unsetenv("EASYCODE_SESSION")
	os.Setenv("EASYCODE_STATE_DIR", m.stateDir())
	m.steps = nil
	m.screen = screenChat

	m.appendLine(okStyle.Render("✓ 프로젝트 전환: ") + textStyle.Render(info.Name))
	m.appendLine(dimStyle.Render("  " + root))
	langs := strings.Join(info.Languages, ", ")
	if langs == "" {
		langs = "감지된 소스 없음"
	}
	m.appendLine(dimStyle.Render("  언어: ") + textStyle.Render(langs) +
		dimStyle.Render("  ·  파일 ") + textStyle.Render(itoa(info.FileCount)))
	m.appendLine(dimStyle.Render("  모델: ") + textStyle.Render(m.currentModel().Label()) +
		dimStyle.Render("  ·  노력: ") + textStyle.Render(string(m.settings.Effort)))
	m.appendLine("")
	if workspaceMoved {
		m.appendLine(okStyle.Render("  ✓ 에이전트 작업 폴더도 이 프로젝트로 옮겼습니다."))
	} else {
		m.appendLine(warnStyle.Render("  ℹ 지금은 미리보기만 바뀌었습니다. 다시 실행하세요: easycode --workspace " + root))
	}
	m.appendLine("")
	return m, nil
}

func (m *Model) resetProject() (tea.Model, tea.Cmd) {
	dir := filepath.Join(m.svc.Root, ".easycode")
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		m.appendLine(dimStyle.Render("초기화할 프로젝트 설정이 없습니다."))
		m.appendLine("")
		return m, nil
	}
	m.screen = screenConfirm
	m.confirm = &confirmState{
		prompt: "프로젝트 설정(.easycode/config.json)을 초기화할까요? 소스 파일은 그대로 둡니다.",
		action: func(mm *Model) tea.Cmd {
			if err := mm.svc.Config.ResetProject(); err != nil {
				mm.appendLine(errStyle.Render("초기화 실패: " + err.Error()))
				return nil
			}
			settings, _ := mm.svc.Config.Load()
			mm.settings = settings
			mm.svc.Engine.SetModel(settings.Model)
			mm.svc.Engine.SetEffort(settings.Effort)
			mm.appendLine(okStyle.Render("✓ 프로젝트 설정을 초기화했습니다."))
			mm.appendLine("")
			return nil
		},
	}
	return m, nil
}

func (m *Model) renameProject(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		m.appendLine(errStyle.Render("새 이름이 필요합니다: /project name <이름>"))
		return m, nil
	}
	name := strings.Join(args, " ")
	if err := m.svc.Project.Touch(m.svc.Root, name); err != nil {
		m.appendLine(errStyle.Render("이름 변경 실패: " + err.Error()))
		return m, nil
	}
	m.proj.Name = name
	m.appendLine(okStyle.Render("✓ 프로젝트 이름: ") + textStyle.Render(name))
	m.appendLine("")
	return m, nil
}

// initProject analyses the project and writes a starter config, without ever
// overwriting existing source files.
func (m *Model) initProject() (tea.Model, tea.Cmd) {
	info := project.Inspect(m.svc.Root)
	dir, err := project.DataDir(m.svc.Root, true)
	if err != nil {
		m.appendLine(errStyle.Render("초기화 실패: " + err.Error()))
		return m, nil
	}
	if _, err := project.SessionsStoreDir(m.svc.Root, true); err != nil {
		m.appendLine(errStyle.Render("대화 폴더 생성 실패: " + err.Error()))
		return m, nil
	}

	created := false
	cfgPath := filepath.Join(dir, "config.json")
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		if err := m.saveScope(true); err != nil {
			m.appendLine(errStyle.Render("설정 저장 실패: " + err.Error()))
			return m, nil
		}
		created = true
	}

	m.appendLine(titleStyle.Render("프로젝트 초기화"))
	m.appendLine(dimStyle.Render("  경로: ") + textStyle.Render(m.svc.Root))
	langs := "없음"
	if len(info.Languages) > 0 {
		langs = strings.Join(info.Languages, ", ")
	}
	m.appendLine(dimStyle.Render("  감지된 언어: ") + textStyle.Render(langs))
	if len(info.Manifests) > 0 {
		m.appendLine(dimStyle.Render("  감지된 설정: ") + textStyle.Render(strings.Join(info.Manifests, ", ")))
	}
	if created {
		m.appendLine(okStyle.Render("✓ .easycode/config.json 생성"))
	} else {
		m.appendLine(dimStyle.Render("  .easycode/config.json 이미 존재 — 유지"))
	}
	m.appendLine(okStyle.Render("✓ .easycode/sessions/ 준비"))
	m.appendLine(dimStyle.Render("  기존 소스 파일은 수정하지 않았습니다."))
	m.appendLine("")
	return m, nil
}

// ── sessions ────────────────────────────────────────────────────────────────

// stateDir is the agent's EASYCODE_STATE_DIR: <project>/.easycode.
func (m *Model) stateDir() string {
	dir, err := project.SessionsDir(m.svc.Root, true)
	if err != nil {
		return filepath.Join(m.svc.Root, ".easycode")
	}
	return dir
}

// sessionsDir is where checkpoint files actually live: <project>/.easycode/sessions.
func (m *Model) sessionsDir() string {
	dir, err := project.SessionsStoreDir(m.svc.Root, true)
	if err != nil {
		return filepath.Join(m.svc.Root, ".easycode", "sessions")
	}
	return dir
}

func (m *Model) openSessions(args []string) (tea.Model, tea.Cmd) {
	if len(args) > 0 && args[0] == "delete" {
		return m.deleteSession(args[1:])
	}
	if len(m.listSessions("대화 — "+m.proj.Name)) == 0 {
		m.picker.items = append(m.picker.items, Match{
			Kind:  "session-none",
			Label: "아직 대화가 없습니다",
			Desc:  "메시지를 보내면 여기에 쌓입니다",
		})
	}
	return m, nil
}

// clearConversation empties the current session after confirmation. It never
// creates a new session and never deletes the file: the history is archived
// beside it so nothing the user did is thrown away.
func (m *Model) clearConversation() (tea.Model, tea.Cmd) {
	if m.running {
		m.appendLine(warnStyle.Render("! 작업 중에는 대화를 초기화할 수 없습니다."))
		m.appendLine("")
		return m, nil
	}
	m.screen = screenConfirm
	m.confirm = &confirmState{
		prompt: "이 대화의 내용을 모두 지울까요? 대화는 그대로 남고 메시지만 사라집니다.",
		action: func(mm *Model) tea.Cmd {
			eng := mm.svc.Engine
			if clearer, ok := eng.(interface{ ClearConversation() error }); ok {
				if err := clearer.ClearConversation(); err != nil {
					mm.appendLine(errStyle.Render("초기화하지 못했습니다: " + err.Error()))
					mm.appendLine("")
					return nil
				}
			}
			mm.lines = nil
			mm.steps = nil
			mm.lastPrompt, mm.lastResume = "", false
			mm.appendLine(okStyle.Render("✓ 대화를 초기화했습니다."))
			mm.appendLine(dimStyle.Render("  이전 기록은 백업으로 보관됩니다."))
			mm.appendLine("")
			return nil
		},
	}
	return m, nil
}

// listSessions fills the picker with the project's conversations and returns
// the records it found.
func (m *Model) listSessions(title string) []session.Record {
	records, err := session.List(m.sessionsDir())
	if err != nil {
		m.appendLine(errStyle.Render("대화 목록을 읽지 못했습니다: " + err.Error()))
		m.appendLine("")
		return nil
	}
	// The session that is open right now is part of the list even if nothing
	// has been written for it yet: it is the conversation on screen.
	current := m.sessionKey
	hasCurrent := false
	for _, r := range records {
		if r.Key == current {
			hasCurrent = true
			break
		}
	}
	if current != "" && !hasCurrent && len(records) == 0 {
		records = append([]session.Record{{
			Key:       current,
			Task:      "(새 대화)",
			Phase:     "new",
			UpdatedAt: time.Now(),
			Workspace: m.svc.Root,
		}}, records...)
	}
	if len(records) == 0 {
		return nil
	}
	m.screen = screenSessions
	m.picker = picker{title: title}
	for i, r := range records {
		label := r.Key
		if r.Key == m.sessionKey {
			label = "● " + label + "  (현재)"
		}
		// Every column the user needs to recognize a conversation before
		// entering it: what it was about, how big it is, when it last moved.
		desc := fmt.Sprintf("%s  ·  메시지 %d · 도구 %d", r.LastText(), r.Messages, r.ToolCalls)
		status := "✓ 완료"
		if !r.Finished() {
			status = "● " + r.Phase
		}
		m.picker.items = append(m.picker.items, Match{
			Kind:  "session",
			Label: label,
			Desc:  desc,
			Group: relativeTime(r.UpdatedAt) + "  ·  " + status,
			Value: r.Key,
		})
		if r.Key == m.sessionKey {
			m.picker.index = i
		}
	}
	return records
}

// deleteSession removes a conversation after asking twice: once for which one,
// once for "really". Nothing is deleted on a single keystroke.
func (m *Model) deleteSession(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		m.appendLine(dimStyle.Render("삭제할 대화를 고르세요: /chats"))
		m.appendLine("")
		return m, nil
	}
	key := args[0]
	path, found := m.sessionPath(key)
	if !found {
		m.appendLine(errStyle.Render("대화를 찾을 수 없습니다."))
		m.appendLine("")
		return m, nil
	}
	if key == m.sessionKey {
		m.appendLine(warnStyle.Render("! 지금 열려 있는 대화는 삭제할 수 없습니다. /new 로 새 대화를 연 뒤 삭제하세요."))
		m.appendLine("")
		return m, nil
	}
	m.screen = screenConfirm
	m.confirm = &confirmState{
		prompt: "이 대화를 삭제할까요? 기록이 사라집니다.",
		action: func(mm *Model) tea.Cmd {
			if err := os.Remove(path); err != nil {
				mm.appendLine(errStyle.Render("삭제하지 못했습니다: " + err.Error()))
			} else {
				mm.appendLine(okStyle.Render("✓ 대화를 삭제했습니다."))
			}
			mm.appendLine("")
			return nil
		},
	}
	return m, nil
}

// resumeSession opens a conversation. It is the same thing as picking one from
// /chats: the history is drawn, and the next message continues it. Nothing is
// run on the user's behalf and no new chat is created.
func (m *Model) resumeSession(args []string) (tea.Model, tea.Cmd) {
	if len(args) > 0 {
		key := args[0]
		if err := session.ValidateKey(key); err != nil && m.sessionPath2(key) == "" {
			m.appendLine(errStyle.Render("대화를 찾을 수 없습니다: " + key))
			m.appendLine(dimStyle.Render("  /chats 로 목록을 확인하세요."))
			m.appendLine("")
			return m, nil
		}
		if _, found := m.sessionPath(key); found {
			return m.openChat(key)
		}
		m.appendLine(errStyle.Render("대화를 찾을 수 없습니다: " + key))
		m.appendLine(dimStyle.Render("  /chats 로 목록을 확인하세요."))
		m.appendLine("")
		return m, nil
	}
	// Most recent conversation first, like a chat app opening the last chat.
	records, _ := session.List(m.sessionsDir())
	if len(records) == 0 {
		m.appendLine(dimStyle.Render("아직 대화가 없습니다. 메시지를 보내면 여기에 쌓입니다."))
		m.appendLine("")
		return m, nil
	}
	if len(records) == 1 {
		return m.openChat(records[0].Key)
	}
	return m.openChats()
}

// sessionPath2 is the "does this key exist" probe used for a friendlier error.
func (m *Model) sessionPath2(key string) string {
	if p, ok := m.sessionPath(key); ok {
		return p
	}
	return ""
}

// sessionRecord is the one-line summary used after a resume.
func (m *Model) sessionRecord(key string) *session.Record {
	records, err := session.List(m.sessionsDir())
	if err != nil {
		return nil
	}
	for i := range records {
		if records[i].Key == key {
			return &records[i]
		}
	}
	return nil
}

func (m *Model) sessionPath(key string) (string, bool) {
	dir := m.sessionsDir()
	hashed := filepath.Join(dir, session.FileName(key))
	if _, err := os.Stat(hashed); err == nil {
		return hashed, true
	}
	records, err := session.List(dir)
	if err != nil {
		return "", false
	}
	for _, r := range records {
		if r.Key == key {
			return r.Path, true
		}
	}
	return "", false
}

func (m *Model) newSession(args []string) (tea.Model, tea.Cmd) {
	if m.running {
		m.appendLine(warnStyle.Render("! 작업 중에는 새 대화를 시작할 수 없습니다."))
		return m, nil
	}
	key := ""
	if len(args) > 0 {
		key = args[0]
		if err := session.ValidateKey(key); err != nil {
			m.appendLine(errStyle.Render(err.Error()))
			return m, nil
		}
	} else {
		key = m.freshSessionKey()
	}
	if _, err := project.SessionsDir(m.svc.Root, true); err != nil {
		m.appendLine(errStyle.Render("대화 폴더를 만들 수 없습니다: " + err.Error()))
		return m, nil
	}
	// The previous session keeps its file; only the pointer moves.
	previous := m.sessionKey
	m.sessionKey = key
	m.pointStateAt()
	_ = session.SetActiveKey(m.sessionsDir(), key)
	m.lastPrompt, m.lastResume = "", false
	// A new conversation starts empty, the way a chat app starts a new chat.
	m.lines = nil
	m.steps = nil
	if previous != "" && previous != key {
		m.appendLine(dimStyle.Render("이전 대화는 /chats 에 그대로 있습니다."))
		m.appendLine("")
	}
	m.appendLine(dimStyle.Render("  " + m.svc.Root))
	m.appendLine("")
	return m, nil
}

func relativeTime(t time.Time) string {
	if t.IsZero() {
		return "기록 없음"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "방금"
	case d < time.Hour:
		return fmt.Sprintf("%d분 전", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d시간 전", int(d.Hours()))
	default:
		return t.Local().Format("01-02 15:04")
	}
}

// looksLikePath reports whether a /project argument is a directory to open
// rather than a subcommand.
func looksLikePath(arg string) bool {
	if arg == "" {
		return false
	}
	if strings.HasPrefix(arg, ".") || strings.HasPrefix(arg, "/") || strings.HasPrefix(arg, "~") {
		return true
	}
	if strings.ContainsRune(arg, filepath.Separator) {
		return true
	}
	// A bare name that exists as a directory under the current workspace's
	// parent is what people type after /project list.
	if info, err := os.Stat(arg); err == nil && info.IsDir() {
		return true
	}
	return false
}
