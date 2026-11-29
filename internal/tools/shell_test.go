package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/8dia479/EasyCodeAI/internal/workspace"
)

func newRegistry(t *testing.T) (*Registry, string) {
	t.Helper()
	root := t.TempDir()
	ws, err := workspace.New(root)
	if err != nil {
		t.Fatal(err)
	}
	return New(ws, false, true), root
}

// TestRunShellRunsInTheWorkspace: the terminal tool must behave like a shell in
// the project, not like a command that refuses to exist.
func TestRunShellRunsInTheWorkspace(t *testing.T) {
	r, root := newRegistry(t)
	if err := os.WriteFile(filepath.Join(root, "marker.txt"), []byte("hi"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := r.Execute(context.Background(), "run_shell", `{"command":"ls"}`)
	if err != nil {
		t.Fatalf("run_shell: %v (%s)", err, out)
	}
	if !strings.Contains(out, "marker.txt") {
		t.Fatalf("output %q does not show the workspace file", out)
	}
	if !strings.Contains(out, "exit=0") {
		t.Fatalf("output %q has no exit status", out)
	}
}

func TestRunShellReportsFailures(t *testing.T) {
	r, _ := newRegistry(t)
	out, err := r.Execute(context.Background(), "run_shell", `{"command":"echo boom >&2; exit 3"}`)
	if err != nil {
		t.Fatalf("a non-zero exit is a result, not a tool failure: %v", err)
	}
	if !strings.Contains(out, "boom") || !strings.Contains(out, "exit status 3") {
		t.Fatalf("output %q lost the error", out)
	}
}

func TestRunShellRefusesToLeaveTheWorkspace(t *testing.T) {
	r, _ := newRegistry(t)
	if _, err := r.Execute(context.Background(), "run_shell", `{"command":"ls","cwd":"../.."}`); err == nil {
		t.Fatal("cwd outside the workspace must be refused")
	}
}

// TestServeThenListPorts is the whole point of the two tools: open a port, see
// it in the list, replace it, stop it.
func TestServeThenListPorts(t *testing.T) {
	r, root := newRegistry(t)
	if err := os.WriteFile(filepath.Join(root, "index.html"), []byte("<h1>ok</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := r.Execute(context.Background(), "serve_ports", `{"entry":"index.html"}`)
	if err != nil {
		t.Fatalf("serve_ports: %v (%s)", err, out)
	}
	if !strings.Contains(out, "http://") {
		t.Fatalf("no URL in %q", out)
	}
	status := r.ServeStatus()
	if status == "" {
		t.Fatal("ServeStatus is empty while a server runs")
	}
	stop, err := r.Execute(context.Background(), "serve_ports", `{"action":"stop"}`)
	if err != nil || !strings.Contains(stop, "stopped") {
		t.Fatalf("stop: %q %v", stop, err)
	}
	if r.ServeStatus() != "" {
		t.Fatal("server still reported after stop")
	}
}
