// Package config holds the persisted user and project configuration:
// model catalog, effort level, permissions, and per-project settings.
//
// Layout on disk:
//
//	~/.easycode/config.json          global defaults
//	<project>/.easycode/config.json  project overrides
//
// Both files are optional. A missing or corrupt file falls back to defaults
// instead of failing, so a broken config never blocks the agent.
package config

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

// Effort is how much analysis the agent is asked to do.
type Effort string

const (
	EffortMinimal Effort = "minimal"
	EffortLow     Effort = "low"
	EffortMedium  Effort = "medium"
	EffortHigh    Effort = "high"
	EffortMaximum Effort = "maximum"
)

// EffortLevels is ordered from cheapest to most thorough.
var EffortLevels = []Effort{EffortMinimal, EffortLow, EffortMedium, EffortHigh, EffortMaximum}

// EffortDescription explains each level in the picker.
var EffortDescription = map[Effort]string{
	EffortMinimal: "최소한의 분석, 빠른 처리",
	EffortLow:     "간단한 분석",
	EffortMedium:  "균형 잡힌 분석",
	EffortHigh:    "깊이 있는 분석과 검증",
	EffortMaximum: "가능한 범위에서 최대한의 분석과 검증",
}

// EffortHint is injected into the system prompt so the setting is not cosmetic.
func EffortHint(e Effort) string {
	switch e {
	case EffortMinimal:
		return "Effort: MINIMAL. Prefer the smallest change that satisfies the request. Inspect only the files you must touch. Do not run optional verification beyond what is required to avoid breaking the build."
	case EffortLow:
		return "Effort: LOW. Keep the change focused. Read the directly affected files and run the project's standard check once."
	case EffortHigh:
		return "Effort: HIGH. Read surrounding code before editing, consider edge cases explicitly, and run the project's checks. Explain any risk you knowingly accepted."
	case EffortMaximum:
		return "Effort: MAXIMUM. Explore the project thoroughly, state a plan before acting, verify with the project's checks, and review your own diff for regressions before finishing."
	default:
		return "Effort: MEDIUM. Balance speed and thoroughness. Read what you need, make a correct change, and verify it once."
	}
}

// ValidEffort reports whether s names a known level.
func ValidEffort(s string) (Effort, bool) {
	for _, e := range EffortLevels {
		if strings.EqualFold(string(e), s) {
			return e, true
		}
	}
	return "", false
}

// Permissions controls what the agent may do.
//
// "Allowed" and "without asking" are separate questions. A tool can be allowed
// — the user turned the permission on — and still stop for a dialog on every
// call, which is tiring when the whole point of enabling it was to let the
// agent work. AskApproval keeps the dialog for people who want it, and
// /permissions ask off turns it off for good.
type Permissions struct {
	ReadFiles   bool `json:"read_files"`
	WriteFiles  bool `json:"write_files"`
	DeleteFiles bool `json:"delete_files"`
	RunShell    bool `json:"run_shell"`
	Network     bool `json:"network"`
	// AskApproval, when true, asks before a destructive or networked tool call
	// even though the permission is on.
	AskApproval bool `json:"ask_approval"`
	// ServePorts allows the web-server tools: opening a port and listing them.
	ServePorts bool `json:"serve_ports"`
}

// DefaultPermissions is deliberately conservative: reads are fine, everything
// that can destroy data or reach the network starts off.
func DefaultPermissions() Permissions {
	return Permissions{
		ReadFiles:   true,
		WriteFiles:  true,
		DeleteFiles: false,
		RunShell:    false,
		Network:     false,
		// Asking is the safe default for a new user; turning it off is one
		// command and is remembered.
		AskApproval: true,
		ServePorts:  true,
	}
}

// PermissionList returns the fixed order and human labels of the toggles.
func PermissionList() []struct {
	Key   string
	Label string
	Hint  string
} {
	return []struct {
		Key   string
		Label string
		Hint  string
	}{
		{"read_files", "파일 읽기", "프로젝트 파일을 읽습니다"},
		{"write_files", "파일 쓰기", "파일 생성 및 수정"},
		{"delete_files", "파일 삭제", "파일을 지웁니다 (되돌릴 수 없음)"},
		{"run_shell", "터미널 사용", "셸·터미널 명령 실행 (테스트, 빌드, npm 등)"},
		{"network", "외부 네트워크", "외부 API 호출"},
		{"serve_ports", "서버 포트 열기", "웹 앱 포트를 열고 사용 중인 포트를 확인"},
		{"ask_approval", "실행 전 확인", "도구를 쓸 때마다 『사용을 허락할까요?』를 묻습니다"},
	}
}

// Get returns the toggle for a key.
func (p Permissions) Get(key string) bool {
	switch key {
	case "read_files":
		return p.ReadFiles
	case "write_files":
		return p.WriteFiles
	case "delete_files":
		return p.DeleteFiles
	case "run_shell":
		return p.RunShell
	case "network":
		return p.Network
	case "serve_ports":
		return p.ServePorts
	case "ask_approval":
		return p.AskApproval
	}
	return false
}

// Set flips the toggle for a key.
func (p *Permissions) Set(key string, v bool) {
	switch key {
	case "read_files":
		p.ReadFiles = v
	case "write_files":
		p.WriteFiles = v
	case "delete_files":
		p.DeleteFiles = v
	case "run_shell":
		p.RunShell = v
	case "network":
		p.Network = v
	case "serve_ports":
		p.ServePorts = v
	case "ask_approval":
		p.AskApproval = v
	}
}

// Settings is what gets written to config.json. Every field is optional so a
// partial file is a valid override.
type Settings struct {
	Model       string      `json:"model,omitempty"`
	Effort      Effort      `json:"effort,omitempty"`
	Permissions Permissions `json:"permissions,omitempty"`
	// Models is the active catalog. Populated from the API at runtime; the
	// file only carries it when someone pins a list by hand.
	Models []Model `json:"models,omitempty"`
	// ModelsFromAPI records that the current list came from the endpoint, so
	// the UI never presents a built-in seed as if it were the real catalog.
	ModelsFromAPI bool `json:"models_from_api,omitempty"`
	// ModelsFetchedAt is when that happened.
	ModelsFetchedAt time.Time `json:"models_fetched_at,omitempty"`
	// ModelsSkipped counts ids the endpoint returned that cannot chat.
	ModelsSkipped int `json:"models_skipped,omitempty"`
	// Timeouts is the per-phase waiting policy. See timeouts.go: a first token
	// may legitimately take minutes, and that must not be confused with a dead
	// connection.
	Timeouts Timeouts `json:"timeouts,omitempty"`
	// ServeHost is the address the web-server tools bind to. 0.0.0.0 is the
	// only useful default on a phone: the preview comes from another machine.
	ServeHost string `json:"serve_host,omitempty"`
	// ServeBase is the first port the agent is told to prefer. Empty means the
	// tool picks one from the static-server range.
	ServeBase int `json:"serve_base,omitempty"`
}

// TimeoutsOrDefault returns the effective policy (never zero values).
func (s Settings) TimeoutsOrDefault() Timeouts { return s.Timeouts.withDefaults() }

// Merge overlays s on top of base, treating empty fields as "unset".
func (s Settings) Merge(base Settings) Settings {
	out := base
	if s.Model != "" {
		out.Model = s.Model
	}
	if s.Effort != "" {
		out.Effort = s.Effort
	}
	out.Permissions = mergePermissions(s.Permissions, out.Permissions)
	if len(s.Models) > 0 {
		out.Models = s.Models
		out.ModelsFromAPI = s.ModelsFromAPI
		out.ModelsFetchedAt = s.ModelsFetchedAt
		out.ModelsSkipped = s.ModelsSkipped
	}
	// Zero means "not configured here", not "zero seconds": layer the fields
	// that the more specific scope actually set. Task keeps an explicit 0 as a
	// meaningful "no limit" only when the scope said something at all.
	if s.Timeouts != (Timeouts{}) {
		out.Timeouts = mergeTimeouts(s.Timeouts, out.Timeouts)
	}
	if s.ServeHost != "" {
		out.ServeHost = s.ServeHost
	}
	if s.ServeBase > 0 {
		out.ServeBase = s.ServeBase
	}
	return out
}

// mergePermissions layers a more specific scope on a broader one. Every grant
// is a plain bool, so the merge cannot tell "off on purpose" from "not written
// here". Files are read as a whole in one scope each, so the specific scope
// wins as soon as it mentions permissions at all; ReadFiles being false is the
// signal that this scope said nothing (it is true by default and nobody turns
// reading off in practice, while a hand-written file that omits the block
// would otherwise reset ask_approval and serve_ports to false).
func mergePermissions(over, base Permissions) Permissions {
	if over == (Permissions{}) {
		return base
	}
	return over
}

// mergeTimeouts overlays the non-zero fields of over on base.
func mergeTimeouts(over, base Timeouts) Timeouts {
	out := base
	if over.Connect > 0 {
		out.Connect = over.Connect
	}
	if over.FirstToken > 0 {
		out.FirstToken = over.FirstToken
	}
	if over.StreamIdle > 0 {
		out.StreamIdle = over.StreamIdle
	}
	if over.Task > 0 {
		out.Task = over.Task
	}
	if over.ModelList > 0 {
		out.ModelList = over.ModelList
	}
	return out
}

// Store reads and writes the two config files.
type Store struct {
	GlobalPath  string
	ProjectPath string
}

// NewStore resolves the default locations.
func NewStore(projectRoot string) *Store {
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return &Store{
		GlobalPath:  filepath.Join(home, ".easycode", "config.json"),
		ProjectPath: filepath.Join(projectRoot, ".easycode", "config.json"),
	}
}

func readSettings(path string) (Settings, error) {
	var s Settings
	data, err := os.ReadFile(path)
	if err != nil {
		return s, err
	}
	if len(data) == 0 {
		return s, nil
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, fmt.Errorf("%s: %w", path, err)
	}
	applyPermissionDefaults(data, &s)
	return s, nil
}

// applyPermissionDefaults fills in toggles a config file predates.
//
// Every permission is a plain bool in JSON, so a file written before
// ask_approval or serve_ports existed cannot express them and they decode as
// false. Reading that as "the user turned asking off" would silently give every
// existing config the least safe possible meaning; a missing key means "not
// configured here" and takes the default.
func applyPermissionDefaults(data []byte, s *Settings) {
	var raw struct {
		Permissions map[string]json.RawMessage `json:"permissions"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return
	}
	block := raw.Permissions
	if len(block) == 0 {
		// No permissions block at all: the scope says nothing, and Merge keeps
		// the inherited value.
		return
	}
	if _, ok := block["ask_approval"]; !ok {
		s.Permissions.AskApproval = true
	}
	if _, ok := block["serve_ports"]; !ok {
		s.Permissions.ServePorts = true
	}
}

// Load returns the effective settings (global overlaid by project) plus any
// warnings about files that could not be read.
func (st *Store) Load() (Settings, []string) {
	var warnings []string
	effective := Settings{
		Effort:      EffortMedium,
		Permissions: DefaultPermissions(),
		Models:      DefaultModels(),
	}
	if g, err := readSettings(st.GlobalPath); err == nil {
		effective = g.Merge(effective)
	} else if !errors.Is(err, os.ErrNotExist) {
		warnings = append(warnings, "global config unreadable, using defaults: "+err.Error())
	}
	if p, err := readSettings(st.ProjectPath); err == nil {
		effective = p.Merge(effective)
	} else if !errors.Is(err, os.ErrNotExist) {
		warnings = append(warnings, "project config unreadable, using defaults: "+err.Error())
	}
	if effective.Effort == "" {
		effective.Effort = EffortMedium
	}
	if len(effective.Models) == 0 {
		effective.Models = DefaultModels()
	}
	return effective, warnings
}

// LoadRaw reads one scope without merging, for the settings screen.
func (st *Store) LoadRaw(project bool) Settings {
	path := st.GlobalPath
	if project {
		path = st.ProjectPath
	}
	s, err := readSettings(path)
	if err != nil {
		return Settings{}
	}
	return s
}

// Save writes settings to one scope, creating the directory if needed.
func (st *Store) Save(s Settings, project bool) error {
	path := st.GlobalPath
	if project {
		path = st.ProjectPath
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ResetProject deletes the project config so defaults apply again.
func (st *Store) ResetProject() error {
	err := os.Remove(st.ProjectPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// SortModels orders the catalog by provider then display name, so the picker
// does not depend on the order somebody typed into JSON.
func SortModels(models []Model) []Model {
	out := append([]Model(nil), models...)
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Provider != out[j].Provider {
			return out[i].Provider < out[j].Provider
		}
		return out[i].Name < out[j].Name
	})
	return out
}
