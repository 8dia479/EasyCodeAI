package sandbox

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func tempStore(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("EASYCODE_HOME", dir)
	s, err := Open()
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s
}

func TestAddAndGet(t *testing.T) {
	s := tempStore(t)
	if err := s.Add(Sandbox{Host: "10.0.0.5", Port: 2222, User: "me", Name: "box"}); err != nil {
		t.Fatalf("Add: %v", err)
	}
	got, ok := s.Get("box")
	if !ok {
		t.Fatal("Get(box) missed the sandbox we just added")
	}
	if got.Port != 2222 || got.User != "me" {
		t.Fatalf("stored %+v, want port 2222 user me", got)
	}
	if got.ID == "" {
		t.Fatal("Add must fill in an ID")
	}
}

func TestAddReplacesSameName(t *testing.T) {
	s := tempStore(t)
	_ = s.Add(Sandbox{Host: "10.0.0.5", Port: 22, User: "a", Name: "box"})
	_ = s.Add(Sandbox{Host: "10.0.0.6", Port: 22, User: "a", Name: "box"})
	if len(s.Sandboxes) != 1 {
		t.Fatalf("have %d sandboxes, want 1 - a repeated name must replace, not duplicate", len(s.Sandboxes))
	}
	if s.Sandboxes[0].Host != "10.0.0.6" {
		t.Fatalf("host is %s, want the newer 10.0.0.6", s.Sandboxes[0].Host)
	}
}

func TestPersistRoundTrip(t *testing.T) {
	s := tempStore(t)
	_ = s.Add(Sandbox{Host: "10.0.0.5", Port: 22, User: "me", Name: "box", Jump: "jump@1.2.3.4:8022"})
	if err := s.SetActive("box"); err != nil {
		t.Fatalf("SetActive: %v", err)
	}

	again, err := Open()
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	got, ok := again.Get("box")
	if !ok {
		t.Fatal("the sandbox did not survive a reopen")
	}
	if got.Jump != "jump@1.2.3.4:8022" {
		t.Fatalf("jump host lost: %q", got.Jump)
	}
	if again.Active != "box" {
		t.Fatalf("active is %q, want box", again.Active)
	}
}

func TestRemoveClearsActive(t *testing.T) {
	s := tempStore(t)
	_ = s.Add(Sandbox{Host: "10.0.0.5", Name: "box"})
	_ = s.SetActive("box")
	if !s.Remove("box") {
		t.Fatal("Remove reported no such sandbox")
	}
	if s.Active != "" {
		t.Fatalf("active is %q after removing it, want empty", s.Active)
	}
}

func TestSetActiveRejectsUnknown(t *testing.T) {
	s := tempStore(t)
	if err := s.SetActive("ghost"); err == nil {
		t.Fatal("SetActive accepted a sandbox that does not exist")
	}
}

func TestAddRequiresHost(t *testing.T) {
	s := tempStore(t)
	if err := s.Add(Sandbox{Name: "nohost"}); err == nil {
		t.Fatal("Add accepted an empty host")
	}
}

// A dead sandbox must be reported, never returned as an error: /list has to show
// unreachable machines rather than fail.
func TestProbeReportsUnreachable(t *testing.T) {
	sb := Sandbox{Host: "127.0.0.1", Port: 1, User: "nobody"}
	Probe(&sb)
	if sb.Reachable {
		t.Fatal("probed port 1 and called it reachable")
	}
	if sb.Error == "" {
		t.Fatal("an unreachable sandbox must carry an error string for /list to print")
	}
}

// Discover must classify a real listener and ignore a closed port.
func TestDiscoverFindsEasycodeListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("cannot listen:", err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			buf := make([]byte, 128)
			_, _ = conn.Read(buf)
			conn.Write([]byte("HTTP/1.0 200 OK\r\n\r\neasycode-sandbox"))
			conn.Close()
		}
	}()

	got := probeCandidate("127.0.0.1", port, 500*time.Millisecond)
	if got == nil {
		t.Fatal("probeCandidate missed a listener that answers as easycode-sandbox")
	}
	if got.Kind != "easycode" {
		t.Fatalf("kind is %q, want easycode", got.Kind)
	}
}

func TestProbeCandidateIgnoresClosedPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skip("cannot listen:", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	if got := probeCandidate("127.0.0.1", port, 300*time.Millisecond); got != nil {
		t.Fatalf("a closed port was reported as a sandbox: %+v", got)
	}
}

func TestStoreFilePermissions(t *testing.T) {
	s := tempStore(t)
	_ = s.Add(Sandbox{Host: "10.0.0.5", Name: "box"})
	info, err := os.Stat(filepath.Join(os.Getenv("EASYCODE_HOME"), "sandboxes.json"))
	if err != nil {
		t.Fatalf("stat: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("store mode is %o, want 600 - it holds ssh targets", perm)
	}
}

func TestSSHCmdUsesJumpWhenSet(t *testing.T) {
	cmd := sshCmd(Sandbox{Host: "10.0.0.5", Port: 9022, User: "u", Jump: "j@1.2.3.4:8022"}, "true")
	joined := ""
	for _, a := range cmd.Args {
		joined += a + " "
	}
	for _, want := range []string{"-J", "j@1.2.3.4:8022", "-p", "9022", "-l", "u", "10.0.0.5"} {
		if !contains(joined, want) {
			t.Fatalf("ssh args missing %q: %s", want, joined)
		}
	}
	_ = strconv.Itoa
	_ = json.Marshal
}

func contains(hay, needle string) bool {
	for i := 0; i+len(needle) <= len(hay); i++ {
		if hay[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}
