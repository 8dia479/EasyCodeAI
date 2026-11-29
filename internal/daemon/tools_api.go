package daemon

// The remaining browser controls: ports, undo/redo, project init and the
// connectivity check. Each one is the daemon's version of a TUI command.

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/8dia479/EasyCodeAI/internal/config"
	"github.com/8dia479/EasyCodeAI/internal/project"
	"github.com/8dia479/EasyCodeAI/internal/tui"
)

// handlePorts reports what is listening, plus any web server the tools opened.
func (s *Server) handlePorts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ports := tui.ScanPorts(s.opts.Root)
	writeJSON(w, map[string]any{"ports": ports})
}

// handleUndo reads or moves the write journal.
//
//	GET            -> how many changes are pending
//	POST {action}  -> "undo" or "redo"
func (s *Server) handleUndo(w http.ResponseWriter, r *http.Request) {
	j, err := openJournal(s.opts.Root)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	switch r.Method {
	case http.MethodGet:
		pending := j.pending()
		rows := make([]map[string]any, 0, len(pending))
		for _, e := range pending {
			rows = append(rows, map[string]any{"path": e.Path, "time": e.Time})
		}
		writeJSON(w, map[string]any{"count": len(pending), "pending": rows})

	case http.MethodPost:
		var body struct {
			Action string `json:"action"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 4096)).Decode(&body); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		var path string
		switch strings.ToLower(body.Action) {
		case "undo":
			path, err = j.undo()
		case "redo":
			path, err = j.redo()
		default:
			http.Error(w, "action must be undo or redo", http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeJSON(w, map[string]any{"path": path, "remaining": len(j.pending())})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleInit creates the project scaffolding the TUI's /init would.
func (s *Server) handleInit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	root := s.opts.Root
	if err := os.MkdirAll(filepath.Join(root, ".easycode"), 0o700); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	info := project.Inspect(root)
	writeJSON(w, map[string]any{
		"root": root,
		"note": "설정 파일과 대화 폴더를 확인했습니다.",
		"info": info,
	})
}

// handleConnect checks that the endpoint answers and the key works.
func (s *Server) handleConnect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	settings, _ := config.NewStore(s.opts.Root).Load()
	result := map[string]any{
		"base_url": s.opts.BaseURL,
		"model":    settings.Model,
		"key_set":  strings.TrimSpace(s.opts.APIKey) != "",
	}
	// The check is a real request: a key that is present but revoked must fail
	// here, not on the user's first task.
	if _, err := s.engineFor(s.opts.Root); err != nil {
		result["ok"] = false
		result["error"] = err.Error()
	} else {
		result["ok"] = true
		result["detail"] = "endpoint and key accepted"
	}
	writeJSON(w, result)
}
