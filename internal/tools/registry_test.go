package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLimitedBufferCapsOutput(t *testing.T) {
	buffer := &limitedBuffer{max: 5}
	if n, err := buffer.Write([]byte("12345678")); err != nil || n != 8 {
		t.Fatalf("Write() = (%d, %v), want (8, nil)", n, err)
	}
	if got, want := buffer.String(), "12345\n[output truncated at 5 bytes]"; got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}

func TestLimitedBufferDoesNotMarkShortOutputAsTruncated(t *testing.T) {
	buffer := &limitedBuffer{max: 10}
	_, _ = buffer.Write([]byte("short"))
	if got := buffer.String(); strings.Contains(got, "truncated") {
		t.Fatalf("unexpected truncation marker: %q", got)
	}
}

func TestSafeGoEnvExcludesNIMCredentials(t *testing.T) {
	t.Setenv("NIM_API_KEY", "do-not-pass-this")
	t.Setenv("NIM_MODEL", "private-model")
	env := strings.Join(safeGoEnv(), "\n")
	if strings.Contains(env, "NIM_API_KEY=") || strings.Contains(env, "NIM_MODEL=") {
		t.Fatalf("NIM credentials leaked into project check environment: %q", env)
	}
	if !strings.Contains(env, "PATH=") {
		t.Fatal("safe project environment is missing PATH")
	}
}

func TestManifestLanguage(t *testing.T) {
	tests := map[string]string{
		"go.mod": "Go", "go.work": "Go", "Cargo.toml": "Rust",
		"pom.xml": "Java", "build.gradle.kts": "Java",
		"pyproject.toml": "Python", "package.json": "JavaScript",
		"Example.csproj": "C#", "Example.sln": "C#", "Example.slnx": "C#",
		"Example.fsproj": "F#", "Example.vbproj": "Visual Basic",
	}
	for name, want := range tests {
		got, ok := manifestLanguage(name)
		if !ok || got != want {
			t.Errorf("manifestLanguage(%q) = (%q, %v), want (%q, true)", name, got, ok, want)
		}
	}
	if got, ok := manifestLanguage("README.md"); ok {
		t.Errorf("manifestLanguage(README.md) = (%q, true), want no match", got)
	}
}

// exec runs a tool with JSON arguments, the way the agent calls it.
func runTool(t *testing.T, r *Registry, name string, args map[string]any) (string, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return r.Execute(context.Background(), name, string(raw))
}

// TestToolsRefuseTheStateDirectory: reading .easycode/sessions/*.json dumps the
// entire message history — tool arguments included — into the transcript and
// burns the context window. Observed on a real device where the agent browsed
// its own checkpoint after a one-line greeting request.
func TestToolsRefuseTheStateDirectory(t *testing.T) {
	r, root := newTestRegistry(t, false, true)
	state := filepath.Join(root, ".easycode", "sessions", "abc.json")
	if err := os.MkdirAll(filepath.Dir(state), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(state, []byte(`{"messages":[{"role":"assistant"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "main.go"), []byte("package main"), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{".easycode", ".easycode/sessions/abc.json", ".easycode/journal.json"} {
		if _, err := runTool(t, r, "read_file", map[string]any{"path": path}); err == nil {
			t.Errorf("read_file %q was allowed", path)
		}
	}
	if _, err := runTool(t, r, "list_files", map[string]any{"path": ".easycode"}); err == nil {
		t.Error("list_files into the state directory was allowed")
	}
	if _, err := runTool(t, r, "write_file", map[string]any{"path": ".easycode/sessions/x.json", "content": "{}"}); err == nil {
		t.Error("write_file into the state directory was allowed")
	}

	out, err := runTool(t, r, "search_files", map[string]any{"query": "assistant"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "sessions/abc.json") {
		t.Errorf("search surfaced the state directory:\n%s", out)
	}

	if _, err := runTool(t, r, "read_file", map[string]any{"path": "main.go"}); err != nil {
		t.Fatalf("reading a normal file broke: %v", err)
	}
}

// TestStateGuardIsNotAPrefixMatch keeps a project file that merely starts with
// the same characters readable.
func TestStateGuardIsNotAPrefixMatch(t *testing.T) {
	r, root := newTestRegistry(t, false, false)
	if err := os.WriteFile(filepath.Join(root, ".easycoderc"), []byte("not state"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runTool(t, r, "read_file", map[string]any{"path": ".easycoderc"}); err != nil {
		t.Fatalf(".easycoderc must stay readable: %v", err)
	}
}
