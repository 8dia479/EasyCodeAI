package tui

import (
	"strings"
	"testing"
)

// TestOpeningAChatIsNotAResume: the words a task runner uses must never appear
// when someone simply opens a conversation. Seen on a device: "세션 복구: …",
// "Resuming: …", "Last phase: interrupted", "round 4/23".
func TestOpeningAChatIsNotAResume(t *testing.T) {
	m, _, root := newTestModel(t)
	key := "20261123-231647"
	seedSession(t, root, key, "이전 작업이 중단됐어. 이어서 만들어", []map[string]any{
		{"role": "user", "content": "이전 작업이 중단됐어. 이어서 만들어"},
		{"role": "assistant", "content": "레이싱 게임 기반 구조를 만들었습니다."},
	})
	submit(m, "/chats")
	if m.screen != screenSessions {
		t.Fatalf("the chat list did not open (screen=%v)", m.screen)
	}
	m.choose(m.picker.items[0])
	out := strings.Join(m.lines, "\n")
	for _, banned := range []string{"세션 복구", "Resuming", "Last phase", "round "} {
		if strings.Contains(out, banned) {
			t.Fatalf("%q appeared when opening a chat:\n%s", banned, out)
		}
	}
	if !strings.Contains(out, "레이싱 게임 기반 구조를 만들었습니다") {
		t.Fatalf("the answer was not shown:\n%s", out)
	}
}

// TestProjectPathIsAccepted: "/project ~/RacingGame" is how people type it.
func TestProjectPathIsAccepted(t *testing.T) {
	m, _, root := newTestModel(t)
	other := t.TempDir()
	submit(m, "/project "+other)
	out := strings.Join(m.lines, "\n")
	if strings.Contains(out, "알 수 없는 하위 명령") {
		t.Fatalf("a path was rejected as a subcommand:\n%s", out)
	}
	if m.svc.Root != other && !strings.Contains(out, "프로젝트 전환") {
		t.Fatalf("project did not switch:\n%s", out)
	}
	_ = root
}
