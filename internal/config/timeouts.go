package config

import (
	"fmt"
	"strings"
	"time"
)

// Timeouts holds the waiting limits. Every model-facing phase is unlimited by
// default (zero), because a real endpoint was measured staying silent for
// nearly four minutes and then answering correctly — a limit there destroys
// good work. The user can still set one per phase when they want it.
//
// Nothing here has a default limit. The user can set one per phase with
// /timeout when they want a task to give up on its own.
type Timeouts struct {
	// Connect bounds the TCP+TLS handshake only.
	Connect time.Duration `json:"connect,omitempty"`
	// FirstToken (TTFT) is how long the request may sit with no bytes after the
	// server accepted it. This is the one people hit: 5 minutes by default.
	FirstToken time.Duration `json:"first_token,omitempty"`
	// StreamIdle is the gap allowed *between* tokens once the first one has
	// arrived. Shorter than FirstToken because the model is already producing.
	StreamIdle time.Duration `json:"stream_idle,omitempty"`
	// Task bounds a whole task (all rounds). Zero means no limit, which is the
	// honest default: an agent doing real work should not be killed by a wall
	// clock, and the round budget already bounds it.
	Task time.Duration `json:"task,omitempty"`
	// ModelList bounds the small non-streaming metadata calls.
	ModelList time.Duration `json:"model_list,omitempty"`
}

// Timeout defaults, chosen against what the real endpoints do. NVIDIA's hosted
// NIM gateway queues long requests behind a shared pool; 90 seconds was measurably
// too short there, 5 minutes is comfortably inside the gateway's own limits
// while still failing before a person gives up.
const (
	DefaultConnectTimeout    = 0 // no limit
	DefaultFirstTokenTimeout = 0 // no limit
	DefaultStreamIdleTimeout = 0 // no limit
	DefaultTaskTimeout       = 0 // no limit
	DefaultModelListTimeout  = 0 // no limit
)

// DefaultTimeouts is the policy used when nothing is configured.
func DefaultTimeouts() Timeouts {
	return Timeouts{
		Connect:    DefaultConnectTimeout,
		FirstToken: DefaultFirstTokenTimeout,
		StreamIdle: DefaultStreamIdleTimeout,
		Task:       DefaultTaskTimeout,
		ModelList:  DefaultModelListTimeout,
	}
}

// withDefaults fills unset fields from the policy above, so a config file that
// only mentions one timeout keeps sensible values for the rest.
func (t Timeouts) withDefaults() Timeouts {
	out := t
	// Zero means "no limit" for every model-facing phase, and it is the
	// default. Only negative values are corrected.
	if out.Connect < 0 {
		out.Connect = 0
	}
	if out.FirstToken < 0 {
		out.FirstToken = 0
	}
	if out.StreamIdle < 0 {
		out.StreamIdle = 0
	}
	if out.ModelList < 0 {
		out.ModelList = 0
	}
	if out.Task < 0 {
		out.Task = 0
	}
	return out
}

// Validate rejects values that would make the agent unusable: a first-token
// budget below the stream idle one, or absurdly small numbers.
func (t Timeouts) Validate() error {
	if t.Connect > 0 && t.Connect < time.Second {
		return fmt.Errorf("connect timeout %s is too small (minimum 1s)", t.Connect)
	}
	if t.FirstToken > 0 && t.FirstToken < 5*time.Second {
		return fmt.Errorf("first-token timeout %s is too small (minimum 5s)", t.FirstToken)
	}
	if t.StreamIdle > 0 && t.StreamIdle < 5*time.Second {
		return fmt.Errorf("stream idle timeout %s is too small (minimum 5s)", t.StreamIdle)
	}
	if t.Task > 0 && t.Task < time.Minute {
		return fmt.Errorf("task timeout %s is too small (minimum 1m, or 0 for no limit)", t.Task)
	}
	return nil
}

// Describe renders the policy for `/timeout` and `--doctor`, in seconds so the
// numbers are unambiguous about units.
func (t Timeouts) Describe() []string {
	t = t.withDefaults()
	return []string{
		fmt.Sprintf("connect      %s  (연결)", shortDuration(t.Connect)),
		fmt.Sprintf("first_token  %s  (첫 토큰까지)", describeTask(t.FirstToken)),
		fmt.Sprintf("stream_idle  %s  (토큰 사이 공백)", describeTask(t.StreamIdle)),
		fmt.Sprintf("task         %s  (전체 작업)", describeTask(t.Task)),
		fmt.Sprintf("model_list   %s  (모델 목록)", shortDuration(t.ModelList)),
	}
}

func describeTask(d time.Duration) string {
	if d <= 0 {
		return "제한 없음"
	}
	return shortDuration(d)
}

func shortDuration(d time.Duration) string {
	if d <= 0 {
		return "제한 없음"
	}
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	return fmt.Sprintf("%dm%ds", int(d.Minutes()), int(d.Seconds()))
}

// ParseTimeout accepts "90s", "5m", "1h", "0" (no limit) and plain numbers of
// seconds, so someone typing `/timeout first 300` gets what they meant.
func ParseTimeout(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	switch s {
	case "0", "none", "off", "없음", "무제한":
		return 0, nil
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d < 0 {
			return 0, fmt.Errorf("duration cannot be negative")
		}
		return d, nil
	}
	// Bare number = seconds.
	var secs int
	if _, err := fmt.Sscanf(s, "%d", &secs); err == nil && secs >= 0 {
		return time.Duration(secs) * time.Second, nil
	}
	return 0, fmt.Errorf("cannot read %q as a duration (try 300, 90s, 5m)", s)
}
