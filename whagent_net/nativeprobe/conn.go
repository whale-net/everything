package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Event is one provider message with its arrival time since the dial.
type Event struct {
	At   time.Duration
	Type string
	Body map[string]any
}

// str reads a nested string, "" when any step is missing.
func (e Event) str(path ...string) string {
	s, _ := dig(e.Body, path...).(string)
	return s
}

func dig(v any, path ...string) any {
	for _, p := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[p]
	}
	return v
}

// Conn is one realtime connection that keeps every event it receives.
type Conn struct {
	ws     *websocket.Conn
	header http.Header
	start  time.Time
	mu     sync.Mutex
	events []Event
	err    error
	wake   chan struct{}
}

// realtimeURL pins one provider and turns fallback off.
func realtimeURL(base, model, provider string) (string, error) {
	u, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	pin, err := json.Marshal(map[string]any{"only": []string{provider}, "allow_fallbacks": false})
	if err != nil {
		return "", err
	}
	q := u.Query()
	q.Set("model", model)
	q.Set("provider", string(pin))
	u.RawQuery = q.Encode()
	return u.String(), nil
}

// RefusedError is a connection refused before the WebSocket opened.
type RefusedError struct {
	Status int
	Code   string
	Reason string // OpenRouter's own message; no session exists yet, so no user content
}

func (e *RefusedError) Error() string {
	return fmt.Sprintf("connection refused: HTTP %d code %q: %.300s", e.Status, e.Code, e.Reason)
}

// Dial opens the connection. Errors never include the key.
func Dial(ctx context.Context, base, key string, lim Limits) (*Conn, error) {
	target, err := realtimeURL(base, lim.Model, lim.Provider)
	if err != nil {
		return nil, err
	}
	start := time.Now()
	ws, resp, err := websocket.DefaultDialer.DialContext(ctx, target, http.Header{"Authorization": {"Bearer " + key}})
	if err != nil {
		if resp != nil {
			code, reason := refusal(resp.Body)
			return nil, &RefusedError{Status: resp.StatusCode, Code: code, Reason: reason}
		}
		return nil, fmt.Errorf("dial: %w", err)
	}
	c := &Conn{ws: ws, header: resp.Header, start: start, wake: make(chan struct{})}
	go c.read()
	return c, nil
}

func refusal(body io.Reader) (code, reason string) {
	var parsed struct {
		Error struct {
			Message  string `json:"message"`
			Metadata struct {
				Code string `json:"realtime_error_code"`
			} `json:"metadata"`
		} `json:"error"`
	}
	b, _ := io.ReadAll(io.LimitReader(body, 1<<16))
	if json.Unmarshal(b, &parsed) != nil {
		return "", "unreadable response"
	}
	return parsed.Error.Metadata.Code, parsed.Error.Message
}

func (c *Conn) read() {
	for {
		_, msg, err := c.ws.ReadMessage()
		at := time.Since(c.start)
		c.mu.Lock()
		if err != nil {
			c.err = err
		} else {
			var body map[string]any
			if json.Unmarshal(msg, &body) == nil {
				t, _ := body["type"].(string)
				c.events = append(c.events, Event{At: at, Type: t, Body: body})
			}
		}
		close(c.wake)
		c.wake = make(chan struct{})
		c.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// headersNaming lists handshake headers that mention the word.
func (c *Conn) headersNaming(word string) []string {
	var names []string
	for k, v := range c.header {
		if strings.Contains(strings.ToLower(k+strings.Join(v, " ")), strings.ToLower(word)) {
			names = append(names, k)
		}
	}
	return names
}

// Send writes one client event.
func (c *Conn) Send(v map[string]any) error { return c.ws.WriteJSON(v) }

// Mark is a position in the event log.
func (c *Conn) Mark() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.events)
}

// Since copies the events after a mark.
func (c *Conn) Since(mark int) []Event {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]Event(nil), c.events[mark:]...)
}

// Elapsed is the time since the dial began.
func (c *Conn) Elapsed() time.Duration { return time.Since(c.start) }

var errTimeout = errors.New("timed out")

// Wait returns the first event after mark that matches.
func (c *Conn) Wait(ctx context.Context, mark int, timeout time.Duration, match func(Event) bool) (Event, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, timeout, errTimeout)
	defer cancel()
	for i := mark; ; {
		c.mu.Lock()
		for ; i < len(c.events); i++ {
			if match(c.events[i]) {
				e := c.events[i]
				c.mu.Unlock()
				return e, nil
			}
		}
		err, wake := c.err, c.wake
		c.mu.Unlock()
		if err != nil {
			return Event{}, fmt.Errorf("connection closed: %w", err)
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return Event{}, context.Cause(ctx)
		}
	}
}

func typed(types ...string) func(Event) bool {
	return func(e Event) bool {
		for _, t := range types {
			if e.Type == t {
				return true
			}
		}
		return false
	}
}

// Close ends the session normally and reports how long it was open.
func (c *Conn) Close() time.Duration {
	open := c.Elapsed()
	_ = c.ws.WriteControl(websocket.CloseMessage,
		websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(2*time.Second))
	_ = c.ws.Close()
	return open
}

// scrub removes audio and real ids from a message so its shape can be kept.
// Ids become stable placeholders, so links between messages survive.
type scrubber struct{ ids map[string]string }

func (s *scrubber) scrub(key string, v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		audio := strings.Contains(fmt.Sprint(t["type"]), "audio.delta")
		for k, x := range t {
			if str, ok := x.(string); ok && str != "" && (k == "audio" || (audio && k == "delta")) {
				out[k] = fmt.Sprintf("<audio %d bytes>", base64.StdEncoding.DecodedLen(len(str)))
				continue
			}
			out[k] = s.scrub(k, x)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = s.scrub(key, x)
		}
		return out
	case string:
		if t != "" && (key == "id" || strings.HasSuffix(key, "_id")) {
			if s.ids == nil {
				s.ids = map[string]string{}
			}
			if _, ok := s.ids[t]; !ok {
				s.ids[t] = fmt.Sprintf("id_%d", len(s.ids)+1)
			}
			return s.ids[t]
		}
	}
	return v
}
