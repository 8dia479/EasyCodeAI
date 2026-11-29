package nim

// Per-model request scheduling.
//
// Parallel tool execution can put several model rounds in flight, and a user
// may run more than one agent against the same endpoint. Each request is a
// full completion that can occupy the provider for a minute; firing six at
// once does not make anything faster, it just converts a queue the provider
// controls into a pile of 429s that this client then has to retry with the
// same backoff.
//
// So there is a per-model ceiling. It is deliberately small (two), because the
// bottleneck is the provider's queue, not this process. The client cannot
// remove that queue - the honest goal is to not make it worse.

import (
	"container/list"
	"context"
	"fmt"
	"sync"
	"time"
)

// DefaultMaxConcurrent is how many requests one model may have in flight.
const DefaultMaxConcurrent = 2

// scheduler enforces the per-model ceiling with a FIFO queue.
//
// A plain buffered semaphore would be enough for the ceiling, but not for
// fairness: a late caller could win a freed slot ahead of one that has been
// waiting, and in a long task that starving caller is the one the user is
// waiting on. The list keeps arrivals in order.
type scheduler struct {
	mu       sync.Mutex
	limit    map[string]int
	inFlight map[string]int
	waiting  map[string]*list.List // model -> list of *waiter
	// queued counts how many callers are currently blocked, which the stats
	// surface reads.
	queued int
}

type waiter struct {
	ready chan struct{}
	elem  *list.Element
}

func newScheduler() *scheduler {
	return &scheduler{
		limit:    map[string]int{},
		inFlight: map[string]int{},
		waiting:  map[string]*list.List{},
	}
}

// SetLimit changes the ceiling for one model. Zero means unlimited; a model
// that was never configured gets DefaultMaxConcurrent.
func (s *scheduler) SetLimit(model string, n int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n < 0 {
		n = 0
	}
	s.limit[model] = n
	// A raised ceiling may let queued callers through immediately.
	s.drainLocked(model)
}

func (s *scheduler) limitFor(model string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n, ok := s.limit[model]; ok {
		return n
	}
	return DefaultMaxConcurrent
}

// acquire blocks until a slot for the model is free, or the context ends.
// The returned function releases the slot and must be called exactly once.
func (s *scheduler) acquire(ctx context.Context, model string) (func(), error) {
	s.mu.Lock()
	limit := s.limitForLocked(model)

	// Unlimited: hand back a no-op release.
	if limit <= 0 {
		s.mu.Unlock()
		return func() {}, nil
	}
	if s.inFlight[model] < limit {
		s.inFlight[model]++
		s.mu.Unlock()
		return s.releaser(model), nil
	}

	w := &waiter{ready: make(chan struct{})}
	l := s.waiting[model]
	if l == nil {
		l = list.New()
		s.waiting[model] = l
	}
	w.elem = l.PushBack(w)
	s.queued++
	s.mu.Unlock()

	select {
	case <-w.ready:
		return s.releaser(model), nil
	case <-ctx.Done():
		s.mu.Lock()
		// The slot may have been handed over between the wait and the
		// cancellation; if it was, give it straight back.
		select {
		case <-w.ready:
			s.mu.Unlock()
			return s.releaser(model), nil
		default:
		}
		if w.elem != nil {
			l.Remove(w.elem)
			w.elem = nil
		}
		s.queued--
		s.drainLocked(model)
		s.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (s *scheduler) releaser(model string) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			s.mu.Lock()
			s.inFlight[model]--
			if s.inFlight[model] < 0 {
				s.inFlight[model] = 0
			}
			s.drainLocked(model)
			s.mu.Unlock()
		})
	}
}

// drainLocked admits as many queued callers as the ceiling allows.
func (s *scheduler) drainLocked(model string) {
	l := s.waiting[model]
	if l == nil {
		return
	}
	limit := s.limitForLocked(model)
	for l.Len() > 0 {
		if limit > 0 && s.inFlight[model] >= limit {
			return
		}
		front := l.Front()
		w := front.Value.(*waiter)
		l.Remove(front)
		w.elem = nil
		s.queued--
		if limit > 0 {
			s.inFlight[model]++
		}
		close(w.ready)
	}
}

func (s *scheduler) limitForLocked(model string) int {
	if n, ok := s.limit[model]; ok {
		return n
	}
	return DefaultMaxConcurrent
}

// snapshot reports the current per-model state, for stats output.
func (s *scheduler) snapshot() (inFlight map[string]int, queued int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inFlight = map[string]int{}
	for k, v := range s.inFlight {
		inFlight[k] = v
	}
	return inFlight, s.queued
}

// SetMaxConcurrent changes how many requests a model may have in flight.
// Zero means unlimited. The default is DefaultMaxConcurrent.
func (c *Client) SetMaxConcurrent(n int) {
	c.ensureScheduler()
	c.sched.SetLimit(c.model, n)
}

func (c *Client) ensureScheduler() {
	c.mu.Lock()
	if c.sched == nil {
		c.sched = newScheduler()
	}
	c.mu.Unlock()
}

// SchedulerState reports what the scheduler is currently holding. Exposed so a
// test - and the CLI summary - can see the queue rather than infer it.
func (c *Client) SchedulerState() (inFlight map[string]int, queued int) {
	c.mu.Lock()
	s := c.sched
	c.mu.Unlock()
	if s == nil {
		return map[string]int{}, 0
	}
	return s.snapshot()
}

// ErrSaturated is returned when a caller gives up waiting for a slot.
var ErrSaturated = fmt.Errorf("model request queue is saturated")

// withSlot runs fn holding a scheduler slot for the client's model.
func (c *Client) withSlot(ctx context.Context, fn func() (Message, error)) (Message, error) {
	c.ensureScheduler()
	c.mu.Lock()
	s := c.sched
	model := c.model
	c.mu.Unlock()
	release, err := s.acquire(ctx, model)
	if err != nil {
		return Message{}, err
	}
	defer release()
	return fn()
}

// idleTimeout keeps a stuck slot from blocking the queue forever. It is a
// backstop above the per-request phase limits, not a request timeout.
const idleTimeout = 30 * time.Minute
