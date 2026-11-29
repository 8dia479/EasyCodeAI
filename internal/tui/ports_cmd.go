package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// /ports and /serve are the human side of the two web-server tools. The agent
// can open a port itself, but a person watching a task should not have to ask
// the model where the app is — typing /ports shows what is listening, and
// /serve starts a static server for the project root.

// handlePorts implements /ports.
func (m *Model) handlePorts() (tea.Model, tea.Cmd) {
	ports, err := scanPorts(m.svc.Root)
	if err != nil {
		m.appendLine(errStyle.Render("! 포트를 확인하지 못했습니다: " + err.Error()))
		m.appendLine("")
		return m, nil
	}
	m.appendLine(titleStyle.Render("사용 중인 포트"))
	if len(ports) == 0 {
		m.appendLine(dimStyle.Render("  없음"))
	}
	for _, p := range ports {
		row := "  " + okStyle.Render(padLeft(itoa(p.Port), 5)) + "  " + dimStyle.Render(padRight(p.process(), 24))
		if note := portHint(p.Port); note != "" {
			row += "  " + mutedStyle.Render(note)
		}
		m.appendLine(strings.TrimRight(row, " "))
	}
	if srv := m.serveStatus(); srv != "" {
		m.appendLine("")
		m.appendLine(okStyle.Render("  ▸ 열려 있는 앱: ") + textStyle.Render(srv))
	}
	m.appendLine("")
	// A phone-bound server needs one more step explained: the terminal kills
	// background processes when it is closed, so the app is reachable while
	// this window is open.
	m.appendLine(dimStyle.Render("  포트는 이 창이 열려 있는 동안 유지됩니다."))
	m.appendLine(dimStyle.Render("  웹 앱 열기: /serve   ·   닫기: /serve 중지"))
	m.appendLine("")
	return m, nil
}

// handleServe implements /serve [중지|포트].
func (m *Model) handleServe(args []string) (tea.Model, tea.Cmd) {
	action := "start"
	port := 0
	for _, a := range args {
		switch strings.ToLower(strings.TrimSpace(a)) {
		case "stop", "off", "중지", "닫기":
			action = "stop"
		default:
			if n, err := strconv.Atoi(a); err == nil {
				port = n
			}
		}
	}
	if action == "stop" {
		out, err := m.executeTool("serve_ports", `{"action":"stop"}`)
		if err != nil {
			m.appendLine(errStyle.Render("! " + out))
		} else if strings.HasPrefix(out, "stopped") {
			m.appendLine(okStyle.Render("✓ 웹 서버를 닫았습니다."))
		} else {
			m.appendLine(dimStyle.Render("  열려 있는 서버가 없습니다."))
		}
		m.appendLine("")
		return m, nil
	}
	if !m.settings.Permissions.ServePorts {
		m.appendLine(warnStyle.Render("! '서버 포트 열기' 권한이 꺼져 있습니다.") +
			dimStyle.Render("  /permissions serve_ports on"))
		m.appendLine("")
		return m, nil
	}
	entry := "index.html"
	root := "."
	if _, err := os.Stat(filepath.Join(m.svc.Root, entry)); err != nil {
		entry = ""
	}
	argsJSON := fmt.Sprintf(`{"root":%q`, root)
	if entry != "" {
		argsJSON += fmt.Sprintf(`,"entry":%q`, entry)
	}
	if port > 0 {
		argsJSON += fmt.Sprintf(`,"port":%d`, port)
	}
	argsJSON += "}"
	out, err := m.executeTool("serve_ports", argsJSON)
	if err != nil {
		m.appendLine(errStyle.Render("! 서버를 열지 못했습니다: " + out))
		m.appendLine("")
		return m, nil
	}
	m.appendLine(okStyle.Render("✓ 웹 서버를 열었습니다."))
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "serving ") {
			// "serving . on http://localhost:8080" — the URL is the news.
			if i := strings.Index(line, "http://"); i >= 0 {
				m.appendLine("  " + titleStyle.Render(line[i:]))
				continue
			}
		}
		if strings.HasPrefix(line, "open from another device: ") {
			m.appendLine("  " + okStyle.Render(strings.TrimPrefix(line, "open from another device: ")) + dimStyle.Render("  (다른 기기에서 접속)"))
			continue
		}
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "press nothing") {
			continue
		}
		m.appendLine(dimStyle.Render("  " + line))
	}
	m.appendLine(dimStyle.Render("  닫기: /serve 중지"))
	m.appendLine("")
	return m, nil
}

// executeTool runs one tool through the live engine.
func (m *Model) executeTool(name, args string) (string, error) {
	if m.svc.Engine == nil {
		return "engine unavailable", fmt.Errorf("engine unavailable")
	}
	runner, ok := m.svc.Engine.(interface {
		RunTool(name, args string) (string, error)
	})
	if !ok {
		return "이 빌드에서는 도구를 직접 실행할 수 없습니다", fmt.Errorf("tool runner unavailable")
	}
	return runner.RunTool(name, args)
}

// serveStatus describes the server the tools currently hold open.
func (m *Model) serveStatus() string {
	runner, ok := m.svc.Engine.(interface {
		ServeStatus() string
	})
	if !ok {
		return ""
	}
	return runner.ServeStatus()
}

// portHint names the services people actually bump into.
func portHint(port int) string {
	switch port {
	case 22:
		return "SSH"
	case 3000:
		return "개발 서버"
	case 5173:
		return "Vite"
	case 4200:
		return "Angular"
	case 5000:
		return "Flask"
	case 8000, 8080:
		return "웹 서버"
	case 8888:
		return "Jupyter"
	}
	return ""
}

// padLeft right-aligns a string in n cells.
func padLeft(s string, n int) string {
	for len(s) < n {
		s = " " + s
	}
	return s
}
