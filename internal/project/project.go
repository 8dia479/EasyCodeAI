// Package project manages the notion of a "project": a directory with an
// .easycode/ folder holding its settings and its own session history.
//
// Projects are tracked in a small registry (~/.easycode/projects.json) so that
// switching between them is a first-class operation rather than "cd somewhere".
package project

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Entry is one known project.
type Entry struct {
	Root        string    `json:"root"`
	Name        string    `json:"name"`
	LastOpened  time.Time `json:"last_opened"`
	Description string    `json:"description,omitempty"`
}

// Info is a snapshot of a project used by the TUI header and the /project
// screen.
type Info struct {
	Entry
	Exists     bool
	GitBranch  string
	Languages  []string
	Manifests  []string
	FileCount  int
	HasConfig  bool
	SessionCnt int
}

const dirName = ".easycode"

// DataDir returns <root>/.easycode, creating it if create is true.
func DataDir(root string, create bool) (string, error) {
	dir := filepath.Join(root, dirName)
	if create {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// SessionsDir is where per-project session checkpoints live.
//
// It is also the agent's EASYCODE_STATE_DIR, and the agent appends "sessions"
// to that value for named sessions. Returning "<data>/sessions" here therefore
// produced "<data>/sessions/sessions"; the correct state root is <data>.
func SessionsDir(root string, create bool) (string, error) {
	return DataDir(root, create)
}

// SessionsStoreDir is the directory the agent actually writes named session
// files into (state dir + "sessions").
func SessionsStoreDir(root string, create bool) (string, error) {
	base, err := DataDir(root, create)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(base, "sessions")
	if create {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// Registry is the list of known projects.
type Registry struct {
	path string
}

// NewRegistry resolves ~/.easycode/projects.json.
func NewRegistry() *Registry {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return &Registry{path: filepath.Join(home, dirName, "projects.json")}
}

// Path exposes the registry file location for display.
func (r *Registry) Path() string { return r.path }

// List returns every known project, most recently opened first.
func (r *Registry) List() ([]Entry, error) {
	data, err := os.ReadFile(r.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var entries []Entry
	if len(data) == 0 {
		return nil, nil
	}
	if err := json.Unmarshal(data, &entries); err != nil {
		// A corrupt registry must not brick the TUI.
		return nil, fmt.Errorf("projects.json unreadable: %w", err)
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return entries[i].LastOpened.After(entries[j].LastOpened)
	})
	return entries, nil
}

func (r *Registry) save(entries []Entry) error {
	if err := os.MkdirAll(filepath.Dir(r.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := r.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, r.path)
}

// Touch records that a project was opened, adding it if new.
func (r *Registry) Touch(root, name string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	entries, err := r.List()
	if err != nil {
		entries = nil // tolerate a corrupt registry: rebuild from scratch
	}
	found := false
	for i := range entries {
		if entries[i].Root == abs {
			entries[i].LastOpened = time.Now()
			if name != "" {
				entries[i].Name = name
			}
			found = true
			break
		}
	}
	if !found {
		if name == "" {
			name = filepath.Base(abs)
		}
		entries = append(entries, Entry{Root: abs, Name: name, LastOpened: time.Now()})
	}
	return r.save(entries)
}

// Remove drops a project from the registry. The directory itself is untouched.
func (r *Registry) Remove(root string) error {
	entries, err := r.List()
	if err != nil {
		return err
	}
	out := entries[:0]
	for _, e := range entries {
		if e.Root != root {
			out = append(out, e)
		}
	}
	return r.save(out)
}

// languageByExt maps extensions to display languages for the project summary.
var languageByExt = map[string]string{
	".go": "Go", ".rs": "Rust", ".py": "Python", ".js": "JavaScript",
	".mjs": "JavaScript", ".cjs": "JavaScript", ".jsx": "JavaScript",
	".ts": "TypeScript", ".tsx": "TypeScript", ".java": "Java",
	".kt": "Kotlin", ".rb": "Ruby", ".php": "PHP", ".cs": "C#",
	".c": "C", ".h": "C", ".cc": "C++", ".cpp": "C++", ".hpp": "C++",
	".swift": "Swift", ".dart": "Dart", ".sh": "Shell",
}

var manifestNames = map[string]string{
	"go.mod": "Go modules", "Cargo.toml": "Cargo", "package.json": "npm",
	"pyproject.toml": "Python project", "requirements.txt": "pip",
	"pom.xml": "Maven", "build.gradle": "Gradle", "Gemfile": "Bundler",
	"composer.json": "Composer", "CMakeLists.txt": "CMake", "Makefile": "Make",
	"pubspec.yaml": "Pub",
}

var skipDirs = map[string]bool{
	".git": true, "node_modules": true, ".easycode": true, "dist": true,
	"build": true, "vendor": true, "__pycache__": true, ".venv": true,
	"venv": true, "target": true,
}

// Inspect walks the project (bounded) and reports language and manifest
// detection plus the current git branch.
func Inspect(root string) Info {
	info := Info{Entry: Entry{Root: root, Name: filepath.Base(root)}}
	if st, err := os.Stat(root); err != nil || !st.IsDir() {
		return info
	}
	info.Exists = true

	langs := map[string]bool{}
	manifests := map[string]bool{}
	visited := 0

	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if path != root && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		visited++
		if visited > 4000 {
			return filepath.SkipAll
		}
		info.FileCount++
		if label, ok := manifestNames[d.Name()]; ok {
			manifests[label] = true
		}
		if lang, ok := languageByExt[strings.ToLower(filepath.Ext(d.Name()))]; ok {
			langs[lang] = true
		}
		return nil
	})

	for l := range langs {
		info.Languages = append(info.Languages, l)
	}
	sort.Strings(info.Languages)
	for m := range manifests {
		info.Manifests = append(info.Manifests, m)
	}
	sort.Strings(info.Manifests)

	if _, err := os.Stat(filepath.Join(root, dirName, "config.json")); err == nil {
		info.HasConfig = true
	}
	if entries, err := os.ReadDir(filepath.Join(root, dirName, "sessions")); err == nil {
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
				info.SessionCnt++
			}
		}
	}
	info.GitBranch = GitBranch(root)
	return info
}

// GitBranch reads .git/HEAD directly. Calling `git` for a header string would
// cost a process spawn on every render, which is noticeable on a phone.
func GitBranch(root string) string {
	head := filepath.Join(root, ".git", "HEAD")
	data, err := os.ReadFile(head)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(data))
	if strings.HasPrefix(line, "ref: refs/heads/") {
		return strings.TrimPrefix(line, "ref: refs/heads/")
	}
	if len(line) >= 7 {
		return line[:7]
	}
	return ""
}

// Create makes a new project directory with the .easycode layout.
func Create(parent, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("project name is required")
	}
	if strings.ContainsAny(name, `/\:*?"<>|`) {
		return "", fmt.Errorf("project name contains an invalid character: %s", name)
	}
	root, err := filepath.Abs(filepath.Join(parent, name))
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(root); err == nil {
		return "", fmt.Errorf("directory already exists: %s", root)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	if _, err := DataDir(root, true); err != nil {
		return "", err
	}
	return root, nil
}
