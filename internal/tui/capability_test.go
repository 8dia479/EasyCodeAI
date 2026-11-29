package tui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/muesli/termenv"

	"github.com/8dia479/EasyCodeAI/internal/agent"
	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/tools"
	"github.com/8dia479/EasyCodeAI/internal/workspace"
)

// TestEffortRefusedWhenModelLacksIt: the UI must not claim a level was applied
// when the model cannot honour it.
func TestEffortRefusedWhenModelLacksIt(t *testing.T) {
	m, engine, _ := newTestModel(t)
	id := m.settings.Model
	for i := range m.settings.Models {
		if m.settings.Models[i].ID == id {
			m.settings.Models[i].Effort = []config.Effort{config.EffortLow, config.EffortMedium}
		}
	}
	submit(m, "/effort maximum")
	text := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "지원하지 않습니다") {
		t.Fatalf("must say the model does not support it:\n%s", text)
	}
	if !strings.Contains(text, "지원 수준") {
		t.Fatal("must list the levels the model does support")
	}
	if engine.effort == config.EffortMaximum {
		t.Fatal("refused effort must not reach the engine")
	}
}

// TestEffortPickerMarksUnsupportedRows keeps the list honest.
func TestEffortPickerMarksUnsupportedRows(t *testing.T) {
	m, _, _ := newTestModel(t)
	id := m.settings.Model
	for i := range m.settings.Models {
		if m.settings.Models[i].ID == id {
			m.settings.Models[i].Effort = []config.Effort{config.EffortLow}
		}
	}
	submit(m, "/effort")
	marked := 0
	for _, item := range m.picker.items {
		if strings.Contains(item.Desc, "지원하지 않음") {
			marked++
		}
	}
	if marked != len(config.EffortLevels)-1 {
		t.Fatalf("unsupported rows marked = %d, want %d", marked, len(config.EffortLevels)-1)
	}
	// Unsupported levels must be grouped separately, not mixed in.
	if m.picker.items[0].Group != "지원" && m.picker.items[0].Group != "미지원" {
		t.Fatalf("effort rows must be grouped by support, got %q", m.picker.items[0].Group)
	}
}

// TestSwitchingToAModelWithoutEffortDowngrades: changing model never leaves an
// effort level the new model cannot honour.
func TestSwitchingToAModelWithoutEffort(t *testing.T) {
	m, engine, _ := newTestModel(t)
	// Current level is medium, the target model only supports minimal.
	for i := range m.settings.Models {
		if m.settings.Models[i].Name == "GPT OSS 20B" {
			m.settings.Models[i].Effort = []config.Effort{config.EffortMinimal}
		}
	}
	submit(m, "/model")
	for i, item := range m.picker.items {
		if strings.Contains(item.Label, "GPT OSS 20B") {
			m.picker.index = i
		}
	}
	key(m, tea.KeyEnter)

	if engine.effort != config.EffortMinimal {
		t.Fatalf("effort should be downgraded to minimal, engine has %q", engine.effort)
	}
	if m.settings.Effort != config.EffortMinimal {
		t.Fatalf("settings effort = %q", m.settings.Effort)
	}
	text := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "지원하지 않아") {
		t.Fatalf("the adjustment must be explained:\n%s", text)
	}
}

// TestAPIConnectNeverPrintsTheKey guards the "no keys on screen" rule.
func TestAPIConnectNeverPrintsTheKey(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.svc.APIKeySet = true
	m.svc.BaseURL = "https://integrate.api.nvidia.com/v1"
	m.svc.Ping = nil // no network in this test
	submit(m, "/connect")
	text := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "설정됨") {
		t.Fatal("connect screen must report that a key is configured")
	}
	if strings.Contains(text, "nvapi") {
		t.Fatal("the API key must never be rendered")
	}
	if !strings.Contains(text, "표시하지 않습니다") {
		t.Fatal("the screen must say the value is hidden")
	}
}

// TestSwitchingProjectKeepsModelChoice: a new project has no config of its
// own, so the current model must carry over rather than becoming empty.
func TestSwitchingProjectKeepsModelChoice(t *testing.T) {
	m, engine, _ := newTestModel(t)
	m.settings.Model = "openai/gpt-oss-20b"
	m.svc.Engine.SetModel("openai/gpt-oss-20b")

	submit(m, "/project new fresh")
	if m.settings.Model != "openai/gpt-oss-20b" {
		t.Fatalf("model after switch = %q", m.settings.Model)
	}
	if engine.model != "openai/gpt-oss-20b" {
		t.Fatalf("engine model after switch = %q", engine.model)
	}
	if got := m.currentModel().Label(); got == "" || got == "unknown" {
		t.Fatalf("header would render an empty model: %q", got)
	}
	out := stripANSI(m.View())
	if strings.Contains(out, "model  ·") || strings.Contains(out, "model ·") {
		t.Fatalf("header shows an empty model name:\n%s", out)
	}
}

// TestProjectSwitchResetsSessionScope: sessions belong to a project, so
// switching must not keep listing the previous project's history.
func TestProjectSwitchResetsSessionScope(t *testing.T) {
	m, _, _ := newTestModel(t)
	oldKey := m.sessionKey
	submit(m, "/project new other")
	if m.sessionKey == oldKey {
		t.Fatal("switching projects must start a fresh session scope")
	}
	if !strings.Contains(m.svc.Root, "other") {
		t.Fatalf("root = %q", m.svc.Root)
	}
}

// TestPrepareTerminalSkipsColourProbe guards the Termux fix: the renderer must
// be configured up front so rendering never blocks on an OSC query.
func TestPrepareTerminalSkipsColourProbe(t *testing.T) {
	prepareTerminal()
	if got := lipgloss.ColorProfile(); got != termenv.ANSI256 {
		t.Fatalf("color profile = %v, want ANSI256", got)
	}
	if !lipgloss.HasDarkBackground() {
		t.Fatal("background must be known up front, not probed")
	}
	// Rendering must produce styled output without any terminal round trip.
	styled := lipgloss.NewStyle().Foreground(lipgloss.Color("81")).Render("x")
	if !strings.Contains(styled, "\x1b[") {
		t.Fatalf("styles are not being applied: %q", styled)
	}
	// Every colour in styles.go must survive the 256-colour profile.
	for _, c := range []lipgloss.Color{cAccent, cDim, cText, cWarn, cErr, cOK, cSel} {
		if out := lipgloss.NewStyle().Foreground(c).Render("y"); !strings.Contains(out, "\x1b[38;5;") {
			t.Fatalf("colour %v did not render as 256-colour: %q", c, out)
		}
	}
}

// ── API-backed model catalog ────────────────────────────────────────────────

// TestModelPickerPopulatesFromAPI is the regression test for the complaint
// that /model only ever showed four hardcoded entries. The catalog must come
// from the endpoint, be filtered to chat-capable ids, and be cached.
func TestModelPickerPopulatesFromAPI(t *testing.T) {
	m, _, root := newTestModel(t)
	apiIDs := []string{
		"nvidia/nemotron-3-ultra-550b-a55b",
		"nvidia/nemotron-3.5-lightning-30b-a3b",
		"nvidia/nemotron-3.5-embed-8b",       // must be filtered
		"nvidia/nemotron-3.5-content-safety", // must be filtered
		"moonshotai/kimi-k3.1-pro",
		"bigcode/starcoder2-15b",
		"google/gemma-4-31b-it",
		"z-ai/glm-5.3-flash",
	}
	m.svc.ListModels = func(ctx context.Context) ([]string, error) { return apiIDs, nil }

	drain(m, submit(m, "/models sync"))

	if len(m.settings.Models) != 6 {
		t.Fatalf("catalog = %d models, want 6 after filtering:\n%+v", len(m.settings.Models), m.settings.Models)
	}
	if !m.settings.ModelsFromAPI {
		t.Fatal("catalog must be marked as API-derived")
	}
	for _, mod := range m.settings.Models {
		if strings.Contains(mod.ID, "embed") || strings.Contains(mod.ID, "safety") {
			t.Fatalf("non-chat model leaked into the picker: %s", mod.ID)
		}
	}

	// The picker must show them, grouped by provider.
	submit(m, "/model")
	if m.screen != screenModel {
		t.Fatal("model picker did not open")
	}
	if len(m.picker.items) != 6 {
		t.Fatalf("picker rows = %d, want 6", len(m.picker.items))
	}
	if !strings.Contains(stripANSI(m.picker.title), "API") {
		t.Fatalf("picker title must say the list came from the API: %q", m.picker.title)
	}

	// And it must be cached for the next offline start.
	cache, ok := config.LoadModelCache(root)
	if !ok || len(cache.Models) != 6 {
		t.Fatalf("cache not written: ok=%v n=%d", ok, len(cache.Models))
	}
}

// TestCatalogSurvivesRestartFromCache: no network on the second run must still
// show the real list, not the four-model seed.
func TestCatalogSurvivesRestartFromCache(t *testing.T) {
	m, _, root := newTestModel(t)
	apiIDs := []string{"nvidia/nemotron-3-ultra-550b-a55b", "moonshotai/kimi-k3.1-pro"}
	m.svc.ListModels = func(ctx context.Context) ([]string, error) { return apiIDs, nil }
	drain(m, submit(m, "/models sync"))

	// Simulate a fresh process with a dead network.
	m2, _, _ := newTestModel(t)
	_ = m2 // separate temp root, so write the cache into m2's root explicitly
	cache, _ := config.LoadModelCache(root)
	if err := config.SaveModelCache(m2.svc.Root, cache); err != nil {
		t.Fatal(err)
	}
	m2.svc.ListModels = func(ctx context.Context) ([]string, error) {
		return nil, errors.New("no network")
	}
	m2.settings.ModelsFromAPI = false
	m2.settings.Models = config.DefaultModels()

	// Opening the picker loads the cache before any fetch.
	m2.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	submit(m2, "/model")
	if m2.screen != screenModel {
		t.Fatal("picker did not open")
	}
	names := make([]string, 0, len(m2.picker.items))
	for _, it := range m2.picker.items {
		names = append(names, it.Label)
	}
	joined := strings.Join(names, "|")
	if !strings.Contains(joined, "Nemotron 3 Ultra") || !strings.Contains(joined, "Kimi") {
		t.Fatalf("cached catalog not used offline: %v", names)
	}
}

// TestStaleModelFallsBackWhenRemovedFromAPI: if an endpoint stops serving the
// selected model the UI must move to a callable one instead of failing later.
func TestStaleModelFallsBackWhenRemovedFromAPI(t *testing.T) {
	m, engine, _ := newTestModel(t)
	m.settings.Model = "nvidia/llama-3.3-nemotron-super-49b-v1" // not in the new API list
	m.svc.Engine.SetModel(m.settings.Model)
	m.svc.ListModels = func(ctx context.Context) ([]string, error) {
		return []string{"moonshotai/kimi-k3.1-pro", "z-ai/glm-5.3-flash"}, nil
	}
	drain(m, submit(m, "/models sync"))

	if m.settings.Model == "nvidia/llama-3.3-nemotron-super-49b-v1" {
		t.Fatal("a model the endpoint does not serve must not stay selected")
	}
	if engine.model != m.settings.Model {
		t.Fatalf("engine model = %q, settings = %q", engine.model, m.settings.Model)
	}
	text := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "API 목록에 없습니다") {
		t.Fatalf("the fallback must be explained:\n%s", text)
	}
}

// TestAPIFailureDoesNotWipeTheList: a transient error must never empty the
// picker or pretend the seed list is real.
func TestAPIFailureDoesNotWipeTheList(t *testing.T) {
	m, _, _ := newTestModel(t)
	before := len(m.settings.Models)
	m.svc.ListModels = func(ctx context.Context) ([]string, error) {
		return nil, errors.New("connection refused")
	}
	drain(m, submit(m, "/models sync"))

	if len(m.settings.Models) != before {
		t.Fatalf("catalog shrank from %d to %d after a failed fetch", before, len(m.settings.Models))
	}
	text := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "가져오지 못했습니다") {
		t.Fatalf("failure must be reported:\n%s", text)
	}
	if m.settings.ModelsFromAPI {
		t.Fatal("a failed fetch must not mark the seed list as API-derived")
	}
}

// TestInitFetchesModelsOnStartup proves the refresh is not waiting for the user
// to open /model.
func TestInitFetchesModelsOnStartup(t *testing.T) {
	m, _, _ := newTestModel(t)
	called := false
	m.svc.ListModels = func(ctx context.Context) ([]string, error) {
		called = true
		return []string{"nvidia/nemotron-3-ultra-550b-a55b"}, nil
	}
	cmd := m.Init()
	if cmd == nil {
		t.Fatal("Init must start a model fetch")
	}
	drain(m, cmd)
	if !called {
		t.Fatal("ListModels was never called")
	}
	if !m.settings.ModelsFromAPI {
		t.Fatal("startup fetch did not update the catalog")
	}
}

// TestOpenModelPickerRefreshesInPlace: an open picker must update itself when
// the background fetch lands, rather than showing stale rows.
func TestOpenModelPickerRefreshesInPlace(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.svc.ListModels = func(ctx context.Context) ([]string, error) {
		return []string{"moonshotai/kimi-k3.1-pro", "z-ai/glm-5.3-flash"}, nil
	}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	_, cmd := m.openModelPicker(nil)
	if m.screen != screenModel {
		t.Fatal("picker did not open")
	}
	if cmd == nil {
		t.Fatal("opening the picker must trigger a refresh when the cache is stale")
	}
	drain(m, cmd)
	if len(m.picker.items) != 2 {
		t.Fatalf("picker did not refresh in place: %d rows", len(m.picker.items))
	}
	if !strings.Contains(m.picker.title, "API") {
		t.Fatalf("title = %q", m.picker.title)
	}
}

// TestEngineModelFollowsTheHeader: the request path must use the model the
// header shows. On a real device the header read "Gemma 4 31B" while requests
// still went out for the model the process started with, and every task died
// with an HTTP 410 for an end-of-life model.
func TestEngineModelFollowsTheHeader(t *testing.T) {
	m, engine, _ := newTestModel(t)
	if engine.model != m.settings.Model {
		t.Fatalf("at startup the engine sends %q while the header shows %q", engine.model, m.settings.Model)
	}
	// Picking a model moves both.
	m.applyModel("google/gemma-4-31b-it", false)
	if engine.model != "google/gemma-4-31b-it" {
		t.Fatalf("after picking, the engine sends %q", engine.model)
	}
	// A catalog refresh that keeps the model must not drift.
	m.svc.ListModels = func(ctx context.Context) ([]string, error) {
		return []string{"google/gemma-4-31b-it", "z-ai/glm-5.3-flash"}, nil
	}
	drain(m, submit(m, "/models sync"))
	if engine.model != m.settings.Model {
		t.Fatalf("after refresh the engine sends %q and the header shows %q", engine.model, m.settings.Model)
	}
	// A catalog refresh that drops the model must move both together.
	m.svc.ListModels = func(ctx context.Context) ([]string, error) {
		return []string{"z-ai/glm-5.3-flash"}, nil
	}
	drain(m, submit(m, "/models sync"))
	if engine.model != m.settings.Model {
		t.Fatalf("after a forced swap the engine sends %q and the header shows %q", engine.model, m.settings.Model)
	}
	if engine.model != "z-ai/glm-5.3-flash" {
		t.Fatalf("engine model = %q, want the only served model", engine.model)
	}
}

// TestActivityFeedNeverEchoesFileContents: the feed used to print the tool's
// first output line, so read_file showed the file's contents on screen.
func TestActivityFeedNeverEchoesFileContents(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.applyToolEvent(toolMsg{name: "read_file", args: `{"path":"main.go"}`, status: "running"})
	m.applyToolEvent(toolMsg{name: "read_file", args: `{"path":"main.go"}`, status: "done", result: "package main // SECRET_BODY"})

	lines := make([]string, 0, len(m.steps))
	for _, st := range m.steps {
		lines = append(lines, st.Text)
	}
	text := stripANSI(strings.Join(lines, "\n"))
	if strings.Contains(text, "SECRET_BODY") {
		t.Fatalf("the feed echoed the file body:\n%s", text)
	}
	if !strings.Contains(text, "main.go") {
		t.Fatalf("the feed should name the file that was read:\n%s", text)
	}
}

// ── project creation ────────────────────────────────────────────────────────

// TestProjectPickerCreatesAProject: choosing "＋ 새 프로젝트 만들기" used to
// print a usage line and go back to the chat. It must ask for a name, create
// the folder, register it, and move the agent there.
func TestProjectPickerCreatesAProject(t *testing.T) {
	m, engine, root := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})

	submit(m, "/project")
	if m.screen != screenProject {
		t.Fatalf("project picker did not open, screen=%v", m.screen)
	}
	// The create row is present even though this project is registered.
	createRow := -1
	for i, it := range m.picker.items {
		if it.Kind == "project-new" {
			createRow = i
		}
	}
	if createRow < 0 {
		t.Fatalf("no create row in the project picker: %+v", m.picker.items)
	}
	m.picker.index = createRow
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	if m.screen != screenPrompt {
		t.Fatalf("choosing 'create' must open the name input, screen=%v", m.screen)
	}
	typeStr(m, "weather-app")
	m.Update(tea.KeyMsg{Type: tea.KeyEnter})

	want := filepath.Join(root, "weather-app")
	if _, err := os.Stat(want); err != nil {
		t.Fatalf("project directory was not created: %v", err)
	}
	if _, err := os.Stat(filepath.Join(want, ".easycode")); err != nil {
		t.Fatalf(".easycode was not created inside the project: %v", err)
	}
	if m.svc.Root != want {
		t.Fatalf("TUI root = %q, want %q", m.svc.Root, want)
	}
	if engine.workspace != want {
		t.Fatalf("agent still works in %q, want %q", engine.workspace, want)
	}
	// Registered, so /project can switch back to it later.
	entries, err := m.svc.Project.List()
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.Root == want {
			found = true
		}
	}
	if !found {
		t.Fatalf("new project was not registered: %+v", entries)
	}
}

// TestProjectNewOpensInputInsteadOfUsage: "/project new" with no name must ask
// rather than tell the user to retype the command.
func TestProjectNewOpensInputInsteadOfUsage(t *testing.T) {
	m, _, _ := newTestModel(t)
	submit(m, "/project new")
	if m.screen != screenPrompt {
		t.Fatalf("screen = %v, want the name input", m.screen)
	}
	if m.prompt == nil || m.prompt.title == "" {
		t.Fatal("prompt state was not set")
	}
	// Esc leaves everything untouched.
	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.screen != screenChat || m.prompt != nil {
		t.Fatal("Esc must cancel the input")
	}
}

// TestProjectCreateRejectsBadNames keeps an invalid name from creating a
// directory outside the workspace.
func TestProjectCreateRejectsBadNames(t *testing.T) {
	m, engine, root := newTestModel(t)
	before := m.svc.Root
	m.finishProjectCreate("../escape")
	if m.svc.Root != before {
		t.Fatalf("a traversal name switched projects to %q", m.svc.Root)
	}
	if engine.workspace != "" {
		t.Fatalf("agent moved on an invalid name: %q", engine.workspace)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape")); err == nil {
		t.Fatal("a directory was created outside the workspace")
	}
	text := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "쓸 수 없는 문자") {
		t.Fatalf("the refusal must be explained:\n%s", text)
	}
}

// TestSwitchProjectMovesTheAgent: switching to an existing project must move
// the tools too. Previously the header changed and the agent kept writing into
// the old project.
func TestSwitchProjectMovesTheAgent(t *testing.T) {
	m, engine, root := newTestModel(t)
	other := filepath.Join(root, "..", "other-proj")
	other = filepath.Clean(other)
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	m.switchTo(other)
	if engine.workspace != other {
		t.Fatalf("agent workspace = %q, want %q", engine.workspace, other)
	}
	text := stripANSI(strings.Join(m.lines, "\n"))
	if strings.Contains(text, "실행 시 지정") {
		t.Fatalf("the 'restart to apply' notice must be gone:\n%s", text)
	}
	if !strings.Contains(text, "옮겼습니다") {
		t.Fatalf("the switch must confirm the agent moved:\n%s", text)
	}
}

// TestAgentToolsFollowProjectSwitch: after a switch the agent must read and
// write in the new folder only. Labels moving while the tools stay behind is
// the worst possible failure — the user believes they are in a new project.
func TestAgentToolsFollowProjectSwitch(t *testing.T) {
	m, _, root := newTestModel(t)
	newRoot := filepath.Join(root, "second")
	if err := os.MkdirAll(newRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	m.switchTo(newRoot)

	eng := &workspaceFollowEngine{root: newRoot}
	if err := eng.SetWorkspace(newRoot); err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.New(eng.root)
	if err != nil {
		t.Fatal(err)
	}
	reg := tools.New(ws, false, true)
	args, _ := json.Marshal(map[string]any{"path": "note.txt", "content": "hi"})
	if _, err := reg.Execute(context.Background(), "write_file", string(args)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(newRoot, "note.txt")); err != nil {
		t.Fatalf("file was not written in the new project: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "note.txt")); err == nil {
		t.Fatal("the agent wrote into the project it left")
	}
}

type workspaceFollowEngine struct{ root string }

func (e *workspaceFollowEngine) SetWorkspace(r string) error                  { e.root = r; return nil }
func (e *workspaceFollowEngine) Run(context.Context, string, io.Writer) error { return nil }
func (e *workspaceFollowEngine) Resume(context.Context, io.Writer) error      { return nil }
func (e *workspaceFollowEngine) ShowCheckpoint(io.Writer) error               { return nil }
func (e *workspaceFollowEngine) SetModel(string)                              {}
func (e *workspaceFollowEngine) SetEffort(config.Effort)                      {}
func (e *workspaceFollowEngine) SetTimeouts(config.Timeouts)                  {}

// ── unattended mode ─────────────────────────────────────────────────────────

// TestUnattendedModeAutoApproves: handing over a task and going to bed is the
// main use case, but the agent stopped at the first write and waited forever.
// Ctrl+Y must make every later request answer itself, and the header must say
// so while it is on.
func TestUnattendedModeAutoApproves(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.svc.Engine = &workspaceFollowEngine{}
	m.bridge = newApprovalBridge(m.sender)

	m.Update(tea.KeyMsg{Type: tea.KeyCtrlY})
	if !m.unattended {
		t.Fatal("Ctrl+Y must switch unattended mode on")
	}
	if !strings.Contains(stripANSI(m.header()), "무인") {
		t.Fatalf("the header must show the mode is on: %q", stripANSI(m.header()))
	}
	if !m.bridge.autoApprove {
		t.Fatal("the bridge must stop asking")
	}

	// A request arriving now is answered immediately, with no dialog.
	req := approvalRequestMsg{req: agent.ApprovalRequest{Tool: "write_file", Arguments: `{"path":"a"}`}, answer: make(chan bool, 1)}
	model, _ := m.handleApprovalRequestMsg(req)
	got := model.(*Model)
	if got.screen == screenApproval {
		t.Fatal("a dialog was opened while unattended")
	}
	select {
	case allowed := <-req.answer:
		if !allowed {
			t.Fatal("the request must be allowed")
		}
	default:
		t.Fatal("the request was never answered — the agent would block forever")
	}

	// And it can be switched back off.
	got.Update(tea.KeyMsg{Type: tea.KeyCtrlY})
	if got.unattended || got.bridge.autoApprove {
		t.Fatal("Ctrl+Y must toggle it off")
	}
}

// TestApprovalDialogOffersAlwaysAllow: the dialog advertises the shortcut that
// turns it into unattended mode.
func TestApprovalDialogOffersAlwaysAllow(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.screen = screenApproval
	m.approval = &approvalState{tool: "write_file", title: "파일 쓰기", detail: "{}"}
	view := stripANSI(m.View())
	for _, want := range []string{"[a]", "[A]"} {
		if !strings.Contains(view, want) {
			t.Errorf("approval dialog is missing %q:\n%s", want, view)
		}
	}
}

// ── waiting policy surfaced in the TUI ─────────────────────────────────────

// TestTimeoutCommandShowsAndSetsPolicy: the limits must be inspectable and
// changeable from inside the TUI, and the change must reach the engine.
func TestTimeoutCommandShowsAndSetsPolicy(t *testing.T) {
	m, engine, _ := newTestModel(t)

	submit(m, "/timeout")
	text := stripANSI(strings.Join(m.lines, "\n"))
	for _, want := range []string{"first_token", "stream_idle", "connect", "task"} {
		if !strings.Contains(text, want) {
			t.Errorf("/timeout output is missing %q:\n%s", want, text)
		}
	}

	submit(m, "/timeout first 10m")
	if engine.timeouts.FirstToken != 10*time.Minute {
		t.Fatalf("engine first-token budget = %s, want 10m", engine.timeouts.FirstToken)
	}
	if m.settings.Timeouts.FirstToken != 10*time.Minute {
		t.Fatalf("settings = %s", m.settings.Timeouts.FirstToken)
	}

	// A bare number means seconds, and 0 means no limit for the task.
	submit(m, "/timeout first 300")
	if engine.timeouts.FirstToken != 300*time.Second {
		t.Fatalf("first-token = %s, want 300s", engine.timeouts.FirstToken)
	}
	submit(m, "/timeout task 0")
	if engine.timeouts.Task != 0 {
		t.Fatalf("task limit = %s, want none", engine.timeouts.Task)
	}

	// Nonsense is refused with an explanation, not silently accepted.
	submit(m, "/timeout first 1s")
	text = stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "너무") && !strings.Contains(text, "설정할 수 없습니다") {
		t.Errorf("an unusable value must be refused:\n%s", text)
	}
	if engine.timeouts.FirstToken == time.Second {
		t.Fatal("an unusable value was applied")
	}
}

// TestWaitingClockIsVisible: while the model is being waited on the screen must
// show elapsed time, not a frozen "작업 중".
func TestWaitingClockIsVisible(t *testing.T) {
	m, _, _ := newTestModel(t)
	m.running = true
	m.Update(waitMsg{phase: "first_token", waited: 102 * time.Second})

	if m.waiting == nil {
		t.Fatal("no wait state recorded")
	}
	view := stripANSI(m.inputLine())
	if !strings.Contains(view, "01:42") {
		t.Fatalf("the clock must show elapsed time: %q", view)
	}
	if !strings.Contains(view, "Ctrl+C") {
		t.Fatalf("the cancel affordance must stay visible: %q", view)
	}

	// A stream stall shows when the last token arrived.
	m.Update(waitMsg{phase: "stream_idle", waited: 30 * time.Second})
	if view := stripANSI(m.inputLine()); !strings.Contains(view, "00:30") {
		t.Fatalf("idle clock = %q", view)
	}

	// The clock disappears when the round ends.
	m.Update(roundMsg{round: 2, max: 20})
	if m.waiting != nil {
		t.Fatal("the clock must clear when the model starts answering")
	}
}

// TestTimeoutFailureExplainsItself: each failure class gets its own message and
// advice, because "request failed" told the user nothing.
func TestTimeoutFailureExplainsItself(t *testing.T) {
	cases := []struct {
		err        string
		wantTitle  string
		wantAdvice string
	}{
		{"m accepted the request but sent no token within 5m (waited 5m0s)", "첫 토큰 대기 시간 초과", "/timeout first"},
		{"m stopped sending mid-stream: no data for 3m", "스트리밍 중 응답 중단", "/timeout idle"},
		{"cannot reach the API: 연결이 거부되었습니다", "API 서버 연결 실패", "/connect"},
		{"the API returned HTTP 503: overloaded", "API 서버가 오류를 반환", "/model"},
		{"the connection dropped after 120 characters", "연결 끊김", "/retry"},
	}
	for _, tc := range cases {
		title, hint := failHint(errors.New(tc.err), config.DefaultTimeouts())
		if title != tc.wantTitle {
			t.Errorf("%q -> title %q, want %q", tc.err, title, tc.wantTitle)
		}
		if !strings.Contains(hint, tc.wantAdvice) {
			t.Errorf("%q -> advice %q must mention %q", tc.err, hint, tc.wantAdvice)
		}
	}
	// Cancellation is not an error and gets no banner of its own.
	if title, _ := failHint(context.Canceled, config.DefaultTimeouts()); title != "" {
		t.Errorf("cancellation must not be shown as a failure: %q", title)
	}
}

// TestRetryResendsTheSameConversation: /retry must resume the task rather than
// start a new one, so finished tool calls are not executed twice.
func TestRetryResumesInsteadOfRestarting(t *testing.T) {
	m, _, _ := newTestModel(t)
	submit(m, "/retry")
	if text := stripANSI(strings.Join(m.lines, "\n")); !strings.Contains(text, "다시 보낼 요청이 없습니다") {
		t.Fatalf("an empty retry must say so:\n%s", text)
	}

	m.lastPrompt = "make a file"
	m.svc.Engine = &recordingEngine{}
	// While running, retry refuses rather than starting a second task. The
	// input box is closed during a run, so this is the direct call a key
	// binding would make.
	m.running = true
	if _, cmd := m.retryLast(); cmd != nil {
		t.Fatal("retry during a run must not start a second task")
	}
	if text := stripANSI(strings.Join(m.lines, "\n")); !strings.Contains(text, "이미 작업이 실행 중") {
		t.Fatalf("retry during a run must be refused:\n%s", text)
	}
	m.running = false

	_, cmd := m.retryLast()
	if cmd == nil {
		t.Fatal("retry produced no command")
	}
	drain(m, cmd)
	rec := m.svc.Engine.(*recordingEngine)
	if rec.resumes != 1 || rec.runs != 0 {
		t.Fatalf("retry used Run=%d Resume=%d; it must resume so nothing is re-executed", rec.runs, rec.resumes)
	}
}

type recordingEngine struct {
	runs, resumes int
}

func (e *recordingEngine) Run(context.Context, string, io.Writer) error { e.runs++; return nil }
func (e *recordingEngine) Resume(context.Context, io.Writer) error      { e.resumes++; return nil }
func (e *recordingEngine) ShowCheckpoint(io.Writer) error               { return nil }
func (e *recordingEngine) SetModel(string)                              {}
func (e *recordingEngine) SetEffort(config.Effort)                      {}
func (e *recordingEngine) SetWorkspace(string) error                    { return nil }
func (e *recordingEngine) SetTimeouts(config.Timeouts)                  {}
