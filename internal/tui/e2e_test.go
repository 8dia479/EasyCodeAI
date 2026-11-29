package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/8dia479/EasyCodeAI/internal/agent"
	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/nim"
	"github.com/8dia479/EasyCodeAI/internal/project"
	"github.com/8dia479/EasyCodeAI/internal/workspace"
)

// fakeNIM speaks just enough of the streaming protocol to drive a real agent
// through tool calls, so the end-to-end test exercises the production path.
type fakeNIM struct {
	round    int
	toolCall string
}

func (f *fakeNIM) handler(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/models" {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]string{
				{"id": "nvidia/llama-3.3-nemotron-super-49b-v1", "owned_by": "nvidia"},
				{"id": "vendor/new-model", "owned_by": "vendor"},
			},
		})
		return
	}
	// Consume the request so the connection stays healthy.
	body, _ := io.ReadAll(r.Body)
	_ = body

	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	emit := func(v any) {
		data, _ := json.Marshal(v)
		fmt.Fprintf(w, "data: %s\n\n", data)
		if flusher != nil {
			flusher.Flush()
		}
	}
	chunk := func(delta map[string]any, finish string) map[string]any {
		return map[string]any{"choices": []map[string]any{{
			"delta": delta, "finish_reason": finish,
		}}}
	}

	f.round++
	switch f.round {
	case 1:
		emit(chunk(map[string]any{"content": "I will look at the project."}, ""))
		emit(chunk(map[string]any{"tool_calls": []map[string]any{{
			"index": 0,
			"id":    "call_1",
			"type":  "function",
			"function": map[string]string{
				"name":      "list_files",
				"arguments": `{"path":"."}`,
			},
		}}}, ""))
		emit(chunk(map[string]any{}, "tool_calls"))
	case 2:
		emit(chunk(map[string]any{"content": "Now I will write the file."}, ""))
		emit(chunk(map[string]any{"tool_calls": []map[string]any{{
			"index": 0,
			"id":    "call_2",
			"type":  "function",
			"function": map[string]string{
				"name":      "write_file",
				"arguments": `{"path":"hello.go","content":"package main\n"}`,
			},
		}}}, ""))
		emit(chunk(map[string]any{}, "tool_calls"))
	default:
		emit(chunk(map[string]any{"content": "Done. <easycode-done>"}, ""))
		emit(chunk(map[string]any{}, "stop"))
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

// TestEndToEndAgentDrivesTUI runs the real agent against a fake NIM endpoint
// and checks the TUI shows the tool activity and receives the written file.
func TestEndToEndAgentDrivesTUI(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EASYCODE_STATE_DIR", filepath.Join(root, ".easycode", "sessions"))
	t.Setenv("EASYCODE_SESSION", "")

	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fake := &fakeNIM{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()

	ws, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	client := nim.NewClient(srv.URL, "test-key", "nvidia/llama-3.3-nemotron-super-49b-v1")
	eng := agent.New(client, ws, agent.Options{MaxRounds: 5, AllowFileOverwrite: true})

	svc := Services{
		Engine:  eng,
		Config:  config.NewStore(root),
		Project: project.NewRegistry(),
		Root:    root,
		ModelID: "nvidia/llama-3.3-nemotron-super-49b-v1",
	}
	m := newModel(svc)
	m.width, m.height = 100, 30
	q := &msgQueue{}
	m.testQueue = q
	m.sender = &sender{fn: q.push}
	t.Cleanup(q.stop)

	// Connect the agent hooks exactly as RunWithHook does.
	bridge := newApprovalBridge(m.sender)
	svc.SetHooks(UIHooks{
		Approve: bridge.Request,
		OnTool: func(name, args, status, result string) {
			m.sender.send(toolMsg{name, args, status, result})
		},
		OnRound: func(round, max int) { m.sender.send(roundMsg{round, max}) },
		Permissions: func() config.Permissions {
			p := config.DefaultPermissions()
			p.WriteFiles = true
			return p
		},
	})

	// Start a task and answer the approval prompt from a helper goroutine.
	cmd := m.startTask("write a hello file", false)
	go func() {
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			if bridge.HasPending() {
				bridge.Resolve(true)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()

	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	// Keep applying UI messages (tool events, the approval dialog) while the
	// agent runs, exactly like the Bubble Tea loop.
	timeout := time.After(25 * time.Second)
	var result tea.Msg
wait:
	for {
		if m.testQueue != nil {
			m.testQueue.drainAll(m)
		}
		select {
		case result = <-done:
			break wait
		case <-timeout:
			t.Fatal("task did not finish")
		default:
			time.Sleep(2 * time.Millisecond)
		}
	}
	if m.testQueue != nil {
		m.testQueue.drainAll(m)
	}
	m.Update(result)

	text := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "[tool] list_files") && !strings.Contains(text, "🔧  list_files") {
		t.Fatalf("tool activity missing from the transcript:\n%s", text)
	}
	if !strings.Contains(text, "Wrote hello.go") {
		t.Fatalf("tool result missing from the transcript:\n%s", text)
	}
	if _, err := os.Stat(filepath.Join(root, "hello.go")); err != nil {
		t.Fatalf("the agent's write_file did not reach the workspace: %v", err)
	}
	if m.running {
		t.Fatal("task must complete")
	}
	if len(m.steps) == 0 {
		t.Fatal("activity feed must have entries")
	}
	for _, s := range m.steps {
		if s.Text == "" {
			t.Fatalf("empty step: %+v", s)
		}
	}
}

// TestEndToEndPermissionDenialBlocksWrite proves the permission toggle is
// enforced by the agent, not just displayed.
func TestEndToEndPermissionDenialBlocksWrite(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EASYCODE_STATE_DIR", filepath.Join(root, ".easycode", "sessions"))
	t.Setenv("EASYCODE_SESSION", "")

	fake := &fakeNIM{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()

	ws, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	client := nim.NewClient(srv.URL, "k", "m")
	eng := agent.New(client, ws, agent.Options{MaxRounds: 5, AllowFileOverwrite: true})
	// Write permission OFF: the agent must refuse rather than write.
	// (DefaultPermissions allows writes, so this must be explicit.)
	eng.SetHooks(nil, nil, nil, func() config.Permissions {
		p := config.DefaultPermissions()
		p.WriteFiles = false
		return p
	})

	svc := Services{
		Engine:  eng,
		Config:  config.NewStore(root),
		Project: project.NewRegistry(),
		Root:    root,
		ModelID: "m",
	}
	m := newModel(svc)
	q := &msgQueue{}
	m.testQueue = q
	m.sender = &sender{fn: q.push}
	t.Cleanup(q.stop)

	cmd := m.startTask("write a hello file", false)
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	// Keep applying UI messages (tool events, the approval dialog) while the
	// agent runs, exactly like the Bubble Tea loop.
	timeout := time.After(25 * time.Second)
	var result tea.Msg
wait:
	for {
		if m.testQueue != nil {
			m.testQueue.drainAll(m)
		}
		select {
		case result = <-done:
			break wait
		case <-timeout:
			t.Fatal("task did not finish")
		default:
			time.Sleep(2 * time.Millisecond)
		}
	}
	if m.testQueue != nil {
		m.testQueue.drainAll(m)
	}
	m.Update(result)

	if _, err := os.Stat(filepath.Join(root, "hello.go")); !os.IsNotExist(err) {
		t.Fatal("permission denial must prevent the write")
	}
	text := stripANSI(strings.Join(m.lines, "\n"))
	if !strings.Contains(text, "permission is off") && !strings.Contains(strings.ToLower(text), "denied") {
		t.Fatalf("denial must be reported to the user:\n%s", text)
	}
}

// TestModelSyncFromAPI proves the picker can populate from the live endpoint.
func TestModelSyncFromAPI(t *testing.T) {
	fake := &fakeNIM{}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()

	client := nim.NewClient(srv.URL, "k", "m")
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())

	svc := Services{
		Config:  config.NewStore(root),
		Project: project.NewRegistry(),
		Root:    root,
		ModelID: "nvidia/llama-3.3-nemotron-super-49b-v1",
		ListModels: func(ctx context.Context) ([]string, error) {
			infos, err := client.ListModels(ctx)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(infos))
			for _, i := range infos {
				ids = append(ids, i.ID)
			}
			return ids, nil
		},
	}
	m := newModel(svc)
	q := &msgQueue{}
	m.testQueue = q
	m.sender = &sender{fn: q.push}
	t.Cleanup(q.stop)

	drain(m, submit(m, "/models sync"))
	q.drainAll(m)

	found := false
	for _, mod := range m.settings.Models {
		if mod.ID == "vendor/new-model" {
			found = true
		}
	}
	if !found {
		t.Fatalf("synced model missing from the catalog: %+v", m.settings.Models)
	}
	// Human names must survive the sync for models that already had them.
	for _, mod := range m.settings.Models {
		if mod.ID == "nvidia/llama-3.3-nemotron-super-49b-v1" && mod.Name != "Nemotron 3 Ultra" {
			t.Fatalf("sync replaced the display name: %q", mod.Name)
		}
	}
}

// TestPingReportsFailure keeps /connect honest when the endpoint is down.
func TestPingReportsFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusUnauthorized)
	}))
	defer srv.Close()

	client := nim.NewClient(srv.URL, "bad", "m")
	_, err := client.Ping(context.Background())
	if err == nil || !strings.Contains(err.Error(), "rejected") {
		t.Fatalf("ping error = %v, want a key rejection", err)
	}
}

// slowFirstTokenNIM accepts the request and stays silent for a while before
// answering — the live behaviour of google/gemma-4-31b-it, measured at 3m44s.
type slowFirstTokenNIM struct {
	delay  time.Duration
	rounds atomic.Int32
}

func (f *slowFirstTokenNIM) handler(w http.ResponseWriter, r *http.Request) {
	f.rounds.Add(1)
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
	select {
	case <-time.After(f.delay):
	case <-r.Context().Done():
		return
	}
	fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"answer"},"finish_reason":""}]}`+"\n\n")
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
	fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"stop"}]}`+"\n\n")
	fmt.Fprint(w, "data: [DONE]\n\n")
}

// TestEndToEndSlowFirstTokenStillCompletes is the whole complaint, end to end:
// a model that thinks for a long time must finish the task, and the screen must
// show the elapsed time while it happens instead of looking dead.
func TestEndToEndSlowFirstTokenStillCompletes(t *testing.T) {
	root := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("EASYCODE_STATE_DIR", filepath.Join(root, ".easycode", "sessions"))
	t.Setenv("EASYCODE_SESSION", "")

	fake := &slowFirstTokenNIM{delay: 2500 * time.Millisecond}
	srv := httptest.NewServer(http.HandlerFunc(fake.handler))
	defer srv.Close()

	ws, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	client := nim.NewClient(srv.URL, "test-key", "google/gemma-4-31b-it")
	// No limits: the reply is late, and that is allowed.
	client.SetWaits(0, 0, nil)
	eng := agent.New(client, ws, agent.Options{MaxRounds: 5, AllowFileOverwrite: true})

	svc := Services{
		Engine:  eng,
		Config:  config.NewStore(root),
		Project: project.NewRegistry(),
		Root:    root,
		ModelID: "google/gemma-4-31b-it",
	}
	m := newModel(svc)
	m.width, m.height = 100, 30
	q := &msgQueue{}
	m.testQueue = q
	m.sender = &sender{fn: q.push}
	t.Cleanup(q.stop)

	bridge := newApprovalBridge(m.sender)
	svc.SetHooks(UIHooks{
		Approve: bridge.Request,
		OnWait: func(phase string, waited time.Duration) {
			m.sender.send(waitMsg{phase: phase, waited: waited})
		},
	})

	cmd := submit(m, "explain the project")
	if cmd == nil {
		t.Fatal("no task started")
	}
	go func() { q.push(cmd()) }()

	// While the model is silent the clock must be running.
	sawClock := false
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		q.drainAll(m)
		if m.waiting != nil {
			line := stripANSI(m.inputLine())
			if strings.Contains(line, "대기") && strings.Contains(line, ":") {
				sawClock = true
			}
		}
		if !m.running {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !sawClock {
		t.Error("the waiting clock never appeared: the screen would look hung")
	}
	if fake.rounds.Load() == 0 {
		t.Fatal("the request never reached the endpoint")
	}

	// And the task finishes instead of failing.
	if got := stripANSI(strings.Join(m.lines, "\n")); !strings.Contains(got, "round") {
		t.Fatalf("task did not complete:\n%s", got[len(got)-min(len(got), 800):])
	}
}
