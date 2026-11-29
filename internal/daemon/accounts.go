package daemon

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// Accounts are how a phone daemon decides who may use it.
//
// The rule is intentionally awkward to change by accident: the first account
// created becomes the administrator, and everyone after that waits for the
// administrator's approval. There is no way to register your way in.

const (
	RoleAdmin  = "admin"
	RoleMember = "member"

	StatusPending  = "pending"
	StatusApproved = "approved"
	StatusRejected = "rejected"

	// A password is the only thing standing between the LAN and a shell.
	minPasswordLen = 8
	// PBKDF2-SHA256 at 210k iterations: cheap enough on a phone, expensive
	// enough that a stolen accounts.json is not a list of passwords.
	pbkdf2Rounds = 210_000
)

var (
	ErrFirstAccountExists = errors.New("an account already exists")
	ErrUserExists         = errors.New("이미 사용 중인 이름입니다")
	ErrBadCredentials     = errors.New("이름 또는 비밀번호가 틀렸습니다")
	ErrNotApproved        = errors.New("아직 승인 전입니다. 관리자가 승인하면 로그인할 수 있습니다")
	ErrRejected           = errors.New("관리자가 이 계정의 가입을 거절했습니다")
	ErrDisabled           = errors.New("이 계정은 비활성화되었습니다")
)

// Account is one user. The hash never leaves this file.
type Account struct {
	Name       string    `json:"name"`
	Hash       string    `json:"hash"`
	Salt       string    `json:"salt"`
	Role       string    `json:"role"`
	Status     string    `json:"status"`
	Created    time.Time `json:"created"`
	Approved   time.Time `json:"approved,omitempty"`
	ApprovedBy string    `json:"approved_by,omitempty"`
	Note       string    `json:"note,omitempty"`
}

// accountStore is a small JSON file on the daemon's own disk. A database would
// be another thing to keep alive on a phone with 300 MB free.
type accountStore struct {
	mu       sync.Mutex
	path     string
	accounts map[string]*Account
	sessions map[string]*session
}

type session struct {
	Name    string
	Expires time.Time
}

type accountsFile struct {
	Accounts []*Account `json:"accounts"`
}

func newAccountStore(dir string) *accountStore {
	return &accountStore{
		path:     filepath.Join(dir, "accounts.json"),
		accounts: map[string]*Account{},
		sessions: map[string]*session{},
	}
}

func (s *accountStore) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var f accountsFile
	if err := json.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("accounts.json is unreadable: %w", err)
	}
	for _, a := range f.Accounts {
		s.accounts[strings.ToLower(a.Name)] = a
	}
	return nil
}

func (s *accountStore) save() error {
	list := make([]*Account, 0, len(s.accounts))
	for _, a := range s.accounts {
		list = append(list, a)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Created.Before(list[j].Created) })
	data, err := json.MarshalIndent(accountsFile{Accounts: list}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	// 0600: the file is password hashes, not configuration.
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// Count reports how many accounts exist. Zero means the daemon is unclaimed and
// the next person to register becomes the administrator.
func (s *accountStore) Count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.accounts)
}

// SetupRequired is what the login page asks first.
func (s *accountStore) SetupRequired() bool { return s.Count() == 0 }

func normalizeName(name string) (string, error) {
	n := strings.TrimSpace(name)
	if len(n) < 2 || len(n) > 32 {
		return "", fmt.Errorf("이름은 2~32자여야 합니다")
	}
	for _, r := range n {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' ||
			(r >= '가' && r <= '힣')
		if !ok {
			return "", fmt.Errorf("이름에는 영문, 숫자, -, _, ., 한글만 쓸 수 있습니다")
		}
	}
	return n, nil
}

func hashPassword(password, salt string) []byte {
	key, err := pbkdf2.Key(sha256.New, password, []byte(salt), pbkdf2Rounds, 32)
	if err != nil {
		return nil
	}
	return key
}

func newSalt() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// Register creates the first administrator or a pending member. There is no
// flag that makes the second account an administrator.
func (s *accountStore) Register(name, password string) (*Account, error) {
	clean, err := normalizeName(name)
	if err != nil {
		return nil, err
	}
	if len(password) < minPasswordLen {
		return nil, fmt.Errorf("비밀번호는 %d자 이상이어야 합니다", minPasswordLen)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.ToLower(clean)
	if _, exists := s.accounts[key]; exists {
		return nil, ErrUserExists
	}
	a := &Account{
		Name:    clean,
		Salt:    newSalt(),
		Role:    RoleMember,
		Status:  StatusPending,
		Created: time.Now(),
	}
	// The first account to exist is the administrator, approved by definition:
	// nobody else is there to approve it.
	if len(s.accounts) == 0 {
		a.Role = RoleAdmin
		a.Status = StatusApproved
		a.Approved = time.Now()
		a.ApprovedBy = "first account"
	}
	a.Hash = hex.EncodeToString(hashPassword(password, a.Salt))
	s.accounts[key] = a
	if err := s.save(); err != nil {
		delete(s.accounts, key)
		return nil, err
	}
	return a, nil
}

// Login checks the password and returns a session token, or the reason it
// cannot: wrong password, pending approval, or rejected.
func (s *accountStore) Login(name, password string) (token string, acc *Account, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		// Hash anyway: answering instantly for unknown names tells an attacker
		// which names exist.
		hashPassword(password, "decoy-salt")
		return "", nil, ErrBadCredentials
	}
	want := hashPassword(password, a.Salt)
	got, _ := hex.DecodeString(a.Hash)
	if subtle.ConstantTimeCompare(want, got) != 1 {
		return "", nil, ErrBadCredentials
	}
	switch a.Status {
	case StatusPending:
		return "", nil, ErrNotApproved
	case StatusRejected:
		return "", nil, ErrRejected
	}
	if a.Hash == "" {
		return "", nil, ErrDisabled
	}
	token = newID() + newID()
	s.sessions[token] = &session{Name: a.Name, Expires: time.Now().Add(30 * 24 * time.Hour)}
	return token, a, nil
}

func (s *accountStore) User(token string) (*Account, bool) {
	if token == "" {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.sessions[token]
	if !ok {
		return nil, false
	}
	if time.Now().After(sess.Expires) {
		delete(s.sessions, token)
		return nil, false
	}
	a, ok := s.accounts[strings.ToLower(sess.Name)]
	return a, ok
}

func (s *accountStore) Logout(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.sessions, token)
}

func (s *accountStore) Get(name string) (*Account, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[strings.ToLower(strings.TrimSpace(name))]
	return a, ok
}

// List returns copies, oldest first. The hash is stripped so an administrator's
// view of the list cannot leak anyone's password.
func (s *accountStore) List() []Account {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Account, 0, len(s.accounts))
	for _, a := range s.accounts {
		cp := *a
		cp.Hash = ""
		cp.Salt = ""
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// SetStatus is the approval gate. Only an administrator may call it; the
// handler enforces that, and it refuses to leave the daemon with no admin.
func (s *accountStore) SetStatus(name, status, by string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return fmt.Errorf("그런 계정이 없습니다: %s", name)
	}
	if status != StatusApproved && status != StatusRejected && status != StatusPending {
		return fmt.Errorf("알 수 없는 상태: %s", status)
	}
	if a.Role == RoleAdmin && status != StatusApproved {
		return fmt.Errorf("관리자는 승인을 해제할 수 없습니다. 다른 계정을 관리자로 만든 뒤에 하세요")
	}
	a.Status = status
	if status == StatusApproved {
		a.Approved = time.Now()
		a.ApprovedBy = by
	} else {
		a.Approved = time.Time{}
		a.ApprovedBy = ""
	}
	return s.save()
}

// SetRole promotes or demotes. Demoting the last administrator would lock
// everyone out of the daemon, so it is refused.
func (s *accountStore) SetRole(name, role, by string) error {
	if role != RoleAdmin && role != RoleMember {
		return fmt.Errorf("알 수 없는 권한: %s", role)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return fmt.Errorf("그런 계정이 없습니다: %s", name)
	}
	if a.Role == RoleAdmin && role != RoleAdmin {
		admins := 0
		for _, other := range s.accounts {
			if other.Role == RoleAdmin && other.Status == StatusApproved {
				admins++
			}
		}
		if admins <= 1 {
			return fmt.Errorf("마지막 관리자는 강등할 수 없습니다")
		}
	}
	a.Role = role
	if role == RoleAdmin && a.Status != StatusApproved {
		a.Status = StatusApproved
		a.Approved = time.Now()
		a.ApprovedBy = by
	}
	return s.save()
}

// Remove deletes an account, with the same last-administrator guard.
func (s *accountStore) Remove(name, by string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := strings.ToLower(strings.TrimSpace(name))
	a, ok := s.accounts[key]
	if !ok {
		return fmt.Errorf("그런 계정이 없습니다: %s", name)
	}
	if a.Role == RoleAdmin {
		admins := 0
		for _, other := range s.accounts {
			if other.Role == RoleAdmin && other.Status == StatusApproved {
				admins++
			}
		}
		if admins <= 1 {
			return fmt.Errorf("마지막 관리자는 삭제할 수 없습니다")
		}
	}
	delete(s.accounts, key)
	// A deleted account must not keep a live session.
	for token, sess := range s.sessions {
		if strings.EqualFold(sess.Name, name) {
			delete(s.sessions, token)
		}
	}
	return s.save()
}

// SetPassword lets a user change their own password, ending other sessions.
func (s *accountStore) SetPassword(name, password, keepToken string) error {
	if len(password) < minPasswordLen {
		return fmt.Errorf("비밀번호는 %d자 이상이어야 합니다", minPasswordLen)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.accounts[strings.ToLower(strings.TrimSpace(name))]
	if !ok {
		return fmt.Errorf("그런 계정이 없습니다: %s", name)
	}
	a.Salt = newSalt()
	a.Hash = hex.EncodeToString(hashPassword(password, a.Salt))
	// Every session but the one changing the password is cut: a leaked cookie
	// must not outlive the password it was issued for.
	for token, sess := range s.sessions {
		if token != keepToken && strings.EqualFold(sess.Name, name) {
			delete(s.sessions, token)
		}
	}
	return s.save()
}

// Pending counts accounts waiting on the administrator, for the header badge.
func (s *accountStore) Pending() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, a := range s.accounts {
		if a.Status == StatusPending {
			n++
		}
	}
	return n
}
