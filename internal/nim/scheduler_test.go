package nim

// Scheduler tests. The scheduler exists to stop this process from making the
// provider's queue worse, so the assertions are about ceilings and fairness,
// not throughput.

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// countingServer tracks how many requests are inside the handler at once.
type countingServer struct {
	*httptest.Server
	inFlight int32
	peak     int32
	total    int32
	hold     time.Duration
}

func newCountingServer(t *testing.T, hold time.Duration) *countingServer {
	t.Helper()
	c := &countingServer{hold: hold}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&c.inFlight, 1)
		defer atomic.AddInt32(&c.inFlight, -1)
		atomic.AddInt32(&c.total, 1)
		for {
			p := atomic.LoadInt32(&c.peak)
			if n <= p || atomic.CompareAndSwapInt32(&c.peak, p, n) {
				break
			}
		}
		time.Sleep(c.hold)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *countingServer) peakSeen() int32 { return atomic.LoadInt32(&c.peak) }
func (c *countingServer) totalSeen() int32 { return atomic.LoadInt32(&c.total) }

func TestSchedulerCapsConcurrency(t *testing.T) {
	srv := newCountingServer(t, 120*time.Millisecond)
	c := NewClient(srv.URL, "k", "m")
	c.SetMaxConcurrent(2)

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
		}()
	}
	wg.Wait()

	if got := srv.totalSeen(); got != 8 {
		t.Errorf("all 8 requests should have run, saw %d", got)
	}
	if got := srv.peakSeen(); got > 2 {
		t.Errorf("peak concurrency %d exceeded the limit of 2", got)
	}
	if got := srv.peakSeen(); got < 2 {
		t.Errorf("peak concurrency %d: requests were serialised rather than queued", got)
	}
}

func TestSchedulerUnlimitedWhenZero(t *testing.T) {
	srv := newCountingServer(t, 80*time.Millisecond)
	c := NewClient(srv.URL, "k", "m")
	c.SetMaxConcurrent(0)

	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
		}()
	}
	wg.Wait()
	if got := srv.peakSeen(); got < 3 {
		t.Errorf("with no limit the requests should overlap, peak was %d", got)
	}
}

func TestSchedulerCancelWhileQueued(t *testing.T) {
	srv := newCountingServer(t, 300*time.Millisecond)
	c := NewClient(srv.URL, "k", "m")
	c.SetMaxConcurrent(1)

	// One request occupies the only slot.
	first := make(chan error, 1)
	go func() {
		_, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
		first <- err
	}()
	time.Sleep(60 * time.Millisecond)

	// The second is queued, then cancelled.
	ctx, cancel := context.WithCancel(context.Background())
	queued := make(chan error, 1)
	go func() {
		_, err := c.Complete(ctx, []Message{{Role: "user", Content: "y"}}, nil, nil)
		queued <- err
	}()
	time.Sleep(60 * time.Millisecond)
	cancel()

	select {
	case err := <-queued:
		if err == nil {
			t.Fatal("a cancelled queued request must not succeed")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled queued request never returned")
	}
	if err := <-first; err != nil {
		t.Errorf("the first request should be unaffected: %v", err)
	}
	_, q := c.SchedulerState()
	if q != 0 {
		t.Errorf("queue should be empty after cancellation, %d left", q)
	}
}

// FIFO: a caller that arrived first gets the next slot.
func TestSchedulerIsFirstInFirstOut(t *testing.T) {
	s := newScheduler()
	s.SetLimit("m", 1)
	var order []int
	var mu sync.Mutex

	release, err := s.acquire(context.Background(), "m")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			rel, err := s.acquire(context.Background(), "m")
			if err != nil {
				return
			}
			mu.Lock()
			order = append(order, i)
			mu.Unlock()
			rel()
		}()
		// Stagger so arrival order is unambiguous.
		time.Sleep(25 * time.Millisecond)
	}
	release()
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(order) != 4 {
		t.Fatalf("all four should have run, got %v", order)
	}
	for i := 1; i < len(order); i++ {
		if order[i] < order[i-1] {
			t.Errorf("arrival order was not preserved: %v", order)
			break
		}
	}
}

func TestSchedulerReleaseIsIdempotent(t *testing.T) {
	s := newScheduler()
	s.SetLimit("m", 1)
	rel, err := s.acquire(context.Background(), "m")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	rel()
	rel() // a double release must not open a second slot
	inFlight, _ := s.snapshot()
	if inFlight["m"] != 0 {
		t.Errorf("in flight after double release: %d", inFlight["m"])
	}
	// The slot must still be usable exactly once. A second acquire must wait,
	// not be admitted: give it a deadline and expect the deadline to win.
	rel2, err := s.acquire(context.Background(), "m")
	if err != nil {
		t.Fatalf("second acquire: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := s.acquire(ctx, "m"); err == nil {
		t.Error("a second holder should not have been admitted with a limit of 1")
	}
	rel2()
}

func TestSchedulerSlotIsReleasedOnFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		fmt.Fprint(w, `{"error":"no"}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, "k", "m")
	c.SetMaxConcurrent(1)
	for i := 0; i < 3; i++ {
		if _, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil); err == nil {
			t.Fatal("expected a failure")
		}
	}
	inFlight, queued := c.SchedulerState()
	if inFlight["m"] != 0 {
		t.Errorf("a failed request leaked its slot: %d in flight", inFlight["m"])
	}
	if queued != 0 {
		t.Errorf("queue should be empty: %d", queued)
	}
}

// A single request with the default ceiling must behave exactly as before.
func TestSingleRequestUnaffectedByScheduler(t *testing.T) {
	srv := newCountingServer(t, 10*time.Millisecond)
	c := NewClient(srv.URL, "k", "m")
	msg, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err != nil {
		t.Fatalf("complete: %v", err)
	}
	if msg.Content != "ok" {
		t.Errorf("content: %q", msg.Content)
	}
	if got := srv.totalSeen(); got != 1 {
		t.Errorf("one request should reach the server once, saw %d", got)
	}
}
