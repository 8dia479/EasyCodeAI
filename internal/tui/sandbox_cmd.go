package tui

// /connect, /list and /serve sandbox are the human side of the sandbox tools.
//
// The three commands answer the question the model's tools cannot: "which machine
// am I about to change, and is it still there?" Attaching prints what the machine
// reported, because a connection that only says "ok" hides a full disk.

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/8dia479/EasyCodeAI/internal/sandbox"
)

// handleConnect implements /connect: no arguments checks the model endpoint,
// host arguments attach a sandbox.
func (m *Model) handleConnect(args []string) (tea.Model, tea.Cmd) {
	host, port, user, name, jump := "", 0, "", "", ""
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-J", "--jump":
			if i+1 < len(args) {
				jump = args[i+1]
				i++
			}
		case "-n", "--name":
			if i+1 < len(args) {
				name = args[i+1]
				i++
			}
		default:
			a := args[i]
			if n, err := strconv.Atoi(a); err == nil && port == 0 {
				port = n
			} else if host == "" {
				host = a
			} else if user == "" {
				user = a
			}
		}
	}
	if host == "" {
		return m.connect()
	}
	if port == 0 {
		port = 22
	}
	if user == "" {
		user = "root"
	}
	if name == "" {
		name = host
	}
	m.appendLine(dimStyle.Render("연결하는 중… " + host + ":" + strconv.Itoa(port)))
	return m, func() tea.Msg {
		sb, err := sandbox.ConnectVia(host, port, user, name, jump)
		if err != nil {
			return sandboxMsg{err: err}
		}
		return sandboxMsg{sandbox: &sb}
	}
}

// handleSandboxList implements /list.
func (m *Model) handleSandboxList() (tea.Model, tea.Cmd) {
	st, err := sandboxOpen()
	if err != nil {
		m.appendLine(errStyle.Render("! " + err.Error()))
		m.appendLine("")
		return m, nil
	}
	all := st.Sandboxes
	m.appendLine(titleStyle.Render("샌드박스"))
	if len(all) == 0 {
		m.appendLine(dimStyle.Render("  없음 — /connect <IP> <포트> 로 추가하세요."))
		m.appendLine("")
		return m, nil
	}
	m.appendLine(dimStyle.Render(fmt.Sprintf("  %-16s %-24s %-9s %4s %10s %10s",
		"NAME", "ADDRESS", "ARCH", "CPU", "RAM FREE", "DISK FREE")))
	for _, sb := range all {
		mark := "  "
		if sb.Name == st.Active {
			mark = okStyle.Render("▸ ")
		}
		addr := fmt.Sprintf("%s:%d", sb.Host, sb.Port)
		line := mark + textStyle.Render(padRight(sb.Name, 16)) + " " +
			dimStyle.Render(padRight(addr, 24)) + " " +
			dimStyle.Render(padRight(sb.Arch, 9)) +
			fmt.Sprintf("%4d", sb.CPUs) +
			fmt.Sprintf(" %7d MB", sb.RAMFreeM) +
			fmt.Sprintf(" %7.1f GB", sb.DiskFreeG)
		m.appendLine(line)
	}
	m.appendLine("")
	m.appendLine(dimStyle.Render("  새로고침: /list refresh   선택: /connect <이름>"))
	m.appendLine("")
	return m, nil
}

// handleServeSandbox implements "/serve sandbox [포트]".
func (m *Model) handleServeSandbox(args []string) (tea.Model, tea.Cmd) {
	port := 8022
	for _, a := range args {
		if n, err := strconv.Atoi(a); err == nil {
			port = n
		}
	}
	st, err := sandboxOpen()
	if err != nil {
		m.appendLine(errStyle.Render("! " + err.Error()))
		m.appendLine("")
		return m, nil
	}
	sb, ok := st.Get(st.Active)
	if !ok {
		m.appendLine(warnStyle.Render("! 선택된 샌드박스가 없습니다.") +
			dimStyle.Render("  /connect <IP> <포트>"))
		m.appendLine("")
		return m, nil
	}
	m.appendLine(dimStyle.Render(fmt.Sprintf("%s 에서 easycode /serve sandbox %d 를 실행합니다…", sb.Name, port)))
	cmd := fmt.Sprintf("nohup ~/easycode /serve sandbox %d > ~/serve.log 2>&1 & sleep 1; sleep 1; head -2 ~/serve.log", port)
	return m, func() tea.Msg {
		code, out, err := sandboxExec(*sb, cmd, 30*time.Second)
		if err != nil {
			return sandboxMsg{err: err}
		}
		return sandboxMsg{out: out, code: code}
	}
}

// handleRun implements /run <command>.
func (m *Model) handleRun(args []string) (tea.Model, tea.Cmd) {
	command := strings.TrimSpace(strings.Join(args, " "))
	if command == "" {
		m.appendLine(dimStyle.Render("  사용법: /run <명령>"))
		m.appendLine("")
		return m, nil
	}
	st, err := sandboxOpen()
	if err != nil {
		m.appendLine(errStyle.Render("! " + err.Error()))
		m.appendLine("")
		return m, nil
	}
	sb, ok := st.Get(st.Active)
	if !ok {
		m.appendLine(warnStyle.Render("! 선택된 샌드박스가 없습니다."))
		m.appendLine("")
		return m, nil
	}
	m.appendLine(dimStyle.Render("$ " + command))
	return m, func() tea.Msg {
		code, out, err := sandboxExec(*sb, command, 180*time.Second)
		if err != nil {
			return sandboxMsg{err: err}
		}
		return sandboxMsg{out: out, code: code, ran: command}
	}
}

// sandboxOpen loads the store the CLI commands use, so /connect in the TUI and
// /connect on the command line never disagree about which machines exist.
func sandboxOpen() (*sandbox.Store, error) {
	return sandbox.Open()
}

func sandboxExec(sb sandbox.Sandbox, command string, timeout time.Duration) (int, string, error) {
	return sandbox.Exec(sb, command, timeout)
}

// handleSandboxCommand is /sandbox: one place for everything that touches
// another machine, so /serve can stay what it was - the project's web server.
//
//	/sandbox                 list
//	/sandbox use phone       select
//	/sandbox serve 8022      run the listener over there
//	/sandbox df -h           run a command over there
func (m *Model) handleSandboxCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		return m.handleSandboxList()
	}
	switch strings.ToLower(args[0]) {
	case "list", "ls", "목록":
		return m.handleSandboxList()
	case "use", "switch", "선택":
		if len(args) < 2 {
			m.appendLine(dimStyle.Render("  사용법: /sandbox use <이름>"))
			m.appendLine("")
			return m, nil
		}
		st, err := sandboxOpen()
		if err != nil {
			m.appendLine(errStyle.Render("! " + err.Error()))
			m.appendLine("")
			return m, nil
		}
		if err := st.SetActive(args[1]); err != nil {
			m.appendLine(errStyle.Render("! " + err.Error()))
			m.appendLine("")
			return m, nil
		}
		m.appendLine(okStyle.Render("✓ 이제 "+args[1]+" 에서 작업합니다."))
		m.appendLine("")
		return m, nil
	case "serve":
		return m.handleServeSandbox(args[1:])
	}
	return m.handleRun(args)
}
