package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ShellTools adds three things the agent could not do before: run a command in
// the project, list the ports something is listening on, and start a web app so
// the user can open it in a browser.
//
// Everything runs inside the workspace and with a bounded lifetime. A coding
// agent that cannot run `npm test`, `git status` or a build is a chat window,
// which is what users kept reporting: the model said it could not use the
// terminal at all.

// maxShellOutput bounds what one command may return to the model. A runaway
// build log must not eat the whole context window.
const maxShellOutput = 256 << 10

// defaultShellTimeout is how long one command may run.
const defaultShellTimeout = 120 * time.Second

// maxShellTimeout caps a caller-supplied timeout so a forgotten number cannot
// pin a task forever.
const maxShellTimeout = 10 * time.Minute

// shellSpec picks the command interpreter for this platform.
func shellSpec() (string, []string) {
	if runtime.GOOS == "windows" {
		if exe := os.Getenv("COMSPEC"); exe != "" {
			return exe, []string{"/c"}
		}
		return "cmd.exe", []string{"/c"}
	}
	shell := os.Getenv("SHELL")
	if shell == "" {
		shell = "/bin/sh"
	}
	return shell, []string{"-c"}
}

// runShell executes a command line in the workspace root.
func (r *Registry) runShell(ctx context.Context, input map[string]any) (string, error) {
	command, _ := input["command"].(string)
	command = strings.TrimSpace(command)
	if command == "" {
		return "", fmt.Errorf("command is required")
	}
	if len(command) > 8192 {
		return "", fmt.Errorf("command exceeds 8192 bytes")
	}
	timeout := defaultShellTimeout
	if _, ok := input["timeout_seconds"]; ok {
		secs, err := intArgument(input, "timeout_seconds", int(defaultShellTimeout/time.Second))
		if err != nil {
			return "", err
		}
		if secs <= 0 {
			return "", fmt.Errorf("timeout_seconds must be positive")
		}
		timeout = time.Duration(secs) * time.Second
		if timeout > maxShellTimeout {
			timeout = maxShellTimeout
		}
	}
	dir := r.ws.Root
	if sub := strings.TrimSpace(mustString(input["cwd"])); sub != "" && sub != "." && sub != "./" {
		var err error
		dir, err = r.ws.Resolve(sub)
		if err != nil {
			return "", err
		}
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	exe, args := shellSpec()
	cmd := exec.CommandContext(runCtx, exe, append(args, command)...)
	cmd.Dir = dir
	cmd.Env = shellEnv()
	// No stdin: a command that waits for input would hang until the timeout,
	// and the agent is the one who should decide what to type.
	cmd.Stdin = strings.NewReader("")
	output := &limitedBuffer{max: maxShellOutput}
	cmd.Stdout = output
	cmd.Stderr = output

	start := time.Now()
	err := cmd.Run()
	elapsed := time.Since(start)
	body := output.String()
	status := fmt.Sprintf("exit=0 (%s)", elapsed.Round(time.Millisecond))
	if err != nil {
		if runCtx.Err() == context.DeadlineExceeded {
			return body, fmt.Errorf("command timed out after %s; output so far:\n%s", timeout, body)
		}
		status = fmt.Sprintf("%s: %v", err, elapsed.Round(time.Millisecond))
	}
	if strings.TrimSpace(body) == "" {
		body = "(no output)"
	}
	return fmt.Sprintf("%s\n%s", status, body), nil
}

// mustString reads an optional JSON string field.
func mustString(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

// shellEnv keeps the user's environment. Unlike the Go check runner this runs
// ordinary project commands, which need PATH, HOME, proxies, JAVA_HOME and the
// rest; hiding them would make `npm` and `gradle` fail in ways nobody can fix.
func shellEnv() []string {
	env := os.Environ()
	// Terminal queries are a trap for a non-interactive child.
	var out []string
	for _, item := range env {
		key, _, _ := strings.Cut(item, "=")
		switch key {
		case "TERM", "COLORTERM", "DISPLAY":
			continue
		}
		out = append(out, item)
	}
	out = append(out, "TERM=dumb", "NO_COLOR=1", "CI=1")
	return out
}

// listeningPort describes one server socket.
type listeningPort struct {
	Port    int    `json:"port"`
	Address string `json:"address"`
	Process string `json:"process,omitempty"`
	PID     int    `json:"pid,omitempty"`
	Command string `json:"command,omitempty"`
}

// describePort labels well-known development ports so the model does not have
// to guess whether 5173 matters.
func describePort(p int) string {
	switch p {
	case 3000:
		return "개발 서버 기본값 (React/Next dev)"
	case 5173:
		return "Vite"
	case 8080, 8000:
		return "일반 웹 서버"
	case 4200:
		return "Angular"
	case 5000:
		return "Flask"
	case 8888:
		return "Jupyter"
	case 22:
		return "SSH"
	}
	return ""
}

// absWorkspacePath is a helper for the tools that need to print a real path.
func absWorkspacePath(root, rel string) string {
	if rel == "" || rel == "." {
		return root
	}
	return filepath.Join(root, rel)
}
