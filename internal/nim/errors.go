package nim

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"syscall"
	"time"
)

// The agent treats these differently, and so must the user. A single "request
// failed" line for six different situations is what made a slow-but-healthy
// model look identical to a dead network.

// Phase names used in messages and by the TUI.
const (
	PhaseConnect    = "connect"
	PhaseFirstToken = "first_token"
	PhaseStreamIdle = "stream_idle"
	PhaseStream     = "stream"
	PhaseAPI        = "api"
)

// TimeoutError is a limit we imposed, not something the server told us.
// It always carries the limit and how long we actually waited, because "timed
// out" without numbers is not actionable.
type TimeoutError struct {
	Phase   string
	Limit   time.Duration
	Elapsed time.Duration
	Model   string
	// Streaming is true when at least one token had already arrived, which
	// changes the advice: the model was working, then stalled.
	Streaming bool
}

func (e *TimeoutError) Error() string {
	switch e.Phase {
	case PhaseConnect:
		return fmt.Sprintf("could not connect to the API within %s", shortDur(e.Limit))
	case PhaseFirstToken:
		return fmt.Sprintf("%s accepted the request but sent no token within %s (waited %s)",
			e.Model, shortDur(e.Limit), shortDur(e.Elapsed))
	case PhaseStreamIdle:
		return fmt.Sprintf("%s stopped sending mid-stream: no data for %s (last token %s ago)",
			e.Model, shortDur(e.Limit), shortDur(e.Elapsed))
	default:
		return fmt.Sprintf("timed out after %s", shortDur(e.Limit))
	}
}

// Detail is the long form for the TUI's "오류 상세" view.
func (e *TimeoutError) Detail() string {
	var b strings.Builder
	b.WriteString("단계: ")
	switch e.Phase {
	case PhaseConnect:
		b.WriteString("연결 (TCP/TLS)")
	case PhaseFirstToken:
		b.WriteString("첫 토큰 대기 (TTFT)")
	case PhaseStreamIdle:
		b.WriteString("스트리밍 유휴")
	default:
		b.WriteString(e.Phase)
	}
	b.WriteString("\n")
	b.WriteString("설정 한도: " + shortDur(e.Limit) + "\n")
	b.WriteString("실제 경과: " + shortDur(e.Elapsed) + "\n")
	b.WriteString("모델: " + e.Model + "\n")
	if e.Streaming {
		b.WriteString("상태: 이미 토큰을 받은 뒤 끊겼습니다 (모델은 동작 중이었음)\n")
	} else {
		b.WriteString("상태: 서버가 요청을 수락했지만 아무 데이터도 보내지 않았습니다\n")
	}
	return b.String()
}

// ConnectionError means we never got a usable connection: DNS, refused, TLS,
// proxy. Retrying is usually pointless without fixing something local.
type ConnectionError struct {
	Err   error
	Model string
}

func (e *ConnectionError) Error() string {
	return fmt.Sprintf("cannot reach the API: %s", describeNetError(e.Err))
}

func (e *ConnectionError) Unwrap() error { return e.Err }

// APIError is an explicit refusal by the server (4xx/5xx) with its body kept
// for the detail view. This one is not a timeout at all and must never be
// presented as one.
type APIError struct {
	Status int
	Body   string
	Model  string
}

func (e *APIError) Error() string {
	body := strings.TrimSpace(e.Body)
	if len(body) > 200 {
		body = body[:200] + "…"
	}
	return fmt.Sprintf("the API returned HTTP %d: %s", e.Status, body)
}

// StreamError is the connection dying after the stream started — distinct from
// a silent stall, because here we know the transport is gone.
type StreamError struct {
	Err       error
	Received  int
	LastToken time.Duration
	Model     string
}

func (e *StreamError) Error() string {
	if e.Received == 0 {
		return fmt.Sprintf("the endpoint closed the stream without sending anything (%s)", describeNetError(e.Err))
	}
	return fmt.Sprintf("the connection dropped after %d characters (%s)", e.Received, describeNetError(e.Err))
}

// Empty reports a stream that ended with nothing in it. Those are worth
// retrying: the gateway does it under load, and the turn is otherwise lost.
func (e *StreamError) Empty() bool { return e.Received == 0 }

func (e *StreamError) Unwrap() error { return e.Err }

// IsTimeout reports whether err is one of our own limits.
func IsTimeout(err error) bool {
	var t *TimeoutError
	return errors.As(err, &t)
}

// IsConnection reports a failure to reach or stay connected.
func IsConnection(err error) bool {
	var c *ConnectionError
	var s *StreamError
	return errors.As(err, &c) || errors.As(err, &s)
}

// IsAPI reports an explicit server-side refusal.
func IsAPI(err error) bool {
	var a *APIError
	return errors.As(err, &a)
}

// IsCanceled reports a user cancellation, which must never be dressed up as an
// error the user has to act on.
func IsCanceled(err error) bool {
	return errors.Is(err, context.Canceled)
}

func describeNetError(err error) string {
	if err == nil {
		return "unknown"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "서버 주소를 찾을 수 없습니다 (" + dnsErr.Err + ")"
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "연결이 거부되었습니다 (서버가 꺼져 있거나 포트가 다름)"
	}
	if errors.Is(err, syscall.ECONNRESET) {
		return "연결이 상대방에 의해 끊겼습니다"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "연결 시간 초과"
	}
	msg := err.Error()
	if strings.Contains(msg, "connection reset") {
		return "연결이 상대방에 의해 끊겼습니다"
	}
	return msg
}

func shortDur(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds()))
}
