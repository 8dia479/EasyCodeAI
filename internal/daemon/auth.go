package daemon

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
)

// CookieName holds the session id. HttpOnly and SameSite=Lax: the page never
// needs to read it, and it must not travel on a cross-site request.
const CookieName = "easycode_session"

// The gate: every API route needs a session belonging to an approved account.
// Public routes are the login page, registration and the login calls themselves
// — nothing else, because everything else can run a shell.

func (s *Server) publicPath(p string) bool {
	switch p {
	case "/", "/index.html", "/api/health", "/api/auth/setup", "/api/auth/register",
		"/api/auth/login", "/api/auth/session", "/favicon.ico":
		return true
	}
	return false
}

func (s *Server) withAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if s.publicPath(path) {
			next.ServeHTTP(w, r)
			return
		}
		token := s.tokenFrom(r)
		acc, ok := s.accounts.User(token)
		if !ok {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]any{
				"error": "로그인이 필요합니다",
				"login": true,
			})
			return
		}
		s.accounts.mu.Lock()
		status := acc.Status
		s.accounts.mu.Unlock()
		if status != StatusApproved {
			http.Error(w, "이 계정은 승인되지 않았습니다", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) tokenFrom(r *http.Request) string {
	if c, err := r.Cookie(CookieName); err == nil && c.Value != "" {
		return c.Value
	}
	// Header and query are kept for scripts: the daemon is used from a
	// terminal as often as from a browser.
	if h := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); h != "" {
		return h
	}
	return r.URL.Query().Get("token")
}

// requireAdmin answers 403 unless the caller is an administrator.
func (s *Server) requireAdmin(w http.ResponseWriter, r *http.Request) (*Account, bool) {
	acc, ok := s.accounts.User(s.tokenFrom(r))
	if !ok {
		http.Error(w, "로그인이 필요합니다", http.StatusUnauthorized)
		return nil, false
	}
	if acc.Role != RoleAdmin {
		http.Error(w, "관리자만 할 수 있습니다", http.StatusForbidden)
		return nil, false
	}
	return acc, true
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	acc, ok := s.accounts.User(s.tokenFrom(r))
	if !ok {
		writeJSON(w, map[string]any{
			"authenticated":  false,
			"setup_required": s.accounts.SetupRequired(),
		})
		return
	}
	s.accounts.mu.Lock()
	status := acc.Status
	s.accounts.mu.Unlock()
	writeJSON(w, map[string]any{
		"authenticated": true,
		"user": map[string]any{
			"name": acc.Name, "role": acc.Role, "status": status,
		},
		"pending": func() int {
			if acc.Role == RoleAdmin {
				return s.accounts.Pending()
			}
			return 0
		}(),
	})
}

type credentials struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

func readCredentials(w http.ResponseWriter, r *http.Request) (credentials, bool) {
	var c credentials
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&c); err != nil {
		http.Error(w, "요청을 읽을 수 없습니다", http.StatusBadRequest)
		return c, false
	}
	return c, true
}

// handleRegister creates the first administrator, or a member who must wait.
func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	c, ok := readCredentials(w, r)
	if !ok {
		return
	}
	first := s.accounts.SetupRequired()
	acc, err := s.accounts.Register(c.Name, c.Password)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, ErrUserExists) {
			status = http.StatusConflict
		}
		http.Error(w, err.Error(), status)
		return
	}
	if first {
		// The administrator is approved by definition; log them straight in so
		// they are not asked to log in to the account they just made.
		token, _, err := s.accounts.Login(c.Name, c.Password)
		if err == nil {
			s.setSessionCookie(w, r, token)
		}
		writeJSON(w, map[string]any{
			"role": acc.Role, "status": acc.Status, "first_account": true,
			"message": "관리자 계정이 만들어졌습니다. 이제 다른 사람의 가입을 승인할 수 있습니다.",
		})
		return
	}
	writeJSON(w, map[string]any{
		"role": acc.Role, "status": acc.Status, "first_account": false,
		"message": "가입했습니다. 관리자가 승인하면 로그인할 수 있습니다.",
	})
}

// handleSetup tells the page whether this daemon has ever been claimed.
// Without it, the first visitor would see a login form for an account that
// cannot exist yet.
func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"setup_required": s.accounts.SetupRequired()})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	c, ok := readCredentials(w, r)
	if !ok {
		return
	}
	token, acc, err := s.accounts.Login(c.Name, c.Password)
	if err != nil {
		status := http.StatusUnauthorized
		switch {
		case errors.Is(err, ErrNotApproved):
			status = http.StatusForbidden
		case errors.Is(err, ErrRejected):
			status = http.StatusForbidden
		}
		http.Error(w, err.Error(), status)
		return
	}
	s.setSessionCookie(w, r, token)
	writeJSON(w, map[string]any{"user": map[string]any{"name": acc.Name, "role": acc.Role}})
}

// setSessionCookie keeps Secure off for a LAN daemon (http://192.168.x.x would
// never send it back) but restricts the cookie to the daemon's own paths.
func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     CookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   30 * 24 * 3600,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	s.accounts.Logout(s.tokenFrom(r))
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1})
	writeJSON(w, map[string]any{"logged_out": true})
}

// handleUsers is the administrator's view.
func (s *Server) handleUsers(w http.ResponseWriter, r *http.Request) {
	admin, ok := s.requireAdmin(w, r)
	if !ok {
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{"users": s.accounts.List(), "you": admin.Name})
	case http.MethodPost:
		var req struct {
			Name     string `json:"name"`
			Action   string `json:"action"` // approve | reject | promote | demote | remove
			Password string `json:"password"`
		}
		if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
			http.Error(w, "요청을 읽을 수 없습니다", http.StatusBadRequest)
			return
		}
		var err error
		switch req.Action {
		case "approve":
			err = s.accounts.SetStatus(req.Name, StatusApproved, admin.Name)
		case "reject":
			err = s.accounts.SetStatus(req.Name, StatusRejected, admin.Name)
		case "promote":
			err = s.accounts.SetRole(req.Name, RoleAdmin, admin.Name)
		case "demote":
			err = s.accounts.SetRole(req.Name, RoleMember, admin.Name)
		case "remove":
			err = s.accounts.Remove(req.Name, admin.Name)
		case "reset_password":
			err = s.accounts.SetPassword(req.Name, req.Password, "")
		default:
			http.Error(w, "알 수 없는 동작: "+req.Action, http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"ok": true, "users": s.accounts.List()})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// handlePassword lets the signed-in user change their own password.
func (s *Server) handlePassword(w http.ResponseWriter, r *http.Request) {
	token := s.tokenFrom(r)
	acc, ok := s.accounts.User(token)
	if !ok {
		http.Error(w, "로그인이 필요합니다", http.StatusUnauthorized)
		return
	}
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8192)).Decode(&req); err != nil {
		http.Error(w, "요청을 읽을 수 없습니다", http.StatusBadRequest)
		return
	}
	if _, _, err := s.accounts.Login(acc.Name, req.Current); err != nil {
		http.Error(w, "현재 비밀번호가 맞지 않습니다", http.StatusUnauthorized)
		return
	}
	if err := s.accounts.SetPassword(acc.Name, req.New, token); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	writeJSON(w, map[string]any{"ok": true})
}
