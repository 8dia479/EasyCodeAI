package tui

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/project"
)

// ── test harness ────────────────────────────────────────────────────────────

// msgQueue stands in for Bubble Tea's message channel.
type msgQueue struct {
	mu     sync.Mutex
	items  []tea.Msg
	closed bool
}

func (q *msgQueue) push(msg tea.Msg) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.closed {
		q.items = append(q.items, msg)
	}
}

// drainAll applies every queued message to the model.
func (q *msgQueue) drainAll(m *Model) {
	for {
		q.mu.Lock()
		if len(q.items) == 0 {
			q.mu.Unlock()
			return
		}
		msg := q.items[0]
		q.items = q.items[1:]
		q.mu.Unlock()
		m.Update(msg)
	}
}

// drainAll implements queueSink.
func (q *msgQueue) stop() {
	q.mu.Lock()
	q.closed = true
	q.items = nil
	q.mu.Unlock()
}

type fakeEngine struct {
	workspace    string
	workspaceErr error
	timeouts     config.Timeouts
	ran          []string
	resumed      int
	model        string
	effort       config.Effort
	output       string
	err          error
	cancelled    bool
	// Tool runner: /serve and /ports go through the engine, not the model.
	toolOutput string
	toolErr    error
	toolCalls  []string
}

func (f *fakeEngine) RunTool(name, args string) (string, error) {
	f.toolCalls = append(f.toolCalls, name)
	return f.toolOutput, f.toolErr
}

func (f *fakeEngine) ServeStatus() string { return "" }

func (f *fakeEngine) Run(ctx context.Context, task string, out io.Writer) error {
	f.ran = append(f.ran, task)
	if f.output != "" {
		_, _ = io.WriteString(out, f.output)
	}
	if f.err != nil {
		return f.err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}
func (f *fakeEngine) Resume(ctx context.Context, out io.Writer) error {
	f.resumed++
	if f.err != nil {
		return f.err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}
func (f *fakeEngine) ShowCheckpoint(out io.Writer) error {
	_, _ = io.WriteString(out, "checkpoint: ok\n")
	return nil
}
func (f *fakeEngine) SetModel(m string)             { f.model = m }
func (f *fakeEngine) SetTimeouts(t config.Timeouts) { f.timeouts = t }
func (f *fakeEngine) SetWorkspace(root string) error {
	f.workspace = root
	return f.workspaceErr
}
func (f *fakeEngine) SetEffort(e config.Effort) { f.effort = e }

func newTestModel(t *testing.T) (*Model, *fakeEngine, string) {
	t.Helper()
	root := t.TempDir()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("EASYCODE_STATE_DIR", filepath.Join(root, ".easycode", "sessions"))
	t.Setenv("EASYCODE_SESSION", "")

	engine := &fakeEngine{}
	svc := Services{
		Engine:  engine,
		Config:  config.NewStore(root),
		Project: project.NewRegistry(),
		Root:    root,
		ModelID: "nvidia/llama-3.3-nemotron-super-49b-v1",
	}
	m := newModel(svc)
	m.width, m.height = 100, 30
	// Async messages are queued and applied by the test on its own goroutine.
	// Bubble Tea's p.Send does the equivalent by serialising into its loop;
	// calling Update from a background goroutine here would be a data race in
	// the test, not in the program.
	q := &msgQueue{}
	m.sender = &sender{fn: q.push}
	m.testQueue = q
	t.Cleanup(q.stop)
	return m, engine, root
}

func key(m *Model, t tea.KeyType) { m.Update(tea.KeyMsg{Type: t}) }
func typeStr(m *Model, s string) {
	for _, r := range s {
		if r == ' ' {
			m.Update(tea.KeyMsg{Type: tea.KeySpace})
			continue
		}
		m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

// submit types a line and presses Enter, returning whatever command the TUI
// asked for. Task execution is asynchronous, so callers that assert on the
// engine must run the command with drain.
func submit(m *Model, s string) tea.Cmd {
	typeStr(m, s)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

// pump applies queued messages until cond is true or the deadline passes.
func pump(m *Model, cond func() bool, timeout time.Duration) bool {
	if cond() {
		return true
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if m.testQueue != nil {
			m.testQueue.drainAll(m)
		}
		if cond() {
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}
	return cond()
}

// drain runs a command to completion and feeds the result back to the model,
// which is what Bubble Tea would do on the next loop iteration.
func drain(m *Model, cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	if msg := cmd(); msg != nil {
		m.Update(msg)
	}
}

// ── completion ──────────────────────────────────────────────────────────────

func TestSlashAloneOpensFullCommandList(t *testing.T) {
	m, _, _ := newTestModel(t)
	typeStr(m, "/")
	if !m.matching {
		t.Fatal("typing / must open the completion popup")
	}
	if len(m.matches) != len(commands) {
		t.Fatalf("got %d matches, want all %d commands", len(m.matches), len(commands))
	}
}

func TestCompletionFiltersLive(t *testing.T) {
	m, _, _ := newTestModel(t)
	typeStr(m, "/mo")
	if !m.matching || len(m.matches) != 2 {
		t.Fatalf("expected /model and /models, got %d matches", len(m.matches))
	}
	labels := []string{m.matches[0].Label, m.matches[1].Label}
	if labels[0] != "/model" || labels[1] != "/models" {
		t.Fatalf("got %v", labels)
	}
	// Typing the full name must leave exactly one match, and a non-matching
	// letter must empty the list rather than show everything again.
	typeStr(m, "d")
	// "/mod" still prefixes both names — that is correct — and the exact
	// match must be first so Enter runs the command that was typed.
	if len(m.matches) != 2 || m.matches[0].Label != "/model" {
		t.Fatalf("/mod must put /model first, got %+v", m.matches)
	}
	// Continue to "/models": now only one candidate remains.
	typeStr(m, "els")
	if len(m.matches) != 1 || m.matches[0].Label != "/models" {
		t.Fatalf("expected only /models, got %+v", m.matches)
	}
}

func TestCompletionArrowNavigation(t *testing.T) {
	m, _, _ := newTestModel(t)
	typeStr(m, "/")
	first := m.matches[0].Label
	key(m, tea.KeyDown)
	if m.matchIndex != 1 {
		t.Fatalf("down must move to index 1, got %d", m.matchIndex)
	}
	key(m, tea.KeyUp)
	if m.matchIndex != 0 {
		t.Fatalf("up must return to 0, got %d", m.matchIndex)
	}
	key(m, tea.KeyUp) // wraps around
	if m.matchIndex != len(m.matches)-1 {
		t.Fatalf("up at top must wrap, got %d", m.matchIndex)
	}
	key(m, tea.KeyDown)
	if m.matches[m.matchIndex].Label != first {
		t.Fatalf("wrap back did not land on first entry")
	}
}

func TestTabAcceptsCompletion(t *testing.T) {
	m, _, _ := newTestModel(t)
	typeStr(m, "/he")
	key(m, tea.KeyTab)
	if got := string(m.input); got != "/help " {
		t.Fatalf("Tab accept = %q, want %q", got, "/help ")
	}
	if m.matching {
		t.Fatal("popup must close after accepting")
	}
}

func TestEnterAcceptsCompletionAndRuns(t *testing.T) {
	m, engine, _ := newTestModel(t)
	typeStr(m, "/he")
	key(m, tea.KeyEnter)
	// "/he" is not a task: Enter must run the highlighted command, never send
	// the fragment to the model.
	if len(engine.ran) != 0 {
		t.Fatalf("Enter on a command completion must not start a model task: %v", engine.ran)
	}
	if m.screen != screenHelp {
		t.Fatalf("Enter must run /help, screen=%v", m.screen)
	}
	if got := string(m.input); got != "" {
		t.Fatalf("input must be cleared before running, got %q", got)
	}
}

// TestEnterClearsInputSoNextCommandIsClean is the regression guard for a real
// bug: the accepted text stayed in the box, so typing "/redo" after "/undo"
// produced "/undo /redo" and silently ran the wrong command.
func TestEnterClearsInputSoNextCommandIsClean(t *testing.T) {
	m, _, _ := newTestModel(t)
	typeStr(m, "/undo")
	key(m, tea.KeyEnter)
	typeStr(m, "/redo")
	if got := string(m.input); got != "/redo" {
		t.Fatalf("input = %q, want %q", got, "/redo")
	}
}

func TestEscClosesCompletionWithoutClearingInput(t *testing.T) {
	m, _, _ := newTestModel(t)
	typeStr(m, "/mo")
	key(m, tea.KeyEsc)
	if m.matching {
		t.Fatal("Esc must close the popup")
	}
	if got := string(m.input); got != "/mo" {
		t.Fatalf("Esc must keep the typed text, got %q", got)
	}
}

func TestCompletionShowsDescriptions(t *testing.T) {
	m, _, _ := newTestModel(t)
	typeStr(m, "/")
	for _, match := range m.matches {
		if match.Desc == "" {
			t.Fatalf("command %s has no description for the popup", match.Label)
		}
	}
}

func TestCompletionSupportsArguments(t *testing.T) {
	m, _, _ := newTestModel(t)
	typeStr(m, "/model ")
	if !m.matching {
		t.Fatal("argument completion must open after the command and a space")
	}
	if m.matchKind != "arg" {
		t.Fatalf("kind = %q, want arg", m.matchKind)
	}
	if len(m.matches) == 0 {
		t.Fatal("expected model arguments")
	}
	typeStr(m, "nvidia/llama")
	if len(m.matches) == 0 || !strings.HasPrefix(m.matches[0].Label, "nvidia/llama") {
		t.Fatalf("argument filter failed: %+v", m.matches)
	}
}

func TestUnknownCommandExplainsItself(t *testing.T) {
	m, _, _ := newTestModel(t)
	submit(m, "/modle")
	text := strings.Join(m.lines, "\n")
	if !strings.Contains(text, "알 수 없는 명령어") {
		t.Fatal("unknown command must be reported")
	}
	if !strings.Contains(text, "/model") {
		t.Fatal("unknown command must suggest the closest match")
	}
}

// ── model picker ────────────────────────────────────────────────────────────

func TestModelPickerListsHumanNames(t *testing.T) {
	m, _, _ := newTestModel(t)
	submit(m, "/model")
	if m.screen != screenModel {
		t.Fatalf("screen = %v, want model picker", m.screen)
	}
	if len(m.picker.items) != len(m.settings.Models) {
		t.Fatalf("picker has %d items, catalog has %d", len(m.picker.items), len(m.settings.Models))
	}
	for _, item := range m.picker.items {
		if strings.Contains(item.Label, "nvidia/") {
			t.Fatalf("picker must show display names, not API ids: %q", item.Label)
		}
	}
}

func TestModelSelectionAppliesAndPersists(t *testing.T) {
	m, engine, root := newTestModel(t)
	submit(m, "/model")
	key(m, tea.KeyDown)
	target := m.picker.items[m.picker.index].Label
	key(m, tea.KeyEnter)

	if m.screen != screenChat {
		t.Fatal("picker must close after choosing")
	}
	if engine.model == "" {
		t.Fatal("engine.SetModel was not called")
	}
	if m.settings.Model != engine.model {
		t.Fatal("settings and engine disagree")
	}
	if !strings.Contains(target, m.currentModel().Name) {
		t.Fatalf("selected %q but active model is %q", target, m.currentModel().Name)
	}

	// Reload from disk: the choice must survive a restart.
	store := config.NewStore(root)
	settings, _ := store.Load()
	if settings.Model != engine.model {
		t.Fatalf("persisted model = %q, want %q", settings.Model, engine.model)
	}
}

func TestModelPickerMarksCurrentSelection(t *testing.T) {
	m, _, _ := newTestModel(t)
	submit(m, "/model")
	found := false
	for _, item := range m.picker.items {
		if strings.HasPrefix(item.Label, "● ") {
			found = true
		}
	}
	if !found {
		t.Fatal("current model must be marked in the list")
	}
}

// ── effort ──────────────────────────────────────────────────────────────────

func TestEffortPickerListsAllLevelsWithDescriptions(t *testing.T) {
	m, _, _ := newTestModel(t)
	submit(m, "/effort")
	if m.screen != screenEffort {
		t.Fatalf("screen = %v, want effort picker", m.screen)
	}
	if len(m.picker.items) != len(config.EffortLevels) {
		t.Fatalf("got %d levels, want %d", len(m.picker.items), len(config.EffortLevels))
	}
	for _, item := range m.picker.items {
		if item.Desc == "" {
			t.Fatalf("effort %q has no description", item.Label)
		}
	}
}

func TestEffortAppliesAndReachesEngine(t *testing.T) {
	m, engine, root := newTestModel(t)
	submit(m, "/effort")
	// Move to "high".
	for i, item := range m.picker.items {
		if strings.HasPrefix(item.Label, "high") || strings.HasPrefix(item.Label, "● high") {
			m.picker.index = i
		}
	}
	key(m, tea.KeyEnter)
	if engine.effort != config.EffortHigh {
		t.Fatalf("engine effort = %q, want high", engine.effort)
	}
	if m.settings.Effort != config.EffortHigh {
		t.Fatalf("settings effort = %q", m.settings.Effort)
	}
	settings, _ := config.NewStore(root).Load()
	if settings.Effort != config.EffortHigh {
		t.Fatalf("persisted effort = %q", settings.Effort)
	}
}

func TestUnsupportedEffortIsRefusedHonestly(t *testing.T) {
	m, engine, _ := newTestModel(t)
	// Restrict the active model to minimal only.
	for i := range m.settings.Models {
		if m.settings.Models[i].ID == m.settings.Model {
			m.settings.Models[i].Effort = []config.Effort{config.EffortMinimal}
		}
	}
	before := engine.effort
	submit(m, "/effort high")
	text := strings.Join(m.lines, "\n")
	if !strings.Contains(text, "지원하지 않습니다") {
		t.Fatal("unsupported effort must be reported, not silently accepted")
	}
	if engine.effort != before {
		t.Fatal("refused effort must not reach the engine")
	}
	if m.settings.Effort == config.EffortHigh {
		t.Fatal("refused effort must not be saved")
	}
}

func TestEffortAppliesToSystemPrompt(t *testing.T) {
	a := config.EffortHint(config.EffortMaximum)
	if !strings.Contains(a, "MAXIMUM") {
		t.Fatal("maximum effort must change the prompt")
	}
	b := config.EffortHint(config.EffortMinimal)
	if a == b {
		t.Fatal("effort levels must produce different prompts")
	}
}

// ── permissions ─────────────────────────────────────────────────────────────

func TestPermissionTogglePersists(t *testing.T) {
	m, _, root := newTestModel(t)
	submit(m, "/permissions")
	if m.screen != screenPermissions {
		t.Fatal("permissions screen must open")
	}
	before := m.settings.Permissions.ReadFiles
	key(m, tea.KeyEnter)
	if m.settings.Permissions.ReadFiles == before {
		t.Fatal("Enter must toggle the highlighted permission")
	}
	settings, _ := config.NewStore(root).Load()
	if settings.Permissions.ReadFiles == before {
		t.Fatal("permission change must be persisted")
	}
	// And the label must reflect the new state.
	if !strings.Contains(m.picker.items[0].Label, "[") || len(m.picker.items) == 0 {
		t.Fatal("permission rows must keep their checkbox")
	}
}

func TestConfigResetRestoresDefaults(t *testing.T) {
	m, _, root := newTestModel(t)
	m.settings.Permissions.DeleteFiles = true
	if err := m.saveScope(true); err != nil {
		t.Fatal(err)
	}
	submit(m, "/config reset")
	settings, _ := config.NewStore(root).Load()
	if settings.Permissions.DeleteFiles {
		t.Fatal("reset must restore the default permissions")
	}
}

func TestCorruptConfigFallsBackToDefaults(t *testing.T) {
	m, _, root := newTestModel(t)
	path := filepath.Join(root, ".easycode", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{ this is not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings, warnings := config.NewStore(root).Load()
	if len(warnings) == 0 {
		t.Fatal("corrupt config must produce a warning")
	}
	if len(settings.Models) == 0 {
		t.Fatal("corrupt config must fall back to the default catalog")
	}
	if settings.Effort != config.EffortMedium {
		t.Fatalf("fallback effort = %q", settings.Effort)
	}
	_ = m
}

// ── projects ────────────────────────────────────────────────────────────────

func TestProjectCreateAndSwitch(t *testing.T) {
	m, _, root := newTestModel(t)
	submit(m, "/project new demo")
	text := strings.Join(m.lines, "\n")
	if !strings.Contains(text, "프로젝트를 만들었습니다") {
		t.Fatalf("create failed: %s", text)
	}
	newRoot := filepath.Join(root, "demo")
	if _, err := os.Stat(filepath.Join(newRoot, ".easycode")); err != nil {
		t.Fatal(".easycode must be created in the new project")
	}
	if m.svc.Root != newRoot {
		t.Fatalf("active root = %q, want %q", m.svc.Root, newRoot)
	}
	entries, err := m.svc.Project.List()
	if err != nil || len(entries) == 0 {
		t.Fatal("new project must be registered")
	}
}

func TestProjectCreateRefusesExistingDirectory(t *testing.T) {
	m, _, _ := newTestModel(t)
	submit(m, "/project new demo")
	last := len(m.lines)
	submit(m, "/project new demo")
	text := strings.Join(m.lines[last:], "\n")
	if !strings.Contains(text, "이미 ") {
		t.Fatalf("creating over an existing project must be refused: %s", text)
	}
}

func TestProjectInfoDetectsLanguageAndManifest(t *testing.T) {
	m, _, root := newTestModel(t)
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	submit(m, "/project info")
	text := strings.Join(m.lines, "\n")
	if !strings.Contains(text, "Go") {
		t.Fatalf("project info must detect Go: %s", text)
	}
	if !strings.Contains(text, "Go modules") {
		t.Fatal("project info must detect the go.mod manifest")
	}
}

func TestProjectSwitchPreservesSourceFiles(t *testing.T) {
	m, _, root := newTestModel(t)
	submit(m, "/project new demo")
	keep := filepath.Join(root, "demo", "keep.txt")
	if err := os.WriteFile(keep, []byte("precious"), 0o600); err != nil {
		t.Fatal(err)
	}
	submit(m, "/project info")
	submit(m, "/config reset")
	data, err := os.ReadFile(keep)
	if err != nil || string(data) != "precious" {
		t.Fatal("project commands must never delete user source files")
	}
}

func TestGitBranchIsReadFromHead(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"),
		[]byte("ref: refs/heads/feature-x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := project.GitBranch(root); got != "feature-x" {
		t.Fatalf("branch = %q, want feature-x", got)
	}
}

// ── sessions ────────────────────────────────────────────────────────────────

func TestNewSessionSetsKeyAndEnv(t *testing.T) {
	m, _, _ := newTestModel(t)
	submit(m, "/new my-session")
	if m.sessionKey != "my-session" {
		t.Fatalf("session key = %q", m.sessionKey)
	}
	if got := os.Getenv("EASYCODE_SESSION"); got != "my-session" {
		t.Fatalf("env session = %q", got)
	}
	if _, err := os.Stat(m.sessionsDir()); err != nil {
		t.Fatal("sessions directory must exist")
	}
}

func TestSessionListReadsCheckpoints(t *testing.T) {
	m, _, _ := newTestModel(t)
	dir := m.sessionsDir()
	body := `{"version":2,"task":"refactor the parser","session":"s1","workspace":"/w","phase":"completed","round":3,"updated_at":"2026-01-02T03:04:05Z","messages":[{"role":"user","content":"refactor the parser"},{"role":"assistant","content":"Parser refactored. <easycode-done>"}]}`
	if err := os.WriteFile(filepath.Join(dir, "abc.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	submit(m, "/sessions")
	if m.screen != screenSessions {
		t.Fatal("the conversation list must open")
	}
	if len(m.picker.items) != 1 {
		t.Fatalf("got %d chat rows, want 1", len(m.picker.items))
	}
	// A chat row reads like a chat: what was asked, what came back.
	if m.picker.items[0].Label != "refactor the parser" {
		t.Fatalf("chat row title = %q", m.picker.items[0].Label)
	}
	if !strings.Contains(m.picker.items[0].Desc, "Parser refactored.") {
		t.Fatalf("chat row must preview the answer: %+v", m.picker.items[0])
	}
}

func TestResumeMissingSessionIsReported(t *testing.T) {
	m, engine, _ := newTestModel(t)
	submit(m, "/resume does-not-exist")
	text := strings.Join(m.lines, "\n")
	if !strings.Contains(text, "찾을 수 없습니다") {
		t.Fatal("resuming a missing session must be reported")
	}
	if engine.resumed != 0 {
		t.Fatal("resume must not run for a missing session")
	}
}

// TestResumeOpensWithoutRunning: /resume is "open this chat", not "run a task".
// The old behaviour started an agent run; a chat app just shows the history.
func TestResumeOpensWithoutRunning(t *testing.T) {
	m, engine, _ := newTestModel(t)
	dir := m.sessionsDir()
	body := `{"version":2,"task":"t","session":"s2","phase":"completed","round":1,"updated_at":"2026-01-02T03:04:05Z","messages":[{"role":"user","content":"hello"},{"role":"assistant","content":"hi there"}]}`
	if err := os.WriteFile(filepath.Join(dir, "x.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, cmd := m.resumeSession([]string{"s2"}); cmd != nil {
		drain(m, cmd)
	}
	if engine.resumed != 0 || len(engine.ran) != 0 {
		t.Fatalf("/resume ran the agent (resume=%d run=%d)", engine.resumed, len(engine.ran))
	}
	if m.sessionKey != "s2" {
		t.Fatalf("session = %q", m.sessionKey)
	}
	text := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "hello") || !strings.Contains(text, "hi there") {
		t.Fatalf("the chat history was not shown:\n%s", text)
	}
}

func TestClearKeepsSession(t *testing.T) {
	m, engine, _ := newTestModel(t)
	key := m.sessionKey
	m.appendLine("something")
	submit(m, "/clear")
	// /clear confirms first and never changes the session id.
	if m.screen != screenConfirm {
		t.Fatalf("/clear must ask before discarding, screen = %v", m.screen)
	}
	if m.sessionKey != key {
		t.Fatal("/clear must not create a new session")
	}
	// Confirming empties the transcript but keeps the conversation's identity.
	if m.confirm == nil {
		t.Fatal("no confirmation to apply")
	}
	m.confirm.action(m)
	m.confirm = nil
	m.screen = screenChat
	joined := strings.Join(m.lines, "\n")
	if strings.Contains(joined, "something") {
		t.Fatal("clear must empty the transcript")
	}
	if m.sessionKey != key {
		t.Fatal("/clear changed the session id")
	}
	if cleared, ok := any(engine).(interface{ ClearConversation() error }); ok {
		_ = cleared
	}
}

func TestCompactReducesTranscript(t *testing.T) {
	m, _, _ := newTestModel(t)
	for i := 0; i < 200; i++ {
		m.appendLine("line")
	}
	before := len(m.lines)
	submit(m, "/compact")
	if len(m.lines) >= before {
		t.Fatalf("compact kept %d lines (was %d)", len(m.lines), before)
	}
}

// ── ctrl+c ──────────────────────────────────────────────────────────────────

func TestCtrlCWhileIdleAsksBeforeQuitting(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if m.screen != screenConfirm {
		t.Fatal("idle Ctrl+C must ask for confirmation")
	}
	if m.quitting {
		t.Fatal("must not quit before confirmation")
	}
}

func TestCtrlCConfirmYesQuits(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'y'}})
	if !m.quitting {
		t.Fatal("confirming must set the quitting flag")
	}
	if cmd == nil {
		t.Fatal("confirming must return a quit command")
	}
}

func TestCtrlCConfirmNoStays(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'n'}})
	if m.screen != screenChat || m.quitting {
		t.Fatal("declining must return to chat")
	}
}

func TestCtrlCWhileRunningCancels(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.running = true
	cancelled := false
	m.cancel = func() { cancelled = true }
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	if !cancelled {
		t.Fatal("Ctrl+C during a task must cancel it")
	}
	if m.screen == screenConfirm {
		t.Fatal("Ctrl+C during a task must not open the quit dialog")
	}
	if !m.stopping {
		t.Fatal("state must show that cancellation is in progress")
	}
}

func TestCtrlCCancelsRunningTaskEndToEnd(t *testing.T) {
	m, _, _ := newTestModel(t)
	cmd := m.startTask("do work", false)
	if !m.running {
		t.Fatal("task must mark the UI as running")
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	// Drain the async command; it must observe the cancelled context.
	if cmd != nil {
		msg := cmd()
		m.Update(msg)
	}
	if m.running {
		t.Fatal("cancelled task must leave the running state")
	}
	text := strings.Join(m.lines, "\n")
	if !strings.Contains(text, "취소") {
		t.Fatalf("cancellation must be reported: %s", text)
	}
}

// ── layout ──────────────────────────────────────────────────────────────────

func TestViewFitsSmallTerminal(t *testing.T) {
	for _, size := range [][2]int{{40, 12}, {50, 16}, {80, 24}, {120, 40}, {30, 10}} {
		m, _, _ := newTestModel(t)
		m.width, m.height = size[0], size[1]
		m.appendLine("a fairly long line of transcript text that must wrap somewhere")
		out := m.View()
		lines := strings.Split(out, "\n")
		if len(lines) > size[1]+4 {
			t.Fatalf("%dx%d produced %d lines", size[0], size[1], len(lines))
		}
		for _, l := range lines {
			if lipgloss.Width(l) > size[0] {
				t.Fatalf("%dx%d line exceeds width: %q", size[0], size[1], l)
			}
		}
	}
}

func TestResizeKeepsLayoutValid(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 12})
	out := m.View()
	if out == "" {
		t.Fatal("narrow terminal must still render")
	}
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 50})
	out = m.View()
	if out == "" {
		t.Fatal("wide terminal must still render")
	}
}

func TestViewShowsProjectBranchModelEffort(t *testing.T) {
	m, _, root := newTestModel(t)
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"),
		[]byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.proj = project.Inspect(root)
	out := m.View()
	for _, want := range []string{"EasyCodeAI", "main", m.currentModel().Label(), "medium"} {
		clean := stripANSI(out)
		if !strings.Contains(clean, want) {
			t.Fatalf("header missing %q:\n%s", want, clean)
		}
	}
}

func TestCompletionPopupRendersInView(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.width, m.height = 100, 30
	typeStr(m, "/")
	out := stripANSI(m.View())
	if !strings.Contains(out, "/model") {
		t.Fatalf("popup must be visible in the rendered view:\n%s", out)
	}
}

func TestPickerPanelRendersAndScrolls(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.width, m.height = 60, 14 // small: forces the scroll window
	submit(m, "/model")
	for i := 0; i < 10; i++ {
		key(m, tea.KeyDown)
	}
	out := stripANSI(m.View())
	if !strings.Contains(out, "모델 선택") {
		t.Fatal("panel title missing")
	}
	if !strings.Contains(out, "▲▼") {
		t.Fatalf("long list must show a position indicator:\n%s", out)
	}
}

func TestBroadcastNoPanicOnZeroSize(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.width, m.height = 0, 0
	if m.View() == "" {
		t.Fatal("zero-size terminal must still render a frame")
	}
}

// ── regression: existing behaviour ──────────────────────────────────────────

func TestMessageSubmitsTask(t *testing.T) {
	m, engine, _ := newTestModel(t)
	cmd := submit(m, "add a test")
	if cmd == nil {
		t.Fatal("submitting a task must return a command")
	}
	if !m.running {
		t.Fatal("running flag must be set while the task runs")
	}
	drain(m, cmd)
	if len(engine.ran) != 1 || engine.ran[0] != "add a test" {
		t.Fatalf("engine ran %v", engine.ran)
	}
	if m.running {
		t.Fatal("running flag must clear when the task returns")
	}
}

func TestOutputStreamsIntoTranscript(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.Update(outputMsg("hello\nworld"))
	joined := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(joined, "hello") || !strings.Contains(joined, "world") {
		t.Fatalf("streamed output missing: %q", joined)
	}
}

func TestTaskDoneReportsError(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.running = true
	m.Update(taskDoneMsg{err: errors.New("boom")})
	if m.running {
		t.Fatal("task must leave the running state")
	}
	if !strings.Contains(stripANSI(strings.Join(m.lines, "\n")), "boom") {
		t.Fatal("task error must be shown")
	}
}

func TestScrollClampsAtBottom(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.scroll = 0
	key(m, tea.KeyDown)
	if m.scroll != 0 {
		t.Fatal("scroll must not go negative")
	}
}

func TestInputEditingKeys(t *testing.T) {
	m, _, _ := newTestModel(t)
	typeStr(m, "hello")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlA})
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("X")})
	if got := string(m.input); got != "Xhello" {
		t.Fatalf("Ctrl+A insert = %q", got)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlW})
	if got := string(m.input); got != "hello" {
		t.Fatalf("Ctrl+W after Ctrl+A = %q", got)
	}
}

// ── helpers ─────────────────────────────────────────────────────────────────
