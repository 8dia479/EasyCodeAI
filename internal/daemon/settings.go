package daemon

// Settings, model catalogue, permissions and timeouts for the browser.
//
// The TUI edits these through /model, /effort, /permissions and /timeout. The
// headless daemon has no TUI, so without these routes a phone-only user cannot
// change the model at all - the settings file is the only other way in.

import (
	"encoding/json"
	"time"
	"io"
	"net/http"
	"strings"

	"github.com/8dia479/EasyCodeAI/internal/config"
)

type modelRow struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// handleModels lists what the endpoint actually serves, with the seed catalogue
// as a fallback so a fresh install still shows something.
func (s *Server) handleModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	st := config.NewStore(s.opts.Root)
	settings, _ := st.Load()
	list := settings.Models
	source := "config"
	if cache, ok := config.LoadModelCache(s.opts.Root); ok && len(cache.Models) > 0 {
		list = cache.Models
		source = "api"
	}
	rows := make([]modelRow, 0, len(list))
	for _, m := range list {
		rows = append(rows, modelRow{ID: m.ID, Label: m.Name})
	}
	writeJSON(w, map[string]any{
		"models":  rows,
		"current": settings.Model,
		"source":  source,
	})
}

func (s *Server) handleSettings(w http.ResponseWriter, r *http.Request) {
	st := config.NewStore(s.opts.Root)
	switch r.Method {
	case http.MethodGet:
		settings, _ := st.Load()
		rows := make([]modelRow, 0, len(settings.Models))
		for _, m := range settings.Models {
			rows = append(rows, modelRow{ID: m.ID, Label: m.Name})
		}
		writeJSON(w, map[string]any{
			"model":          settings.Model,
			"effort":         string(settings.Effort),
			"models":         rows,
			"models_source":  sourceLabel(settings),
			"permissions":    settings.Permissions,
			"timeouts":       settings.TimeoutsOrDefault(),
			"serve_host":     settings.ServeHost,
			"serve_base":     settings.ServeBase,
		})

	case http.MethodPost:
		var patch struct {
			Model  string `json:"model"`
			Effort string `json:"effort"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&patch); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		settings, _ := st.Load()
		if patch.Model != "" {
			settings.Model = strings.TrimSpace(patch.Model)
		}
		if patch.Effort != "" {
			if e, ok := config.ValidEffort(patch.Effort); ok {
				settings.Effort = e
			} else {
				http.Error(w, "unknown effort: "+patch.Effort, http.StatusBadRequest)
				return
			}
		}
		if err := st.Save(settings, true); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"model": settings.Model, "effort": string(settings.Effort)})

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func sourceLabel(s config.Settings) string {
	if s.ModelsFromAPI {
		return "api"
	}
	return "builtin"
}

func (s *Server) handlePermissions(w http.ResponseWriter, r *http.Request) {
	st := config.NewStore(s.opts.Root)
	switch r.Method {
	case http.MethodGet:
		settings, _ := st.Load()
		writeJSON(w, map[string]any{"permissions": settings.Permissions})
	case http.MethodPost:
		var body map[string]any
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		settings, _ := st.Load()
		for k, v := range body {
			if b, ok := v.(bool); ok {
				settings.Permissions.Set(k, b)
			}
		}
		if err := st.Save(settings, true); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"permissions": settings.Permissions})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleTimeouts(w http.ResponseWriter, r *http.Request) {
	st := config.NewStore(s.opts.Root)
	switch r.Method {
	case http.MethodGet:
		settings, _ := st.Load()
		t := settings.TimeoutsOrDefault()
		writeJSON(w, map[string]any{
			"connect":     int(t.Connect.Seconds()),
			"first_token": int(t.FirstToken.Seconds()),
			"stream_idle": int(t.StreamIdle.Seconds()),
			"task":        int(t.Task.Seconds()),
			"model_list":  int(t.ModelList.Seconds()),
		})
	case http.MethodPost:
		var body map[string]int
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&body); err != nil {
			http.Error(w, "bad request: "+err.Error(), http.StatusBadRequest)
			return
		}
		settings, _ := st.Load()
		if v, ok := body["connect"]; ok {
			settings.Timeouts.Connect = secs(v)
		}
		if v, ok := body["first_token"]; ok {
			settings.Timeouts.FirstToken = secs(v)
		}
		if v, ok := body["stream_idle"]; ok {
			settings.Timeouts.StreamIdle = secs(v)
		}
		if v, ok := body["task"]; ok {
			settings.Timeouts.Task = secs(v)
		}
		if v, ok := body["model_list"]; ok {
			settings.Timeouts.ModelList = secs(v)
		}
		if err := st.Save(settings, true); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"saved": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handleConfig answers the "what am I running with" question: paths, model,
// effort and whether a key is set (never the key itself).
func (s *Server) handleConfig(w http.ResponseWriter, r *http.Request) {
	settings, _ := config.NewStore(s.opts.Root).Load()
	keySet := strings.TrimSpace(s.opts.APIKey) != ""
	writeJSON(w, map[string]any{
		"project":   s.opts.Root,
		"model":     settings.Model,
		"effort":    string(settings.Effort),
		"base_url":  s.opts.BaseURL,
		"api_key":   map[string]bool{"set": keySet},
		"version":   "daemon-1",
	})
}

// secs turns the number of seconds a browser sends into a duration. Zero means
// no limit, which is what the UI labels it as.
func secs(v int) time.Duration {
	if v <= 0 {
		return 0
	}
	return time.Duration(v) * time.Second
}
