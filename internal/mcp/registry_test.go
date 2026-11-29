package mcp

// Regression tests for the MCP client. The package had none before this file,
// which is why the two hard faults below (a hang with no deadline, and a
// goroutine that outlives its timeout) could survive in a released branch.
//
// Every test drives a real subprocess, because the behaviour that matters -
// JSON-RPC over a pipe - is exactly what a fake would paper over. The helper
// server is this test binary re-executed with an env marker, so it needs no
// external tool beyond the Go runtime.

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// helperEnv makes the test binary act as an MCP server.
const helperEnv = "EASYCODE_MCP_HELPER"

func TestMain(m *testing.M) {
	if mode := os.Getenv(helperEnv); mode != "" {
		runHelper(mode)
		return
	}
	os.Exit(m.Run())
}

// runHelper speaks just enough MCP to exercise the client. The mode selects the
// misbehaviour to simulate.
func runHelper(mode string) {
	in := bufio.NewReader(os.Stdin)
	out := bufio.NewWriter(os.Stdout)
	defer out.Flush()

	for {
		line, err := in.ReadBytes('\n')
		if err != nil {
			return
		}
		var req struct {
			ID     int             `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if json.Unmarshal(line, &req) != nil {
			continue
		}
		reply := func(result interface{}) {
			b, _ := json.Marshal(map[string]interface{}{
				"jsonrpc": "2.0", "id": req.ID, "result": result,
			})
			out.Write(append(b, '\n'))
			out.Flush()
		}

		switch req.Method {
		case "initialize":
			if mode == "hang-init" {
				// Never answer. The client must impose its own deadline.
				// Block on a sleep, not select{}: with only blocked goroutines
				// the Go runtime declares a deadlock and exits, which would
				// look like a crash rather than a silent server.
				time.Sleep(time.Hour)
			}
			reply(map[string]interface{}{
				"protocolVersion": "2024-11-05",
				"serverInfo":      map[string]string{"name": "helper", "version": "1"},
				"capabilities":    map[string]interface{}{},
			})
		case "tools/list":
			if mode == "hang-list" {
				time.Sleep(time.Hour)
			}
			reply(map[string]interface{}{
				"tools": []map[string]interface{}{
					{"name": "echo", "description": "echoes its text",
						"inputSchema": map[string]interface{}{"type": "object"}},
					{"name": "boom", "description": "always fails",
						"inputSchema": map[string]interface{}{"type": "object"}},
				},
			})
		case "tools/call":
			var p struct {
				Name      string                 `json:"name"`
				Arguments map[string]interface{} `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if mode == "hang-call" {
				time.Sleep(time.Hour)
			}
			if p.Name == "boom" {
				b, _ := json.Marshal(map[string]interface{}{
					"jsonrpc": "2.0", "id": req.ID,
					"error": map[string]interface{}{"code": -32000, "message": "boom refuses"},
				})
				out.Write(append(b, '\n'))
				out.Flush()
				continue
			}
			text, _ := p.Arguments["text"].(string)
			reply(map[string]interface{}{
				"content": []map[string]interface{}{{"type": "text", "text": "echo:" + text}},
			})
		case "notifications/initialized":
			// No reply for notifications.
		default:
			b, _ := json.Marshal(map[string]interface{}{
				"jsonrpc": "2.0", "id": req.ID,
				"error": map[string]interface{}{"code": -32601, "message": "no such method"},
			})
			out.Write(append(b, '\n'))
			out.Flush()
		}
	}
}

// helperServer registers this binary as an MCP server with the given mode.
func helperServer(t *testing.T, reg *Registry, name, mode string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("locating test binary: %v", err)
	}
	if err := reg.Register(Server{
		Name:    name,
		Command: self,
		Env:     []string{helperEnv + "=" + mode},
	}); err != nil {
		t.Fatalf("registering helper: %v", err)
	}
}

// newTestRegistry builds a registry that writes nowhere the developer cares
// about, so a failed run cannot clobber ~/.easycode/mcp.json.
func newTestRegistry(t *testing.T) *Registry {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	reg := NewRegistry()
	t.Cleanup(reg.Close)
	return reg
}

func TestToolsListsWhatTheServerAdvertises(t *testing.T) {
	reg := newTestRegistry(t)
	helperServer(t, reg, "helper", "ok")

	tools, failed := reg.Tools()
	if len(failed) != 0 {
		t.Fatalf("unexpected failures: %v", failed)
	}
	if len(tools) != 2 {
		t.Fatalf("want 2 tools, got %d: %+v", len(tools), tools)
	}
	names := map[string]bool{}
	for _, tl := range tools {
		names[tl.Name] = true
		if tl.Server != "helper" {
			t.Errorf("tool %q attributed to %q", tl.Name, tl.Server)
		}
	}
	if !names["echo"] || !names["boom"] {
		t.Errorf("missing expected tools: %v", names)
	}
}

func TestCallReturnsTheToolResult(t *testing.T) {
	reg := newTestRegistry(t)
	helperServer(t, reg, "helper", "ok")

	got, err := reg.Call("helper", "echo", map[string]interface{}{"text": "hello"})
	if err != nil {
		t.Fatalf("call: %v", err)
	}
	if !strings.Contains(string(got), "echo:hello") {
		t.Errorf("result did not carry the echo: %s", got)
	}
}

func TestCallReportsToolError(t *testing.T) {
	reg := newTestRegistry(t)
	helperServer(t, reg, "helper", "ok")

	_, err := reg.Call("helper", "boom", nil)
	if err == nil {
		t.Fatal("a tool that returns an rpc error must not look like success")
	}
	if !strings.Contains(err.Error(), "boom refuses") {
		t.Errorf("error lost the server's message: %v", err)
	}
}

func TestCallOnUnregisteredServer(t *testing.T) {
	reg := newTestRegistry(t)
	_, err := reg.Call("nope", "echo", nil)
	if err == nil {
		t.Fatal("expected an error for an unregistered server")
	}
}

// B1 regression: a server that accepts the process but never answers
// initialize used to block Tools() forever, which blocked agent start-up.
func TestToolsTimesOutOnASilentServer(t *testing.T) {
	reg := newTestRegistry(t)
	reg.SetCallTimeout(700 * time.Millisecond)
	helperServer(t, reg, "silent", "hang-init")

	done := make(chan struct{})
	var tools []Tool
	var failed []string
	go func() {
		tools, failed = reg.Tools()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("Tools() never returned: the initialize call has no deadline")
	}
	if len(tools) != 0 {
		t.Errorf("a silent server must contribute no tools, got %+v", tools)
	}
	if len(failed) != 1 {
		t.Fatalf("want one reported failure, got %v", failed)
	}
	if !strings.Contains(strings.ToLower(strings.Join(failed, " ")), "timed out") {
		t.Errorf("failure should name the timeout, got %v", failed)
	}
}

func TestToolsTimesOutOnSilentToolsList(t *testing.T) {
	reg := newTestRegistry(t)
	reg.SetCallTimeout(700 * time.Millisecond)
	helperServer(t, reg, "silent", "hang-list")

	done := make(chan struct{})
	var failed []string
	go func() {
		_, failed = reg.Tools()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("tools/list hung with no deadline")
	}
	if len(failed) != 1 {
		t.Fatalf("want one failure, got %v", failed)
	}
}

// B2 regression: the previous implementation raced a goroutine against a
// timer and returned on the timer, leaving the goroutine parked in ReadBytes
// for the life of the process.
func TestCallTimeoutDoesNotLeakAGoroutine(t *testing.T) {
	reg := newTestRegistry(t)
	reg.SetCallTimeout(600 * time.Millisecond)
	reg.SetToolTimeout(600 * time.Millisecond)
	helperServer(t, reg, "silent", "hang-call")

	before := runtimeGoroutines()

	if _, err := reg.Call("silent", "echo", map[string]interface{}{"text": "x"}); err == nil {
		t.Fatal("a silent server must time out, not succeed")
	} else if !strings.Contains(strings.ToLower(err.Error()), "timed out") {
		t.Errorf("want a timeout error, got %v", err)
	}

	// Give the abandoned read a moment to unwind if it is going to.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if runtimeGoroutines() <= before+2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("goroutines: %d before, %d after a timed out call", before, runtimeGoroutines())
}

// A timed out session must be discarded, not reused: its reader is parked
// mid-frame, so the next call would read the previous reply.
func TestCallAfterTimeoutStartsAFreshSession(t *testing.T) {
	reg := newTestRegistry(t)
	reg.SetCallTimeout(600 * time.Millisecond)
	reg.SetToolTimeout(600 * time.Millisecond)
	helperServer(t, reg, "slow", "hang-call")

	if _, err := reg.Call("slow", "echo", nil); err == nil {
		t.Fatal("expected a timeout")
	}
	// The registry should have dropped the stuck session. Restarting it must
	// produce a working (if still slow) session rather than deadlocking on a
	// half-read pipe.
	start := time.Now()
	_, err := reg.Call("slow", "echo", nil)
	if err == nil {
		t.Fatal("the helper still hangs, so this must time out again")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("second call took %s: the dead session was reused", elapsed)
	}
}

// B5 regression: a server whose process died stayed in the procs map, so
// every later call failed without ever trying to start it again.
func TestDeadServerIsRestarted(t *testing.T) {
	reg := newTestRegistry(t)
	helperServer(t, reg, "helper", "ok")

	if _, err := reg.Call("helper", "echo", map[string]interface{}{"text": "one"}); err != nil {
		t.Fatalf("first call: %v", err)
	}
	// Kill the child the way a crash would.
	reg.mu.Lock()
	sess := reg.procs["helper"]
	reg.mu.Unlock()
	if sess == nil {
		t.Fatal("no session to kill")
	}
	_ = sess.cmd.Process.Kill()
	// Wait for the process to actually go away.
	_, _ = sess.cmd.Process.Wait()

	done := make(chan struct{})
	var err error
	go func() {
		_, err = reg.Call("helper", "echo", map[string]interface{}{"text": "two"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Call blocked after the server died")
	}
	if err != nil {
		t.Fatalf("a dead server should be restarted transparently, got %v", err)
	}
}

// Concurrent calls must not interleave frames on one pipe.
func TestConcurrentCallsDoNotMixReplies(t *testing.T) {
	reg := newTestRegistry(t)
	reg.SetCallTimeout(15 * time.Second)
	helperServer(t, reg, "helper", "ok")

	var wg sync.WaitGroup
	errs := make(chan string, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			want := fmt.Sprintf("v%d", n)
			got, err := reg.Call("helper", "echo", map[string]interface{}{"text": want})
			if err != nil {
				errs <- fmt.Sprintf("call %d: %v", n, err)
				return
			}
			if !strings.Contains(string(got), "echo:"+want) {
				errs <- fmt.Sprintf("call %d got the wrong reply: %s", n, got)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
}

func TestRegisterRejectsEmptyName(t *testing.T) {
	reg := newTestRegistry(t)
	if err := reg.Register(Server{Name: "", Command: "true"}); err == nil {
		t.Error("an unnamed server must be refused")
	}
}

func TestUnregisterStopsTheProcess(t *testing.T) {
	reg := newTestRegistry(t)
	helperServer(t, reg, "helper", "ok")
	if _, err := reg.Call("helper", "echo", map[string]interface{}{"text": "x"}); err != nil {
		t.Fatalf("call: %v", err)
	}
	reg.mu.Lock()
	sess := reg.procs["helper"]
	reg.mu.Unlock()
	if sess == nil || sess.cmd.Process == nil {
		t.Skip("no live process to observe")
	}
	pid := sess.cmd.Process.Pid

	if !reg.Unregister("helper") {
		t.Fatal("unregister should report that it removed something")
	}
	// The child should be gone or on its way out.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := sess.cmd.Process.Signal(os.Signal(nil)); err != nil {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	// Signal(nil) on an unreaped child still succeeds, so fall back to a
	// process listing rather than claiming a false pass.
	if procAlive(pid) {
		t.Errorf("process %d still running after Unregister", pid)
	}
}

// procAlive reports whether a pid is still present in /proc.
func procAlive(pid int) bool {
	_, err := os.Stat(fmt.Sprintf("/proc/%d", pid))
	return err == nil
}

// runtimeGoroutines is wrapped so the leak test reads like the assertion it is.
func runtimeGoroutines() int { return runtime.NumGoroutine() }
