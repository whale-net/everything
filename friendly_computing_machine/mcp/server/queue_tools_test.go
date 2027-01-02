package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const listQueuesTestBody = `{"items":[],"message":"no queues"}`

// listQueuesTestClient starts a fake queue API answering the listing route.
func listQueuesTestClient(t *testing.T, capture *queueClientCapture) *QueueClient {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if capture != nil {
			capture.record(r)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, listQueuesTestBody)
	}))
	t.Cleanup(ts.Close)
	return NewQueueClient(ts.URL, queueClientTestToken)
}

func TestListQueuesToolSpecChangesNothingAndTakesNoInputs(t *testing.T) {
	spec := ListQueuesTool(listQueuesTestClient(t, nil))
	if spec.Name != "list_queues" {
		t.Fatalf("Name = %q, want list_queues", spec.Name)
	}
	if spec.Writes {
		t.Error("list_queues must declare writes=False")
	}
	if spec.TimeoutResult == "" || !strings.Contains(spec.TimeoutResult, "could_not_read") {
		t.Errorf("TimeoutResult = %q, want code could_not_read", spec.TimeoutResult)
	}
	if spec.InputSchema == nil || spec.InputSchema.AdditionalProperties == nil {
		t.Fatal("schema must refuse additional properties and declare no inputs")
	}
	if len(spec.InputSchema.Properties) != 0 {
		t.Errorf("list_queues has inputs %v, want none", spec.InputSchema.Properties)
	}
	if !strings.Contains(spec.Description, "user_text") {
		t.Errorf("Description must warn about user_text, got %q", spec.Description)
	}
}

// Scaffold check: the handler reaches GET /internal/queue/v1/queues and passes
// the JSON body through unchanged.
func TestListQueuesToolCallsQueuesRouteAndPassesBodyThrough(t *testing.T) {
	capture := &queueClientCapture{}
	spec := ListQueuesTool(listQueuesTestClient(t, capture))
	got, err := spec.Handler(context.Background(), queueClientTestPerson(), json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("Handler: %v", err)
	}
	if got != listQueuesTestBody {
		t.Errorf("Handler text = %q, want %q", got, listQueuesTestBody)
	}
	capture.mu.Lock()
	defer capture.mu.Unlock()
	if capture.method != http.MethodGet || capture.path != queueAPIPrefix+"queues" {
		t.Errorf("got %s %s, want GET %squeues", capture.method, capture.path, queueAPIPrefix)
	}
}
