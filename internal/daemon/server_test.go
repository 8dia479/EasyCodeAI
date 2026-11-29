package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// slowModel answers after a delay, one token at a time. The delay is the whole
// point: the test must hang up while the model is still talking.
func slowModel(t *testing.T, delay time.Duration) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/models") {
			json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{{"id": "test-model"}},
			})
			return
		}
		time.Sleep(delay)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		// The harness only stops looping when the model says it is done; a
		// test model that stays silent gets a round limit, not an answer.
		for _, chunk := range []string{"힌지 ", "간격은 ", "0.2mm", "입니다. ", "<easycode-done>"} {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", chunk)
			flusher.Flush()
			time.Sleep(30 * time.Millisecond)
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		flusher.Flush()
	}))
}

func newTestServer(t *testing.T, model string) (*Server, *httptest.Server, string) {
	t.Helper()
	root := t.TempDir()
	modelSrv := slowModel(t, 300*time.Millisecond)
	t.Cleanup(modelSrv.Close)
	s := New(Options{
		Root: root, Model: "test-model", BaseURL: modelSrv.URL,
		APIKey: "k", StateDir: filepath.Join(root, ".easycode", "daemon"),
	})
	httpSrv := httptest.NewServer(s.Handler())
	t.Cleanup(httpSrv.Close)
	return s, httpSrv, root
}

// loginAdmin creates the first account and returns its session cookie, which is
// what every authenticated call now needs.
func loginAdmin(t *testing.T, httpSrv *httptest.Server) *http.Cookie {
	t.Helper()
	resp, body := doJSON(t, "POST", httpSrv.URL+"/api/auth/register",
		`{"name":"tester","password":"testpass123"}`, nil)
	if resp.StatusCode != 200 {
		t.Fatalf("register: %d %s", resp.StatusCode, body)
	}
	c := sessionCookie(resp)
	if c == nil {
		t.Fatal("no session cookie from the first account")
	}
	return c
}

func authed(t *testing.T, method, url, body string, cookie *http.Cookie) *http.Response {
	t.Helper()
	resp, _ := doJSON(t, method, url, body, cookie)
	return resp
}

// TestJobSurvivesTheClientHangingUp is the requirement in one test: start a
// turn, drop the connection immediately, and the answer must still arrive.
func TestJobSurvivesTheClientHangingUp(t *testing.T) {
	_, httpSrv, _ := newTestServer(t, "test-model")
	cookie := loginAdmin(t, httpSrv)

	_, body := doJSON(t, "POST", httpSrv.URL+"/api/jobs", `{"prompt":"힌지 설계해줘"}`, cookie)
	var created struct{ ID string }
	json.Unmarshal([]byte(body), &created)
	if created.ID == "" {
		t.Fatal("no job id returned")
	}

	// Attach, read one event, then hang up mid-answer.
	streamReq, _ := http.NewRequest("GET", httpSrv.URL+"/api/jobs/"+created.ID+"?stream=1", nil)
	streamReq.AddCookie(cookie)
	streamResp, err := http.DefaultClient.Do(streamReq)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(streamResp.Body)
	reader.ReadString('\n')
	streamResp.Body.Close() // the client is gone

	// Come back and wait for the job to finish on its own. Generous on purpose:
	// this asserts the turn survives the disconnect, not how fast it is, and a
	// machine running the whole suite at once is slower than an idle one.
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		_, body := doJSON(t, "GET", httpSrv.URL+"/api/jobs/"+created.ID, "", cookie)
		var data struct {
			Job    Job     `json:"job"`
			Events []Event `json:"events"`
		}
		json.Unmarshal([]byte(body), &data)
		if data.Job.Phase == "done" {
			if !strings.Contains(data.Job.Answer, "힌지") {
				t.Fatalf("answer is missing after reconnect: %q", data.Job.Answer)
			}
			return
		}
		if data.Job.Phase == "error" {
			t.Fatalf("job failed instead of continuing: %s", data.Job.Err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("the job never finished after the client disconnected")
}

// TestRestartIsReportedNotForgotten: a job left running by a dead process must
// be shown as interrupted, not as a spinner that never ends.
func TestRestartIsReportedNotForgotten(t *testing.T) {
	dir := t.TempDir()
	job := Job{ID: "abc123", Prompt: "긴 작업", Phase: "running", Started: time.Now()}
	data, _ := json.Marshal(job)
	os.WriteFile(filepath.Join(dir, "abc123.json"), data, 0o600)

	store := newJobStore(dir)
	store.loadRestored(10)
	got, ok := store.get("abc123")
	if !ok {
		t.Fatal("the interrupted job was not restored")
	}
	if got.Phase != "error" || !strings.Contains(got.Err, "종료") {
		t.Fatalf("an interrupted job was not reported honestly: %+v", got)
	}
}

// TestTwoJobsInOneProjectAreRefused: interleaving two turns would corrupt both
// conversations.
func TestTwoJobsInOneProjectAreRefused(t *testing.T) {
	_, httpSrv, _ := newTestServer(t, "test-model")
	cookie := loginAdmin(t, httpSrv)
	body := `{"prompt":"첫 작업"}`
	authed(t, "POST", httpSrv.URL+"/api/jobs", body, cookie)
	r2 := authed(t, "POST", httpSrv.URL+"/api/jobs", body, cookie)
	if r2.StatusCode != http.StatusConflict {
		t.Fatalf("second concurrent job got %d, want 409", r2.StatusCode)
	}
}

// TestApiRequiresApprovedAccount: the daemon listens on a network, so an
// unauthenticated request must not reach a shell.
func TestApiRequiresApprovedAccount(t *testing.T) {
	_, srv, _ := newTestServer(t, "test-model")
	resp := authed(t, "GET", srv.URL+"/api/state", "", nil)
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("anonymous request got %d", resp.StatusCode)
	}
	cookie := loginAdmin(t, srv)
	resp = authed(t, "GET", srv.URL+"/api/state", "", cookie)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("authenticated request got %d", resp.StatusCode)
	}
}

func TestIndexServesTheClient(t *testing.T) {
	s := New(Options{Root: t.TempDir(), Model: "m", StateDir: t.TempDir()})
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	buf := new(strings.Builder)
	bufio.NewReader(resp.Body).WriteTo(buf)
	if !strings.Contains(buf.String(), "EasyCodeAI") || !strings.Contains(buf.String(), "/api/jobs") {
		t.Fatal("the served page is not the chat client")
	}
}

var _ = context.Background
