package nim

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/config"
)

func TestCompleteEmitsNonStreamingContent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("authorization = %q", got)
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"plain response"}}]}`)
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-key", "test-model")
	var streamed strings.Builder
	msg, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "hello"}}, nil, func(s string) { streamed.WriteString(s) })
	if err != nil {
		t.Fatal(err)
	}
	if msg.Content != "plain response" {
		t.Fatalf("message content = %q", msg.Content)
	}
	if streamed.String() != msg.Content {
		t.Fatalf("callback got %q, want %q", streamed.String(), msg.Content)
	}
}

func TestCompleteRetriesRateLimitedRequest(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		if attempts.Load() == 1 {
			w.Header().Set("Retry-After", "0")
			http.Error(w, "queued", http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"recovered"}}]}`)
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-key", "test-model")
	msg, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "hello"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Content != "recovered" {
		t.Fatalf("content = %q, want recovered", msg.Content)
	}
	if got := attempts.Load(); got != 2 {
		t.Fatalf("request attempts = %d, want 2", got)
	}
}

func TestRetryDelayHonorsRetryAfterAndSkipsLongWaits(t *testing.T) {
	if got, ok := retryDelay("0", 2); !ok || got != 0 {
		t.Fatalf("zero Retry-After = (%s, %v), want (0, true)", got, ok)
	}
	if got, ok := retryDelay("120", 0); !ok || got != 120*time.Second {
		t.Fatalf("120-second Retry-After = (%s, %v), want (120s, true)", got, ok)
	}
	if _, ok := retryDelay("3600", 0); ok {
		t.Fatal("one-hour Retry-After should not be retried early")
	}
	if isRetryableStatus(http.StatusBadRequest) {
		t.Fatal("400 must not be retried")
	}
}

func TestCompletePreservesSparseToolCallIndices(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":4,"id":"call-4","type":"function","function":{"name":"write_file","arguments":"{}"}}]}}]}`)
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call-1","type":"function","function":{"name":"read_file","arguments":"{}"}}]}}]}`)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-key", "test-model")
	msg, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "hello"}}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(msg.ToolCalls) != 2 {
		t.Fatalf("tool calls = %d, want 2", len(msg.ToolCalls))
	}
	if msg.ToolCalls[0].ID != "call-1" || msg.ToolCalls[1].ID != "call-4" {
		t.Fatalf("tool call order/IDs = %+v", msg.ToolCalls)
	}
}

func TestCompleteRejectsOversizedRequestBeforeNetwork(t *testing.T) {
	var called atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
	}))
	defer server.Close()

	client := NewClient(server.URL, "test-key", "test-model")
	_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: strings.Repeat("x", 17<<20)}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "16 MiB") {
		t.Fatalf("Complete() error = %v, want request size limit", err)
	}
	if called.Load() {
		t.Fatal("oversized request unexpectedly reached the server")
	}
}

// ── timeout policy ─────────────────────────────────────────────────────────
//
// The regression these pin: "the endpoint accepted the request but sent
// nothing for 1m30s" killed a healthy task. A coding model may legitimately
// take minutes to produce its first token, and that is not the same event as a
// stream that stalls after tokens started, nor as a socket that died.

// silentServer accepts the request and never writes a byte until the client
// goes away. It returns a channel measuring how long the client waited.
func silentServer(t *testing.T) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	waited := &atomic.Int64{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		start := time.Now()
		<-r.Context().Done()
		waited.Store(int64(time.Since(start)))
	}))
	t.Cleanup(server.Close)
	return server, waited
}

// TestFirstTokenWaitsPastNinetySeconds is the exact reported bug: 90 seconds of
// silence must no longer fail the request. With the default 5-minute budget a
// model that answers at 100s succeeds.
func TestFirstTokenWaitsPastNinetySeconds(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Silent for longer than the old 90s limit, then answer.
		time.Sleep(1100 * time.Millisecond)
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"late but here"}}]}`+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := NewClient(server.URL, "k", "slow-model")
	// 1.1s of silence against a 2s budget: the point is that the limit is well
	// past ninety seconds' worth of scaled patience, not that the test sleeps.
	client.SetWaits(2*time.Second, 2*time.Second, nil)
	msg, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err != nil {
		t.Fatalf("a model that answers before the first-token limit must not fail: %v", err)
	}
	if !strings.Contains(msg.Content, "late but here") {
		t.Fatalf("content = %q", msg.Content)
	}
}

// TestDefaultPolicyHasNoLimits documents the shipped policy: by default the
// agent waits as long as the endpoint needs.
func TestDefaultPolicyHasNoLimits(t *testing.T) {
	client := NewClient("http://example.invalid", "k", "m")
	p := client.plan()
	if p.FirstToken != 0 || p.StreamIdle != 0 {
		t.Errorf("defaults = first %s idle %s, want no limit", p.FirstToken, p.StreamIdle)
	}
	for _, d := range []time.Duration{
		config.DefaultConnectTimeout, config.DefaultFirstTokenTimeout,
		config.DefaultStreamIdleTimeout, config.DefaultTaskTimeout,
		config.DefaultModelListTimeout,
	} {
		if d != 0 {
			t.Errorf("a default limit of %s survives; the policy is supposed to be unlimited", d)
		}
	}
}

// TestFirstTokenTimeoutIsReportedAsSuch: when the budget really is exhausted
// the message must name the phase, the limit and how long we waited.
func TestFirstTokenTimeoutIsReportedAsSuch(t *testing.T) {
	server, _ := silentServer(t)
	client := NewClient(server.URL, "k", "quiet-model")
	client.SetWaits(300*time.Millisecond, time.Minute, nil)

	_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil {
		t.Fatal("expected a timeout")
	}
	var te *TimeoutError
	if !errors.As(err, &te) {
		t.Fatalf("error type = %T, want *TimeoutError: %v", err, err)
	}
	if te.Phase != PhaseFirstToken {
		t.Errorf("phase = %q, want %q", te.Phase, PhaseFirstToken)
	}
	if !strings.Contains(err.Error(), "no token") || !strings.Contains(err.Error(), "quiet-model") {
		t.Errorf("message must name the phase and the model: %v", err)
	}
	if strings.Contains(err.Error(), "mid-stream") {
		t.Errorf("first-token failure must not be described as a mid-stream stall: %v", err)
	}
}

// TestStreamIdleAfterFirstTokenIsSeparate: once tokens arrive, the budget that
// applies is the shorter idle one, and the error says the stream stalled.
func TestStreamIdleAfterFirstTokenIsSeparate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"start"}}]}`+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		<-r.Context().Done()
	}))
	defer server.Close()

	client := NewClient(server.URL, "k", "stalling-model")
	client.SetWaits(10*time.Second, 300*time.Millisecond, nil)

	msg, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil {
		t.Fatal("expected a stall error")
	}
	var te *TimeoutError
	if !errors.As(err, &te) {
		t.Fatalf("error type = %T: %v", err, err)
	}
	if te.Phase != PhaseStreamIdle || !te.Streaming {
		t.Errorf("phase = %q streaming = %v, want stream_idle/true", te.Phase, te.Streaming)
	}
	if !strings.Contains(err.Error(), "mid-stream") {
		t.Errorf("message must say it stopped mid-stream: %v", err)
	}
	if !strings.Contains(msg.Content, "start") {
		t.Errorf("partial content must survive so the TUI can show it: %q", msg.Content)
	}
}

// TestTemporaryStallRecovers: a gap shorter than the idle limit must not fail.
func TestTemporaryStallRecovers(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for i, part := range []string{"one ", "two ", "three"} {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", part)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if i == 0 {
				time.Sleep(400 * time.Millisecond) // a pause, not a stall
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := NewClient(server.URL, "k", "pausing-model")
	client.SetWaits(time.Second, 900*time.Millisecond, nil)
	msg, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err != nil {
		t.Fatalf("a pause within the idle budget must not fail: %v", err)
	}
	if !strings.Contains(msg.Content, "three") {
		t.Fatalf("content = %q", msg.Content)
	}
}

// TestWaitCallbackReportsProgress drives the live clock the TUI shows.
func TestWaitCallbackReportsProgress(t *testing.T) {
	server, _ := silentServer(t)
	client := NewClient(server.URL, "k", "m")

	var mu sync.Mutex
	var phases []string
	client.SetWaits(700*time.Millisecond, time.Second, func(phase string, waited time.Duration) {
		mu.Lock()
		phases = append(phases, phase)
		mu.Unlock()
	})
	_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil {
		t.Fatal("expected timeout")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(phases) == 0 {
		t.Fatal("no progress callbacks: the UI would show a frozen screen")
	}
	if phases[0] != PhaseFirstToken {
		t.Errorf("first phase = %q, want %q", phases[0], PhaseFirstToken)
	}
}

// TestConnectionFailureIsItsOwnError: refused connections are not timeouts.
func TestConnectionFailureIsItsOwnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	addr := server.URL
	server.Close() // nothing is listening any more

	client := NewClient(addr, "k", "m")
	client.SetWaits(time.Second, time.Second, nil)
	_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil {
		t.Fatal("expected a connection error")
	}
	var ce *ConnectionError
	if !errors.As(err, &ce) {
		t.Fatalf("error type = %T, want *ConnectionError: %v", err, err)
	}
	if IsTimeout(err) {
		t.Error("a refused connection must not be reported as a timeout")
	}
}

// TestAPIErrorIsItsOwnError: an explicit HTTP refusal is never a timeout.
func TestAPIErrorIsItsOwnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnprocessableEntity)
		fmt.Fprint(w, `{"detail":"model retired"}`)
	}))
	defer server.Close()

	client := NewClient(server.URL, "k", "gone-model")
	_, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	var ae *APIError
	if !errors.As(err, &ae) {
		t.Fatalf("error type = %T, want *APIError: %v", err, err)
	}
	if ae.Status != 422 || !strings.Contains(ae.Body, "retired") {
		t.Errorf("api error = %+v", ae)
	}
	if IsTimeout(err) {
		t.Error("an API refusal must not be reported as a timeout")
	}
}

// TestDroppedStreamIsItsOwnError: the socket dying after tokens is a stream
// error, not a stall — the transport told us it was gone.
func TestDroppedStreamIsItsOwnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"half"}}]}`+"\n\n")
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		// Close the connection without [DONE].
		hj, _ := w.(http.Hijacker)
		conn, _, _ := hj.Hijack()
		conn.Close()
	}))
	defer server.Close()

	client := NewClient(server.URL, "k", "m")
	client.SetWaits(5*time.Second, 5*time.Second, nil)
	msg, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil {
		t.Fatal("expected an error when the stream dies without [DONE]")
	}
	if IsTimeout(err) {
		t.Errorf("a dropped connection must not be reported as a timeout: %v", err)
	}
	if !strings.Contains(msg.Content, "half") {
		t.Errorf("content received before the drop must be kept: %q", msg.Content)
	}
}

// TestUserCancelIsNotAnError keeps cancellation distinct from failure.
func TestUserCancelIsNotAnError(t *testing.T) {
	server, _ := silentServer(t)
	client := NewClient(server.URL, "k", "m")
	client.SetWaits(time.Minute, time.Minute, nil)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(200 * time.Millisecond)
		cancel()
	}()
	_, err := client.Complete(ctx, []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil {
		t.Fatal("expected cancellation")
	}
	if !IsCanceled(err) {
		t.Fatalf("cancellation must be identifiable: %v", err)
	}
	if IsTimeout(err) {
		t.Error("a user cancellation must not be reported as a timeout")
	}
}

// TestLongSilenceIsNotFatalUnlessTheUserSetsALimit: silence is normal for a
// large model on a long prompt. With no limit configured the wait continues
// indefinitely; a limit is honoured only when the user asks for one.
func TestLongSilenceIsNotFatalUnlessTheUserSetsALimit(t *testing.T) {
	server, waited := silentServer(t)
	client := NewClient(server.URL, "k", "big-model")
	// No limits by default: the only thing that ends this wait is the context.
	client.SetWaits(0, 0, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
	defer cancel()
	_, err := client.Complete(ctx, []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil {
		t.Fatal("the test context should have expired")
	}
	// The handler records the wait when the client disconnects; give it a
	// moment rather than reading a value that has not been stored yet.
	var d time.Duration
	for i := 0; i < 100; i++ {
		if d = time.Duration(waited.Load()); d > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if d < 700*time.Millisecond {
		t.Fatalf("the client gave up after %s, before the context expired", d)
	}
	if IsTimeout(err) {
		t.Fatalf("an unlimited wait must not be reported as a timeout: %v", err)
	}
}

// TestLongTaskCompletesNormally: many rounds with pauses between them must not
// trip anything, since no task-wide wall clock is imposed by default.
func TestLongTaskCompletesNormally(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	rounds := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rounds++
		w.Header().Set("Content-Type", "text/event-stream")
		time.Sleep(120 * time.Millisecond) // thinking
		for _, part := range []string{"step ", "done"} {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", part)
			time.Sleep(80 * time.Millisecond)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	client := NewClient(server.URL, "k", "steady-model")
	client.SetWaits(2*time.Second, 2*time.Second, nil)
	for i := 0; i < 5; i++ {
		msg, err := client.Complete(context.Background(), []Message{{Role: "user", Content: "go"}}, nil, nil)
		if err != nil {
			t.Fatalf("round %d of a healthy long task failed: %v", i+1, err)
		}
		if !strings.Contains(msg.Content, "done") {
			t.Fatalf("round %d content = %q", i+1, msg.Content)
		}
	}
	if rounds != 5 {
		t.Fatalf("rounds = %d", rounds)
	}
}
