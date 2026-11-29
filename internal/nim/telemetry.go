package nim

// Request telemetry.
//
// The question this answers is "where did the minute go?", and the honest
// answer needs the phases kept apart. Three bounds are measurable from the
// client and nothing more:
//
//	wait    request written  -> response headers arrived
//	ttft            headers  -> first content token
//	generate    first token  -> last token
//
// Anything the provider does beyond that (queue position, admission delay) is
// not observable here, so it is not recorded. The wait phase is labelled
// "wait" rather than "queue" for that reason: it contains both the network
// round trip and whatever the server does before it answers, and the client
// cannot tell them apart.

import (
	"context"
	"sync"
	"time"
)

// RequestRecord is one model request, measured.
type RequestRecord struct {
	Model  string
	Start  time.Time
	Header time.Time // zero when the request never produced headers
	First  time.Time // zero when no content ever arrived
	Last   time.Time
	End    time.Time

	StatusCode  int
	ToolCalls   int
	Retries     int           // attempts beyond the first
	RateLimited int           // 429s seen, including the one that succeeded
	RetryWait   time.Duration // total time spent sleeping for retries
	Err         string        // empty on success

	// Header latency is split from token latency on purpose; see above.
	Wait     time.Duration
	TTFT     time.Duration
	Generate time.Duration
	Total    time.Duration
}

// Wait is time to headers, TTFT is headers to first token, Generate is first
// token to last, Total is request start to completion. Each is zero when the
// phase it measures never happened.

// Stats is an aggregate over many requests.
type Stats struct {
	Requests    int
	Failed      int
	RateLimited int
	Retries     int
	ToolCalls   int

	WaitTotal     time.Duration
	TTFTTotal     time.Duration
	GenerateTotal time.Duration
	TotalTotal    time.Duration

	// Samples keeps the raw values so a caller can compute a median, which is
	// the number that matters when one request in five hits a two-minute stall.
	Ttfts []time.Duration
	Waits []time.Duration
}

// Observe records one request into the aggregate.
func (s *Stats) Observe(r RequestRecord) {
	s.Requests++
	if r.Err != "" {
		s.Failed++
	}
	s.RateLimited += r.RateLimited
	s.Retries += r.Retries
	s.ToolCalls += r.ToolCalls
	s.WaitTotal += r.Wait
	s.TTFTTotal += r.TTFT
	s.GenerateTotal += r.Generate
	s.TotalTotal += r.Total
	if r.TTFT > 0 {
		s.Ttfts = append(s.Ttfts, r.TTFT)
	}
	if r.Wait > 0 {
		s.Waits = append(s.Waits, r.Wait)
	}
}

// Average returns the mean of a duration slice, or zero.
func Average(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	var sum time.Duration
	for _, d := range ds {
		sum += d
	}
	return sum / time.Duration(len(ds))
}

// Median returns the middle value of a duration slice, or zero.
func Median(ds []time.Duration) time.Duration {
	if len(ds) == 0 {
		return 0
	}
	sorted := make([]time.Duration, len(ds))
	copy(sorted, ds)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j] < sorted[j-1]; j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	mid := len(sorted) / 2
	if len(sorted)%2 == 1 {
		return sorted[mid]
	}
	return (sorted[mid-1] + sorted[mid]) / 2
}

// Timer measures one request. It is safe for concurrent use because the
// scheduler may have several requests in flight.
type timer struct {
	mu  sync.Mutex
	rec RequestRecord
}

func newTimer(model string) *timer {
	now := time.Now()
	return &timer{rec: RequestRecord{Model: model, Start: now}}
}

func (t *timer) headers(status int) {
	t.mu.Lock()
	if t.rec.Header.IsZero() {
		t.rec.Header = time.Now()
	}
	if status != 0 {
		t.rec.StatusCode = status
	}
	if status == 429 {
		t.rec.RateLimited++
	}
	t.mu.Unlock()
}

func (t *timer) token() {
	t.mu.Lock()
	now := time.Now()
	if t.rec.First.IsZero() {
		t.rec.First = now
	}
	t.rec.Last = now
	t.mu.Unlock()
}

func (t *timer) retried(delay time.Duration) {
	t.mu.Lock()
	t.rec.Retries++
	t.rec.RetryWait += delay
	t.mu.Unlock()
}

func (t *timer) rateLimited() {
	t.mu.Lock()
	t.rec.RateLimited++
	t.mu.Unlock()
}

// finish fills the derived phase durations and returns the record.
func (t *timer) finish(toolCalls int, err error) RequestRecord {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rec.End = time.Now()
	t.rec.ToolCalls = toolCalls
	if err != nil {
		t.rec.Err = err.Error()
	}
	if !t.rec.Header.IsZero() {
		t.rec.Wait = t.rec.Header.Sub(t.rec.Start)
	}
	if !t.rec.First.IsZero() {
		base := t.rec.Header
		if base.IsZero() {
			base = t.rec.Start
		}
		t.rec.TTFT = t.rec.First.Sub(base)
		if !t.rec.Last.IsZero() {
			t.rec.Generate = t.rec.Last.Sub(t.rec.First)
		}
	}
	t.rec.Total = t.rec.End.Sub(t.rec.Start)
	return t.rec
}

// SetRecorder installs a callback invoked once per completed request. It is
// used by the CLI to print a summary and by tests to assert on the numbers.
func (c *Client) SetRecorder(fn func(RequestRecord)) {
	c.mu.Lock()
	c.recorder = fn
	c.mu.Unlock()
}

// SetStats installs an aggregate that every request updates.
func (c *Client) SetStats(st *Stats) {
	c.mu.Lock()
	c.stats = st
	c.mu.Unlock()
}

// Stats returns the current aggregate, if one was installed.
func (c *Client) Stats() *Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.stats
}

// report hands a finished record to the sinks.
//
// Observers are instrumentation: they must never be able to fail a task. A
// panic in a statistics callback would otherwise take down a request that had
// already succeeded, so it is contained here.
func (c *Client) report(rec RequestRecord) {
	c.mu.Lock()
	recorder, st := c.recorder, c.stats
	c.mu.Unlock()
	guard := func(fn func()) {
		defer func() { _ = recover() }()
		fn()
	}
	if st != nil {
		guard(func() { st.Observe(rec) })
	}
	if recorder != nil {
		guard(func() { recorder(rec) })
	}
}

// ctxToolCalls is a small helper so attempt() can report how many tool calls
// came back without threading another return value through every path.
func countToolCalls(m Message) int { return len(m.ToolCalls) }

// _ keeps context imported for the doc comment reference above even if a build
// tag strips the usage; harmless and self-documenting.
var _ = context.Background
