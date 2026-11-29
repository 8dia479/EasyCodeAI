package tui

import (
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/8dia479/EasyCodeAI/internal/config"
)

// Waiting policy, seen from the UI. The rules live in one place
// (config.Timeouts, enforced by internal/nim) — this file only reports them,
// edits them, and shows the clock.

// timeoutKey maps a short CLI word to the struct field it edits.
type timeoutKey struct {
	key   string
	label string
	get   func(config.Timeouts) time.Duration
	set   func(*config.Timeouts, time.Duration)
	help  string
}

var timeoutKeys = []timeoutKey{
	{"first", "첫 응답 대기 (TTFT)",
		func(t config.Timeouts) time.Duration { return t.FirstToken },
		func(t *config.Timeouts, d time.Duration) { t.FirstToken = d },
		"모델이 요청을 받은 뒤 첫 토큰까지 기다리는 시간"},
	{"idle", "스트림 유휴",
		func(t config.Timeouts) time.Duration { return t.StreamIdle },
		func(t *config.Timeouts, d time.Duration) { t.StreamIdle = d },
		"토큰이 오다가 멈췄을 때 기다리는 시간"},
	{"connect", "연결",
		func(t config.Timeouts) time.Duration { return t.Connect },
		func(t *config.Timeouts, d time.Duration) { t.Connect = d },
		"API 서버와 연결(TCP/TLS)하는 시간"},
	{"task", "전체 작업",
		func(t config.Timeouts) time.Duration { return t.Task },
		func(t *config.Timeouts, d time.Duration) { t.Task = d },
		"한 작업 전체의 제한. 0 = 제한 없음"},
	{"list", "모델 목록",
		func(t config.Timeouts) time.Duration { return t.ModelList },
		func(t *config.Timeouts, d time.Duration) { t.ModelList = d },
		"GET /models 같은 짧은 메타데이터 요청"},
}

// /timeout — show the policy, or change one value.
func (m *Model) timeoutCommand(args []string) (tea.Model, tea.Cmd) {
	if len(args) == 0 {
		m.showTimeouts()
		return m, nil
	}
	key := strings.ToLower(args[0])
	var entry *timeoutKey
	for i := range timeoutKeys {
		if timeoutKeys[i].key == key {
			entry = &timeoutKeys[i]
			break
		}
	}
	if entry == nil {
		m.appendLine(errStyle.Render("알 수 없는 항목: " + args[0]))
		m.appendLine(dimStyle.Render("  사용법: /timeout [first|idle|connect|task|list] [값]"))
		m.appendLine(dimStyle.Render("  값 예: 300 (초), 90s, 5m, 0 (제한 없음)"))
		m.appendLine("")
		return m, nil
	}
	if len(args) < 2 {
		t := m.svc.Engine
		_ = t
		m.appendLine(titleStyle.Render(entry.label) +
			dimStyle.Render(fmt.Sprintf("  ·  %s", shortWait(entry.get(m.settings.TimeoutsOrDefault())))))
		m.appendLine(dimStyle.Render("  " + entry.help))
		m.appendLine(dimStyle.Render("  변경: /timeout " + entry.key + " 5m"))
		m.appendLine("")
		return m, nil
	}

	value, err := config.ParseTimeout(args[1])
	if err != nil {
		m.appendLine(errStyle.Render("값을 읽을 수 없습니다: " + err.Error()))
		m.appendLine("")
		return m, nil
	}
	next := m.settings.TimeoutsOrDefault()
	entry.set(&next, value)
	if err := next.Validate(); err != nil {
		m.appendLine(errStyle.Render("설정할 수 없습니다: " + err.Error()))
		m.appendLine("")
		return m, nil
	}
	m.settings.Timeouts = next
	if err := m.saveScope(true); err != nil {
		m.appendLine(warnStyle.Render("! 저장하지 못했습니다: " + err.Error()))
	}
	m.applyTimeouts()
	m.appendLine(okStyle.Render("✓ " + entry.label + " = " + shortWait(value)))
	m.appendLine(dimStyle.Render("  다음 요청부터 적용됩니다."))
	m.appendLine("")
	return m, nil
}

// showTimeouts prints the whole policy plus what is happening right now.
func (m *Model) showTimeouts() {
	t := m.settings.TimeoutsOrDefault()
	m.appendLine(titleStyle.Render("응답 대기 정책"))
	for _, line := range t.Describe() {
		m.appendLine(dimStyle.Render("  " + line))
	}
	m.appendLine("")
	m.appendLine(dimStyle.Render("  변경: /timeout first 5m   ·   /timeout task 0"))
	m.appendLine(dimStyle.Render("  파일: ~/.easycode/config.json 의 \"timeouts\""))
	m.appendLine("")
	if m.waiting != nil {
		m.appendLine(warnStyle.Render("  지금 대기 중: ") + textStyle.Render(m.waiting.Describe()))
		m.appendLine("")
	}
}

// applyTimeouts pushes the policy into the agent so it takes effect on the
// next request.
func (m *Model) applyTimeouts() {
	t := m.settings.TimeoutsOrDefault()
	if setter, ok := m.svc.Engine.(interface{ SetTimeouts(config.Timeouts) }); ok {
		setter.SetTimeouts(t)
	}
}

// ── live waiting clock ──────────────────────────────────────────────────────

// waitMsg is pushed from the agent goroutine while it waits for the model.
type waitMsg struct {
	phase  string
	waited time.Duration
}

// waitState is the on-screen clock.
type waitState struct {
	phase   string
	started time.Time
	waited  time.Duration
}

// Describe renders "first token · 01:42".
func (w *waitState) Describe() string {
	switch w.phase {
	case "first_token":
		return "모델 응답 대기 중 · 대기 " + clockOf(w.waited)
	case "stream_idle":
		return "스트리밍 중 · 마지막 토큰 " + clockOf(w.waited) + " 전"
	}
	return w.phase + " · " + clockOf(w.waited)
}

func clockOf(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	secs := int(d.Seconds())
	return fmt.Sprintf("%02d:%02d", secs/60, secs%60)
}

func shortWait(d time.Duration) string {
	if d <= 0 {
		return "제한 없음"
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%d분", int(d.Minutes()))
	}
	if d < time.Minute {
		return fmt.Sprintf("%d초", int(d.Seconds()))
	}
	return fmt.Sprintf("%d분 %d초", int(d.Minutes()), int(d.Seconds())%60)
}

// tickWait advances the clock on screen so the number moves even when the
// agent has nothing to say.
func (m *Model) tickWait() tea.Cmd {
	if m.waiting == nil {
		return nil
	}
	return tea.Tick(500*time.Millisecond, func(time.Time) tea.Msg { return waitTickMsg{} })
}

type waitTickMsg struct{}

// failHintFor explains the last failure in the terms the user needs: what
// happened, whether it was our limit or the network, and what to do.
func failHint(err error, t config.Timeouts) (string, string) {
	if err == nil {
		return "", ""
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "no token within"):
		return "첫 토큰 대기 시간 초과",
			fmt.Sprintf("서버가 요청을 받았지만 %s 동안 한 글자도 보내지 않았습니다.\n"+
				"  · 모델이 바쁘거나 대기열에 있을 수 있습니다: /retry 로 다시 보내세요\n"+
				"  · 더 오래 기다리려면: /timeout first 10m\n"+
				"  · 지금 한도: %s", shortWait(t.FirstToken), shortWait(t.FirstToken))
	case strings.Contains(msg, "mid-stream"):
		return "스트리밍 중 응답 중단",
			fmt.Sprintf("토큰이 오다가 %s 동안 멈췄습니다. 이미 받은 내용은 보존됩니다.\n"+
				"  · /retry 로 다시 시도하거나 /timeout idle 로 한도를 조정하세요 (현재 %s)",
				shortWait(t.StreamIdle), shortWait(t.StreamIdle))
	case strings.Contains(msg, "connection dropped"):
		return "연결 끊김",
			"스트리밍 도중 연결이 종료되었습니다. 네트워크 상태를 확인하고 /retry 하세요."
	case strings.Contains(msg, "cannot reach the API"):
		return "API 서버 연결 실패",
			"서버에 접속하지 못했습니다. 주소·네트워크를 확인하세요 (/connect 로 재확인, /timeout connect 로 연결 한도 조정)."
	case strings.Contains(msg, "HTTP "):
		return "API 서버가 오류를 반환",
			"요청 자체가 거부되었습니다. 모델 이름과 권한을 확인하세요 (/model, /models)."
	case strings.Contains(msg, "context deadline exceeded"):
		return "전체 작업 제한 시간 초과",
			"설정한 전체 작업 한도에 도달했습니다. /timeout task 0 으로 제한을 없앨 수 있습니다."
	case strings.Contains(msg, "context canceled"), strings.Contains(msg, "interrupted"):
		return "", ""
	}
	return "", ""
}

// retryLast re-sends the last request. The conversation lives in the
// checkpoint, so a retry continues instead of restarting: already-finished
// tool calls are not executed again.
func (m *Model) retryLast() (tea.Model, tea.Cmd) {
	if m.running {
		// Checked before anything else: a second task must never start while
		// one is running, whatever the user has queued.
		m.appendLine(warnStyle.Render("! 이미 작업이 실행 중입니다. Ctrl+C 로 취소한 뒤 다시 시도하세요."))
		m.appendLine("")
		return m, nil
	}
	if m.lastPrompt == "" && !m.lastResume {
		m.appendLine(dimStyle.Render("다시 보낼 요청이 없습니다."))
		m.appendLine("")
		return m, nil
	}
	if m.lastResume {
		m.appendLine(okStyle.Render("↻ 마지막 요청을 다시 보냅니다."))
		m.appendLine("")
		return m, m.startTask("", true)
	}
	m.appendLine(okStyle.Render("↻ 마지막 요청을 다시 보냅니다."))
	m.appendLine("")
	// Resume rather than start: the checkpoint holds the messages and the tool
	// results already produced for this task.
	return m, m.startTask("", true)
}
