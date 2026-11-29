package nim

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

type ToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	// Internal marks a message the program added to keep the model working
	// (round-budget nudges). It is sent to the model but is not part of the
	// conversation the user had, so the chat view skips it.
	Internal bool `json:"internal,omitempty"`
}

type ToolSpec struct {
	Type     string           `json:"type"`
	Function ToolFunctionSpec `json:"function"`
}

type ToolFunctionSpec struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	Parameters  any    `json:"parameters"`
}

type Client struct {
	mu      sync.Mutex
	baseURL string
	apiKey  string
	model   string
	http    *http.Client
	wait    waitPlan
	// recorder and stats are the telemetry sinks; both are optional.
	recorder func(RequestRecord)
	stats    *Stats
	// sched bounds how many requests this model may have in flight. Lazily
	// created so a zero-value Client still works.
	sched *scheduler
}

func NewClient(baseURL, apiKey, model string) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		apiKey:  apiKey,
		model:   model,
		// No Client.Timeout and no ResponseHeaderTimeout: a coding model can
		// legitimately think for minutes before its first byte, and the phase
		// reader enforces the per-phase limits with messages that say which
		// phase it was. A blanket timeout here would pre-empt it with a useless
		// "context deadline exceeded".
		http: &http.Client{Transport: &http.Transport{
			// No dial timeout and no TLS handshake timeout either: if the
			// address is wrong the operator sees a failure from the OS, and a
			// slow network is not an error worth destroying a task over.
			DialContext:           dial,
			ForceAttemptHTTP2:     true,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConnsPerHost:   4,
			ExpectContinueTimeout: time.Second,
		}},
	}
}

type request struct {
	Model       string     `json:"model"`
	Messages    []Message  `json:"messages"`
	Stream      bool       `json:"stream"`
	Temperature float64    `json:"temperature,omitempty"`
	MaxTokens   int        `json:"max_tokens,omitempty"`
	Tools       []ToolSpec `json:"tools,omitempty"`
	ToolChoice  string     `json:"tool_choice,omitempty"`
}

type response struct {
	Choices []struct {
		Message Message `json:"message"`
	} `json:"choices"`
}

type chunk struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
	} `json:"choices"`
}

const maxRequestAttempts = 4

// maxEmptyRetries is how many times a stream that closed with nothing in it is
// retried. Three is enough for the gateway's worst moments.
const maxEmptyRetries = 3

// waitPlan is what Complete uses for one request.
//
// A zero value means "no limit": the request waits as long as the endpoint
// needs. Nothing in this program decides that a model has been silent for too
// long — models on the hosted gateway were measured taking minutes, and killing
// them lost finished work. What is still bounded is the connect handshake and
// the small metadata calls, where a hang really does mean a broken address or
// a dead network.
type waitPlan struct {
	FirstToken time.Duration // 0 = no limit
	StreamIdle time.Duration // 0 = no limit
	// OnWait is called while the request is still waiting, with how long it has
	// been waiting and which phase it is in. The TUI uses it to show a live
	// clock instead of a frozen screen.
	OnWait func(phase string, waited time.Duration)
}

func (c *Client) plan() waitPlan {
	c.mu.Lock()
	p := c.wait
	c.mu.Unlock()
	if p.FirstToken < 0 {
		p.FirstToken = 0
	}
	if p.StreamIdle < 0 {
		p.StreamIdle = 0
	}
	return p
}

// SetWaits installs the per-phase waiting policy. Safe to call while a request
// is in flight: the next one picks it up.
func (c *Client) SetWaits(firstToken, streamIdle time.Duration, onWait func(string, time.Duration)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.wait = waitPlan{FirstToken: firstToken, StreamIdle: streamIdle, OnWait: onWait}
}

// phaseReader times reads by phase: the first byte may take much longer than
// the gaps between later bytes. It reports which phase it is in so the caller
// can build the right error, and it never lets a read block without telling the
// UI how long it has been waiting.
type phaseReader struct {
	body       io.Reader
	firstToken time.Duration
	streamIdle time.Duration
	onWait     func(string, time.Duration)
	tick       time.Duration

	mu        sync.Mutex
	gotFirst  bool
	startedAt time.Time
	lastAt    time.Time
	read      int64
}

func newPhaseReader(body io.Reader, p waitPlan) *phaseReader {
	now := time.Now()
	// The clock on screen ticks once a second. It is a report, not a deadline.
	tick := time.Second
	if lim := shortestPositive(p.FirstToken, p.StreamIdle); lim > 0 {
		if lim/4 < tick {
			tick = lim / 4
		}
		if tick < 50*time.Millisecond {
			tick = 50 * time.Millisecond
		}
	}
	return &phaseReader{
		body:       body,
		firstToken: p.FirstToken,
		streamIdle: p.StreamIdle,
		onWait:     p.OnWait,
		tick:       tick,
		startedAt:  now,
		lastAt:     now,
	}
}

func shortestPositive(a, b time.Duration) time.Duration {
	if a <= 0 {
		return b
	}
	if b <= 0 || a < b {
		return a
	}
	return b
}

// unlimited reports whether this phase may wait forever.
func (r *phaseReader) unlimited() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.gotFirst {
		return r.streamIdle <= 0
	}
	return r.firstToken <= 0
}

// stats reports bytes and timing for error messages.
func (r *phaseReader) stats() (bytes int64, gotFirst bool, since time.Duration) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.read, r.gotFirst, time.Since(r.lastAt)
}

func (r *phaseReader) Read(p []byte) (int, error) {
	if r.unlimited() && r.onWait == nil {
		// Nothing to enforce and nobody to tell: a plain read.
		n, err := r.body.Read(p)
		if err != nil && errors.Is(err, context.Canceled) {
			return n, err
		}
		if n > 0 {
			r.mu.Lock()
			r.gotFirst = true
			r.read += int64(n)
			r.lastAt = time.Now()
			r.mu.Unlock()
		}
		return n, err
	}
	for {
		r.mu.Lock()
		gotFirst := r.gotFirst
		limit := r.firstToken
		phase := PhaseFirstToken
		if gotFirst {
			limit = r.streamIdle
			phase = PhaseStreamIdle
		}
		lastAt := r.lastAt
		r.mu.Unlock()

		type result struct {
			n   int
			err error
		}
		done := make(chan result, 1)
		go func() {
			n, err := r.body.Read(p)
			done <- result{n, err}
		}()

		// A zero limit means no timer at all: the read blocks until the
		// endpoint answers or the transport fails.
		var deadline <-chan time.Time
		if limit > 0 {
			timer := time.NewTimer(limit)
			defer timer.Stop()
			deadline = timer.C
		}
		ticker := time.NewTicker(r.tick)
		for {
			select {
			case res := <-done:
				ticker.Stop()
				if res.n > 0 {
					r.mu.Lock()
					r.gotFirst = true
					r.read += int64(res.n)
					r.lastAt = time.Now()
					r.mu.Unlock()
				}
				return res.n, res.err
			case <-ticker.C:
				if r.onWait != nil {
					r.onWait(phase, time.Since(lastAt))
				}
			case <-deadline:
				ticker.Stop()
				// The goroutine above is still blocked; the caller closes the
				// body, which releases it.
				return 0, &TimeoutError{
					Phase:     phase,
					Limit:     limit,
					Elapsed:   time.Since(lastAt),
					Streaming: gotFirst,
				}
			}
		}
	}
}

// Complete asks the model for one reply, retrying the failures that are worth
// retrying: a busy endpoint, and a stream that closed without a single token.
func (c *Client) Complete(ctx context.Context, messages []Message, tools []ToolSpec, onDelta func(string)) (Message, error) {
	body, err := json.Marshal(request{c.model, messages, true, 0.2, 8192, tools, "auto"})
	if err != nil {
		return Message{}, err
	}
	if len(body) > 16<<20 {
		return Message{}, fmt.Errorf("NIM request exceeds the 16 MiB safety limit")
	}

	tm := newTimer(c.model)

	// Take a slot for this model before any bytes go out. Waiting here is
	// cheaper than waiting inside the provider's queue with four retries.
	c.ensureScheduler()
	c.mu.Lock()
	sched, model := c.sched, c.model
	c.mu.Unlock()
	release, err := sched.acquire(ctx, model)
	if err != nil {
		c.report(tm.finish(0, err))
		return Message{}, err
	}
	defer release()

	var lastErr error
	for attempt := 0; attempt < maxEmptyRetries; attempt++ {
		msg, err := c.attempt(ctx, body, onDelta, tm)
		if err == nil {
			c.report(tm.finish(countToolCalls(msg), nil))
			return msg, nil
		}
		// Keep whatever arrived before the failure: the caller shows it, and
		// losing text the model already produced is worse than the error.
		partial := msg
		lastErr = err
		if ctx.Err() != nil {
			c.report(tm.finish(countToolCalls(partial), ctx.Err()))
			return Message{}, ctx.Err()
		}
		var se *StreamError
		if !errors.As(err, &se) || !se.Empty() {
			c.report(tm.finish(countToolCalls(partial), err))
			return partial, err
		}
		// Silence, not a refusal: say so once and try again.
		if c.plan().OnWait != nil {
			c.plan().OnWait(PhaseFirstToken, 0)
		}
		select {
		case <-ctx.Done():
			c.report(tm.finish(0, ctx.Err()))
			return Message{}, ctx.Err()
		case <-time.After(time.Duration(attempt+1) * 2 * time.Second):
		}
	}
	c.report(tm.finish(0, lastErr))
	return Message{}, lastErr
}

// attempt performs one request and reads what comes back.
func (c *Client) attempt(ctx context.Context, body []byte, onDelta func(string), tm *timer) (Message, error) {
	var resp *http.Response
	for retry := 0; retry < maxRequestAttempts; retry++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return Message{}, err
		}
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "text/event-stream")

		resp, err = c.http.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return Message{}, ctx.Err()
			}
			return Message{}, &ConnectionError{Err: err, Model: c.model}
		}
		if isRetryableStatus(resp.StatusCode) {
			tm.rateLimited()
		}
		if !isRetryableStatus(resp.StatusCode) || retry == maxRequestAttempts-1 {
			break
		}
		delay, retryAllowed := retryDelay(resp.Header.Get("Retry-After"), retry)
		if !retryAllowed {
			break
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		_ = resp.Body.Close()
		tm.retried(delay)
		select {
		case <-ctx.Done():
			return Message{}, ctx.Err()
		case <-time.After(delay):
		}
	}
	defer resp.Body.Close()
	tm.headers(resp.StatusCode)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return Message{}, &APIError{Status: resp.StatusCode, Body: string(data), Model: c.model}
	}

	if !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		return c.readWhole(resp.Body, onDelta, tm)
	}
	return c.readStream(resp.Body, onDelta, tm)
}

// readWhole handles a plain JSON answer, for endpoints that do not stream.
func (c *Client) readWhole(body io.Reader, onDelta func(string), tm *timer) (Message, error) {
	reader := newPhaseReader(body, c.plan())
	data, err := io.ReadAll(io.LimitReader(reader, (32<<20)+1))
	if err != nil {
		return Message{}, c.enrich(err)
	}
	if len(data) > 32<<20 {
		return Message{}, fmt.Errorf("NIM response exceeds the 32 MiB safety limit")
	}
	var value response
	if err := json.Unmarshal(data, &value); err != nil {
		return Message{}, err
	}
	if len(value.Choices) == 0 {
		return Message{}, &StreamError{Err: errors.New("no choices in the response"), Model: c.model}
	}
	msg := value.Choices[0].Message
	if msg.Role == "" {
		msg.Role = "assistant"
	}
	// A non-streaming answer arrives whole: the first and last token are the
	// same instant as far as this client can observe.
	tm.token()
	if msg.Content != "" && onDelta != nil {
		onDelta(msg.Content)
	}
	return msg, nil
}

// readStream reads a server-sent-event stream into one message.
func (c *Client) readStream(body io.Reader, onDelta func(string), tm *timer) (Message, error) {
	var out Message
	calls := map[int]*ToolCall{}
	// A model that accepts the request and then goes silent is the worst
	// failure mode: the round counter climbs, the user sees nothing, and the
	// budget is gone by morning. Watch the gap between events and fail loudly
	// instead, so the TUI can say which model never spoke.
	pr := newPhaseReader(body, c.plan())
	limited := &io.LimitedReader{R: pr, N: (32 << 20) + 1}
	scanner := bufio.NewScanner(limited)
	scanner.Buffer(make([]byte, 65536), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "[DONE]" {
			break
		}
		var value chunk
		if err := json.Unmarshal([]byte(payload), &value); err != nil {
			return out, err
		}
		if len(value.Choices) == 0 {
			continue
		}
		delta := value.Choices[0].Delta
		if delta.Content != "" || len(delta.ToolCalls) > 0 {
			// A tool call with no prose is still the model producing output, so
			// it counts as the first token for TTFT purposes.
			tm.token()
		}
		if delta.Content != "" {
			out.Content += delta.Content
			if onDelta != nil {
				onDelta(delta.Content)
			}
		}
		for _, part := range delta.ToolCalls {
			call := calls[part.Index]
			if call == nil {
				if len(calls) >= 64 {
					return out, fmt.Errorf("NIM response contains more than 64 tool calls")
				}
				call = &ToolCall{Type: "function"}
				calls[part.Index] = call
			}
			if part.ID != "" {
				call.ID = part.ID
			}
			if part.Type != "" {
				call.Type = part.Type
			}
			call.Function.Name += part.Function.Name
			call.Function.Arguments += part.Function.Arguments
		}
	}
	if err := scanner.Err(); err != nil {
		// A phase timeout or a dropped socket: tell them apart, because one is
		// our own limit and the other is evidence the network went away.
		return out, c.enrichStream(err, pr, out.Content)
	}
	if limited.N == 0 {
		return out, fmt.Errorf("NIM stream exceeds the 32 MiB safety limit")
	}
	indices := make([]int, 0, len(calls))
	for index := range calls {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	if len(indices) > 64 {
		return out, fmt.Errorf("NIM response contains more than 64 tool calls")
	}
	for _, index := range indices {
		out.ToolCalls = append(out.ToolCalls, *calls[index])
	}
	out.Role = "assistant"
	if out.Content == "" && len(out.ToolCalls) == 0 {
		// The endpoint closed the stream without saying anything. That is the
		// gateway giving up, not an answer. The caller (Complete) retries a
		// few times before the round is lost.
		return out, &StreamError{
			Err:      errors.New("the endpoint closed the stream without sending a token"),
			Model:    c.model,
			Received: 0,
		}
	}
	return out, nil
}

func isRetryableStatus(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func retryDelay(retryAfter string, attempt int) (time.Duration, bool) {
	if seconds, err := strconv.ParseInt(strings.TrimSpace(retryAfter), 10, 64); err == nil && seconds >= 0 {
		if seconds > 120 {
			return 0, false
		}
		return time.Duration(seconds) * time.Second, true
	}
	if when, err := http.ParseTime(retryAfter); err == nil {
		delay := time.Until(when)
		if delay < 0 {
			delay = 0
		}
		if delay > 120*time.Second {
			return 0, false
		}
		return delay, true
	}
	delay := time.Duration(1<<attempt) * time.Second
	if delay > 8*time.Second {
		delay = 8 * time.Second
	}
	return delay, true
}

// SetModel changes the model used by subsequent requests.
func (c *Client) SetModel(model string) { c.model = model }

// enrich fills in the model name on a timeout produced by the phase reader.
func (c *Client) enrich(err error) error {
	var t *TimeoutError
	if errors.As(err, &t) {
		t.Model = c.model
		return t
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	return err
}

// enrichStream classifies a failure that happened after headers arrived.
func (c *Client) enrichStream(err error, pr *phaseReader, received string) error {
	var t *TimeoutError
	if errors.As(err, &t) {
		t.Model = c.model
		_, gotFirst, _ := pr.stats()
		t.Streaming = gotFirst
		return t
	}
	if errors.Is(err, context.Canceled) {
		return err
	}
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		// The stream ended without [DONE]: the connection went away.
		return &StreamError{Err: err, Received: len(received), Model: c.model}
	}
	// Anything else from the body reader is a transport problem.
	return &StreamError{Err: err, Received: len(received), Model: c.model}
}
