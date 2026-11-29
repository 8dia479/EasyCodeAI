package tui

import (
	"fmt"
	"os"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/mattn/go-runewidth"

	"github.com/8dia479/EasyCodeAI/internal/session"
)

// Chats, the way a chat app does it.
//
// A project keeps its conversations; /chats lists them the way a sidebar does
// (title, last answer, when), and picking one opens it and shows the messages
// that are already there. There is nothing to "recover": the conversation was
// never lost, it is simply the history of that chat.

// chatTitle is what a conversation is called in the list: the first thing the
// user asked, which is how people remember a chat.
func chatTitle(rec session.Record) string {
	turns, err := session.Transcript(rec.Path)
	if err == nil {
		for _, t := range turns {
			if t.User != "" {
				return session.LastTextOf(t.User)
			}
		}
	}
	if rec.Task != "" {
		return session.LastTextOf(rec.Task)
	}
	return "새 대화"
}

// openChats lists the project's conversations.
func (m *Model) openChats() (tea.Model, tea.Cmd) {
	records, err := session.List(m.sessionsDir())
	if err != nil {
		m.appendLine(errStyle.Render("대화 목록을 읽지 못했습니다: " + err.Error()))
		m.appendLine("")
		return m, nil
	}
	if len(records) == 0 {
		m.appendLine(dimStyle.Render("아직 대화가 없습니다. 메시지를 보내면 여기에 쌓입니다."))
		m.appendLine("")
		return m, nil
	}
	m.screen = screenSessions
	m.picker = picker{title: "대화 — " + m.proj.Name}
	for i, r := range records {
		label := chatTitle(r)
		if r.Key == m.sessionKey {
			label = "● " + label
		}
		// Second line: the last thing the assistant said, then the size and
		// age. That is the whole point of a chat list.
		desc := r.LastReply
		if desc == "" {
			desc = "(답변 없음)"
		}
		m.picker.items = append(m.picker.items, Match{
			Kind:  "session",
			Label: label,
			Desc:  session.LastTextOf(desc),
			Group: relativeTime(r.UpdatedAt),
			Value: r.Key,
		})
		if r.Key == m.sessionKey {
			m.picker.index = i
		}
	}
	return m, nil
}

// openChat makes a conversation the current one and draws what is in it.
func (m *Model) openChat(key string) (tea.Model, tea.Cmd) {
	path, found := m.sessionPath(key)
	if !found {
		m.appendLine(errStyle.Render("대화를 찾을 수 없습니다: " + key))
		m.appendLine("")
		return m, nil
	}
	m.sessionKey = key
	m.pointStateAt()
	_ = session.SetActiveKey(m.sessionsDir(), key)
	m.screen = screenChat

	// A chat is read, not resumed. Opening one must never print "resuming",
	// a phase, or a round counter — those are words from a task runner, and
	// the user's job here is to read the conversation and keep typing.
	if turns, err := session.Transcript(path); err == nil && len(turns) > 0 {
		m.replayChat(turns)
	} else {
		m.appendLine(dimStyle.Render("대화에 표시할 내용이 없습니다."))
		m.appendLine("")
	}
	return m, nil
}

// replayChat prints an existing conversation into the transcript, in the same
// shape a new message takes: what the user said, then the answer.
func (m *Model) replayChat(turns []session.Turn) {
	m.lines = nil
	m.steps = nil
	for _, t := range turns {
		if t.User != "" {
			m.appendPrompt(t.User)
			m.appendLine("")
		}
		if t.Assistant != "" {
			m.appendAnswer(t.Assistant)
			m.appendLine("")
		}
	}
	// The input box is still where the next message goes, so the user can
	// carry on from exactly here.
	if len(turns) > 0 {
		if last := turns[len(turns)-1].User; last != "" {
			m.lastPrompt = last
		}
	}
}

// appendAnswer writes an assistant reply into the transcript. Long lines are
// wrapped to the terminal width so replayed history reads like live output
// instead of one enormous line.
func (m *Model) appendAnswer(text string) {
	width := m.safeWidth() - 2
	if width < 20 {
		width = 20
	}
	for _, para := range strings.Split(text, "\n") {
		for _, line := range wrapText(para, width) {
			m.appendLine(textStyle.Render(line))
		}
	}
}

// wrapText breaks a paragraph at spaces, leaving short lines alone. Width is
// measured in terminal cells so Hangul and other wide characters wrap where
// they actually end on screen.
func wrapText(s string, width int) []string {
	if runewidth.StringWidth(s) <= width {
		return []string{s}
	}
	var out []string
	var cur strings.Builder
	curW := 0
	for _, word := range strings.Fields(s) {
		ww := runewidth.StringWidth(word)
		switch {
		case curW == 0:
			cur.WriteString(word)
			curW = ww
		case curW+1+ww <= width:
			cur.WriteString(" ")
			cur.WriteString(word)
			curW += 1 + ww
		default:
			out = append(out, cur.String())
			cur.Reset()
			cur.WriteString(word)
			curW = ww
		}
	}
	if curW > 0 {
		out = append(out, cur.String())
	}
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

// appendPrompt writes a user message into the transcript, wrapped with a
// hanging indent so a long request stays readable.
func (m *Model) appendPrompt(text string) {
	width := m.safeWidth() - 4
	if width < 20 {
		width = 20
	}
	for i, line := range strings.Split(text, "\n") {
		for j, part := range wrapText(line, width) {
			switch {
			case i == 0 && j == 0:
				m.appendLine(userStyle.Render("❯ ") + textStyle.Render(part))
			default:
				m.appendLine("  " + textStyle.Render(part))
			}
		}
	}
}

// chatStatus is the one-line summary under the header for /chats.
func (m *Model) chatStatus() string {
	records, _ := session.List(m.sessionsDir())
	if len(records) == 0 {
		return "대화 없음"
	}
	return fmt.Sprintf("대화 %d개", len(records))
}

// newChatFromMenu is /new: the current conversation is kept, a fresh one starts.
func (m *Model) newChatFromMenu() (tea.Model, tea.Cmd) {
	if m.running {
		m.appendLine(warnStyle.Render("! 작업 중에는 새 대화를 시작할 수 없습니다."))
		return m, nil
	}
	return m.newSession(nil)
}

// deleteChat removes a conversation after asking.
func (m *Model) deleteChat(key string) (tea.Model, tea.Cmd) {
	path, found := m.sessionPath(key)
	if !found {
		m.appendLine(errStyle.Render("대화를 찾을 수 없습니다: " + key))
		m.appendLine("")
		return m, nil
	}
	if key == m.sessionKey {
		m.appendLine(warnStyle.Render("! 지금 열려 있는 대화는 삭제할 수 없습니다. /new 로 다른 대화를 연 뒤 삭제하세요."))
		m.appendLine("")
		return m, nil
	}
	m.screen = screenConfirm
	m.confirm = &confirmState{
		prompt: "이 대화를 삭제할까요? 기록이 사라집니다.",
		action: func(mm *Model) tea.Cmd {
			if err := os.Remove(path); err != nil {
				mm.appendLine(errStyle.Render("삭제하지 못했습니다: " + err.Error()))
			} else {
				mm.appendLine(okStyle.Render("✓ 대화를 삭제했습니다."))
			}
			mm.appendLine("")
			return nil
		},
	}
	return m, nil
}

var _ = time.Now
