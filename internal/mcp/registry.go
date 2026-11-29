// Package mcp registers and runs Model Context Protocol servers.
//
// An MCP server is a child process that speaks JSON-RPC over stdio. Registering one
// is the only thing an AI needs in order to gain its tools: after that the tools are
// listed from the server itself, never hard-coded here.
package mcp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

// Server is one registered MCP server.
type Server struct {
	Name    string   `json:"name"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
	Env     []string `json:"env,omitempty"`
}

// Tool is a tool advertised by a server.
type Tool struct {
	Server      string          `json:"server"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema,omitempty"`
}

type rpcReq struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      int         `json:"id"`
	Method  string      `json:"method"`
	Params  interface{} `json:"params,omitempty"`
}

type rpcResp struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Registry holds the servers and the live sessions.
type Registry struct {
	mu      sync.Mutex
	servers []Server
	procs   map[string]*session
	// callTimeout bounds one handshake round trip (initialize, tools/list).
	// Zero means DefaultCallTimeout. Without it a server that starts but never
	// answers parks whoever asked - in practice the agent, at start-up.
	callTimeout time.Duration
	// toolTimeout bounds one tools/call. A tool does real work, so it gets a
	// longer budget than a handshake. Zero means DefaultToolTimeout.
	toolTimeout time.Duration
}

// DefaultCallTimeout is how long one MCP round trip may take. A tool call is
// allowed longer than a handshake, since a tool may legitimately do real work.
const (
	DefaultCallTimeout = 30 * time.Second
	DefaultToolTimeout = 120 * time.Second
)

// session is one running server. The mutex serialises round trips: request and
// reply are matched positionally on the pipe, so two callers writing at once
// would swap each other's answers.
type session struct {
	mu   sync.Mutex
	cmd  *exec.Cmd
	in   *bufio.Writer
	out  *bufio.Reader
	dead bool
}

func NewRegistry() *Registry { return &Registry{procs: map[string]*session{}} }

// SetCallTimeout changes how long one round trip may take. Intended for tests
// and for a user who runs slow servers; the default is DefaultCallTimeout.
func (r *Registry) SetCallTimeout(d time.Duration) {
	r.mu.Lock()
	r.callTimeout = d
	r.mu.Unlock()
}

// SetToolTimeout changes how long one tools/call may take.
func (r *Registry) SetToolTimeout(d time.Duration) {
	r.mu.Lock()
	r.toolTimeout = d
	r.mu.Unlock()
}

func (r *Registry) timeoutFor() time.Duration {
	r.mu.Lock()
	d := r.callTimeout
	r.mu.Unlock()
	if d <= 0 {
		return DefaultCallTimeout
	}
	return d
}

func (r *Registry) toolTimeoutFor() time.Duration {
	r.mu.Lock()
	d := r.toolTimeout
	r.mu.Unlock()
	if d <= 0 {
		return DefaultToolTimeout
	}
	return d
}

// Path is where the registry is persisted.
func Path() string { return filepath.Join(homeDir(), ".easycode", "mcp.json") }

func homeDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return "."
}

// LoadRegistry reads the persisted server list (one JSON object per line).
func LoadRegistry() (*Registry, error) {
	r := NewRegistry()
	b, err := os.ReadFile(Path())
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	for _, line := range splitLines(string(b)) {
		if line == "" {
			continue
		}
		var s Server
		if err := json.Unmarshal([]byte(line), &s); err == nil && s.Name != "" {
			r.servers = append(r.servers, s)
		}
	}
	return r, nil
}

func splitLines(s string) []string {
	var out []string
	cur := ""
	for _, c := range s {
		if c == '\n' {
			out = append(out, cur)
			cur = ""
			continue
		}
		cur += string(c)
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// Register adds a server and persists it.
func (r *Registry) Register(s Server) error {
	if s.Name == "" {
		return errors.New("mcp server needs a name")
	}
	if s.Command == "" {
		return errors.New("mcp server needs a command")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.servers {
		if r.servers[i].Name == s.Name {
			r.servers[i] = s
			return r.persistLocked()
		}
	}
	r.servers = append(r.servers, s)
	return r.persistLocked()
}

func (r *Registry) persistLocked() error {
	if err := os.MkdirAll(filepath.Dir(Path()), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(Path(), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	for _, s := range r.servers {
		if err := enc.Encode(s); err != nil {
			return err
		}
	}
	return nil
}

// Servers returns the registered servers.
func (r *Registry) Servers() []Server {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Server, len(r.servers))
	copy(out, r.servers)
	return out
}

// Unregister removes a server and stops it if running.
func (r *Registry) Unregister(name string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.servers {
		if r.servers[i].Name == name {
			if sess, ok := r.procs[name]; ok {
				_ = sess.cmd.Process.Kill()
				delete(r.procs, name)
			}
			r.servers = append(r.servers[:i], r.servers[i+1:]...)
			_ = r.persistLocked()
			return true
		}
	}
	return false
}

// start launches a server once and keeps the stdin/stdout pair.
func (r *Registry) start(name string) (*session, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.procs[name]; ok {
		if !s.isDead() {
			return s, nil
		}
		// The previous child crashed or was killed after a timeout. Drop it
		// and start a fresh one: leaving it in the map made every later call
		// fail against a pipe nobody was reading.
		_ = s.close()
		delete(r.procs, name)
	}
	var srv *Server
	for i := range r.servers {
		if r.servers[i].Name == name {
			srv = &r.servers[i]
			break
		}
	}
	if srv == nil {
		return nil, fmt.Errorf("mcp server %q is not registered", name)
	}
	cmd := exec.Command(srv.Command, srv.Args...)
	cmd.Env = append(os.Environ(), srv.Env...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting %s: %w", name, err)
	}
	sess := &session{cmd: cmd, in: bufio.NewWriter(stdin), out: bufio.NewReader(stdout)}
	r.procs[name] = sess
	return sess, nil
}

func (s *session) isDead() bool {
	s.mu.Lock()
	dead := s.dead
	s.mu.Unlock()
	if dead {
		return true
	}
	// A child that exited on its own never set the flag, so ask the OS. On
	// Linux the /proc entry disappears at exit.
	if s.cmd != nil && s.cmd.Process != nil {
		if _, err := os.Stat("/proc/" + strconv.Itoa(s.cmd.Process.Pid)); err != nil {
			return true
		}
	}
	return false
}

// close kills the child and releases the pipes.
func (s *session) close() error {
	s.mu.Lock()
	s.dead = true
	s.mu.Unlock()
	if s.cmd != nil && s.cmd.Process != nil {
		return s.cmd.Process.Kill()
	}
	return nil
}

// call performs one JSON-RPC round trip under a deadline.
//
// ReadBytes on a pipe has no deadline of its own, and a goroutine parked in it
// cannot be interrupted. So the read runs in a goroutine while the caller
// waits on a timer; when the timer wins, the session is marked dead and the
// process killed, which closes the pipe and lets the parked reader unwind.
// That is the only way to reclaim the goroutine without a second OS thread
// per call.
func (s *session) call(id int, method string, params interface{}, timeout time.Duration) (json.RawMessage, error) {
	req := rpcReq{JSONRPC: "2.0", ID: id, Method: method, Params: params}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dead {
		return nil, errSessionDead
	}
	if _, err := s.in.Write(append(b, '\n')); err != nil {
		s.dead = true
		return nil, err
	}
	if err := s.in.Flush(); err != nil {
		s.dead = true
		return nil, err
	}

	type readResult struct {
		line []byte
		err  error
	}
	done := make(chan readResult, 1)
	go func() {
		line, err := s.out.ReadBytes('\n')
		done <- readResult{line, err}
	}()

	var res readResult
	select {
	case res = <-done:
	case <-time.After(timeout):
		// Kill the process: it closes the pipe, the reader returns, and the
		// goroutine above gets collected. We cannot reuse this session.
		s.dead = true
		if s.cmd != nil && s.cmd.Process != nil {
			_ = s.cmd.Process.Kill()
		}
		return nil, fmt.Errorf("%s timed out after %s", method, timeout)
	}
	if res.err != nil {
		s.dead = true
		return nil, res.err
	}
	var resp rpcResp
	if err := json.Unmarshal(res.line, &resp); err != nil {
		return nil, fmt.Errorf("bad rpc reply: %w", err)
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("%s: %s", method, resp.Error.Message)
	}
	return resp.Result, nil
}

// errSessionDead marks a session that must be replaced before the next call.
var errSessionDead = errors.New("mcp session is dead")

// Tools lists every tool every registered server advertises.
func (r *Registry) Tools() ([]Tool, []string) {
	var tools []Tool
	var failed []string
	for _, srv := range r.Servers() {
		sess, err := r.start(srv.Name)
		if err != nil {
			failed = append(failed, srv.Name+": "+err.Error())
			continue
		}
		var initRes json.RawMessage
		initRes, err = sess.call(1, "initialize", map[string]interface{}{
			"protocolVersion": "2024-11-05",
			"clientInfo":      map[string]string{"name": "easycode", "version": "1.0"},
			"capabilities":    map[string]interface{}{},
		}, r.timeoutFor())
		_ = initRes
		if err != nil {
			failed = append(failed, srv.Name+": initialize: "+err.Error())
			continue
		}
		raw, err := sess.call(2, "tools/list", map[string]interface{}{}, r.timeoutFor())
		if err != nil {
			failed = append(failed, srv.Name+": tools/list: "+err.Error())
			continue
		}
		var parsed struct {
			Tools []struct {
				Name        string          `json:"name"`
				Description string          `json:"description"`
				InputSchema json.RawMessage `json:"inputSchema"`
			} `json:"tools"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			failed = append(failed, srv.Name+": parse: "+err.Error())
			continue
		}
		for _, t := range parsed.Tools {
			tools = append(tools, Tool{Server: srv.Name, Name: t.Name, Description: t.Description, InputSchema: t.InputSchema})
		}
	}
	return tools, failed
}

// Call invokes one tool on its server.
func (r *Registry) Call(server, tool string, args map[string]interface{}) (json.RawMessage, error) {
	sess, err := r.start(server)
	if err != nil {
		return nil, err
	}
	if _, err := sess.call(1, "initialize", map[string]interface{}{
		"protocolVersion": "2024-11-05",
		"clientInfo":      map[string]string{"name": "easycode", "version": "1.0"},
		"capabilities":    map[string]interface{}{},
	}, r.timeoutFor()); err != nil {
		return nil, err
	}
	// A tool may legitimately run longer than a handshake, so it gets the
	// longer budget. The deadline lives inside call(), which kills the child on
	// expiry - the old shape raced a goroutine against a timer and returned,
	// leaving the goroutine parked on the pipe forever.
	return sess.call(3, "tools/call", map[string]interface{}{"name": tool, "arguments": args}, r.toolTimeoutFor())
}

// Close stops every running server.
func (r *Registry) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for name, s := range r.procs {
		_ = s.cmd.Process.Kill()
		delete(r.procs, name)
	}
}
