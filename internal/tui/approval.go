package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/8dia479/EasyCodeAI/internal/agent"
)

// approvalBridge asks the user for consent from inside the agent goroutine and
// blocks until the TUI answers.
//
// The agent runs in a tea.Cmd (its own goroutine), so it cannot read keys
// directly. It sends a request message and waits on a channel; the Update loop
// renders the dialog and resolves that channel when the user presses y or n.
type approvalBridge struct {
	mu      sync.Mutex
	send    *sender
	pending chan bool
	// autoApprove is set by --approve-all / non-interactive runs so a
	// headless invocation cannot deadlock waiting for a human.
	autoApprove bool
	// remember records the user's "don't ask again for this tool" choice.
	remember map[string]bool
	// onCancel is called when the task is cancelled while a dialog is open.
	onCancel func()
}

func newApprovalBridge(s *sender) *approvalBridge {
	return &approvalBridge{send: s, remember: map[string]bool{}}
}

// approvalRequestMsg travels from the agent goroutine to the Update loop.
type approvalRequestMsg struct {
	req    agent.ApprovalRequest
	answer chan bool
}

// Request implements the agent's Approve callback contract.
func (b *approvalBridge) Request(req agent.ApprovalRequest) bool {
	if b.autoApprove {
		return true
	}
	b.mu.Lock()
	if b.remember[req.Tool] {
		b.mu.Unlock()
		return true
	}
	b.mu.Unlock()
	if b.send == nil || (b.send.p == nil && b.send.fn == nil) {
		// No UI attached: deny rather than block forever.
		return false
	}

	answer := make(chan bool, 1)
	b.mu.Lock()
	b.pending = answer
	b.mu.Unlock()
	b.send.send(approvalRequestMsg{req: req, answer: answer})

	ok := <-answer
	b.mu.Lock()
	b.pending = nil
	b.mu.Unlock()
	return ok
}

// Remember stores an "always allow this tool" decision.
func (b *approvalBridge) Remember(tool string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.remember[tool] = true
}

// Resolve answers a pending request. It is safe to call when nothing is
// pending (for example after a cancel) because it simply does nothing.
func (b *approvalBridge) Resolve(allow bool) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.pending == nil {
		return false
	}
	select {
	case b.pending <- allow:
	default:
	}
	return true
}

// HasPending reports whether a dialog is waiting for an answer.
func (b *approvalBridge) HasPending() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.pending != nil
}

// formatApproval renders the tool arguments as a short, readable detail block.
func formatApproval(req agent.ApprovalRequest) (string, string) {
	title := fmt.Sprintf("%s 도구 실행", req.Tool)
	switch req.Tool {
	case "write_file":
		title = "파일 쓰기"
	case "run_checks":
		title = "검사 명령 실행"
	case "run_shell":
		title = "터미널 명령 실행"
	case "serve_ports":
		title = "서버 포트 열기"
	case "list_ports":
		title = "포트 목록 확인"
	case "cad_model":
		title = "3D 모델 만들기"
	case "cad_export":
		title = "모델 검사·변환"
	case "scad_render":
		title = "OpenSCAD 렌더"
	case "scad_check":
		title = "SCAD 문법 검사"
	case "fit_check":
		title = "유격 검사"
	}
	detail := req.Reason
	if args := strings.TrimSpace(req.Arguments); args != "" {
		if len(args) > 400 {
			args = args[:400] + "…"
		}
		detail += "\n\n" + args
	}
	return title, detail
}

// handleApprovalRequestMsg installs the dialog for a request coming from the
// agent goroutine.
func (m *Model) handleApprovalRequestMsg(msg approvalRequestMsg) (tea.Model, tea.Cmd) {
	title, detail := formatApproval(msg.req)
	answer := msg.answer
	bridge := m.bridge
	if m.unattended {
		// Unattended mode was switched on: answer before the dialog is even
		// drawn, so a long task cannot stop at 3am waiting for a keypress.
		select {
		case answer <- true:
		default:
		}
		m.appendLine(dimStyle.Render("  ✓ 무인 모드: 자동 허용 (" + toolLabel(msg.req.Tool) + ")"))
		return m, nil
	}
	m.approval = &approvalState{
		tool:   msg.req.Tool,
		title:  title,
		detail: detail,
		allow: func(mm *Model) tea.Cmd {
			select {
			case answer <- true:
			default:
			}
			return nil
		},
		deny: func(mm *Model) tea.Cmd {
			select {
			case answer <- false:
			default:
			}
			return nil
		},
		denyNow: func() {
			select {
			case answer <- false:
			default:
			}
			if bridge != nil {
				bridge.Resolve(false)
			}
		},
	}
	m.screen = screenApproval
	return m, nil
}

// ── tool activity feed ──────────────────────────────────────────────────────

// toolMsg reports one tool call's progress to the UI.
type toolMsg struct {
	name, args, status, result string
}

// roundMsg marks the start of a model round.
type roundMsg struct{ round, max int }

// toolLabels gives each tool a short human name for the activity feed.
func toolLabel(name string) string {
	switch name {
	case "inspect_project":
		return "프로젝트 분석"
	case "list_files":
		return "파일 목록"
	case "search_files":
		return "파일 검색"
	case "read_file":
		return "파일 읽기"
	case "write_file":
		return "파일 쓰기"
	case "run_checks":
		return "검사 실행"
	case "run_shell":
		return "터미널"
	case "list_ports":
		return "포트 확인"
	case "serve_ports":
		return "서버 열기"
	case "cad_model":
		return "3D 모델 생성"
	case "cad_export":
		return "모델 검사"
	case "scad_render":
		return "3D 렌더"
	}
	return name
}

// applyToolEvent turns a tool callback into a step in the activity feed.
func (m *Model) applyToolEvent(msg toolMsg) {
	label := toolLabel(msg.name)
	switch msg.status {
	case "running":
		// Collapse consecutive "running" states of the same tool.
		m.pushStep("running", label+" 중…")
	case "done":
		m.markStepDone(label+" "+toolSummary(msg.name, msg.args, msg.result), "")
	case "failed":
		m.markStepFailed(label, msg.result)
	}
}

// toolSummary is what the activity feed says about a finished call. It must
// never be the tool's raw output: for read_file that is the file's contents,
// which belongs in the model's context, not on screen.
func toolSummary(name, args, result string) string {
	var in struct {
		Path  string `json:"path"`
		Query string `json:"query"`
	}
	_ = json.Unmarshal([]byte(args), &in)
	switch name {
	case "read_file":
		if in.Path != "" {
			return truncate(in.Path, 48)
		}
	case "list_files":
		if in.Path != "" {
			return truncate(in.Path, 48)
		}
	case "search_files":
		if in.Query != "" {
			return "\"" + truncate(in.Query, 40) + "\""
		}
	case "write_file":
		if in.Path != "" {
			return truncate(in.Path, 48)
		}
		if line := feedFirstLine(result); line != "" {
			return truncate(line, 48)
		}
		return ""
	default:
		return truncate(feedFirstLine(result), 48)
	}
	return truncate(feedFirstLine(result), 48)
}

func feedFirstLine(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return strings.TrimSpace(strings.SplitN(s, "\n", 2)[0])
}

// noteWrite records a successful write in the undo journal. The agent reports
// "Wrote <path>" and, when it replaced a file, the backup it made first.
func (m *Model) noteWrite(result string) {
	var path, backup string
	existed := false
	for _, line := range strings.Split(result, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Wrote "):
			path = strings.TrimSpace(strings.TrimPrefix(line, "Wrote "))
		case strings.Contains(line, "backed up to"):
			idx := strings.Index(line, "backed up to")
			backup = strings.TrimSpace(line[idx+len("backed up to"):])
			existed = true
		}
	}
	if path == "" {
		return
	}
	m.recordWrite(path, backup, existed)
}

func (m *Model) markStepDone(label, result string) {
	for i := len(m.steps) - 1; i >= 0; i-- {
		if m.steps[i].State == "running" {
			m.steps[i] = Step{State: "done", Text: label + summarySuffix(result)}
			return
		}
	}
	m.pushStep("done", label+summarySuffix(result))
}

func (m *Model) markStepFailed(label, result string) {
	for i := len(m.steps) - 1; i >= 0; i-- {
		if m.steps[i].State == "running" {
			m.steps[i] = Step{State: "failed", Text: label + summarySuffix(result)}
			return
		}
	}
	m.pushStep("failed", label+summarySuffix(result))
}

// summarySuffix keeps the feed to one short line, since the full tool output
// already lands in the transcript.
func summarySuffix(result string) string {
	result = strings.TrimSpace(result)
	if result == "" {
		return ""
	}
	line := strings.SplitN(result, "\n", 2)[0]
	line = strings.TrimSpace(line)
	if line == "" {
		return ""
	}
	return "  ·  " + truncate(line, 60)
}
