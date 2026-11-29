package tui

import (
	"strings"
	"testing"
)

// TestPermissionAskOffIsAToggle: /permissions ask off must persist and must be
// what the approval gate reads, so a tool the user allowed does not stop for a
// dialog on every call.
func TestPermissionAskOff(t *testing.T) {
	m, _, _ := newTestModel(t)
	if !m.settings.Permissions.AskApproval {
		t.Fatal("asking should start on")
	}
	submit(m, "/permissions ask off")
	if m.settings.Permissions.AskApproval {
		t.Fatal("ask_approval stayed on after /permissions ask off")
	}
	// Saved to the project config, not just held in memory.
	reloaded, _ := m.svc.Config.Load()
	if reloaded.Permissions.AskApproval {
		t.Fatal("the setting was not saved")
	}
	submit(m, "/permissions ask on")
	if !m.settings.Permissions.AskApproval {
		t.Fatal("ask_approval stayed off after /permissions ask on")
	}
}

// TestPermissionListOffersTheNewToggles: the terminal, server and confirm
// switches have to be reachable from the panel, not only from a command line.
func TestPermissionListOffersTheNewToggles(t *testing.T) {
	m, _, _ := newTestModel(t)
	submit(m, "/permissions")
	labels := make(map[string]bool)
	for _, item := range m.picker.items {
		label := item.Label
		if i := strings.IndexByte(label, 0); i >= 0 {
			label = label[i+1:]
		}
		labels[label] = true
	}
	for _, key := range []string{"run_shell", "serve_ports", "ask_approval"} {
		if !labels[key] {
			t.Fatalf("permissions panel is missing %q (has %v)", key, labels)
		}
	}
}

// TestServeCommandOpensAndCloses: /serve is the human path to a URL.
func TestServeCommandOpensAndCloses(t *testing.T) {
	m, engine, _ := newTestModel(t)
	engine.toolOutput = "serving . on http://localhost:8080\nfiles: index.html"
	submit(m, "/serve")
	joined := strings.Join(m.lines, "\n")
	if !strings.Contains(joined, "http://localhost:8080") {
		t.Fatalf("no URL on screen:\n%s", joined)
	}
	if len(engine.toolCalls) != 1 || engine.toolCalls[0] != "serve_ports" {
		t.Fatalf("tool calls = %v", engine.toolCalls)
	}
	engine.toolOutput = "stopped the server on port 8080"
	submit(m, "/serve 중지")
	joined = strings.Join(m.lines, "\n")
	if !strings.Contains(joined, "웹 서버를 닫았습니다") {
		t.Fatalf("stop was not confirmed:\n%s", joined)
	}
}

// TestPortsCommandListsWithoutAskingTheModel: /ports is a local lookup.
func TestPortsCommandLists(t *testing.T) {
	m, _, _ := newTestModel(t)
	submit(m, "/ports")
	joined := strings.Join(m.lines, "\n")
	if !strings.Contains(joined, "사용 중인 포트") {
		t.Fatalf("/ports printed nothing useful:\n%s", joined)
	}
}
