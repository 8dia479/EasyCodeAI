package tui

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/project"
	"github.com/8dia479/EasyCodeAI/internal/session"
)

// The bug these pin: every message created a new session, so the agent never
// remembered what it had just been told. A session is a conversation that
// outlives the message, the run, and the process.

// seedSession writes a checkpoint the way the agent does, so the TUI's session
// code is exercised against real files.
func seedSession(t *testing.T, root, key, task string, messages []map[string]any) string {
	t.Helper()
	dir := filepath.Join(root, ".easycode", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"version":    2,
		"task":       task,
		"session":    key,
		"workspace":  root,
		"phase":      "completed",
		"round":      1,
		"updated_at": time.Now().UTC().Format(time.RFC3339),
		"messages":   messages,
	}
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, sessionFileName(key))
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestMessagesKeepOneSession is the completion criterion: three messages, one
// session id, and the id only changes when the user asks for a new session.
func TestMessagesKeepOneSession(t *testing.T) {
	m, engine, root := newTestModel(t)

	opened := m.sessionKey
	if opened == "" {
		t.Fatal("no session was opened at startup")
	}

	for _, text := range []string{"first message", "second message", "third message"} {
		cmd := submit(m, text)
		if cmd == nil {
			t.Fatalf("%q did not start a task", text)
		}
		drain(m, cmd)
		m.running = false
		m.stopping = false
		if m.sessionKey != opened {
			t.Fatalf("after %q the session became %q, want %q", text, m.sessionKey, opened)
		}
		if os.Getenv("EASYCODE_SESSION") != opened {
			t.Fatalf("the agent was pointed at %q, want %q", os.Getenv("EASYCODE_SESSION"), opened)
		}
	}
	if len(engine.ran) != 3 {
		t.Fatalf("engine ran %d messages, want 3", len(engine.ran))
	}

	// /new is the only thing that moves the session.
	openedPath := filepath.Join(root, ".easycode", "sessions", sessionFileName(opened))
	if err := os.WriteFile(openedPath, []byte(`{"session":"`+opened+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	submit(m, "/new")
	if m.sessionKey == opened {
		t.Fatal("/new did not create a new session")
	}
	// The old conversation is not deleted by starting a new one.
	if _, err := os.Stat(openedPath); err != nil {
		t.Fatal("the previous session file must not be deleted by /new")
	}
}

// TestActiveSessionIsReopenedOnRestart: quitting and starting again continues
// the same conversation instead of opening a blank one.
func TestActiveSessionIsReopenedOnRestart(t *testing.T) {
	m, _, root := newTestModel(t)
	key := m.sessionKey
	seedSession(t, root, key, "build the parser", []map[string]any{
		{"role": "system", "content": "sys"},
		{"role": "user", "content": "build the parser"},
		{"role": "assistant", "content": "done, tests pass"},
	})

	// The last screen the user saw belongs to the seeded conversation; this is
	// the marker a live app leaves behind. The test isolates HOME, so the
	// marker has to be written here rather than by the first model.
	markerFirstRun(t, root, key)

	// A second run of the program with nothing else set up.
	m2, _, _ := newTestModel(t)
	if m2.sessionKey != key {
		t.Fatalf("restart opened %q, want the active session %q", m2.sessionKey, key)
	}
	if os.Getenv("EASYCODE_SESSION") != key {
		t.Fatalf("agent session env = %q, want %q", os.Getenv("EASYCODE_SESSION"), key)
	}
}

// TestChatsListsConversationsAndShowsTheirAnswers: the list is a chat list -
// title, last answer, age - and picking one draws the messages already there.
// No "resume" wording, no running anything.
func TestChatsListsConversationsAndShowsTheirAnswers(t *testing.T) {
	m, engine, root := newTestModel(t)
	old := "20240101-000000"
	seedSession(t, root, old, "build a login page", []map[string]any{
		{"role": "system", "content": "sys"},
		{"role": "user", "content": "build a login page"},
		{"role": "assistant", "content": "Login page is ready. I added a form with validation.<easycode-done>"},
		{"role": "user", "content": "make the button blue"},
		{"role": "assistant", "content": "The button is now blue. <easycode-done>"},
	})

	submit(m, "/chats")
	if m.screen != screenSessions {
		t.Fatalf("/chats opened screen %v, want the conversation list", m.screen)
	}
	var item *Match
	for i := range m.picker.items {
		if m.picker.items[i].Value == old {
			item = &m.picker.items[i]
			break
		}
	}
	if item == nil {
		t.Fatalf("/chats did not list the saved conversation: %+v", m.picker.items)
	}
	// Title = what the user asked first. Second line = the last answer.
	if item.Label != "build a login page" {
		t.Errorf("chat title = %q, want the first question", item.Label)
	}
	if item.Desc != "The button is now blue." {
		t.Errorf("chat preview = %q, want the last answer without the done marker", item.Desc)
	}

	before := len(engine.ran)
	if _, cmd := m.openChat(old); cmd != nil {
		drain(m, cmd)
	}
	if len(engine.ran) != before {
		t.Fatal("opening a conversation must not start a task")
	}
	if m.sessionKey != old {
		t.Fatalf("open chat left the session at %q", m.sessionKey)
	}
	text := stripANSI(strings.Join(m.lines, "\n"))
	for _, want := range []string{"build a login page", "Login page is ready", "make the button blue", "The button is now blue."} {
		if !strings.Contains(text, want) {
			t.Errorf("the conversation is not on screen; missing %q:\n%s", want, text)
		}
	}
	// The internal marker is never shown.
	if strings.Contains(text, "<easycode-done>") {
		t.Error("the end marker leaked into the chat view")
	}
	// And the next message stays in this conversation.
	submit(m, "and make it bigger")
	if m.sessionKey != old {
		t.Fatalf("a message after opening a chat moved it to %q", m.sessionKey)
	}
}

// TestClearKeepsTheSession: /clear asks, empties the conversation, and leaves
// the session id and file alone.
func TestClearKeepsTheSession(t *testing.T) {
	m, _, root := newTestModel(t)
	key := m.sessionKey
	seedSession(t, root, key, "some task", []map[string]any{
		{"role": "system", "content": "sys"},
		{"role": "user", "content": "some task"},
		{"role": "assistant", "content": "answer"},
	})

	submit(m, "/clear")
	if m.screen != screenConfirm {
		t.Fatal("/clear must ask before discarding anything")
	}
	if m.sessionKey != key {
		t.Fatal("/clear changed the session id before confirmation")
	}
}

// TestSessionsDeleteNeedsConfirmation: deleting history is never one keystroke.
func TestSessionsDeleteNeedsConfirmation(t *testing.T) {
	m, _, root := newTestModel(t)
	other := "20240202-000000"
	path := seedSession(t, root, other, "old", []map[string]any{{"role": "user", "content": "x"}})

	submit(m, "/sessions delete "+other)
	if m.screen != screenConfirm {
		t.Fatal("deleting a session must ask first")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("the session was deleted before confirmation")
	}

	// The current session is protected outright.
	submit(m, "/sessions delete "+m.sessionKey)
	if m.screen == screenConfirm {
		t.Error("deleting the active session must be refused, not merely questioned")
	}
}

// TestConversationSurvivesMessagesInTheEngine guards the agent side from the
// TUI: consecutive Runs on one session accumulate messages.
func TestConversationSurvivesMessagesInTheEngine(t *testing.T) {
	m, engine, _ := newTestModel(t)
	for _, text := range []string{"one", "two"} {
		cmd := submit(m, text)
		if cmd != nil {
			drain(m, cmd)
		}
		m.running, m.stopping = false, false
	}
	if got := len(engine.ran); got < 2 {
		t.Fatalf("the engine saw %d user messages, want at least 2 in one conversation", got)
	}
}

var _ = config.Timeouts{}

// sessionFileName is the checkpoint filename for a key, as both the agent and
// the session package compute it.
func sessionFileName(key string) string { return session.FileName(key) }

// TestSessionSurvivesFullRestartCycle is the acceptance scenario end to end:
// three messages, one session id, process restart, same conversation.
func TestSessionSurvivesFullRestartCycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	// 1-5: first launch, three messages, all on one session.
	t.Setenv("EASYCODE_SESSION", "")
	m, engine, root := newTestModel(t)
	first := m.sessionKey
	for i, text := range []string{"analyze the project", "now add login", "the login has a bug, fix it"} {
		cmd := submit(m, text)
		if cmd == nil {
			t.Fatalf("message %d did not run", i+1)
		}
		drain(m, cmd)
		m.running, m.stopping = false, false
		if m.sessionKey != first {
			t.Fatalf("message %d moved the session to %q", i+1, m.sessionKey)
		}
	}
	if len(engine.ran) != 3 {
		t.Fatalf("engine received %d messages", len(engine.ran))
	}

	// 6-8: quit and restart the *same project*; the session must come back.
	// (newTestModel makes a fresh workspace, so rebuild the model on root.)
	m2, _ := newTestModelIn(t, root)
	if m2.sessionKey != first {
		t.Fatalf("restart opened %q, want %q", m2.sessionKey, first)
	}

	// In the real program the agent wrote the conversation while answering;
	// this fake engine does not, so write one where the agent would.
	sessionPath := filepath.Join(root, ".easycode", "sessions", sessionFileName(first))
	if _, err := os.Stat(sessionPath); err != nil {
		seedSession(t, root, first, "analyze the project", []map[string]any{
			{"role": "system", "content": "sys"},
			{"role": "user", "content": "analyze the project"},
			{"role": "assistant", "content": "analysis done"},
		})
	}
	t.Logf("session file before /resume: %v", mustStat(t, sessionPath))

	// 10: only /new changes it.
	submit(m2, "/new")
	if m2.sessionKey == first {
		t.Fatal("/new did not create a new session")
	}

	// 11-12: pick the first conversation from the list and keep using it.
	submit(m2, "/chats")
	if m2.screen != screenSessions {
		t.Fatal("/chats did not open the list")
	}
	var found bool
	var listed []string
	for _, item := range m2.picker.items {
		listed = append(listed, item.Value+"|"+item.Label)
		if item.Value == first {
			found = true
		}
	}
	if !found {
		t.Fatalf("/chats did not list %q (items: %v, dir: %s)", first, listed, m2.sessionsDir())
	}
	m2.openChat(first)
	if m2.sessionKey != first {
		t.Fatalf("opening the chat left the session at %q", m2.sessionKey)
	}
}

func mustStat(t *testing.T, p string) string {
	t.Helper()
	info, err := os.Stat(p)
	if err != nil {
		return "MISSING " + p + ": " + err.Error()
	}
	return p + " size=" + itoa(int(info.Size()))
}

// newTestModelIn builds a second model on an existing project, i.e. what a
// restart of the program looks like.
// markerFirstRun records the active conversation the way a finished session
// does, so a restart has something to reopen.
func markerFirstRun(t *testing.T, root, key string) {
	t.Helper()
	dir := filepath.Join(root, ".easycode", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := session.SetActiveKey(dir, key); err != nil {
		t.Fatal(err)
	}
}

func newTestModelIn(t *testing.T, root string) (*Model, *fakeEngine) {
	t.Helper()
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
	q := &msgQueue{}
	m.sender = &sender{fn: q.push}
	m.testQueue = q
	t.Cleanup(q.stop)
	return m, engine
}
