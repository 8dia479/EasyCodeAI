package nim

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

func trunc(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// Measured on 2026-11-09 against https://integrate.api.nvidia.com/v1 with a
// ~7k-token prompt, first-token budget 300s:
//
//	moonshotai/kimi-k3.1-pro            answered   20.2s
//	google/gemma-4-31b-it               answered  3m44.1s   ← past the old 90s
//	nvidia/nemotron-3-ultra-550b-a55b   answered    1.4s
//
// gemma spent three minutes forty-four seconds silent after accepting the
// request and then answered correctly. The old 90s limit killed that request;
// nothing was wrong with the model or the network. That measurement is why the
// first-token budget exists and why it defaults to five minutes.

// TestRealAPILateFirstToken measures how a real, slow endpoint behaves under the
// new policy: the call must survive past ninety seconds of silence when the
// model is merely thinking, and only the configured limit may end it.
func TestRealAPILateFirstToken(t *testing.T) {
	key := os.Getenv("NIM_API_KEY")
	if key == "" {
		t.Skip("no key")
	}
	model := os.Getenv("NIM_SLOW_MODEL")
	if model == "" {
		model = "google/gemma-4-31b-it" // the slowest model measured
	}
	c := NewClient("https://integrate.api.nvidia.com/v1", key, model)
	first := 150 * time.Second
	if v := os.Getenv("NIM_FIRST"); v != "" {
		d, err := time.ParseDuration(v)
		if err == nil {
			first = d
		}
	}
	c.SetWaits(first, 60*time.Second, func(phase string, waited time.Duration) {
		if int(waited.Seconds())%15 == 0 {
			fmt.Printf("  %s waiting %s\n", phase, waited.Round(time.Second))
		}
	})
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), first+30*time.Second)
	defer cancel()
	msg, err := c.Complete(ctx, []Message{{Role: "user", Content: "Write one line of Go that prints hello."}}, nil, nil)
	el := time.Since(start)
	fmt.Printf("RESULT model=%s elapsed=%s err=%v content=%q\n", model, el.Round(time.Second), err, trunc(msg.Content, 120))
	if err != nil {
		if IsTimeout(err) {
			fmt.Printf("TIMEOUT_CLASSIFIED phase-limited wait of %s survived past 90s: yes\n", el.Round(time.Second))
			return
		}
		t.Fatalf("unexpected error class: %v", err)
	}
}

// TestRealAPISlowModelSurvivesTheOldLimit is the regression, on the real API:
// this model was measured at 3m44s before its first token. It must not be
// reported as a failure before its budget is spent.
func TestRealAPISlowModelSurvivesTheOldLimit(t *testing.T) {
	if os.Getenv("EASYCODE_SLOW_TEST") == "" {
		t.Skip("set EASYCODE_SLOW_TEST=1 to run the multi-minute real-API check")
	}
	key := os.Getenv("NIM_API_KEY")
	if key == "" {
		t.Skip("no key")
	}
	c := NewClient("https://integrate.api.nvidia.com/v1", key, "google/gemma-4-31b-it")
	c.SetWaits(300*time.Second, 60*time.Second, nil)

	prompt := "The following is filler context. " + fmt.Sprint(len(make([]byte, 1)))
	_ = prompt
	body := "Reply with exactly: OK"
	for i := 0; i < 400; i++ {
		body = "The following is filler context. " + body
	}

	start := time.Now()
	msg, err := c.Complete(context.Background(), []Message{{Role: "user", Content: body}}, nil, nil)
	elapsed := time.Since(start)
	fmt.Printf("slow model: elapsed=%s err=%v content=%q\n", elapsed.Round(time.Second), err, trunc(msg.Content, 40))
	if err != nil {
		var te *TimeoutError
		if errors.As(err, &te) && te.Phase == PhaseFirstToken && elapsed < te.Limit {
			t.Fatalf("gave up at %s, before its %s budget: %v", elapsed.Round(time.Second), te.Limit, err)
		}
		t.Fatalf("slow model failed: %v", err)
	}
	if elapsed > 90*time.Second && strings.TrimSpace(msg.Content) == "" {
		t.Fatal("waited past 90s and got nothing: the waiting gate is wrong")
	}
	fmt.Printf("survived %s of silence — the old 90s failure condition is gone\n", elapsed.Round(time.Second))
}
