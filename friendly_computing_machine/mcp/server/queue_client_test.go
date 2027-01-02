package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const queueClientTestToken = "svc-credential-test-value"

// queueClientCapture records the last request a fake queue API received.
type queueClientCapture struct {
	mu      sync.Mutex
	method  string
	path    string
	headers http.Header
	body    string
}

func (c *queueClientCapture) record(r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.method, c.path, c.headers, c.body = r.Method, r.URL.Path, r.Header.Clone(), string(b)
}

func queueClientTestPerson() Person {
	return Person{
		SubjectIssuer: "https://keycloak.test/realms/fcm",
		Subject:       "person-sub-4821",
		AgentID:       "agent-qc-7",
		SessionID:     "whagent-sess-qc-9",
	}
}

// queueClientFake starts a fake queue API answering with status and body.
func queueClientFake(t *testing.T, status int, reply string, capture *queueClientCapture) *QueueClient {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if capture != nil {
			capture.record(r)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(ts.Close)
	return NewQueueClient(ts.URL, queueClientTestToken)
}

func TestQueueClientSendsCredentialAndVerifiedPersonAsHeaders(t *testing.T) {
	capture := &queueClientCapture{}
	client := queueClientFake(t, http.StatusOK, `{"items":[]}`, capture)
	person := queueClientTestPerson()

	if _, err := client.Call(context.Background(), person, http.MethodGet, queueAPIPrefix+"queues", nil); err != nil {
		t.Fatalf("Call: %v", err)
	}

	capture.mu.Lock()
	defer capture.mu.Unlock()
	if capture.method != http.MethodGet || capture.path != queueAPIPrefix+"queues" {
		t.Errorf("got %s %s, want GET %squeues", capture.method, capture.path, queueAPIPrefix)
	}
	want := map[string]string{
		"Authorization":        "Bearer " + queueClientTestToken,
		"X-Acting-Sub-Iss":     person.SubjectIssuer,
		"X-Acting-Sub":         person.Subject,
		"X-Acting-Agent-Id":    person.AgentID,
		"X-Whagent-Session-Id": person.SessionID,
	}
	for name, value := range want {
		if got := capture.headers.Get(name); got != value {
			t.Errorf("header %s = %q, want %q", name, got, value)
		}
	}
}

// The acting person travels only in headers: never in the body or the URL.
func TestQueueClientNeverPutsPersonInBodyOrURL(t *testing.T) {
	capture := &queueClientCapture{}
	client := queueClientFake(t, http.StatusOK, `{}`, capture)
	person := queueClientTestPerson()
	body := map[string]string{"queue": "q-1"}

	if _, err := client.Call(context.Background(), person, http.MethodPost, queueAPIPrefix+"queues/q-1/items", body); err != nil {
		t.Fatalf("Call: %v", err)
	}

	capture.mu.Lock()
	defer capture.mu.Unlock()
	for _, leaked := range []string{person.Subject, person.SubjectIssuer, person.AgentID, person.SessionID} {
		if strings.Contains(capture.body, leaked) || strings.Contains(capture.path, leaked) {
			t.Errorf("person value %q leaked into body or path", leaked)
		}
	}
	if got := capture.headers.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
}

func TestQueueClientRefusesPathOutsideQueueRoutes(t *testing.T) {
	capture := &queueClientCapture{}
	client := queueClientFake(t, http.StatusOK, `{}`, capture)
	for _, path := range []string{"/internal/other/v1/queues", "/queues", "/internal/queue/v1"} {
		_, err := client.Call(context.Background(), queueClientTestPerson(), http.MethodGet, path, nil)
		if err == nil {
			t.Errorf("Call(%q): want refusal", path)
		}
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	if capture.path != "" {
		t.Errorf("a refused path still reached the queue API: %q", capture.path)
	}
}

func TestQueueClientRefusesCallWithoutVerifiedPerson(t *testing.T) {
	capture := &queueClientCapture{}
	client := queueClientFake(t, http.StatusOK, `{}`, capture)
	for _, person := range []Person{{Subject: "sub-only"}, {SubjectIssuer: "https://iss.test"}, {}} {
		if _, err := client.Call(context.Background(), person, http.MethodGet, queueAPIPrefix+"queues", nil); err == nil {
			t.Errorf("Call with person %+v: want refusal", person)
		}
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	if capture.path != "" {
		t.Errorf("a call with no verified person reached the queue API")
	}
}

func TestQueueClient5xxIsUnavailable(t *testing.T) {
	client := queueClientFake(t, http.StatusBadGateway, "upstream secret-body-text", nil)
	_, err := client.Call(context.Background(), queueClientTestPerson(), http.MethodGet, queueAPIPrefix+"queues", nil)
	if !errors.Is(err, ErrQueueUnavailable) {
		t.Fatalf("5xx: error %v, want ErrQueueUnavailable", err)
	}
	if strings.Contains(err.Error(), "secret-body-text") {
		t.Errorf("5xx error carries the response body: %q", err)
	}
}

func TestQueueClientBelow500IsStatusErrorWithoutBody(t *testing.T) {
	client := queueClientFake(t, http.StatusConflict, "echo of secret-body-text", nil)
	_, err := client.Call(context.Background(), queueClientTestPerson(), http.MethodGet, queueAPIPrefix+"queues", nil)
	var statusErr *QueueStatusError
	if !errors.As(err, &statusErr) || statusErr.Status != http.StatusConflict {
		t.Fatalf("4xx: error %v, want QueueStatusError{409}", err)
	}
	if errors.Is(err, ErrQueueUnavailable) {
		t.Error("4xx must not read as an unavailable queue API")
	}
	if strings.Contains(err.Error(), "secret-body-text") {
		t.Errorf("4xx error carries the response body: %q", err)
	}
}

// A slow queue API call gives up before the tool deadline, as unavailable.
func TestQueueClientTimeoutIsUnavailableAndShorterThanToolDeadline(t *testing.T) {
	if queueCallTimeout >= ToolDeadline {
		t.Fatalf("queueCallTimeout %v must be shorter than ToolDeadline %v", queueCallTimeout, ToolDeadline)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}))
	t.Cleanup(ts.Close)
	client := NewQueueClient(ts.URL, queueClientTestToken)
	client.http.Timeout = 100 * time.Millisecond

	start := time.Now()
	_, err := client.Call(context.Background(), queueClientTestPerson(), http.MethodGet, queueAPIPrefix+"queues", nil)
	if !errors.Is(err, ErrQueueUnavailable) {
		t.Fatalf("timeout: error %v, want ErrQueueUnavailable", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Errorf("timed-out call took %v", elapsed)
	}
}
