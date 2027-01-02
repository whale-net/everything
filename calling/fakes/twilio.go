// Package fakes holds in-process stand-ins for Twilio and whagent-net.
package fakes

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
)

// TwilioRequest is one request the fake Twilio received.
type TwilioRequest struct {
	Method  string
	Address string
	Path    string
	Form    url.Values
}

// twilioReplyOverride replaces the default create reply.
type twilioReplyOverride struct {
	code int
	body string
}

// Twilio is a fake Twilio REST server that records every request.
type Twilio struct {
	server *httptest.Server

	mu          sync.Mutex
	requests    []TwilioRequest
	calls       map[string]string
	nextID      int
	override    *twilioReplyOverride
	loseCreates bool
}

// NewTwilio starts a fake Twilio server. The caller must call Close.
func NewTwilio() *Twilio {
	t := &Twilio{calls: map[string]string{}}
	t.server = httptest.NewServer(http.HandlerFunc(t.serve))
	return t
}

// URL is the base URL to give calling's Twilio client.
func (t *Twilio) URL() string { return t.server.URL }

// Requests returns a copy of every request received so far.
func (t *Twilio) Requests() []TwilioRequest {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]TwilioRequest(nil), t.requests...)
}

// SetCreateReply makes every later create answer with code and body, in
// place of a created call.
func (t *Twilio) SetCreateReply(code int, body string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.override = &twilioReplyOverride{code: code, body: body}
}

// LoseCreateReplies, when on, makes later creates place the call but close
// the connection before any reply is sent.
func (t *Twilio) LoseCreateReplies(on bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.loseCreates = on
}

// Close stops the server.
func (t *Twilio) Close() { t.server.Close() }

// serve routes one request to the create, end or fetch behaviour.
func (t *Twilio) serve(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()

	t.mu.Lock()
	t.requests = append(t.requests, TwilioRequest{
		Method: r.Method, Address: r.Host + r.URL.RequestURI(), Path: r.URL.Path, Form: cloneValues(r.PostForm),
	})
	defer t.mu.Unlock()

	switch {
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/Calls.json"):
		t.create(w)
	case strings.Contains(r.URL.Path, "/Calls/") && strings.HasSuffix(r.URL.Path, ".json"):
		sid := callSID(r.URL.Path)
		if _, ok := t.calls[sid]; !ok {
			http.Error(w, "not found", http.StatusNotFound)
			return
		}
		if r.Method == http.MethodPost {
			t.calls[sid] = "completed"
		}
		writeCall(w, http.StatusOK, sid, t.calls[sid])
	default:
		http.Error(w, "not found", http.StatusNotFound)
	}
}

// create places a call in the fake and writes the reply, or loses it.
func (t *Twilio) create(w http.ResponseWriter) {
	t.nextID++
	sid := fmt.Sprintf("CA%032d", t.nextID)
	t.calls[sid] = "queued"

	if t.loseCreates {
		if hj, ok := w.(http.Hijacker); ok {
			if conn, _, err := hj.Hijack(); err == nil {
				_ = conn.Close()
				return
			}
		}
	}
	if t.override != nil {
		w.WriteHeader(t.override.code)
		_, _ = fmt.Fprint(w, t.override.body)
		return
	}
	writeCall(w, http.StatusCreated, sid, "queued")
}

// writeCall writes Twilio's call reply shape.
func writeCall(w http.ResponseWriter, code int, sid, status string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"sid": sid, "status": status})
}

// callSID reads the call id from a /Calls/{sid}.json path.
func callSID(path string) string {
	i := strings.LastIndex(path, "/Calls/")
	return strings.TrimSuffix(path[i+len("/Calls/"):], ".json")
}

// cloneValues copies form values so callers cannot change what was recorded.
func cloneValues(v url.Values) url.Values {
	out := make(url.Values, len(v))
	for k, vs := range v {
		out[k] = append([]string(nil), vs...)
	}
	return out
}
