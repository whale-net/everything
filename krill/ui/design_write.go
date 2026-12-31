// Design-session writes: open a session and submit an `answer` round. Both go
// through withKrillSession and call the same api operations as their MCP twins.
// Neither writes a spec entity; entity_deltas is always empty.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/ui/pages"
)

// ── wire types ───────────────────────────────────────────────────────────────

// These types mirror api/handlers' appendRevisionEvent* shapes field for
// field, so a browser write matches the same MCP tool write.

// answerEntityDelta mirrors entityDeltaRequest; always sent empty.
type answerEntityDelta struct {
	EntityID    string `json:"entity_id"`
	Change      string `json:"change"`
	SummaryLine string `json:"summary_line"`
}

type answerOpenedQuestion struct {
	QuestionID string `json:"question_id"`
	Blocking   bool   `json:"blocking"`
	Text       string `json:"text"`
}

type answerQuestionsDelta struct {
	Opened   []answerOpenedQuestion `json:"opened"`
	Resolved []string               `json:"resolved"`
}

// answerRevisionEventRequest has no identity or scope fields: those always
// come from the krill session.
type answerRevisionEventRequest struct {
	EventType          string               `json:"event_type"`
	EntityDeltas       []answerEntityDelta  `json:"entity_deltas"`
	OpenQuestionsDelta answerQuestionsDelta `json:"open_questions_delta"`
	VerifiedAgainst    *string              `json:"verified_against"`
	SignoffStatus      *string              `json:"signoff_status"`
}

// createdResponse mirrors api's IDResponse.
type createdResponse struct {
	ID string `json:"id"`
}

// ── write plumbing ───────────────────────────────────────────────────────────

// writeRejection is a non-2xx api response: a normal outcome carrying api's
// status and message, shown to operators only via operatorRejectionText.
type writeRejection struct {
	status  int
	message string
}

func (w *writeRejection) Error() string { return w.message }

// writeAndDecode issues one write and decodes a 2xx body into out. Non-2xx
// becomes *writeRejection; a transport failure returns the underlying error.
func (app *App) writeAndDecode(ctx context.Context, sessionID store.SessionID, method, path string, body, out any) error {
	resp, err := app.writes.Write(ctx, sessionID, method, path, body)
	if err != nil {
		return err
	}
	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var parsed struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&parsed)
		if parsed.Error == "" {
			parsed.Error = http.StatusText(resp.StatusCode)
		}
		return &writeRejection{status: resp.StatusCode, message: parsed.Error}
	}

	if out == nil {
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode api response: %w", err)
	}
	return nil
}

// ── refusal text ────────────────────────────────────────────────────────────

// operatorRejectionText renders a rejection for an operator. api's error body
// is a verbatim contract for MCP clients, so store text is translated here
// instead; unrecognised store text degrades to a generic refusal.
func operatorRejectionText(rejection *writeRejection) string {
	cause, isStoreValidation := strings.CutPrefix(rejection.message, store.ErrInvalidRevisionEvent.Error()+": ")
	if !isStoreValidation {
		return fmt.Sprintf("%d: %s", rejection.status, rejection.message)
	}

	if id, ok := neverOpenedQuestionID(cause); ok {
		// Quote the id: an unopened question is not in the rail to see.
		return fmt.Sprintf("%d: Question %s was never opened in this session, so nothing was sent. "+
			"It is not one of the open questions listed above -- reload the page to see the questions still open.",
			rejection.status, id)
	}

	return fmt.Sprintf("%d: krill could not accept this round, so nothing was sent. "+
		"Reload the page to see this session's current state, then try again.", rejection.status)
}

// neverOpenedQuestionID extracts the id from the store's "never opened"
// validation error by its format string; a reword falls back to the generic
// refusal.
func neverOpenedQuestionID(cause string) (string, bool) {
	const (
		head = "open_questions_delta.resolved names "
		tail = ", which was never opened in this session"
	)
	rest, ok := strings.CutPrefix(cause, head)
	if !ok {
		return "", false
	}
	quoted, ok := strings.CutSuffix(rest, tail)
	if !ok {
		return "", false
	}
	id, err := strconv.Unquote(quoted)
	if err != nil {
		return "", false
	}
	return id, true
}

// renderOpenFormFailure re-renders the new-session blade with the operator's
// text preserved. Always 200, since htmx does not swap on error statuses;
// non-rejection causes are logged, never rendered.
func (app *App) renderOpenFormFailure(w http.ResponseWriter, r *http.Request, productID uuid.UUID, opening string, err error) {
	blade := app.newDesignSessionBlade(r, productID)
	blade.OpeningSubmission = opening

	var rejection *writeRejection
	if errors.As(err, &rejection) {
		blade.Error = operatorRejectionText(rejection)
	} else {
		blade.Error = "Could not reach krill: " + transportFailureMessage(err)
	}

	page := app.designSessionListPage(r, productID, nil)
	page.NewBlade = blade

	// If the list read fails, still return the blade and say so inline.
	if rejection != nil {
		sessions, listErr := app.designSessionRows(r.Context(), productID, time.Now())
		if listErr != nil {
			logger.Error("failed to re-read design sessions after a refusal", "product_id", productID, "error", listErr)
			blade.Error += " (the session list could not be reloaded)"
		} else {
			page.Sessions = sessions
		}
	}

	if isHXRequest(r) {
		renderFragment(w, r, pages.NewDesignSessionBlade(blade))
		return
	}
	app.renderShell(w, r, "Design sessions", r.URL.Path, pages.DesignSessionList(page))
}

// transportFailureMessage is the operator-facing text for a non-rejection
// failure; the cause can carry internal URLs, so it is logged only.
func transportFailureMessage(err error) string {
	logger.Error("design write failed before reaching krill", "error", err)
	return "the request did not complete. Check the logs, then try again."
}

// renderAnswerDetail keeps feedback in the same region for htmx and plain forms.
func (app *App) renderAnswerDetail(w http.ResponseWriter, r *http.Request, detail pages.DesignSessionDetailPage, toast string) {
	if isHXRequest(r) {
		renderFragment(w, r, withToast(toast, pages.DesignSessionRound(detail)))
		return
	}
	app.renderShell(w, r, "Design session", r.URL.Path, pages.DesignSessionDetail(detail))
}

// hxRedirect is the htmx counterpart of a 303: 200 with HX-Redirect, for a
// success that navigates to a different page.
func hxRedirect(w http.ResponseWriter, to string) {
	w.Header().Set("HX-Redirect", to)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
}

// ── handlers ─────────────────────────────────────────────────────────────────

// handleOpenDesignSessionForm backs the new-session blade for both no-JS and
// htmx. The body is only product_id + opening_submission; success redirects
// to the new session (POST/Redirect/Get).
func (app *App) handleOpenDesignSessionForm(w http.ResponseWriter, r *http.Request) {
	productID, err := parseUUIDPathValue(w, r, "productID", "product")
	if err != nil {
		return
	}
	if err := r.ParseForm(); err != nil {
		logger.Error("could not parse the open-session form body", "product_id", productID, "error", err)
		blade := app.newDesignSessionBlade(r, productID)
		blade.Error = "The form could not be read, so nothing was submitted. Try again."
		if isHXRequest(r) {
			renderFragment(w, r, pages.NewDesignSessionBlade(blade))
			return
		}
		page := app.designSessionListPage(r, productID, nil)
		page.NewBlade = blade
		app.renderShell(w, r, "Design sessions", r.URL.Path, pages.DesignSessionList(page))
		return
	}
	opening := strings.TrimSpace(r.PostFormValue("opening_submission"))
	if opening == "" {
		// `required` misses whitespace-only input; re-render in context.
		app.renderOpenFormFailure(w, r, productID, "", &writeRejection{
			status:  http.StatusBadRequest,
			message: "Describe your idea in plain language before opening the session.",
		})
		return
	}

	var created createdResponse
	err = app.withKrillSession(r.Context(), func(ctx context.Context, sessionID store.SessionID) error {
		return app.writeAndDecode(ctx, sessionID, http.MethodPost, "design-sessions",
			openDesignSessionRequest{ProductID: productID.String(), OpeningSubmission: opening}, &created)
	})
	if err != nil {
		app.renderOpenFormFailure(w, r, productID, opening, err)
		return
	}

	id, err := parseUUIDOrFail(w, r, created.ID, "design session id")
	if err != nil {
		return
	}
	// Both outcomes are navigations with no body, so confirm via the flash cookie.
	flashSuccess(w, "Design session opened.")
	if isHXRequest(r) {
		hxRedirect(w, designSessionPath(productID, id))
		return
	}
	http.Redirect(w, r, designSessionPath(productID, id), http.StatusSeeOther)
}

// handleDesignSessionAnswerForm sends an answer only after checking the form,
// scope, current stage and open questions for that exact rendered intent.
func (app *App) handleDesignSessionAnswerForm(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	productID, productErr := uuid.Parse(r.PathValue("productID"))
	id, idErr := uuid.Parse(r.PathValue("id"))
	if productErr != nil || idErr != nil {
		app.renderAnswerDetail(w, r, pages.DesignSessionDetailPage{Error: "This link does not name a design session."}, "")
		return
	}
	href := designSessionPath(productID, id)
	fields := map[string]bool{"workspace_intent": false, "follow_up": false, "resolve": true}
	if message := app.checkWorkspacePost(w, r, fields); message != "" {
		app.renderAnswerDetail(w, r, pages.DesignSessionDetailPage{Error: message, SessionPath: href}, "")
		return
	}

	actor, _ := OperatorSubjectFromContext(r.Context())
	intent := answerIntent(r, actor)
	followUp := r.PostForm.Get("follow_up")
	resolved := nonEmptyValues(r.PostForm["resolve"])
	var detail pages.DesignSessionDetailPage
	var message string
	draft := url.Values{"follow_up": {followUp}, "resolve": resolved}
	result := app.submitWorkspaceOnce(intent, r.PostForm.Get("workspace_intent"), draft, func() workspaceResult {
		var err error
		detail, err = app.readWorkspaceDesignDetail(r, productID, id)
		if err != nil {
			if !errors.Is(err, store.ErrNotFound) {
				logger.Error("could not verify answer target", "error", err)
			}
			message = "The session could not be verified. No answer was sent."
			if errors.Is(err, store.ErrNotFound) {
				return workspaceRefused
			}
			return workspaceRefusedUnrefreshed
		}
		switch {
		case !answerStageOpen(detail):
			message = "This session is not accepting answers. No answer was sent."
			return workspaceRefused
		case !answerReadComplete(detail):
			message = "The stage, history and questions could not all be checked. No answer was sent."
			return workspaceRefusedUnrefreshed
		case strings.TrimSpace(followUp) == "" && len(resolved) == 0:
			message = "Write a follow-up, or tick an open question your answer closes."
			return workspaceRefused
		}
		if stale := countStaleAnswerTicks(detail.OpenQuestions, resolved); stale > 0 {
			message = staleAnswerMessage(stale)
			return workspaceRefused
		}

		if !app.canSubmitWorkspace(r) {
			message = "Only a signed-in Swarm Operator can submit this form. No answer was sent."
			return workspaceRefused
		}

		body := answerRevisionEventRequest{
			EventType:    string(store.EventTypeAnswer),
			EntityDeltas: []answerEntityDelta{},
			OpenQuestionsDelta: answerQuestionsDelta{
				Opened: []answerOpenedQuestion{}, Resolved: resolved,
			},
		}
		if text := strings.TrimSpace(followUp); text != "" {
			body.OpenQuestionsDelta.Opened = append(body.OpenQuestionsDelta.Opened, answerOpenedQuestion{
				QuestionID: newAnswerQuestionID(), Text: text,
			})
		}
		outcome := app.writeWorkspace(r.Context(), "design-sessions/"+id.String()+"/revision-events", body)
		if outcome == workspaceUnknown {
			return outcome
		}
		detail, err = app.readWorkspaceDesignDetail(r, productID, id)
		if err != nil {
			logger.Error("could not refresh answer target after submission", "error", err)
		}
		switch outcome {
		case workspaceRefused, workspaceNotSent:
			message = "Krill did not accept the answer. Review the current questions before trying again."
			if outcome == workspaceNotSent {
				message = "Could not start the submission. No answer was sent."
			}
			if !answerReadComplete(detail) {
				return workspaceRefusedUnrefreshed
			}
		case workspaceCommitted:
			if !answerReadComplete(detail) {
				return workspaceCommittedUnrefreshed
			}
		}
		return outcome
	})

	var toast string
	detail.SessionPath = href
	switch result {
	case workspaceCommitted:
		if !isHXRequest(r) {
			flashSuccess(w, answerSuccessToast)
			http.Redirect(w, r, href, http.StatusSeeOther)
			return
		}
		toast = answerSuccessToast
		if app.canSubmitWorkspace(r) {
			app.prepareAnswerForm(&detail, intent, app.workspaceAttemptOf(intent), false, href)
		}
	case workspaceRefused, workspaceNotSent, workspaceRefusedUnrefreshed:
		if app.canSubmitWorkspace(r) {
			attempt := app.workspaceAttemptOf(intent)
			if answerStageOpen(detail) {
				applyAnswerDraft(&detail, followUp, resolved)
			}
			if result == workspaceRefusedUnrefreshed && attempt.draft != nil {
				detail.FollowUp = attempt.draft.Get("follow_up")
			}
			app.prepareAnswerForm(&detail, intent, attempt, false, href)
		}
		detail.Error = message
	default:
		detail.CheckPath = href + "?check=answer"
		if result == workspaceUnknown {
			detail = pages.DesignSessionDetailPage{
				OpeningRequest: detail.OpeningRequest, SessionPath: href, CheckPath: detail.CheckPath,
			}
		}
		detail.SubmissionFeedback = answerRecoveryFeedback(result)
	}
	app.renderAnswerDetail(w, r, detail, toast)
}

func applyAnswerDraft(detail *pages.DesignSessionDetailPage, text string, resolved []string) {
	detail.FollowUp = text
	detail.CheckedResolve = make(map[string]bool, len(resolved))
	for _, qid := range resolved {
		detail.CheckedResolve[qid] = true
	}
}

// A resolve for an already-closed question would be accepted as a no-op by
// the store. Refuse the whole round rather than dropping some selections.
func countStaleAnswerTicks(questions []pages.OpenQuestionRow, selected []string) int {
	open := make(map[string]bool, len(questions))
	for _, q := range questions {
		open[q.QuestionID] = true
	}
	stale := make(map[string]bool)
	for _, qid := range selected {
		if !open[qid] {
			stale[qid] = true
		}
	}
	return len(stale)
}

func staleAnswerMessage(count int) string {
	if count == 1 {
		return "A question you selected has already closed. No answer was sent. Review the remaining selections before sending again."
	}
	return fmt.Sprintf("%d questions you selected have already closed. No answer was sent. Review the remaining selections before sending again.", count)
}

// answerSuccessToast is shared by the flash and the toast so both modes say
// the same thing.
const answerSuccessToast = "Follow-up submitted."

// newAnswerQuestionID mints a UUID so concurrent answers never collide within
// the session's ever-opened question set.
func newAnswerQuestionID() string {
	return "a-" + uuid.NewString()
}

// ── small form helpers ───────────────────────────────────────────────────────

// parseUUIDPathValue parses a UUID path value, writing a 400 if malformed.
func parseUUIDPathValue(w http.ResponseWriter, r *http.Request, name, what string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		http.Error(w, fmt.Sprintf("invalid %s id: must be a UUID", what), http.StatusBadRequest)
		return uuid.Nil, err
	}
	return id, nil
}

// parseUUIDOrFail parses an id api returned, writing a 500 if unusable: a
// malformed id in a 2xx is a contract break.
func parseUUIDOrFail(w http.ResponseWriter, r *http.Request, value, what string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil {
		logger.Error("api returned an unusable id on a 2xx", "what", what, "error", err)
		if isHXRequest(r) {
			// The write landed; say so, or a resubmit would create a second session.
			renderFragment(w, r, pages.OpsInlineError(
				"The session was created, but krill returned an id this UI could not link to. Find it under Design sessions."))
			return uuid.Nil, err
		}
		http.Error(w, fmt.Sprintf("api returned an unusable %s", what), http.StatusInternalServerError)
		return uuid.Nil, err
	}
	return id, nil
}

// nonEmptyValues drops empty checkbox values, preserving order.
func nonEmptyValues(values []string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}
