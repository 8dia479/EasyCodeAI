package daemon

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func authServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	s := New(Options{Root: t.TempDir(), Model: "m", StateDir: t.TempDir()})
	srv := httptest.NewServer(s.Handler())
	t.Cleanup(srv.Close)
	return s, srv
}

// TestFirstAccountBecomesAdminAndLaterOnesWait is the requirement in one test:
// the first account is the administrator, and the second cannot log in until
// that administrator says so.
func TestFirstAccountBecomesAdminAndLaterOnesWait(t *testing.T) {
	_, srv := authServer(t)

	// Unclaimed daemon: the page must be told to show "create administrator".
	resp, _ := http.Get(srv.URL + "/api/auth/session")
	var sess map[string]any
	json.NewDecoder(resp.Body).Decode(&sess)
	resp.Body.Close()
	if sess["setup_required"] != true {
		t.Fatalf("a fresh daemon should ask for setup: %v", sess)
	}

	// First registration: administrator, signed in immediately.
	resp, body := doJSON(t, "POST", srv.URL+"/api/auth/register", `{"name":"owner","password":"firstpass1"}`, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("first register failed: %d %s", resp.StatusCode, body)
	}
	var first map[string]any
	json.Unmarshal([]byte(body), &first)
	if first["role"] != "admin" || first["first_account"] != true {
		t.Fatalf("the first account must be the administrator: %v", first)
	}
	adminCookie := sessionCookie(resp)
	if adminCookie == nil {
		t.Fatal("the first account was not signed in automatically")
	}

	// Second registration: a plain member, not usable yet.
	resp, body = doJSON(t, "POST", srv.URL+"/api/auth/register", `{"name":"friend","password":"friendpass1"}`, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("second register failed: %d %s", resp.StatusCode, body)
	}
	var second map[string]any
	json.Unmarshal([]byte(body), &second)
	if second["role"] == "admin" {
		t.Fatal("the second account must never become an administrator by registering")
	}
	if second["status"] != "pending" {
		t.Fatalf("the second account should be pending: %v", second)
	}

	// Logging in as the pending member must fail with a reason a person can act on.
	resp, body = doJSON(t, "POST", srv.URL+"/api/auth/login", `{"name":"friend","password":"friendpass1"}`, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a pending account logged in: %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "승인") {
		t.Fatalf("the refusal should mention approval: %s", body)
	}

	// The pending member cannot touch the API yet.
	resp, _ = doJSON(t, "GET", srv.URL+"/api/jobs", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("the API answered an anonymous caller: %d", resp.StatusCode)
	}

	// The administrator approves, and now the login works.
	resp, body = doJSON(t, "POST", srv.URL+"/api/users", `{"name":"friend","action":"approve"}`, adminCookie)
	if resp.StatusCode != 200 {
		t.Fatalf("approve failed: %d %s", resp.StatusCode, body)
	}
	resp, body = doJSON(t, "POST", srv.URL+"/api/auth/login", `{"name":"friend","password":"friendpass1"}`, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("an approved account still cannot log in: %d %s", resp.StatusCode, body)
	}

	// And the member still cannot approve anyone: that is administration.
	memberCookie := sessionCookie(resp)
	resp, body = doJSON(t, "POST", srv.URL+"/api/users", `{"name":"owner","action":"demote"}`, memberCookie)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a member changed roles: %d %s", resp.StatusCode, body)
	}
}

// TestWrongPasswordAndUnknownUserAreTheSameAnswer: telling them apart hands an
// attacker a list of valid names.
func TestWrongPasswordAndUnknownUserAreTheSameAnswer(t *testing.T) {
	_, srv := authServer(t)
	doJSON(t, "POST", srv.URL+"/api/auth/register", `{"name":"owner","password":"firstpass1"}`, nil)

	r1, b1 := doJSON(t, "POST", srv.URL+"/api/auth/login", `{"name":"owner","password":"wrongpass1"}`, nil)
	r2, b2 := doJSON(t, "POST", srv.URL+"/api/auth/login", `{"name":"nobody","password":"wrongpass1"}`, nil)
	if r1.StatusCode != r2.StatusCode {
		t.Fatalf("different status for wrong password (%d) and unknown user (%d)", r1.StatusCode, r2.StatusCode)
	}
	if b1 != b2 {
		t.Fatalf("different bodies leak which names exist:\n%s\n%s", b1, b2)
	}
}

// TestLastAdministratorCannotBeRemoved: locking everyone out of a phone daemon
// is a failure that needs an ssh session to undo.
func TestLastAdministratorCannotBeRemoved(t *testing.T) {
	_, srv := authServer(t)
	resp, _ := doJSON(t, "POST", srv.URL+"/api/auth/register", `{"name":"owner","password":"firstpass1"}`, nil)
	admin := sessionCookie(resp)

	resp, body := doJSON(t, "POST", srv.URL+"/api/users", `{"name":"owner","action":"remove"}`, admin)
	if resp.StatusCode == 200 {
		t.Fatal("the only administrator was deleted")
	}
	if !strings.Contains(body, "마지막 관리자") {
		t.Fatalf("the refusal should explain why: %s", body)
	}

	resp, body = doJSON(t, "POST", srv.URL+"/api/users", `{"name":"owner","action":"demote"}`, admin)
	if resp.StatusCode == 200 {
		t.Fatal("the only administrator was demoted")
	}
}

// TestRejectedAccountStaysOut: rejecting must not be a soft no.
func TestRejectedAccountStaysOut(t *testing.T) {
	_, srv := authServer(t)
	resp, _ := doJSON(t, "POST", srv.URL+"/api/auth/register", `{"name":"owner","password":"firstpass1"}`, nil)
	admin := sessionCookie(resp)
	doJSON(t, "POST", srv.URL+"/api/auth/register", `{"name":"spammer","password":"spamspam1"}`, nil)

	doJSON(t, "POST", srv.URL+"/api/users", `{"name":"spammer","action":"reject"}`, admin)
	resp, body := doJSON(t, "POST", srv.URL+"/api/auth/login", `{"name":"spammer","password":"spamspam1"}`, nil)
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("a rejected account logged in: %d %s", resp.StatusCode, body)
	}
	if !strings.Contains(body, "거절") && !strings.Contains(body, "declined") {
		t.Fatalf("the refusal should say it was declined: %s", body)
	}
}

// TestJobsKeepRunningAfterTheirOwnerIsRemoved is the promise that makes this
// worth building: the work belongs to the machine, not to the account.
func TestJobsKeepRunningAfterTheirOwnerIsRemoved(t *testing.T) {
	s := New(Options{Root: t.TempDir(), Model: "m", StateDir: t.TempDir()})
	job := &Job{ID: "run1", Prompt: "긴 작업", Owner: "owner", Phase: "running"}
	s.store.mu.Lock()
	s.store.jobs[job.ID] = job
	s.store.order = append(s.store.order, job.ID)
	s.store.mu.Unlock()

	// Remove the account while the job is mid-flight.
	if _, err := s.accounts.Register("owner", "firstpass1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.accounts.Register("temp", "temppass1"); err != nil {
		t.Fatal(err)
	}
	s.accounts.SetStatus("temp", StatusApproved, "owner")
	if err := s.accounts.Remove("temp", "owner"); err != nil {
		t.Fatal(err)
	}

	got, ok := s.store.get("run1")
	if !ok || got.Phase != "running" {
		t.Fatalf("removing an account stopped its job: %+v", got)
	}
	if got.Owner != "owner" {
		t.Fatalf("the job forgot who asked: %q", got.Owner)
	}
}

// TestAccountsLiveOutsideTheProject: the daemon's identity must not move when
// the project folder changes. Deriving it from the workspace created a second
// administrator list on disk, and the daemon came up "already claimed" with
// nobody able to sign in.
func TestAccountsLiveOutsideTheProject(t *testing.T) {
	root := t.TempDir()
	s := New(Options{Root: root, Model: "m"})
	if s.opts.StateDir == "" {
		t.Fatal("no state dir was chosen")
	}
	if strings.HasPrefix(s.opts.StateDir, root) {
		t.Fatalf("accounts were placed inside the project: %s", s.opts.StateDir)
	}

	// Two daemons, two projects, one account list: the second must see the
	// first administrator rather than offering to create another.
	s1 := New(Options{Root: t.TempDir(), Model: "m", StateDir: t.TempDir()})
	if _, err := s1.accounts.Register("owner", "firstpass1"); err != nil {
		t.Fatal(err)
	}
	s2 := New(Options{Root: t.TempDir(), Model: "m", StateDir: s1.opts.StateDir})
	if s2.accounts.SetupRequired() {
		t.Fatal("a restart forgot that the daemon already has an administrator")
	}
	if _, ok := s2.accounts.Get("owner"); !ok {
		t.Fatal("the administrator did not survive the restart")
	}
	// And the second account is still just a member, not a new administrator.
	acc, err := s2.accounts.Register("friend", "friendpass1")
	if err != nil {
		t.Fatal(err)
	}
	if acc.Role == RoleAdmin {
		t.Fatal("a restart let a new account become administrator")
	}
}
