package tui

import (
	"sort"
	"strings"
)

// Command describes one slash command. The completion popup, /help, and the
// dispatcher all read from this single table so they cannot drift apart.
type Command struct {
	Name string
	Args string // e.g. "<name>" — shown after the name in the popup
	Desc string
	// Group orders the popup into sections.
	Group string
	// ArgSource names a dynamic argument supplier (models, projects,
	// sessions, efforts, permissions). Empty means free text.
	ArgSource string
}

var commands = []Command{
	{Name: "/init", Desc: "프로젝트 분석 및 초기화", Group: "프로젝트"},
	{Name: "/project", Desc: "프로젝트 열기·생성·전환·정보", Group: "프로젝트", Args: "[open|new|list|info|reset]", ArgSource: "projects"},
	{Name: "/config", Desc: "프로젝트/전역 설정", Group: "설정"},
	{Name: "/model", Desc: "AI 모델 선택", Group: "설정", Args: "[이름]", ArgSource: "models"},
	{Name: "/models", Desc: "사용 가능한 모델 목록", Group: "설정"},
	{Name: "/effort", Desc: "AI 작업 노력 정도 설정", Group: "설정", Args: "[수준]", ArgSource: "efforts"},
	{Name: "/permissions", Desc: "권한 설정", Group: "설정"},
	{Name: "/timeout", Desc: "응답 대기 시간 설정·확인", Group: "설정", Args: "[first|idle|connect|task] [값]", ArgSource: "timeoutkeys"},
	{Name: "/agents", Desc: "에이전트 목록", Group: "에이전트"},
	{Name: "/status", Desc: "현재 작업 상태·대기 시간", Group: "에이전트"},
	{Name: "/retry", Desc: "마지막 요청 다시 보내기", Group: "에이전트"},
	{Name: "/chats", Desc: "대화 목록 (열기·삭제)", Group: "대화", Args: "[delete]"},
	{Name: "/sessions", Desc: "대화 목록", Group: "대화"},
	{Name: "/resume", Desc: "최근 대화 열기", Group: "대화"},
	{Name: "/new", Desc: "새 대화 시작", Group: "대화"},
	{Name: "/compact", Desc: "대화 내용 압축", Group: "대화"},
	{Name: "/clear", Desc: "대화 내용 지우기", Group: "대화"},
	{Name: "/ports", Desc: "사용 중인 포트 확인", Group: "서버"},
	{Name: "/serve", Desc: "프로젝트 웹 앱 서버 (샌드박스는 /sandbox)", Group: "서버", Args: "[중지|포트]", ArgSource: "ports"},
	{Name: "/sandbox", Desc: "샌드박스: 목록·연결·실행·리스너", Group: "서버", Args: "[list|use 이름|<명령>|serve 포트]"},
	{Name: "/connect", Desc: "샌드박스 연결 (IP 포트) / 모델 확인", Group: "서버", Args: "[IP] [포트] [사용자]", ArgSource: "hosts"},
	{Name: "/list", Desc: "샌드박스 목록", Group: "서버"},
	{Name: "/run", Desc: "샌드박스에서 명령 실행", Group: "서버", Args: "<명령>"},
	{Name: "/undo", Desc: "이전 변경 취소", Group: "편집"},
	{Name: "/redo", Desc: "변경 복구", Group: "편집"},
	{Name: "/help", Desc: "도움말", Group: "기타"},
	{Name: "/exit", Desc: "종료", Group: "기타"},
}

// groupOrder fixes the popup order; map iteration would shuffle it.
var groupOrder = []string{"프로젝트", "설정", "에이전트", "대화", "서버", "편집", "기타"}

// Commands returns the table (copy, so callers cannot mutate it).
func Commands() []Command {
	out := make([]Command, len(commands))
	copy(out, commands)
	return out
}

// findCommand resolves an exact name.
func findCommand(name string) (Command, bool) {
	for _, c := range commands {
		if c.Name == name {
			return c, true
		}
	}
	return Command{}, false
}

// Match is one row in the completion popup.
type Match struct {
	// Kind is "command" for slash commands and "arg" for argument values.
	Kind  string
	Label string // text inserted on accept
	Desc  string
	Group string
	// Value is the payload a picker hands back when it is not the label
	// itself (a session key, for instance, where the label is decorated).
	Value string
}

// FilterCommands returns commands whose name starts with prefix, ordered by
// group then name. A bare "/" returns everything.
func FilterCommands(prefix string) []Match {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	var out []Match
	for _, g := range groupOrder {
		var group []Match
		for _, c := range commands {
			if c.Group != g {
				continue
			}
			if prefix == "/" || strings.HasPrefix(strings.ToLower(c.Name), prefix) {
				group = append(group, Match{Kind: "command", Label: c.Name, Desc: c.Desc, Group: c.Group})
			}
		}
		sort.SliceStable(group, func(i, j int) bool {
			// An exact match must be row one so Enter runs what was typed.
			ei := strings.EqualFold(group[i].Label, prefix)
			ej := strings.EqualFold(group[j].Label, prefix)
			if ei != ej {
				return ei
			}
			return group[i].Label < group[j].Label
		})
		out = append(out, group...)
	}
	return out
}

// currentToken splits the input around the cursor into the token being edited
// and its byte offset, so completion knows what to replace.
func currentToken(input string, cursor int) (string, int) {
	if cursor > len(input) {
		cursor = len(input)
	}
	if cursor < 0 {
		cursor = 0
	}
	start := strings.LastIndexAny(input[:cursor], " \t") + 1
	return input[start:cursor], start
}

// CompletionState decides what the popup should show for the given input.
//
//	"/"         -> all commands
//	"/mo"       -> commands starting with /mo
//	"/model "   -> argument list for /model
//	"/model ne" -> filtered argument list
func CompletionState(input string, cursor int, args func(string) []Match) ([]Match, string) {
	if cursor > len(input) {
		cursor = len(input)
	}
	if !strings.HasPrefix(input, "/") {
		return nil, ""
	}
	token, start := currentToken(input, cursor)

	// start == 0 means the cursor is still inside the first token, which is
	// the command name itself.
	if start == 0 {
		if token == "" {
			return nil, ""
		}
		return FilterCommands(token), "command"
	}

	cmdName := strings.Fields(input[:start])[0]
	cmd, ok := findCommand(cmdName)
	if !ok || cmd.ArgSource == "" || args == nil {
		return nil, ""
	}
	return filterArgs(args(cmd.ArgSource), token), "arg"
}

func filterArgs(all []Match, prefix string) []Match {
	prefix = strings.ToLower(strings.TrimSpace(prefix))
	if prefix == "" {
		return all
	}
	var out []Match
	for _, m := range all {
		if strings.HasPrefix(strings.ToLower(m.Label), prefix) {
			out = append(out, m)
		}
	}
	return out
}

// suggestCommands finds the closest command names for a mistyped one, so the
// error message is actionable instead of just "unknown".
func suggestCommands(name string) []string {
	name = strings.ToLower(strings.TrimPrefix(name, "/"))
	type scored struct {
		name  string
		score int
	}
	var all []scored
	for _, c := range commands {
		target := strings.TrimPrefix(strings.ToLower(c.Name), "/")
		d := editDistance(name, target)
		// A short prefix still counts as a hint even when the distance is large.
		if d <= 3 || strings.HasPrefix(target, name) || strings.HasPrefix(name, target) {
			all = append(all, scored{c.Name, d})
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].score < all[j].score })
	var out []string
	for _, s := range all {
		out = append(out, s.name)
		if len(out) == 4 {
			break
		}
	}
	return out
}

func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := 0; j <= len(rb); j++ {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func min3(a, b, c int) int {
	if b < a {
		a = b
	}
	if c < a {
		a = c
	}
	return a
}

// acceptedInput replaces the token being completed with the chosen label.
func acceptedInput(input string, cursor int, label string, kind string) (string, int) {
	_, start := currentToken(input, cursor)
	tail := ""
	if cursor < len(input) {
		tail = input[cursor:]
	}
	prefix := input[:start]
	insert := label
	if kind == "command" {
		insert += " "
	}
	out := prefix + insert + tail
	return out, len(prefix) + len(insert)
}
