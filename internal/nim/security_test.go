package nim

// Security tests: the API key must not escape through any string this package
// produces. These are behavioural - they read the actual error text and the
// actual request, not the source.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const secretKey = "nvapi-THIS-MUST-NOT-APPEAR-0123456789"

// APIError.Body carries whatever the server said. Make sure no code path
// copies the request's Authorization header into a message.
func TestErrorsNeverContainTheKey(t *testing.T) {
	cases := []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"unauthorised", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":"invalid api key"}`)
		}},
		{"server error", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(500)
			fmt.Fprint(w, `{"error":"boom"}`)
		}},
		{"garbage body", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `not json`)
		}},
		{"empty stream", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(200)
			fmt.Fprint(w, "data: [DONE]\n\n")
		}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			defer srv.Close()
			c := NewClient(srv.URL, secretKey, "m")
			c.SetWaits(300*time.Millisecond, 300*time.Millisecond, nil)

			_, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
			if err == nil {
				// Some cases may succeed; that is fine, but nothing to check.
				return
			}
			if strings.Contains(err.Error(), secretKey) {
				t.Fatalf("the API key leaked into an error message: %v", err)
			}
		})
	}
}

// Connection failures wrap a net error; the URL must not carry the key.
func TestConnectionErrorDoesNotCarryTheKey(t *testing.T) {
	c := NewClient("http://127.0.0.1:1", secretKey, "m")
	_, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)
	if err == nil {
		t.Fatal("expected a connection failure")
	}
	if strings.Contains(err.Error(), secretKey) {
		t.Fatalf("key leaked: %v", err)
	}
	var ce *ConnectionError
	if !errors.As(err, &ce) {
		t.Logf("error type was %T (not ConnectionError); text still clean", err)
	}
}

// The key must be in the header, and nowhere else in the request.
func TestKeyTravelsInTheHeaderOnly(t *testing.T) {
	var sawAuth string
	var sawBody string
	body := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawAuth = r.Header.Get("Authorization")
		buf := make([]byte, r.ContentLength)
		_, _ = r.Body.Read(buf)
		body <- string(buf)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"}}]}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, secretKey, "m")
	if _, err := c.Complete(context.Background(), []Message{{Role: "user", Content: "hello"}}, nil, nil); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if !strings.HasPrefix(sawAuth, "Bearer ") {
		t.Errorf("authorization header: %q", sawAuth)
	}
	sawBody = <-body
	if strings.Contains(sawBody, secretKey) {
		t.Error("the key was serialised into the request body")
	}
}

// Telemetry records must not carry credentials either: they are printed.
func TestRecordsCarryNoCredentials(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		fmt.Fprint(w, `{"error":"nope"}`)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, secretKey, "m")
	var got RequestRecord
	c.SetRecorder(func(r RequestRecord) { got = r })
	_, _ = c.Complete(context.Background(), []Message{{Role: "user", Content: "x"}}, nil, nil)

	if strings.Contains(got.Err, secretKey) {
		t.Errorf("record error text carries the key: %q", got.Err)
	}
	if strings.Contains(got.Model, secretKey) {
		t.Error("record model carries the key")
	}
}
