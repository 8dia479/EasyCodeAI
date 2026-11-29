package nim

// Goroutine leak check: a long session repeatedly requesting, failing,
// retrying, and cancelling must not accumulate goroutines. The scheduler and
// the phase reader both spawn work, so this guards the seams between them.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"testing"
	"time"
)

func TestNoGoroutineGrowthOverManyRequests(t *testing.T) {
	var n int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n++
		// Every third request fails with a retryable status, every seventh
		// hangs briefly, the rest succeed. That exercises the retry, the
		// timeout, and the happy path in one loop.
		switch {
		case n%7 == 0:
			time.Sleep(150 * time.Millisecond)
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
		case n%3 == 0:
			w.WriteHeader(429)
			fmt.Fprint(w, `{"error":"slow"}`)
		default:
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
		}
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "k", "m")
	c.SetMaxConcurrent(2)
	c.SetWaits(2*time.Second, 2*time.Second, nil)

	// Warm up so one-time goroutines (transport, etc.) are already running.
	for i := 0; i < 3; i++ {
		_, _ = c.Complete(context.Background(), []Message{{Role: "user", Content: "warm"}}, nil, nil)
	}
	runtime.GC()
	before := runtime.NumGoroutine()

	for i := 0; i < 30; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_, _ = c.Complete(ctx, []Message{{Role: "user", Content: "x"}}, nil, nil)
		cancel()
	}

	// Give stragglers a moment to unwind.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= before+3 {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("goroutines: %d before, %d after 30 requests", before, runtime.NumGoroutine())
}
