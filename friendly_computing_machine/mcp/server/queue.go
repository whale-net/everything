package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// queueCallTimeout is shorter than ToolDeadline, so a slow queue API call
// returns to the handler before its deadline.
const queueCallTimeout = 6 * time.Second

// queueAPIPrefix is the only path prefix the client will call (FCM's queue routes).
const queueAPIPrefix = "/internal/queue/v1/"

// maxQueueResponse caps how much of a queue API response is read.
const maxQueueResponse = 1 << 20

// ErrQueueUnavailable means the queue API timed out or returned a 5xx.
var ErrQueueUnavailable = errors.New("queue api unavailable")

// QueueStatusError is a non-2xx answer below 500. The body is never included.
type QueueStatusError struct {
	Status int
}

func (e *QueueStatusError) Error() string {
	return fmt.Sprintf("queue api refused the call with status %d", e.Status)
}

// QueueClient calls FCM's Python queue API. It sends the service credential
// and the verified person as headers, never in the URL or body.
type QueueClient struct {
	baseURL string
	token   string
	http    *http.Client
}

// Header names carrying the service credential and the acting person. The
// Python queue API reads these same names.
const (
	headerSubIss    = "X-Acting-Sub-Iss"
	headerSub       = "X-Acting-Sub"
	headerAgentID   = "X-Acting-Agent-Id"
	headerSessionID = "X-Whagent-Session-Id"
)

// NewQueueClient builds a client for the queue API at baseURL.
func NewQueueClient(baseURL, token string) *QueueClient {
	return &QueueClient{
		baseURL: strings.TrimRight(baseURL, "/"),
		token:   token,
		http:    &http.Client{Timeout: queueCallTimeout},
	}
}

// Call sends method with body (JSON-encoded when non-nil) to path for person,
// and returns the response body. path must sit under /internal/queue/v1/.
func (c *QueueClient) Call(ctx context.Context, person Person, method, path string, body any) ([]byte, error) {
	if !strings.HasPrefix(path, queueAPIPrefix) {
		return nil, fmt.Errorf("queue api path must start with %s", queueAPIPrefix)
	}
	if person.SubjectIssuer == "" || person.Subject == "" {
		return nil, errors.New("queue api call has no verified person")
	}

	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("encode queue api body: %w", err)
		}
		reader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, fmt.Errorf("build queue api request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set(headerSubIss, person.SubjectIssuer)
	req.Header.Set(headerSub, person.Subject)
	req.Header.Set(headerAgentID, person.AgentID)
	req.Header.Set(headerSessionID, person.SessionID)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrQueueUnavailable, errKind(err))
	}
	defer resp.Body.Close()

	if resp.StatusCode >= http.StatusInternalServerError {
		return nil, fmt.Errorf("%w: status %d", ErrQueueUnavailable, resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &QueueStatusError{Status: resp.StatusCode}
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxQueueResponse))
}

// errKind names a transport failure without its text, which may carry the URL.
func errKind(err error) string {
	if errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout") {
		return "timeout"
	}
	return "transport error"
}
