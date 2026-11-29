package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/agent"
	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/nim"
	"github.com/8dia479/EasyCodeAI/internal/project"
	"github.com/8dia479/EasyCodeAI/internal/workspace"
)

// Options describes one daemon.
type Options struct {
	Addr    string // e.g. 0.0.0.0:8787
	Root    string // default project
	Model   string
	BaseURL string
	APIKey  string
	Effort  config.Effort
	// StateDir holds accounts and job history. Defaults to ~/.easycode/daemon,
	// never the project: signing in must not depend on which folder is open.
	StateDir string
}

// Server owns the projects and the jobs. A job is a goroutine in this process
// with a context of its own: closing the connection that asked for it changes
// nothing, which is the entire point.
type Server struct {
	opts     Options
	projects *project.Registry
	store    *jobStore
	accounts *accountStore
	settings config.Settings

	mu   sync.Mutex
	busy map[string]bool // project root -> a task is running
}

// DefaultStateDir is where accounts and job history live when the caller does
// not choose. It must NOT be derived from the project: accounts belong to the
// daemon, and a stale --workspace would create a second administrator list
// somewhere else on disk.
func DefaultStateDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".easycode", "daemon")
	}
	return filepath.Join(home, ".easycode", "daemon")
}

// New prepares a server. It does not listen.
func New(opts Options) *Server {
	if opts.StateDir == "" {
		opts.StateDir = DefaultStateDir()
	}
	settings, _ := config.NewStore(opts.Root).Load()
	s := &Server{
		opts:     opts,
		projects: project.NewRegistry(),
		store:    newJobStore(opts.StateDir),
		accounts: newAccountStore(opts.StateDir),
		settings: settings,
		busy:     map[string]bool{},
	}
	if err := s.accounts.load(); err != nil {
		// A broken accounts file must not silently become "no accounts", which
		// would hand administrator to whoever registers next.
		fmt.Fprintf(os.Stderr, "accounts: %v — refusing to start\n", err)
		panic(err)
	}
	s.store.loadRestored(40)
	return s
}

// Handler returns the HTTP surface. Kept separate from Listen so tests can use
// httptest without a socket.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", s.handleHealth)
	mux.HandleFunc("/api/auth/setup", s.handleSetup)
	mux.HandleFunc("/api/auth/register", s.handleRegister)
	mux.HandleFunc("/api/auth/login", s.handleLogin)
	mux.HandleFunc("/api/auth/logout", s.handleLogout)
	mux.HandleFunc("/api/auth/session", s.handleSession)
	mux.HandleFunc("/api/auth/password", s.handlePassword)
	mux.HandleFunc("/api/users", s.handleUsers)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/jobs", s.handleJobs)
	mux.HandleFunc("/api/jobs/", s.handleJob)
	mux.HandleFunc("/api/projects", s.handleProjects)
	mux.HandleFunc("/api/sandboxes", s.handleSandboxes)
	mux.HandleFunc("/api/sandboxes/connect", s.handleSandboxConnect)
	mux.HandleFunc("/api/sandboxes/active", s.handleSandboxActive)
	mux.HandleFunc("/api/sandboxes/discover", s.handleSandboxDiscover)
	mux.HandleFunc("/api/sandboxes/run", s.handleSandboxRun)
	mux.HandleFunc("/api/mcp", s.handleMCP)
	mux.HandleFunc("/api/models", s.handleModels)
	mux.HandleFunc("/api/settings", s.handleSettings)
	mux.HandleFunc("/api/permissions", s.handlePermissions)
	mux.HandleFunc("/api/timeouts", s.handleTimeouts)
	mux.HandleFunc("/api/config", s.handleConfig)
	mux.HandleFunc("/api/ports", s.handlePorts)
	mux.HandleFunc("/api/undo", s.handleUndo)
	mux.HandleFunc("/api/init", s.handleInit)
	mux.HandleFunc("/api/connect", s.handleConnect)
	mux.HandleFunc("/api/skills", s.handleSkills)
	mux.HandleFunc("/api/file", s.handleFile)
	mux.HandleFunc("/", s.handleIndex)
	return s.withAuth(mux)
}

// TLSOptions configures the HTTPS side of a daemon.
type TLSOptions struct {
	Cert string
	Key  string
	// Port serves HTTPS on its own socket while plain HTTP keeps working, which
	// is what a phone needs: the LAN uses http, the public domain needs TLS.
	Port string
}

// Listen serves until ctx ends. The agent's own turns are not tied to it: a
// shutdown stops accepting requests, and the jobs decide for themselves.
func (s *Server) Listen(ctx context.Context, out io.Writer) error {
	ln, err := net.Listen("tcp", s.opts.Addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 15 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	if out != nil {
		host, port, _ := net.SplitHostPort(ln.Addr().String())
		if host == "0.0.0.0" || host == "::" {
			host = localIP()
		}
		fmt.Fprintf(out, "easycode daemon listening on http://%s:%s\n", host, port)
		fmt.Fprintf(out, "project: %s\n", s.opts.Root)
		if s.accounts.SetupRequired() {
			fmt.Fprintf(out, "no account yet: the first person to open the page becomes the administrator\n")
		} else {
			fmt.Fprintf(out, "accounts enabled: sign in at http://%s:%s/ (new accounts need administrator approval)\n", host, port)
		}
	}
	err = srv.Serve(ln)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// ListenTLS serves the same handler over HTTPS until ctx ends.
func (s *Server) ListenTLS(ctx context.Context, opts TLSOptions, out io.Writer) error {
	if opts.Port == "" {
		opts.Port = "9443"
	}
	addr := "0.0.0.0:" + opts.Port
	if host, _, err := net.SplitHostPort(opts.Port); err == nil && host != "" {
		addr = opts.Port
	}
	srv := &http.Server{Addr: addr, Handler: s.Handler(), ReadHeaderTimeout: 15 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	if out != nil {
		fmt.Fprintf(out, "easycode daemon listening on https://0.0.0.0:%s (tls)\n", opts.Port)
	}
	err := srv.ListenAndServeTLS(opts.Cert, opts.Key)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

func localIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:80")
	if err != nil {
		return "127.0.0.1"
	}
	defer conn.Close()
	if a, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		return a.IP.String()
	}
	return "127.0.0.1"
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{
		"ok": true, "model": s.opts.Model, "project": s.opts.Root,
		"version": "daemon-1", "time": time.Now().Format(time.RFC3339),
	})
}

// engineFor builds an agent for a project. Each job gets its own agent so
// two projects cannot share a conversation by accident.
func (s *Server) engineFor(root string) (*agent.Agent, error) {
	ws, err := workspace.New(root)
	if err != nil {
		return nil, err
	}
	settings, _ := config.NewStore(root).Load()
	model := s.opts.Model
	if model == "" {
		model = settings.Model
	}
	if model == "" {
		model = "moonshotai/kimi-k3.1-pro"
	}
	client := nim.NewClient(s.opts.BaseURL, s.opts.APIKey, model)
	effort := s.opts.Effort
	if effort == "" {
		effort = settings.Effort
	}
	eng := agent.New(client, ws, agent.Options{
		MaxRounds:   40,
		Effort:      effort,
		Permissions: &settings.Permissions,
	})
	eng.SetServeOptions(settings.ServeHost, settings.ServeBase)
	eng.SetTimeouts(settings.TimeoutsOrDefault())
	return eng, nil
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

// handleJobs starts a turn, or lists recent ones.
func (s *Server) handleJobs(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.mu.Lock()
		var jobs []Job
		for _, id := range s.store.order {
			if j, ok := s.store.get(id); ok {
				cp, _ := s.store.snapshot(j, 1<<30)
				cp.Answer = firstLines(cp.Clean, 6)
				cp.Clean = ""
				jobs = append(jobs, cp)
			}
		}
		s.mu.Unlock()
		// Newest first.
		for i, j := 0, len(jobs)-1; i < j; i, j = i+1, j-1 {
			jobs[i], jobs[j] = jobs[j], jobs[i]
		}
		writeJSON(w, map[string]any{"jobs": jobs})
	case http.MethodPost:
		s.startJob(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func firstLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func (s *Server) startJob(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Prompt   string `json:"prompt"`
		Resume   bool   `json:"resume"`
		Project  string `json:"project"`
		Model    string `json:"model"`
		MaxRound int    `json:"max_rounds"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" && !req.Resume {
		http.Error(w, "prompt is required", http.StatusBadRequest)
		return
	}
	root := req.Project
	if root == "" {
		root = s.opts.Root
	}
	if !isDir(root) {
		http.Error(w, "project folder does not exist: "+root, http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	if s.busy[root] {
		s.mu.Unlock()
		// One conversation per project: two turns at once would interleave
		// into a transcript nobody can follow.
		http.Error(w, "this project is already running a task", http.StatusConflict)
		return
	}
	s.busy[root] = true
	s.mu.Unlock()

	job := s.store.create(prompt, req.Resume, root, s.opts.Model)
	if acc, ok := s.accounts.User(s.tokenFrom(r)); ok {
		job.Owner = acc.Name
	}
	ctx, cancel := context.WithCancel(context.Background())
	job.Cancel = cancel
	s.store.append(job, "output", "")

	go s.runJob(ctx, job, root)
	writeJSON(w, map[string]any{"id": job.ID, "phase": job.Phase})
}

// runJob is the whole reason this package exists: it is not attached to any
// HTTP request.
func (s *Server) runJob(ctx context.Context, job *Job, root string) {
	defer func() {
		s.mu.Lock()
		s.busy[root] = false
		s.mu.Unlock()
	}()
	eng, err := s.engineFor(root)
	if err != nil {
		s.store.finish(job, "error", err)
		return
	}
	defer eng.Close()
	eng.BindState()

	w := &eventWriter{s: s.store, j: job}
	err = func() (err error) {
		defer func() {
			if r := recover(); r != nil {
				err = fmt.Errorf("the agent stopped unexpectedly: %v", r)
			}
		}()
		if job.Resume {
			return eng.Resume(ctx, w)
		}
		return eng.Run(ctx, job.Prompt, w)
	}()
	switch {
	case ctx.Err() != nil:
		s.store.finish(job, "cancelled", nil)
	case err != nil && agent.IsRoundLimit(err):
		// The turn did what it could within its round budget. The answer is
		// real; calling that an error would make the user think it failed.
		s.store.finish(job, "partial", err)
	case err != nil:
		s.store.finish(job, "error", err)
	default:
		s.store.finish(job, "done", nil)
	}
}

// eventWriter turns the agent's text stream into events. Everything the model
// says is kept; the client decides what to show.
type eventWriter struct {
	s *jobStore
	j *Job
}

func (w *eventWriter) Write(p []byte) (int, error) {
	w.s.append(w.j, "output", string(p))
	return len(p), nil
}

// handleJob serves one job: GET returns its state, plus a stream when asked.
func (s *Server) handleJob(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/jobs/")
	parts := strings.Split(strings.Trim(rest, "/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		http.Error(w, "job id required", http.StatusBadRequest)
		return
	}
	job, ok := s.store.get(parts[0])
	if !ok {
		http.Error(w, "no such job", http.StatusNotFound)
		return
	}
	if len(parts) > 1 && parts[1] == "cancel" {
		s.store.mu.Lock()
		cancel := job.Cancel
		s.store.mu.Unlock()
		if cancel != nil {
			cancel()
		}
		writeJSON(w, map[string]any{"cancelled": true})
		return
	}
	if r.URL.Query().Get("stream") != "1" {
		cp, events := s.store.snapshot(job, 0)
		writeJSON(w, map[string]any{"job": cp, "events": events})
		return
	}
	s.streamJob(w, r, job)
}

// streamJob sends events as they happen. A disconnect ends only the stream;
// the job keeps writing into the store, which is what lets a user close the
// laptop, reopen, and find the answer already finished.
func (s *Server) streamJob(w http.ResponseWriter, r *http.Request, job *Job) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	after := 0
	if v := r.URL.Query().Get("after"); v != "" {
		fmt.Sscanf(v, "%d", &after)
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		cp, events := s.store.snapshot(job, after)
		for _, e := range events {
			data, _ := json.Marshal(e)
			fmt.Fprintf(w, "data: %s\n\n", data)
			after = e.Seq
		}
		phase := cp.Phase
		if phase != "running" && len(events) == 0 {
			end, _ := json.Marshal(map[string]any{"kind": "end", "phase": phase, "error": cp.Err})
			fmt.Fprintf(w, "data: %s\n\n", end)
			flusher.Flush()
			return
		}
		flusher.Flush()
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			// Comment frame keeps proxies from dropping an idle stream.
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var req struct {
			Root string `json:"root"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		root := strings.TrimSpace(req.Root)
		if !isDir(root) {
			http.Error(w, "not a directory: "+root, http.StatusBadRequest)
			return
		}
		// Switching the default project changes what a new job uses; jobs
		// already running keep the project they started in.
		s.mu.Lock()
		s.opts.Root = root
		s.mu.Unlock()
		writeJSON(w, map[string]any{"root": root})
		return
	}
	writeJSON(w, map[string]any{
		"root":     s.opts.Root,
		"model":    s.opts.Model,
		"effort":   s.opts.Effort,
		"projects": s.projectRoots(),
	})
}

func (s *Server) handleProjects(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{"projects": s.projectRoots(), "current": s.opts.Root})
	case http.MethodPost:
		var req struct {
			Path string `json:"path"`
		}
		json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req)
		path := strings.TrimSpace(req.Path)
		if !isDir(path) {
			http.Error(w, "not a directory: "+path, http.StatusBadRequest)
			return
		}
		// Remember it so the next client sees the same list.
		if err := s.projects.Touch(path, filepath.Base(path)); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"added": path})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleFile serves a file preview from the project. Bounded to the project so
// the browser cannot read the whole phone.
func (s *Server) handleFile(w http.ResponseWriter, r *http.Request) {
	rel := r.URL.Query().Get("path")
	if rel == "" {
		http.Error(w, "path required", http.StatusBadRequest)
		return
	}
	full := filepath.Join(s.opts.Root, filepath.FromSlash(rel))
	if !strings.HasPrefix(full, s.opts.Root) || strings.Contains(rel, "..") {
		http.Error(w, "outside the project", http.StatusForbidden)
		return
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() || info.Size() > 4<<20 {
		http.Error(w, "not a readable file under 4 MB", http.StatusNotFound)
		return
	}
	http.ServeFile(w, r, full)
}

// projectRoots lists the projects the user has opened, plus the default.
func (s *Server) projectRoots() []string {
	roots := []string{s.opts.Root}
	entries, err := s.projects.List()
	if err != nil {
		return roots
	}
	for _, e := range entries {
		if e.Root == s.opts.Root {
			continue
		}
		roots = append(roots, e.Root)
	}
	return roots
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
