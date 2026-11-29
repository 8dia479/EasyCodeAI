// Package session lists, names, and restores the agent's saved tasks.
//
// The agent already writes a checkpoint per EASYCODE_SESSION into a
// deterministic path. This package adds the two things the TUI needs on top:
// a directory that follows the project, and a readable index (task text, when
// it ran, whether it finished) so /sessions is not a wall of hex filenames.
package session

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Record is the summary shown in the session list.
type Record struct {
	Key       string    `json:"key"`  // value for EASYCODE_SESSION
	Task      string    `json:"task"` // title: the newest user message
	Phase     string    `json:"phase"`
	Round     int       `json:"round"`
	UpdatedAt time.Time `json:"updated_at"`
	Path      string    `json:"path"`
	Size      int64     `json:"size"`
	// The rest describe the conversation, so /resume can show what the user is
	// about to continue: how much is in it, and when it was last touched.
	Workspace string    `json:"workspace,omitempty"`
	Messages  int       `json:"messages,omitempty"`
	ToolCalls int       `json:"tool_calls,omitempty"`
	LastReply string    `json:"last_reply,omitempty"`
	StartedAt time.Time `json:"started_at,omitempty"`
}

// Turn is one exchange as a person reads it: what they said, what the assistant
// answered. Tool calls are not part of it - a chat is a chat.
type Turn struct {
	User      string    `json:"user"`
	Assistant string    `json:"assistant,omitempty"`
	At        time.Time `json:"at,omitempty"`
}

// isDoneMarker reports the internal "<easycode-done>" end marker.
func isDoneMarker(s string) bool {
	return strings.Contains(s, "<easycode-done>")
}

// isProgramMessage catches the nudges older versions saved as if the user had
// typed them. They were never part of the conversation, so a chat view must
// not show them - including for files written before they were flagged.
func isProgramMessage(s string) bool {
	t := strings.TrimSpace(s)
	for _, prefix := range []string{
		"Continue the task. Use available tools",
		"[Context note: older conversation messages were compacted",
		"You modified project files but no successful check was recorded",
	} {
		if strings.HasPrefix(t, prefix) {
			return true
		}
	}
	return false
}

// cleanAnswer strips the internal end marker and surrounding blank lines so the
// transcript reads like an assistant's reply and nothing else.
func cleanAnswer(s string) string {
	s = strings.ReplaceAll(s, "<easycode-done>", "")
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, line := range lines {
		out = append(out, line)
	}
	s = strings.Join(out, "\n")
	s = strings.TrimSpace(s)
	return strings.ReplaceAll(s, "\r\n", "\n")
}

// Transcript returns the conversation of a saved session, oldest first: user
// messages and the assistant's answers, with nothing else.
func Transcript(path string) ([]Turn, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var env checkpointEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, err
	}
	var turns []Turn
	pending := -1 // index of the question still waiting for its answer
	for _, msg := range env.Messages {
		if msg.Internal || isProgramMessage(msg.Content) {
			continue
		}
		switch msg.Role {
		case "user":
			q := strings.TrimSpace(msg.Content)
			if q == "" {
				continue
			}
			turns = append(turns, Turn{User: q, At: env.UpdatedAt})
			pending = len(turns) - 1
		case "assistant":
			answer := cleanAnswer(msg.Content)
			if answer == "" {
				// A tool-call-only turn: the model is working, nothing to read.
				continue
			}
			if pending >= 0 && turns[pending].Assistant == "" {
				turns[pending].Assistant = answer
				pending = -1
				continue
			}
			// An answer that continues the previous one (the agent kept working
			// across rounds, then summarised): join it to that turn rather than
			// inventing a bubble with no question.
			if n := len(turns); n > 0 {
				if turns[n-1].Assistant != "" {
					turns[n-1].Assistant += "\n\n" + answer
					continue
				}
				if turns[n-1].User == "" {
					turns[n-1].Assistant = answer
					continue
				}
			}
			turns = append(turns, Turn{Assistant: answer, At: env.UpdatedAt})
		}
	}
	// A question that never got an answer last is not worth a bubble of its
	// own if nothing else is there; the caller still sees the chat.
	return turns, nil
}

// Preview is the last thing that was actually said in this conversation. A
// message whose answer never arrived would otherwise leave the row blank.
func (r Record) Preview() string {
	if r.LastReply != "" {
		return truncateLine(r.LastReply, 100)
	}
	return truncateLine(r.Task, 100)
}

// LastText is the most useful single line to show under a session name: the
// last thing the assistant said, falling back to the task.
func (r Record) LastText() string {
	if r.LastReply != "" {
		return truncateLine(r.LastReply, 100)
	}
	return truncateLine(r.Task, 100)
}

// LastTextOf is LastText for a bare string: first line, trimmed, elided.
func LastTextOf(s string) string { return truncateLine(s, 100) }

func truncateLine(s string, n int) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " ")
	s = strings.TrimSpace(s)
	if len([]rune(s)) <= n {
		return s
	}
	return string([]rune(s)[:n]) + "…"
}

// Finished reports whether the session ran to completion.
func (r Record) Finished() bool { return r.Phase == "completed" }

// FileName maps a session key to its checkpoint filename. This must match the
// agent's statePath() hashing, otherwise /resume would look in the wrong file.
func FileName(key string) string {
	key = strings.TrimSpace(key)
	if key == "" || key == "default" {
		return "checkpoint.json"
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:]) + ".json"
}

// KeyFromFile is the inverse used when listing: it cannot recover the original
// key, so callers should prefer the stored session field inside the JSON.
func KeyFromFile(name string) string {
	if name == "checkpoint.json" {
		return "default"
	}
	return strings.TrimSuffix(name, ".json")
}

// checkpointEnvelope mirrors only the fields needed for the index.
type checkpointEnvelope struct {
	Task      string    `json:"task"`
	Session   string    `json:"session"`
	Workspace string    `json:"workspace"`
	Phase     string    `json:"phase"`
	Round     int       `json:"round"`
	UpdatedAt time.Time `json:"updated_at"`
	Messages  []struct {
		Role       string `json:"role"`
		Content    string `json:"content"`
		ToolCallID string `json:"tool_call_id"`
		Internal   bool   `json:"internal"`
		ToolCalls  []struct {
			ID string `json:"id"`
		} `json:"tool_calls"`
	} `json:"messages"`
}

// List reads every checkpoint in dir and returns them newest first.
// Unreadable files are skipped rather than failing the whole listing.
func List(dir string) ([]Record, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var out []Record
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, e.Name())
		info, err := e.Info()
		if err != nil {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var env checkpointEnvelope
		if err := json.Unmarshal(data, &env); err != nil {
			continue
		}
		key := env.Session
		if key == "" {
			key = "default"
		}
		task := strings.TrimSpace(env.Task)
		if i := strings.IndexByte(task, '\n'); i >= 0 {
			task = task[:i]
		}
		if len(task) > 80 {
			task = task[:80] + "…"
		}
		rec := Record{
			Key:       key,
			Task:      task,
			Phase:     env.Phase,
			Round:     env.Round,
			UpdatedAt: env.UpdatedAt,
			Path:      path,
			Size:      info.Size(),
			Workspace: env.Workspace,
		}
		for _, msg := range env.Messages {
			if msg.Internal || isProgramMessage(msg.Content) {
				continue
			}
			switch msg.Role {
			case "system":
				continue
			case "user":
				rec.Messages++
			case "assistant":
				rec.Messages++
				rec.ToolCalls += len(msg.ToolCalls)
				rec.LastReply = cleanAnswer(msg.Content)
			case "tool":
				rec.Messages++
			}
		}
		out = append(out, rec)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out, nil
}

// activeFile records which session the project is currently continuing, so a
// restart opens the same conversation instead of a blank one.
const activeFile = "active-session"

// ActiveKey returns the session the project was last working in, or "" when
// there is none. A missing or unreadable marker is not an error: the caller
// simply starts the first session.
func ActiveKey(dir string) string {
	data, err := os.ReadFile(filepath.Join(dir, activeFile))
	if err != nil {
		return ""
	}
	key := strings.TrimSpace(string(data))
	if err := ValidateKey(key); err != nil {
		return ""
	}
	if _, err := os.Stat(filepath.Join(dir, FileName(key))); err != nil {
		// The marker points at a session that no longer exists.
		return ""
	}
	return key
}

// SetActiveKey remembers the session to reopen next time.
func SetActiveKey(dir, key string) error {
	if err := ValidateKey(key); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, activeFile), []byte(key+"\n"), 0o600)
}

// NewKey generates a timestamp-based session key that sorts naturally and is
// valid for the agent's --session validator (letters, digits, dot, dash).
func NewKey(t time.Time) string {
	return t.UTC().Format("20060102-150405")
}

// ValidateKey enforces the same rule as the agent's flag parser so the TUI
// never hands it a key that would be rejected later.
func ValidateKey(key string) error {
	if key == "" {
		return fmt.Errorf("session name is required")
	}
	if len(key) > 64 {
		return fmt.Errorf("session name must be at most 64 characters")
	}
	for _, ch := range key {
		ok := (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') ||
			(ch >= '0' && ch <= '9') || ch == '-' || ch == '_' || ch == '.'
		if !ok {
			return fmt.Errorf("session name may contain only letters, digits, dot, dash, and underscore")
		}
	}
	return nil
}
