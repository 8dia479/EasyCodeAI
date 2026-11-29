package tui

import (
	"context"
	"io"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/8dia479/EasyCodeAI/internal/agent"
	"github.com/8dia479/EasyCodeAI/internal/boot"
	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/project"
	"github.com/8dia479/EasyCodeAI/internal/session"
)

// Engine is what the TUI needs from the agent. Keeping it an interface means
// the TUI is testable without a model server.
type Engine interface {
	Run(context.Context, string, io.Writer) error
	Resume(context.Context, io.Writer) error
	ShowCheckpoint(io.Writer) error
	SetModel(string)
	SetEffort(config.Effort)
	// SetWorkspace moves the agent to another project. Optional: an engine
	// that does not implement it cannot follow a project switch, and the TUI
	// says so instead of pretending the switch happened.
	SetWorkspace(string) error
	// SetTimeouts applies the waiting policy. Optional.
	SetTimeouts(config.Timeouts)
}

// Services is the rest of the outside world the TUI talks to.
type Services struct {
	Engine  Engine
	Config  *config.Store
	Project *project.Registry
	Root    string
	// ModelID is the starting model; the TUI takes it from config afterwards.
	ModelID string
	// ListModels asks the endpoint which models exist. Nil disables sync.
	ListModels func(context.Context) ([]string, error)
	// Ping checks connectivity. Nil disables /connect checks.
	Ping func(context.Context) (string, error)
	// APIKeySet tells the header whether a key is configured.
	APIKeySet bool
	BaseURL   string
	// Approve asks the user before destructive actions. Nil means the agent
	// runs with whatever the permission settings allow, no prompting.
	Approve func(agent.ApprovalRequest) bool
	// Close releases a port opened by the web-server tool when the TUI exits.
	Close func()
}

// Screen is which full-screen panel is open, if any.
type Screen int

const (
	screenChat Screen = iota
	screenModel
	screenEffort
	screenPermissions
	screenProject
	screenSessions
	screenHelp
	screenConfirm
	screenApproval
	screenPrompt
)

// Model is the whole TUI state.
type Model struct {
	svc Services

	// Persisted settings, resolved from global + project.
	settings config.Settings

	width, height int

	// Conversation transcript. Each line is already styled.
	lines  []string
	scroll int // 0 = pinned to the bottom

	input  []rune
	cursor int

	// Running task state.
	running  bool
	stopping bool
	cancel   context.CancelFunc
	sender   *sender

	// Activity feed shown above the input while the agent works.
	steps []Step

	// unattended means "approve everything for the rest of this task". Set by
	// the user before leaving the agent alone; the header shows it so nobody
	// forgets it is on.
	unattended bool

	// waiting drives the live "still waiting for the model" clock. A frozen
	// screen with no numbers is indistinguishable from a hang.
	waiting *waitState

	// lastPrompt/lastResume make /retry possible: the same request, with the
	// same conversation, sent again.
	lastPrompt string
	lastResume bool

	// Completion popup.
	matches    []Match
	matchKind  string
	matchIndex int
	matching   bool
	// suppressCompletion stops the popup from reopening immediately after an
	// autocompletion, which would undo the "it closed" feedback.
	suppressCompletion bool

	// Picker state (shared by model/effort/permissions/project/session).
	picker picker

	// Modal state.
	screen    Screen
	confirm   *confirmState
	approval  *approvalState
	prompt    *promptState
	errBanner string

	// Project info refreshed on open.
	proj project.Info

	// Session bookkeeping.
	sessionKey string

	// bridge resolves approval dialogs so a cancel can unblock the agent.
	bridge *approvalBridge
	// modelsFetching prevents a second background refresh while one runs.
	modelsFetching bool
	// lastModelError keeps the picker honest about a failed refresh.
	lastModelError string

	// testQueue is only used by tests to stand in for Bubble Tea's loop.
	// Declared as an interface so production builds never import a test type.
	testQueue queueSink

	quitting bool
}

type picker struct {
	title  string
	items  []Match
	index  int
	offset int
	// multi is used by permissions, where Enter toggles instead of closing.
	multi bool
	// note is a one-line hint shown under the panel: how to leave, why the
	// dialog appears, or why saving failed. Errors that land in the
	// transcript are invisible while a full-screen panel is open.
	note string
	err  string
}

type confirmState struct {
	prompt string
	action func(*Model) tea.Cmd
}

// promptState is a one-line text input, used where a project name has to be
// typed. It exists so creating a project never means "read the usage text and
// retype the command".
type promptState struct {
	title  string
	hint   string
	value  []rune
	action func(*Model, string) tea.Cmd
}

type approvalState struct {
	// tool is the tool name being approved, so "always allow" can remember it.
	tool   string
	title  string
	detail string
	allow  func(*Model) tea.Cmd
	deny   func(*Model) tea.Cmd
	// denyNow resolves the pending channel immediately, for cancellations
	// that bypass the dialog.
	denyNow func()
}

// queueSink lets a test drain UI messages on its own goroutine.
type queueSink interface {
	drainAll(m *Model)
}

// sender delivers messages either to a live program or to a test sink.
type sender struct {
	p  *tea.Program
	fn func(tea.Msg)
}

func (s *sender) send(msg tea.Msg) {
	if s == nil {
		return
	}
	if s.fn != nil {
		s.fn(msg)
		return
	}
	if s.p != nil {
		s.p.Send(msg)
	}
}

// prepareTerminal replaces Lip Gloss's renderer with one that never asks the
// terminal anything.
//
// By default Lip Gloss builds a termenv output over os.Stdout and, the first
// time a style is rendered, queries the terminal's background colour with
// OSC 11. It then blocks reading the reply — five seconds per byte when the
// reply never comes, which is the case in cmd.exe's console and in a bare
// Windows ssh session. Bubble Tea's own package initialiser makes that same
// query, so the guard has to live in internal/boot and run before bubbletea
// is initialised; this function covers the renderer the TUI installs after
// that.
func prepareTerminal() { boot.Quiet() }

// Run starts the TUI and blocks until the user exits.
//
// The approval bridge must exist before the program does, because the agent
// goroutine needs a way to post a dialog into the running UI.
func Run(svc Services) error {
	return RunWithHook(svc, nil)
}

// RunWithHook is Run with a callback that receives the hot-swappable agent
// hooks, so main() can hand the agent a UI bridge after the program exists.
func RunWithHook(svc Services, hook func(UIHooks)) error {
	if svc.Root == "" {
		svc.Root = "."
	}
	prepareTerminal()
	m := newModel(svc)
	p := tea.NewProgram(m, tea.WithAltScreen())
	m.sender = &sender{p: p}

	bridge := newApprovalBridge(m.sender)
	m.bridge = bridge
	// A cancelled task must release any dialog still waiting for an answer.
	bridge.onCancel = func() {
		if m.approval != nil {
			m.approval.denyNow()
		}
	}
	if hook != nil {
		hook(UIHooks{
			Approve:     bridge.Request,
			OnTool:      func(name, args, status, result string) { m.sender.send(toolMsg{name, args, status, result}) },
			OnRound:     func(round, max int) { m.sender.send(roundMsg{round, max}) },
			Permissions: func() config.Permissions { return m.settings.Permissions },
			OnWait: func(phase string, waited time.Duration) {
				m.sender.send(waitMsg{phase: phase, waited: waited})
			},
		})
	}

	_, err := p.Run()
	// A dev server started by the agent must not outlive the app: the port
	// would stay held with no window to stop it from.
	if svc.Close != nil {
		svc.Close()
	}
	return err
}

// UIHooks is how the TUI hands its callbacks to the agent.
type UIHooks struct {
	Approve     func(agent.ApprovalRequest) bool
	OnTool      func(name, args, status, result string)
	OnRound     func(round, max int)
	Permissions func() config.Permissions
	// OnWait reports that the model is still being waited on.
	OnWait func(phase string, waited time.Duration)
}

// SetHooks installs the callbacks on the services' engine, if it supports them.
func (svc Services) SetHooks(h UIHooks) {
	if svc.Engine == nil {
		return
	}
	type hookable interface {
		SetHooks(approve func(agent.ApprovalRequest) bool,
			onTool func(name, args, status, result string),
			onRound func(round, max int),
			perms func() config.Permissions)
	}
	if hk, ok := svc.Engine.(hookable); ok {
		hk.SetHooks(h.Approve, h.OnTool, h.OnRound, h.Permissions)
	}
	if waiter, ok := svc.Engine.(interface {
		SetWaitHook(func(string, time.Duration))
	}); ok && h.OnWait != nil {
		waiter.SetWaitHook(h.OnWait)
	}
}

func newModel(svc Services) *Model {
	m := &Model{svc: svc, width: 80, height: 24, sessionKey: "default"}

	settings, warnings := svc.Config.Load()
	m.settings = settings
	if svc.ModelID != "" && settings.Model == "" {
		m.settings.Model = svc.ModelID
	}
	if m.settings.Model == "" && len(m.settings.Models) > 0 {
		m.settings.Model = m.settings.Models[0].ID
	}
	// Whatever was decided above is what the engine must send from the very
	// first request. Leaving the engine on its construction-time model is how
	// the header could say one thing while requests went out for another.
	if m.settings.Model != "" && svc.Engine != nil {
		svc.Engine.SetModel(m.settings.Model)
	}

	m.proj = project.Inspect(svc.Root)
	if m.proj.Name == "" {
		m.proj.Name = svc.Root
	}
	_ = svc.Project.Touch(svc.Root, m.proj.Name)

	// Open the project's active session. A session is a conversation that
	// outlives the process: on the next start the user continues where they
	// left off, and a new session is created only when there is none.
	m.openActiveSession()

	// Prefer a real cached catalog over the built-in seed on the very first
	// frame; the API refresh happens right after startup.
	if cache, ok := config.LoadModelCache(svc.Root); ok {
		if !settings.ModelsFromAPI || len(cache.Models) > len(settings.Models) {
			m.settings.Models = config.MergeKnownPreferences(cache.Models, m.settings.Models)
			m.settings.ModelsFromAPI = true
			m.settings.ModelsFetchedAt = cache.FetchedAt
		}
	}

	for _, w := range warnings {
		m.lines = append(m.lines, warnStyle.Render("! "+w))
	}
	m.lines = append(m.lines,
		mutedStyle.Render("작업을 설명하거나 / 를 입력해 명령어를 고르세요."),
		dimStyle.Render("/help 에서 전체 명령과 단축키를 볼 수 있습니다."),
		"",
	)
	// A chat app opens the last conversation with its messages visible. The
	// history goes on the screen after the one-time hint, so the hint is not
	// stranded in the middle of a conversation.
	m.replayActiveChat()
	return m
}

// openActiveSession binds the model to the project's current session. Nothing
// is created here unless the project has never had a session.
// freshSessionKey returns a key that is not already in use: two sessions in the
// same second must not collide into one file.
func (m *Model) freshSessionKey() string {
	dir := m.sessionsDir()
	base := session.NewKey(time.Now())
	// Every project has at most a handful of sessions, so reading the list is
	// cheap and exactly right: the new key must differ from every session that
	// exists, from the one on screen, and from any file left by an earlier run.
	taken := map[string]bool{}
	if records, err := session.List(dir); err == nil {
		for _, r := range records {
			taken[r.Key] = true
		}
	}
	taken[m.sessionKey] = true
	key := base
	for i := 2; taken[key]; i++ {
		key = base + "-" + itoa(i)
	}
	return key
}

func (m *Model) openActiveSession() {
	dir := m.sessionsDir()
	if _, err := project.SessionsDir(m.svc.Root, true); err != nil {
		return
	}
	m.sessionKey = session.ActiveKey(dir)
	if m.sessionKey != "" {
		// A marker can outlive the conversation it names (a crash between the
		// delete and the rewrite). Fall through to the newest chat instead of
		// opening a key with no file behind it.
		if _, found := m.sessionPath(m.sessionKey); !found {
			m.sessionKey = ""
		}
	}
	if m.sessionKey == "" {
		// No marker: open the most recent conversation, which is what a chat
		// app does when you come back. Only a project with no history at all
		// starts a new chat.
		// Newest conversation that actually has something in it. A chat that
		// died before the first answer is not what someone wants to see when
		// they come back.
		if records, err := session.List(dir); err == nil {
			for _, r := range records {
				if r.LastReply != "" {
					m.sessionKey = r.Key
					break
				}
			}
			if m.sessionKey == "" && len(records) > 0 {
				m.sessionKey = records[0].Key
			}
		}
	}
	if m.sessionKey == "" {
		m.sessionKey = m.freshSessionKey()
	}
	m.pointStateAt()
	_ = session.SetActiveKey(dir, m.sessionKey)
}

// replayActiveChat draws the saved conversation of the open session.
func (m *Model) replayActiveChat() {
	path, found := m.sessionPath(m.sessionKey)
	if !found {
		return
	}
	turns, err := session.Transcript(path)
	if err != nil || len(turns) == 0 {
		return
	}
	m.replayChat(turns)
}

// pointStateAt makes the agent read and write the active session.
func (m *Model) pointStateAt() {
	os.Setenv("EASYCODE_SESSION", m.sessionKey)
	os.Setenv("EASYCODE_STATE_DIR", m.stateDir())
}

// applyModel pushes the current model into the engine and the config.
// Engine.SetModel is the single place the request path learns the model, so
// Settings.Model and the engine must never be written apart.
func (m *Model) applyModel(id string, persist bool) error {
	m.settings.Model = id
	m.svc.Engine.SetModel(id)
	if !persist {
		return nil
	}
	return m.saveScope(true)
}

// saveScope writes settings to the project (project=true) or global file.
func (m *Model) saveScope(projectScope bool) error {
	raw := m.svc.Config.LoadRaw(projectScope)
	raw.Model = m.settings.Model
	raw.Effort = m.settings.Effort
	raw.Permissions = m.settings.Permissions
	raw.Timeouts = m.settings.Timeouts
	return m.svc.Config.Save(raw, projectScope)
}

// appendLine adds one already-rendered line and keeps the buffer bounded.
func (m *Model) appendLine(s string) {
	m.lines = append(m.lines, s)
	if len(m.lines) > 4000 {
		m.lines = append([]string(nil), m.lines[len(m.lines)-4000:]...)
	}
	if m.scroll == 0 {
		m.refreshSteps()
	}
}

func (m *Model) appendText(chunk string) {
	if chunk == "" {
		return
	}
	parts := strings.Split(chunk, "\n")
	if len(m.lines) == 0 {
		m.lines = append(m.lines, "")
	}
	m.lines[len(m.lines)-1] += parts[0]
	for _, p := range parts[1:] {
		m.lines = append(m.lines, p)
	}
	if len(m.lines) > 4000 {
		m.lines = append([]string(nil), m.lines[len(m.lines)-4000:]...)
	}
}

func (m *Model) clearInput() {
	m.input = nil
	m.cursor = 0
	m.matching = false
	m.matches = nil
}

func (m *Model) refreshCompletion() {
	if m.matching == false && !strings.HasPrefix(string(m.input), "/") {
		m.matches = nil
		return
	}
	matches, kind := CompletionState(string(m.input), m.cursor, m.argMatches)
	m.matches = matches
	m.matchKind = kind
	m.matching = len(matches) > 0
	if m.matchIndex >= len(matches) {
		m.matchIndex = 0
	}
}

// argMatches supplies dynamic argument values to the completion popup.
func (m *Model) argMatches(source string) []Match {
	switch source {
	case "models":
		var out []Match
		for _, mod := range config.SortModels(m.settings.Models) {
			out = append(out, Match{
				Kind:  "arg",
				Label: mod.ID,
				Desc:  mod.Name + " — " + mod.Description,
				Group: mod.Provider,
			})
		}
		return out
	case "projects":
		entries, _ := m.svc.Project.List()
		var out []Match
		for _, e := range entries {
			out = append(out, Match{Kind: "arg", Label: e.Root, Desc: e.Name})
		}
		return out
	case "efforts":
		var out []Match
		for _, level := range config.EffortLevels {
			out = append(out, Match{
				Kind:  "arg",
				Label: string(level),
				Desc:  config.EffortDescription[level],
			})
		}
		return out
	case "ports":
		// The port list changes constantly, so asking the OS here keeps the
		// completion honest; a stale list is worse than none.
		entries, err := scanPorts(m.svc.Root)
		out := []Match{{Kind: "arg", Label: "중지", Desc: "열려 있는 웹 서버 닫기"}}
		if err == nil {
			for _, p := range entries {
				out = append(out, Match{
					Kind:  "arg",
					Label: itoa(p.Port),
					Desc:  p.process() + portHintSuffix(p.Port),
				})
			}
		}
		return out
	case "timeoutkeys":
		var out []Match
		for _, k := range timeoutKeys {
			out = append(out, Match{
				Kind:  "arg",
				Label: k.key,
				Desc:  k.label + " · " + shortWait(k.get(m.settings.TimeoutsOrDefault())),
			})
		}
		return out
	case "sessions":
		records, _ := session.List(m.sessionsDir())
		var out []Match
		for _, r := range records {
			out = append(out, Match{Kind: "arg", Label: r.Key, Desc: r.Task})
		}
		return out
	}
	return nil
}

// currentModel resolves the active catalog entry, falling back to the first
// catalog entry so the header never renders an empty model name.
func (m *Model) currentModel() config.Model {
	if m.settings.Model == "" {
		if len(m.settings.Models) > 0 {
			return m.settings.Models[0]
		}
		return config.Model{Name: "unknown"}
	}
	return config.ModelFor(m.settings.Models, m.settings.Model)
}

// safeWidth/safeHeight guard against the zero size Bubble Tea reports before
// the first WindowSizeMsg. Once a real size is known it is used verbatim, so a
// genuine 30x10 Termux window is laid out for 30x10 rather than for a fantasy
// 80x24 that would overflow the screen.
func (m *Model) safeWidth() int {
	if m.width < 20 {
		return 20
	}
	return m.width
}

func (m *Model) safeHeight() int {
	if m.height < 6 {
		return 6
	}
	return m.height
}

// portHintSuffix names well-known ports for the completion popup.
func portHintSuffix(port int) string {
	if h := portHint(port); h != "" {
		return " · " + h
	}
	return ""
}
