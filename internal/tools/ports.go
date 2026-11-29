package tools

import (
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Port tools answer the two questions a web project always asks: what is
// already listening, and how do I get this folder onto a port. The scanner is
// deliberately not a new dependency: `ss`, `netstat` or `lsof` is present on
// every platform this runs on, and each prints a line per socket.

// scannerOrder is tried in turn; the first one that exists wins.
func portScanner() (string, []string) {
	candidates := [][]string{
		{"ss", "-ltnpH"},
		{"ss", "-ltnH"},
		{"netstat", "-ltnp"},
		{"netstat", "-ltn"},
		{"lsof", "-nP", "-iTCP", "-sTCP:LISTEN"},
	}
	for _, c := range candidates {
		if path, err := exec.LookPath(c[0]); err == nil && path != "" {
			return c[0], c[1:]
		}
	}
	return "", nil
}

// scanListeningPorts returns every TCP socket in LISTEN state.
func scanListeningPorts(ctx context.Context) ([]listeningPort, error) {
	name, args := portScanner()
	if name == "" {
		return nil, fmt.Errorf("no port scanner found (ss, netstat or lsof)")
	}
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, name, args...).Output()
	// `ss` exits non-zero when a socket belongs to another user and -p cannot
	// read it; the listing itself is still valid, so parse what came back.
	if err != nil && len(out) == 0 {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	ports := parsePorts(name, string(out))
	sort.Slice(ports, func(i, j int) bool { return ports[i].Port < ports[j].Port })
	return ports, nil
}

// parsePorts understands the four output shapes above.
func parsePorts(tool, output string) []listeningPort {
	seen := map[int]*listeningPort{}
	add := func(p listeningPort) {
		if p.Port <= 0 {
			return
		}
		if prev, ok := seen[p.Port]; ok {
			if prev.Process == "" && p.Process != "" {
				prev.Process = p.Process
			}
			if prev.PID == 0 && p.PID != 0 {
				prev.PID = p.PID
			}
			return
		}
		cp := p
		seen[p.Port] = &cp
	}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "State") || strings.HasPrefix(line, "Proto") {
			continue
		}
		switch tool {
		case "ss":
			// LISTEN 0 511 0.0.0.0:8080 0.0.0.0:* users:(("node",pid=1234,fd=21))
			fields := strings.Fields(line)
			if len(fields) < 4 {
				continue
			}
			addr := fields[len(fields)-2]
			p := portFromAddress(addr)
			if p <= 0 {
				p = portFromAddress(fields[3])
			}
			lp := listeningPort{Port: p, Address: addr}
			if i := strings.Index(line, "users:("); i >= 0 {
				lp.Process, lp.PID = processFromUsers(line[i:])
			}
			add(lp)
		case "netstat":
			// LISTEN 0 128 0.0.0.0:22 0.0.0.0:*  users:(("sshd",pid=1,fd=3))
			// tcp   0  0 0.0.0.0:22  0.0.0.0:*  LISTEN  1234/sshd
			fields := strings.Fields(line)
			var addr, proc string
			for _, f := range fields {
				if strings.Contains(f, ":") && portFromAddress(f) > 0 {
					addr = f
					break
				}
			}
			for _, f := range fields {
				if strings.Contains(f, "/") {
					parts := strings.SplitN(f, "/", 2)
					if pid, err := strconv.Atoi(parts[0]); err == nil {
						proc = fmt.Sprintf("%s (pid %d)", parts[1], pid)
						lp := listeningPort{Port: portFromAddress(addr), Address: addr, Process: parts[1], PID: pid}
						add(lp)
					}
				}
			}
			if i := strings.Index(line, "users:("); i >= 0 {
				name, pid := processFromUsers(line[i:])
				add(listeningPort{Port: portFromAddress(addr), Address: addr, Process: name, PID: pid})
				continue
			}
			if proc == "" {
				add(listeningPort{Port: portFromAddress(addr), Address: addr})
			}
		case "lsof":
			// node  1234 user  21u  IPv4 0x…  0t0  TCP *:5173 (LISTEN)
			fields := strings.Fields(line)
			if len(fields) < 9 {
				continue
			}
			name := fields[0]
			pid, _ := strconv.Atoi(fields[1])
			addr := fields[8]
			if i := strings.Index(line, "TCP "); i >= 0 {
				rest := strings.TrimSpace(line[i+4:])
				addr, _, _ = strings.Cut(rest, " ")
			}
			add(listeningPort{Port: portFromAddress(addr), Address: addr, Process: name, PID: pid})
		}
	}
	out := make([]listeningPort, 0, len(seen))
	for _, p := range seen {
		out = append(out, *p)
	}
	return out
}

// portFromAddress extracts the port from "0.0.0.0:8080", "*:5173", "[::]:80"
// or "127.0.0.1.8080".
func portFromAddress(addr string) int {
	if addr == "" || addr == "*" || addr == "*:*" {
		return 0
	}
	if i := strings.LastIndex(addr, ":"); i >= 0 && i+1 < len(addr) {
		if p, err := strconv.Atoi(strings.TrimRight(addr[i+1:], "*")); err == nil {
			return p
		}
	}
	// BSD netstat uses a dot: 127.0.0.1.8080
	if i := strings.LastIndex(addr, "."); i >= 0 && i+1 < len(addr) {
		if p, err := strconv.Atoi(addr[i+1:]); err == nil {
			return p
		}
	}
	return 0
}

// processFromUsers reads `users:(("node",pid=1234,fd=21))`.
func processFromUsers(s string) (string, int) {
	name := ""
	pid := 0
	if i := strings.Index(s, "((\""); i >= 0 {
		rest := s[i+3:]
		if j := strings.Index(rest, "\""); j > 0 {
			name = rest[:j]
		}
	}
	if i := strings.Index(s, "pid="); i >= 0 {
		rest := s[i+4:]
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end > 0 {
			pid, _ = strconv.Atoi(rest[:end])
		}
	}
	return name, pid
}

// listPortsTool renders the LISTEN table for the model.
func (r *Registry) listPorts(ctx context.Context) (string, error) {
	ports, err := scanListeningPorts(ctx)
	if err != nil {
		return "", err
	}
	if len(ports) == 0 {
		return "no listening TCP ports", nil
	}
	var b strings.Builder
	b.WriteString("PORT   ADDRESS             PROCESS\n")
	for _, p := range ports {
		proc := p.Process
		if p.PID != 0 && proc != "" {
			proc = fmt.Sprintf("%s (pid %d)", proc, p.PID)
		} else if proc == "" && p.PID != 0 {
			proc = fmt.Sprintf("pid %d", p.PID)
		}
		line := fmt.Sprintf("%-6d %-19s %s", p.Port, p.Address, proc)
		if note := describePort(p.Port); note != "" && proc == "" {
			line += "  · " + note
		}
		b.WriteString(strings.TrimRight(line, " ") + "\n")
	}
	r.serve.mu.Lock()
	if cur := r.serve.server; cur != nil {
		b.WriteString("\n이 앱이 연 서버: " + cur.describe() + "\n")
	}
	r.serve.mu.Unlock()
	return b.String(), nil
}

// portFree reports whether nothing is listening on port.
func portFree(ctx context.Context, port int) bool {
	ports, err := scanListeningPorts(ctx)
	if err != nil {
		// Cannot prove it is free; let the bind decide.
		return true
	}
	for _, p := range ports {
		if p.Port == port {
			return false
		}
	}
	return true
}

// serveManager runs the static web server started by serve_ports.
type serveManager struct {
	mu     sync.Mutex
	server *staticServer
}

// staticServer is a running serve_ports instance.
type staticServer struct {
	root    string
	host    string
	port    int
	started time.Time
	stop    func()
}

func (s *staticServer) describe() string {
	return fmt.Sprintf("http://%s:%d  (문서 루트 %s, %s 전 시작)", s.host, s.port, s.root, time.Since(s.started).Round(time.Second))
}

// PortEntry is the public view of a listening socket, used by the TUI's /ports.
type PortEntry struct {
	Port    int
	Address string
	Process string
	PID     int
}

// ScanPorts lists listening TCP ports without needing a registry.
func ScanPorts(ctx context.Context) ([]PortEntry, error) {
	ports, err := scanListeningPorts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PortEntry, 0, len(ports))
	for _, p := range ports {
		out = append(out, PortEntry{Port: p.Port, Address: p.Address, Process: p.Process, PID: p.PID})
	}
	return out, nil
}
