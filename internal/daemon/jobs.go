// Package daemon runs EasyCodeAI as a server: tasks execute here, on the
// machine that owns the tools, and any number of thin clients attach to watch.
//
// The reason is not convenience. An agent turn is minutes of model time, and a
// terminal that dies halfway used to kill the turn with it. Here the work lives
// in this process, independent of every connection to it.
package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Event is one line of observable progress in a job.
type Event struct {
	Seq   int       `json:"seq"`
	At    time.Time `json:"at"`
	Kind  string    `json:"kind"` // output | done | error | tool
	Text  string    `json:"text,omitempty"`
	Error string    `json:"error,omitempty"`
}

// Job is one agent turn. It is deliberately persisted: a job whose server
// crashed is still mentioned to the user rather than silently forgotten.
type Job struct {
	ID      string `json:"id"`
	Prompt  string `json:"prompt"`
	Resume  bool   `json:"resume"`
	Project string `json:"project"`
	Model   string `json:"model"`
	// Owner is who started the turn. It is recorded, never enforced: a running
	// job belongs to the machine, not to the account. Deleting the user who
	// asked must not silently kill an hour of work.
	Owner   string    `json:"owner,omitempty"`
	Started time.Time `json:"started"`
	Ended   time.Time `json:"ended,omitempty"`
	Phase   string    `json:"phase"` // running | done | error | cancelled
	Err     string    `json:"error,omitempty"`
	Answer  string    `json:"answer,omitempty"`
	// Clean is Answer without terminal escape sequences, for the web client.
	Clean  string             `json:"clean,omitempty"`
	Seq    int                `json:"seq"`
	Events []Event            `json:"-"`
	Cancel context.CancelFunc `json:"-"`
}

// Answer is what the client sees: the final text the model produced, without
// the tool chatter.
func (j *Job) answerText() string {
	var b strings.Builder
	for _, e := range j.Events {
		if e.Kind == "answer" {
			b.WriteString(e.Text)
		}
	}
	return b.String()
}

// jobStore keeps jobs in memory and mirrors finished ones to disk so a restart
// can report what happened instead of losing the turn.
type jobStore struct {
	mu    sync.Mutex
	jobs  map[string]*Job
	order []string
	dir   string
}

func newJobStore(dir string) *jobStore {
	return &jobStore{jobs: map[string]*Job{}, dir: dir}
}

func newID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

func (s *jobStore) create(prompt string, resume bool, project, model string) *Job {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := &Job{
		ID:      newID(),
		Prompt:  prompt,
		Resume:  resume,
		Project: project,
		Model:   model,
		Started: time.Now(),
		Phase:   "running",
	}
	s.jobs[j.ID] = j
	s.order = append(s.order, j.ID)
	return j
}

// append records an event. The answer text accumulates separately so a client
// can read the reply without replaying every tool line.
func (s *jobStore) append(j *Job, kind, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j.Seq++
	j.Events = append(j.Events, Event{Seq: j.Seq, At: time.Now(), Kind: kind, Text: stripANSI(text)})
	if kind == "answer" || kind == "output" {
		j.Answer += text
	}
	// Clients get a copy without terminal control sequences: the round header
	// is written for a TTY, and a browser showing ESC[36m is just noise.
	if kind == "output" {
		j.Clean += stripANSI(text)
	}
	if len(j.Events) > 4000 {
		// Keep the tail; a client that reconnects late needs the recent past,
		// and unbounded buffering is how a daemon dies of its own verbosity.
		j.Events = append([]Event{}, j.Events[len(j.Events)-3000:]...)
	}
}

func (s *jobStore) finish(j *Job, phase string, err error) {
	s.mu.Lock()
	j.Phase = phase
	j.Ended = time.Now()
	if err != nil {
		j.Err = err.Error()
	}
	j.Cancel = nil
	s.mu.Unlock()
	s.persist(j)
}

func (s *jobStore) get(id string) (*Job, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, ok := s.jobs[id]
	return j, ok
}

// snapshot copies events so a slow or dead client cannot hold the lock.
func (s *jobStore) snapshot(j *Job, after int) (Job, []Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *j
	cp.Events = nil
	var events []Event
	for _, e := range j.Events {
		if e.Seq > after {
			events = append(events, e)
		}
	}
	return cp, events
}

func (s *jobStore) persist(j *Job) {
	if s.dir == "" {
		return
	}
	s.mu.Lock()
	cp := *j
	cp.Events = append([]Event{}, j.Events...)
	s.mu.Unlock()
	if len(cp.Events) > 200 {
		cp.Events = cp.Events[len(cp.Events)-200:]
	}
	data, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return
	}
	tmp := filepath.Join(s.dir, cp.ID+".json.tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return
	}
	os.Rename(tmp, filepath.Join(s.dir, cp.ID+".json"))
}

// loadRestored reads jobs left by a previous process. A job still marked
// running did not survive: the machine went away mid-turn, and the user is told
// exactly that instead of finding a spinner forever.
func (s *jobStore) loadRestored(limit int) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	var loaded []*Job
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(s.dir, e.Name()))
		if err != nil {
			continue
		}
		var j Job
		if json.Unmarshal(data, &j) != nil || j.ID == "" {
			continue
		}
		if j.Phase == "running" {
			j.Phase = "error"
			j.Err = "서버가 이 작업 도중에 종료되었습니다. 다시 보내면 이어서 진행합니다."
		}
		loaded = append(loaded, &j)
	}
	// Newest first, capped: history is for context, not an archive.
	for i := 0; i < len(loaded); i++ {
		for k := i + 1; k < len(loaded); k++ {
			if loaded[k].Started.After(loaded[i].Started) {
				loaded[i], loaded[k] = loaded[k], loaded[i]
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range loaded {
		if len(s.order) >= limit {
			break
		}
		if _, exists := s.jobs[j.ID]; exists {
			continue
		}
		s.jobs[j.ID] = j
		s.order = append(s.order, j.ID)
	}
}

// stripANSI removes CSI colour/control sequences. The agent writes its round
// markers for a terminal; a chat page shows the text, not the control codes.
func stripANSI(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == 0x1b && i+1 < len(s) && s[i+1] == '[' {
			i += 2
			for i < len(s) && (s[i] < '@' || s[i] > '~') {
				i++
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
