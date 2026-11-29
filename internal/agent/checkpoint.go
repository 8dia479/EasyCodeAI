package agent

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/nim"
)

const checkpointVersion = 2
const maxCheckpointSize = 64 << 20

type Checkpoint struct {
	Version      int           `json:"version"`
	Task         string        `json:"task"`
	Session      string        `json:"session,omitempty"`
	Workspace    string        `json:"workspace"`
	Phase        string        `json:"phase"`
	Round        int           `json:"round"`
	Modified     bool          `json:"modified"`
	Verification string        `json:"verification"`
	UpdatedAt    time.Time     `json:"updated_at"`
	History      []string      `json:"history"`
	Messages     []nim.Message `json:"messages,omitempty"`
}

// stateDirOverride is set per agent so a project switch moves the checkpoint
// with it. The environment variable stays the fallback for CLI use, where the
// process only ever serves one project.
var agentStateDir struct {
	sync.RWMutex
	dir string
}

// SetStateDir pins where this agent keeps checkpoints. Empty means "use the
// environment, as before".
func SetStateDir(dir string) {
	agentStateDir.Lock()
	agentStateDir.dir = dir
	agentStateDir.Unlock()
}

func agentStateDirValue() string {
	agentStateDir.RLock()
	dir := agentStateDir.dir
	agentStateDir.RUnlock()
	return dir
}

func statePath() string {
	// Precedence: what this agent was told (project switches) → the process
	// environment (CLI, and the TUI's per-task session switch) → the home
	// directory. Getting this order wrong meant a task started from the TUI
	// wrote its checkpoint somewhere the agent never read back when resuming.
	dir := agentStateDirValue()
	if dir == "" {
		dir = os.Getenv("EASYCODE_STATE_DIR")
	}
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			dir = ".easycode"
		} else {
			dir = filepath.Join(home, ".easycode")
		}
	}
	session := strings.TrimSpace(os.Getenv("EASYCODE_SESSION"))
	if session == "" || session == "default" {
		return filepath.Join(dir, "checkpoint.json")
	}
	sum := sha256.Sum256([]byte(session))
	return filepath.Join(dir, "sessions", hex.EncodeToString(sum[:])+".json")
}

func saveCheckpoint(cp Checkpoint) error {
	path := statePath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create checkpoint directory: %w", err)
	}
	cp.Version = checkpointVersion
	if len(cp.History) > 1000 {
		cp.History = append([]string(nil), cp.History[len(cp.History)-1000:]...)
	}
	cp.UpdatedAt = time.Now().UTC()
	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return fmt.Errorf("encode checkpoint: %w", err)
	}
	if len(data) > maxCheckpointSize {
		return fmt.Errorf("checkpoint exceeds the %d MiB safety limit", maxCheckpointSize>>20)
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".checkpoint-*.tmp")
	if err != nil {
		return fmt.Errorf("create checkpoint temp file: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return fmt.Errorf("write checkpoint: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync checkpoint: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close checkpoint: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace checkpoint: %w", err)
	}
	return nil
}

func loadCheckpoint() (Checkpoint, error) {
	var cp Checkpoint
	path := statePath()
	info, err := os.Stat(path)
	if err != nil {
		return cp, err
	}
	if !info.Mode().IsRegular() {
		return cp, fmt.Errorf("checkpoint is not a regular file")
	}
	if info.Size() > maxCheckpointSize {
		return cp, fmt.Errorf("checkpoint exceeds the %d MiB safety limit", maxCheckpointSize>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return cp, err
	}
	if err := json.Unmarshal(data, &cp); err != nil {
		return cp, fmt.Errorf("decode checkpoint: %w", err)
	}
	if cp.Version == 1 {
		for _, item := range cp.History {
			if strings.Contains(item, "tool write_file:") {
				cp.Modified = true
				cp.Verification = "not-run"
				break
			}
		}
		cp.Version = checkpointVersion
	}
	if cp.Version != checkpointVersion {
		return cp, fmt.Errorf("unsupported checkpoint version %d (expected %d)", cp.Version, checkpointVersion)
	}
	if cp.Task == "" || len(cp.Messages) == 0 {
		return cp, fmt.Errorf("checkpoint does not contain a resumable conversation")
	}
	return cp, nil
}

// archiveCheckpoint moves the current session file aside under a timestamped
// name so a new task can start without losing the old one.
func archiveCheckpoint(cp Checkpoint) error {
	path := statePath()
	dir := filepath.Dir(path)
	base := strings.TrimSuffix(filepath.Base(path), ".json")
	stamp := cp.UpdatedAt
	if stamp.IsZero() {
		stamp = time.Now()
	}
	name := fmt.Sprintf("%s-archived-%s.json", base, stamp.UTC().Format("20060102-150405"))
	target := filepath.Join(dir, name)
	for i := 1; ; i++ {
		if _, err := os.Stat(target); os.IsNotExist(err) {
			break
		}
		target = filepath.Join(dir, fmt.Sprintf("%s-archived-%s-%d.json", base,
			stamp.UTC().Format("20060102-150405"), i))
	}
	if err := os.Rename(path, target); err != nil {
		return err
	}
	// Mark the archived copy so /sessions shows it as abandoned rather than
	// as something that is actively running.
	cp.Phase = "archived"
	cp.Session = name
	targetData, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return nil
	}
	return os.WriteFile(target, targetData, 0o600)
}
