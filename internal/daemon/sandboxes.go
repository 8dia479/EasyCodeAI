package daemon

// Sandbox routes for the headless server.
//
// The daemon is what a phone connects to over HTTPS, so the machine that runs it
// is usually the one managing the others. These handlers hand the browser the
// same store the CLI commands use - there is no second source of truth.

import (
	"encoding/json"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/sandbox"
)

func (s *Server) handleSandboxes(w http.ResponseWriter, r *http.Request) {
	st, err := sandbox.Open()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if r.Method == http.MethodGet {
		all := st.Sandboxes
		sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
		writeJSON(w, map[string]any{"active": st.Active, "sandboxes": all})
		return
	}
	http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
}

func (s *Server) handleSandboxConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Host string `json:"host"`
		Port int    `json:"port"`
		User string `json:"user"`
		Name string `json:"name"`
		Jump string `json:"jump"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	req.Host = strings.TrimSpace(req.Host)
	if req.Host == "" {
		http.Error(w, "host is required", http.StatusBadRequest)
		return
	}
	if req.Port == 0 {
		req.Port = 22
	}
	sb, err := sandbox.ConnectVia(req.Host, req.Port, req.User, req.Name, req.Jump)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"connected": sb})
}

func (s *Server) handleSandboxActive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&req)
	st, err := sandbox.Open()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := st.SetActive(strings.TrimSpace(req.Name)); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"active": req.Name})
}

// handleRun executes a command on a sandbox - the browser's /run.
func (s *Server) handleSandboxRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Name    string `json:"name"`
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 65536)).Decode(&req); err != nil {
		http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
		return
	}
	command := strings.TrimSpace(req.Command)
	if command == "" {
		http.Error(w, "command is required", http.StatusBadRequest)
		return
	}
	st, err := sandbox.Open()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	name := req.Name
	if name == "" {
		name = st.Active
	}
	sb, ok := st.Get(name)
	if !ok {
		http.Error(w, "no sandbox named "+name, http.StatusNotFound)
		return
	}
	if req.Timeout <= 0 || req.Timeout > 600 {
		req.Timeout = 120
	}
	code, out, err := sandbox.Exec(*sb, command, time.Duration(req.Timeout)*time.Second)
	if err != nil && out == "" {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	writeJSON(w, map[string]any{"sandbox": sb.Name, "exit_code": code, "stdout": out})
}

// handleSandboxDiscover scans this machine and its LAN for listeners.
func (s *Server) handleSandboxDiscover(w http.ResponseWriter, r *http.Request) {
	port := 0
	if v := r.URL.Query().Get("port"); v != "" {
		port, _ = strconv.Atoi(v)
	}
	found, err := sandbox.Discover(port, 400*time.Millisecond)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	writeJSON(w, map[string]any{"found": found})
}
