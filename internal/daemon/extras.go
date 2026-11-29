package daemon

// MCP and skill routes for the headless server.
//
// The TUI shows both; without these the browser user cannot see which tools the
// agent has, which makes a refusal ("unknown tool: echo") impossible to explain.

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/8dia479/EasyCodeAI/internal/mcp"
	"github.com/8dia479/EasyCodeAI/internal/skill"
)

func (s *Server) handleMCP(w http.ResponseWriter, r *http.Request) {
	reg, err := mcp.LoadRegistry()
	if err != nil {
		writeJSON(w, map[string]any{"servers": []any{}, "tools": []any{}, "errors": []string{err.Error()}})
		return
	}
	defer reg.Close()
	switch r.Method {
	case http.MethodGet:
		tools, errs := reg.Tools()
		type toolRow struct {
			Server      string `json:"server"`
			Name        string `json:"name"`
			Description string `json:"description"`
		}
		rows := make([]toolRow, 0, len(tools))
		for _, t := range tools {
			rows = append(rows, toolRow{Server: t.Server, Name: t.Name, Description: t.Description})
		}
		writeJSON(w, map[string]any{"servers": reg.Servers(), "tools": rows, "errors": errs})

	case http.MethodPost:
		var req struct {
			Name    string   `json:"name"`
			Command string   `json:"command"`
			Args    []string `json:"args"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		if req.Name == "" || req.Command == "" {
			http.Error(w, "name and command are required", http.StatusBadRequest)
			return
		}
		if err := reg.Register(mcp.Server{Name: req.Name, Command: req.Command, Args: req.Args}); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"registered": req.Name})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleSkills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	list, errs := skill.Load(s.opts.Root)
	type row struct {
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Scope       string   `json:"scope"`
		Tools       []string `json:"tools"`
	}
	rows := make([]row, 0, len(list))
	for _, sk := range list {
		rows = append(rows, row{
			Name: sk.Name, Description: sk.Description, Scope: sk.Scope, Tools: sk.Tools,
		})
	}
	writeJSON(w, map[string]any{"skills": rows, "errors": errs})
}
