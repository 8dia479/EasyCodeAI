package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCreateAndInspect(t *testing.T) {
	parent := t.TempDir()
	root, err := Create(parent, "demo")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, ".easycode")); err != nil {
		t.Fatal(".easycode must be created")
	}
	info := Inspect(root)
	if !info.Exists || info.Name != "demo" {
		t.Fatalf("info = %+v", info)
	}
}

func TestCreateRefusesExistingAndInvalidNames(t *testing.T) {
	parent := t.TempDir()
	if _, err := Create(parent, "dup"); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(parent, "dup"); err == nil {
		t.Fatal("existing directory must be refused")
	}
	for _, bad := range []string{"", "  ", "a/b", `a\b`, "a:b"} {
		if _, err := Create(parent, bad); err == nil {
			t.Fatalf("name %q should be rejected", bad)
		}
	}
}

func TestInspectDetectsLanguagesAndManifests(t *testing.T) {
	root := t.TempDir()
	files := map[string]string{
		"go.mod":            "module x\n",
		"main.go":           "package main\n",
		"app.py":            "print(1)\n",
		"package.json":      "{}\n",
		"src/index.ts":      "export {}\n",
		"node_modules/x.js": "// ignored\n",
	}
	for name, body := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	info := Inspect(root)
	joined := strings.Join(info.Languages, ",")
	for _, want := range []string{"Go", "Python", "TypeScript"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing language %s in %v", want, info.Languages)
		}
	}
	// node_modules must be skipped entirely.
	if strings.Contains(joined, "JavaScript") {
		t.Fatalf("dependency directory was scanned: %v", info.Languages)
	}
	mans := strings.Join(info.Manifests, ",")
	if !strings.Contains(mans, "Go modules") || !strings.Contains(mans, "npm") {
		t.Fatalf("manifests = %v", info.Manifests)
	}
}

func TestGitBranchVariants(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	head := filepath.Join(root, ".git", "HEAD")

	if err := os.WriteFile(head, []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := GitBranch(root); got != "main" {
		t.Fatalf("branch = %q", got)
	}

	// A detached HEAD stores a raw commit id.
	if err := os.WriteFile(head, []byte("0123456789abcdef\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := GitBranch(root); got != "0123456" {
		t.Fatalf("detached branch = %q", got)
	}

	// No repository must not error or return garbage.
	if got := GitBranch(t.TempDir()); got != "" {
		t.Fatalf("non-repo branch = %q", got)
	}
}

func TestRegistryLifecycle(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	reg := NewRegistry()

	if entries, err := reg.List(); err != nil || len(entries) != 0 {
		t.Fatalf("empty registry: %v %v", entries, err)
	}

	a := t.TempDir()
	b := t.TempDir()
	if err := reg.Touch(a, "alpha"); err != nil {
		t.Fatal(err)
	}
	if err := reg.Touch(b, "beta"); err != nil {
		t.Fatal(err)
	}
	entries, err := reg.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 {
		t.Fatalf("entries = %d", len(entries))
	}
	// Most recently opened first.
	if entries[0].Name != "beta" {
		t.Fatalf("order = %v", entries)
	}

	// Touching again must not duplicate.
	if err := reg.Touch(a, "alpha"); err != nil {
		t.Fatal(err)
	}
	entries, _ = reg.List()
	if len(entries) != 2 {
		t.Fatalf("duplicate created: %d", len(entries))
	}

	// Removing only drops the registry entry, never the directory.
	if err := reg.Remove(a); err != nil {
		t.Fatal(err)
	}
	entries, _ = reg.List()
	if len(entries) != 1 {
		t.Fatalf("after remove: %d", len(entries))
	}
	if _, err := os.Stat(a); err != nil {
		t.Fatal("removing from the registry must not delete the directory")
	}
}

func TestCorruptRegistryDoesNotBrick(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".easycode", "projects.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	reg := NewRegistry()
	if _, err := reg.List(); err == nil {
		t.Fatal("a corrupt registry should be reported")
	}
	// Touch must recover by rebuilding the file.
	if err := reg.Touch(t.TempDir(), "recovered"); err != nil {
		t.Fatalf("touch over corrupt registry: %v", err)
	}
	entries, err := reg.List()
	if err != nil || len(entries) != 1 {
		t.Fatalf("recovered entries = %v %v", entries, err)
	}
}

func TestSessionsDirMatchesAgentLayout(t *testing.T) {
	root := t.TempDir()
	state, err := SessionsDir(root, true)
	if err != nil {
		t.Fatal(err)
	}
	// The agent appends "sessions" to EASYCODE_STATE_DIR itself, so the state
	// root must not already end in /sessions.
	if filepath.Base(state) == "sessions" {
		t.Fatalf("state dir must not double the sessions segment: %s", state)
	}
	store, err := SessionsStoreDir(root, true)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(state, "sessions"); store != want {
		t.Fatalf("store dir = %s, want %s", store, want)
	}
}
