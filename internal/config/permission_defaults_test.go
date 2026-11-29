package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestOldConfigKeepsAskingOn: a config file written before ask_approval and
// serve_ports existed must not decode as "never ask" and "no ports".
func TestOldConfigKeepsAskingOn(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	old := `{"model":"moonshotai/kimi-k3.1-pro","effort":"high",
	  "permissions":{"read_files":true,"write_files":true,"delete_files":true,"run_shell":true,"network":true}}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := readSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Permissions.AskApproval {
		t.Fatal("ask_approval defaulted to false for an old config")
	}
	if !s.Permissions.ServePorts {
		t.Fatal("serve_ports defaulted to false for an old config")
	}
	if !s.Permissions.RunShell {
		t.Fatal("an existing permission was lost")
	}
}

// TestExplicitOffSurvives: turning asking off must persist as off.
func TestExplicitOffSurvives(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	body := `{"permissions":{"read_files":true,"write_files":true,"run_shell":true,"serve_ports":false,"ask_approval":false}}`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := readSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Permissions.AskApproval {
		t.Fatal("explicit ask_approval=false was overridden")
	}
	if s.Permissions.ServePorts {
		t.Fatal("explicit serve_ports=false was overridden")
	}
}
