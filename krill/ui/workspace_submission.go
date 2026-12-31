package main

import (
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/store"
)

func (app *App) canSubmitWorkspace(r *http.Request) bool {
	if app.workspaceOrigin == "" || (app.devAuth && app.devAPIToken == "") {
		return false
	}
	persona, ok := app.operatorPersona(r)
	if !ok || persona != server.PersonaSwarmOperator {
		return false
	}
	_, ok = app.operatorSubject(r)
	return ok
}

func workspaceURLOrigin(u *url.URL) string {
	if u == nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	return u.Scheme + "://" + strings.ToLower(u.Hostname()) + ":" + port
}

// checkWorkspacePost accepts only the chosen route and form contract. Bool
// values in fields denote whether that field can legitimately be repeated.
func (app *App) checkWorkspacePost(w http.ResponseWriter, r *http.Request, fields map[string]bool) string {
	subject, ok := OperatorSubjectFromContext(r.Context())
	current, currentOK := app.operatorSubject(r)
	if !ok || !currentOK || current != subject || !app.canSubmitWorkspace(r) {
		return "Only a signed-in Swarm Operator can submit this form."
	}
	if r.Method != http.MethodPost || !app.workspaceSameOrigin(r) {
		return "This submission could not be verified. Open the form from this workspace and try again."
	}
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || media != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" {
		return "The form could not be read. Open it again from this workspace."
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		return "The form could not be read. Open it again from this workspace."
	}
	for name, values := range r.PostForm {
		multiple, allowed := fields[name]
		if !allowed || (!multiple && len(values) != 1) {
			return "The form contains unexpected fields. Open it again from this workspace."
		}
	}
	return ""
}

func (app *App) workspaceSameOrigin(r *http.Request) bool {
	for _, v := range r.Header.Values("Sec-Fetch-Site") {
		if v != "same-origin" {
			return false
		}
	}
	verified := false
	for _, name := range []string{"Origin", "Referer"} {
		values := r.Header.Values(name)
		if len(values) == 0 {
			continue
		}
		if len(values) != 1 {
			return false
		}
		u, err := url.Parse(values[0])
		if err != nil || workspaceURLOrigin(u) != app.workspaceOrigin ||
			(name == "Origin" && (u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "")) {
			return false
		}
		verified = true
	}
	return verified
}

type workspaceIntent struct {
	actor   store.Subject
	action  string
	product uuid.UUID
	target  string
}

type workspaceResult uint8

const (
	workspaceReady workspaceResult = iota
	workspacePending
	workspaceRefused
	workspaceNotSent
	workspaceRefusedUnrefreshed
	workspaceUnknown
	workspaceCommittedUnrefreshed
	workspaceCommitted
	workspaceStale
)

func (r workspaceResult) needsCheck() bool {
	return r == workspaceUnknown || r == workspaceCommittedUnrefreshed || r == workspaceRefusedUnrefreshed
}

type workspaceAttempt struct {
	token  string
	result workspaceResult
	at     time.Time
	draft  *url.Values
}

type workspaceSubmissions struct {
	mu      sync.Mutex
	intents map[workspaceIntent]workspaceAttempt
}

// workspaceAttemptOf snapshots the attempt before a potentially slow fresh read.
func (app *App) workspaceAttemptOf(intent workspaceIntent) workspaceAttempt {
	s := &app.workspaceSubmissions
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.intents[intent]
}

// workspaceForm issues a new intent only after an eligible read. A check cannot
// clear an attempt that started or finished while that read was running.
func (app *App) workspaceForm(intent workspaceIntent, before workspaceAttempt, checked, fresh, eligible bool) (string, workspaceResult) {
	s := &app.workspaceSubmissions
	s.mu.Lock()
	defer s.mu.Unlock()
	current := s.intents[intent]
	if current.result == workspacePending {
		return "", workspacePending
	}
	if current.result.needsCheck() {
		if !checked || !fresh || current != before {
			return "", current.result
		}
		if !eligible {
			delete(s.intents, intent)
			return "", workspaceReady
		}
	}
	if !eligible {
		return "", current.result
	}
	if current != before && current.result != workspaceReady {
		return "", workspaceStale
	}

	now := time.Now()
	if current.result == workspaceReady && current.token != "" && now.Sub(current.at) < 30*time.Minute {
		return current.token, workspaceReady
	}
	const maxWorkspaceForms = 16384
	if len(s.intents) >= maxWorkspaceForms {
		for key, attempt := range s.intents {
			if attempt.result != workspacePending && !attempt.result.needsCheck() && now.Sub(attempt.at) >= 30*time.Minute {
				delete(s.intents, key)
			}
		}
		if _, exists := s.intents[intent]; !exists && len(s.intents) >= maxWorkspaceForms {
			return "", workspaceStale
		}
	}
	if s.intents == nil {
		s.intents = make(map[workspaceIntent]workspaceAttempt)
	}
	token := uuid.NewString()
	s.intents[intent] = workspaceAttempt{token: token, at: now}
	return token, workspaceReady
}

// submitWorkspaceOnce reserves the target before rechecking or sending. No
// locks are held across IO, and every result consumes the old form.
func (app *App) submitWorkspaceOnce(intent workspaceIntent, token string, draft url.Values, run func() workspaceResult) workspaceResult {
	s := &app.workspaceSubmissions
	s.mu.Lock()
	current := s.intents[intent]
	switch {
	case current.result == workspacePending || current.result.needsCheck():
		s.mu.Unlock()
		return current.result
	case token == "" || token != current.token || current.result != workspaceReady || time.Since(current.at) >= 30*time.Minute:
		s.mu.Unlock()
		return workspaceStale
	}
	s.intents[intent] = workspaceAttempt{token: token, result: workspacePending, at: time.Now()}
	s.mu.Unlock()

	result := run()
	s.mu.Lock()
	fi := workspaceAttempt{token: token, result: result, at: time.Now()}
	if result == workspaceRefusedUnrefreshed {
		fi.draft = &draft
	}
	s.intents[intent] = fi
	s.mu.Unlock()
	return result
}

// writeWorkspace classifies the one send separately from the session mint.
// Redirects cannot replay or transform the mutation.
func (app *App) writeWorkspace(ctx context.Context, path string, body any) workspaceResult {
	payload, err := json.Marshal(body)
	if err != nil {
		logger.Error("could not encode workspace submission", "error", err)
		return workspaceNotSent
	}

	result := workspaceNotSent
	err = app.withKrillSession(ctx, func(ctx context.Context, id store.SessionID) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		client := *app.writes
		httpClient := *client.http
		httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client.http = &httpClient
		resp, err := client.Write(ctx, id, http.MethodPost, path, json.RawMessage(payload))
		if err != nil {
			result = workspaceUnknown
			return err
		}
		defer resp.Body.Close() //nolint:errcheck
		switch code := resp.StatusCode; {
		case code >= 200 && code < 300:
			result = workspaceCommitted
		case code >= 400 && code < 500 && code != http.StatusRequestTimeout:
			result = workspaceRefused
		default:
			result = workspaceUnknown
		}
		return nil
	})
	if err != nil {
		var rejection *writeRejection
		if !errors.As(err, &rejection) {
			logger.Error("workspace submission did not complete", "error", err)
		}
	}
	return result
}
