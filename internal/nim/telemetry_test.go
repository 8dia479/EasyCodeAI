package nim

// Telemetry tests. Every one of these drives a real httptest server rather
// than a fake client, because the numbers being asserted are wall-clock
// measurements of an HTTP exchange: a stub that returns instantly would let a
// broken timer pass.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// streamServer answers with a chunked SSE response after the given delays.
func streamServer(t *testing.T, headerDelay, firstTokenDelay, totalDelay time.Duration, chunks int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(headerDelay)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		time.Sleep(firstTokenDelay)
		for i := 0; i < chunks; i++ {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"t%d\"}}]}\n\n", i)
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			if chunks > 1 {
				time.Sleep(totalDelay / time.Duration(chunks))
			}
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
}

func TestTelemetrySplitsWaitFromGeneration(t *testing.T) {
	srv := streamServer(t, 150*time.Millisecond, 120*time.Millisecond, 200*time.Millisecond, 5)
	defer srv.Close()

	c := NewClient(srv.URL, "k", "test-model")
	var got []RequestRecord
	c.SetRecorder(func(r RequestRecord) { got = append(got, r) })

	msg, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hi"}}, nil, nil)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if msg.Content != "t0t1t2t3t4" {
		t.Fatalf("content: %q", msg.Content)
	}
	if len(got) != 1 {
		t.Fatalf("want one record, got %d", len(got))
	}
	r := got[0]

	if r.Model != "test-model" {
		t.Errorf("model: %q", r.Model)
	}
	if r.StatusCode != 200 {
		t.Errorf("status: %d", r.StatusCode)
	}
	// The header phase exists and is at least the delay we imposed.
	if r.Wait < 120*time.Millisecond {
		t.Errorf("wait %s should be at least the 150ms header delay", r.Wait)
	}
	if r.TTFT < 100*time.Millisecond {
		t.Errorf("ttft %s should cover the 120ms first-token delay", r.TTFT)
	}
	if r.Generate <= 0 {
		t.Errorf("generate phase not measured: %s", r.Generate)
	}
	if r.Total < r.Wait+r.TTFT {
		t.Errorf("total %s is smaller than wait+ttft %s", r.Total, r.Wait+r.TTFT)
	}
	if r.Err != "" {
		t.Errorf("unexpected error recorded: %s", r.Err)
	}
}

func TestTelemetryRecordsRateLimitAndRetries(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		if hits == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":"slow down"}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"}}]}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "k", "m")
	var got []RequestRecord
	c.SetRecorder(func(r RequestRecord) { got = append(got, r) })

	if _, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil); err != nil {
		t.Fatalf("complete: %v", err)
	}
	r := got[0]
	if hits != 2 {
		t.Errorf("expected a retry after the 429, server saw %d requests", hits)
	}
	if r.RateLimited != 1 {
		t.Errorf("rate limited count: %d", r.RateLimited)
	}
	if r.Retries != 1 {
		t.Errorf("retries: %d", r.Retries)
	}
	if r.RetryWait < 900*time.Millisecond {
		t.Errorf("retry wait %s should honour the 1s Retry-After", r.RetryWait)
	}
	if r.StatusCode != 200 {
		t.Errorf("final status: %d", r.StatusCode)
	}
}

func TestTelemetryRecordsFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":"bad model"}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "k", "m")
	var got []RequestRecord
	c.SetRecorder(func(r RequestRecord) { got = append(got, r) })

	if _, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil); err == nil {
		t.Fatal("expected an error")
	}
	if len(got) != 1 {
		t.Fatalf("a failed request must still be recorded, got %d records", len(got))
	}
	if got[0].Err == "" {
		t.Error("record should carry the error text")
	}
	if got[0].StatusCode != 400 {
		t.Errorf("status: %d", got[0].StatusCode)
	}
}

func TestTelemetryCountsToolCalls(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[
			{"id":"a","type":"function","function":{"name":"read_file","arguments":"{}"}},
			{"id":"b","type":"function","function":{"name":"list_files","arguments":"{}"}}]}}]}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "k", "m")
	var got []RequestRecord
	c.SetRecorder(func(r RequestRecord) { got = append(got, r) })

	if _, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if got[0].ToolCalls != 2 {
		t.Errorf("tool calls recorded: %d, want 2", got[0].ToolCalls)
	}
}

func TestStatsAggregateAndMedian(t *testing.T) {
	st := &Stats{}
	for i, d := range []time.Duration{10, 20, 100, 30, 40} {
		st.Observe(RequestRecord{
			TTFT:  d * time.Millisecond,
			Total: d * 2 * time.Millisecond,
			Err:   map[bool]string{true: "boom", false: ""}[i == 2],
		})
	}
	if st.Requests != 5 {
		t.Errorf("requests: %d", st.Requests)
	}
	if st.Failed != 1 {
		t.Errorf("failed: %d", st.Failed)
	}
	if got := Median(st.Ttfts); got != 30*time.Millisecond {
		t.Errorf("median ttft: %s, want 30ms", got)
	}
	if got := Average(st.Ttfts); got != 40*time.Millisecond {
		t.Errorf("average ttft: %s, want 40ms", got)
	}
}

func TestStatsMedianOfEvenCount(t *testing.T) {
	st := &Stats{}
	for _, d := range []time.Duration{10, 20, 30, 40} {
		st.Observe(RequestRecord{TTFT: d * time.Millisecond})
	}
	if got := Median(st.Ttfts); got != 25*time.Millisecond {
		t.Errorf("median: %s, want 25ms", got)
	}
}

func TestMedianOfEmptyIsZero(t *testing.T) {
	if got := Median(nil); got != 0 {
		t.Errorf("median of nothing: %s", got)
	}
	if got := Average(nil); got != 0 {
		t.Errorf("average of nothing: %s", got)
	}
}

// A stream that never produces content must still be recorded, with a wait
// phase and no TTFT: that is what tells an operator the model was silent
// rather than slow.
func TestTelemetryOnSilentStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(200)
		if f, ok := w.(http.Flusher); ok {
			f.Flush()
		}
		te := time.AfterFunc(300*time.Millisecond, func() {})
		defer te.Stop()
		// Hold the connection open, send nothing useful, then finish.
		time.Sleep(700 * time.Millisecond)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "k", "m")
	c.SetWaits(500*time.Millisecond, 2*time.Second, nil)
	var got []RequestRecord
	c.SetRecorder(func(r RequestRecord) { got = append(got, r) })

	_, _ = c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if len(got) != 1 {
		t.Fatalf("record: %d", len(got))
	}
	if got[0].StatusCode != 200 {
		t.Errorf("status should be recorded once headers arrive, got %d", got[0].StatusCode)
	}
	if got[0].Header.IsZero() {
		t.Error("header time should be set even when no token arrived")
	}
	if !got[0].First.IsZero() {
		t.Error("no token arrived, so the first-token time must stay zero")
	}
}

// The recorder must not change what Complete returns.
func TestRecorderDoesNotAlterTheAnswer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{
				"message": map[string]any{"role": "assistant", "content": "the answer"},
			}},
		})
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "k", "m")
	c.SetRecorder(func(RequestRecord) { panic("recorder must not panic the request") })

	msg, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if msg.Content != "the answer" {
		t.Errorf("content: %q", msg.Content)
	}
	if !strings.Contains(msg.Role, "assistant") {
		t.Errorf("role: %q", msg.Role)
	}
}
