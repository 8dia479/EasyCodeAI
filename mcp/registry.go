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
}

type session struct {
	cmd *exec.Cmd
	in  *bufio.Writer
	out *bufio.Reader
}

func NewRegistry() *Registry { return &Registry{procs: map[string]*session{}} }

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
		return s, nil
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

func (s *session) call(id int, method string, params interface{}) (json.RawMessage, error) {
	req := rpcReq{JSONRPC: "2.0", ID: id, Method: method, Params: params}
	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := s.in.Write(append(b, '\n')); err != nil {
		return nil, err
	}
	if err := s.in.Flush(); err != nil {
		return nil, err
	}
	line, err := s.out.ReadBytes('\n')
	if err != nil {
		return nil, err
	}
	var resp rpcResp
	if err := json.Unmarshal(line, &resp); err != nil {
		return nil, fmt.Errorf("bad rpc reply: %w", err)
	}
	if resp.Error != nil {
		return nil, fmt.Errorf("%s: %s", method, resp.Error.Message)
	}
	return resp.Result, nil
}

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
		})
		_ = initRes
		if err != nil {
			failed = append(failed, srv.Name+": initialize: "+err.Error())
			continue
		}
		raw, err := sess.call(2, "tools/list", map[string]interface{}{})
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
	}); err != nil {
		return nil, err
	}
	done := make(chan struct{})
	var out json.RawMessage
	var callErr error
	go func() {
		out, callErr = sess.call(3, "tools/call", map[string]interface{}{"name": tool, "arguments": args})
		close(done)
	}()
	select {
	case <-done:
		return out, callErr
	case <-time.After(120 * time.Second):
		return nil, errors.New("mcp tool call timed out after 120s")
	}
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
