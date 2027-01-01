package main

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/logging"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/ui/components"
)

// readTranscriptPageSize is the page size handleSessionDetail's initial
// full-page read and handleSessionEvents' seed/incremental reads
// (handlers_session_live.go) pass as ReadTranscriptRequest.Limit. A
// session's transcript is typically small (single-digit to low-hundreds
// of events, ARCHITECTURE.md "Guardrails": default caps 100 turns), so a
// single generously-sized page covers the common case; true pagination
// (a "load older events" affordance) is out of this task's scope.
const readTranscriptPageSize = 500

// readTranscript reads sessionID's transcript starting at fromSeq through
// the api client, converting the response to
// []components.TranscriptEventView (../convert.go). Shared by
// handleSessionDetail (fromSeq=0, the initial full-page render) and
// handlers_session_live.go's seed/incremental reads (fromSeq=cursor+1) so
// the two paths can never disagree about how a TranscriptEvent is
// projected for rendering.
func (app *App) readTranscript(ctx context.Context, sessionID uuid.UUID, fromSeq int64) ([]components.TranscriptEventView, int64, error) {
	resp, err := app.session.Client().ReadTranscript(ctx, &whagentpb.ReadTranscriptRequest{
		SessionId: sessionID.String(),
		FromSeq:   fromSeq,
		Limit:     readTranscriptPageSize,
	})
	if err != nil {
		return nil, fromSeq, err
	}

	views := make([]components.TranscriptEventView, len(resp.GetEvents()))
	for i, ev := range resp.GetEvents() {
		views[i] = transcriptEventToView(ev)
	}
	return views, resp.GetNextFromSeq(), nil
}

// readSession reads sessionID's current state through the api client and
// converts it to components.SessionView (../convert.go). Shared by
// handleSessionDetail (the initial full-page render) and
// handlers_session_live.go's sessionTranscriptFragment.Render (re-read on
// every SSE delivery, per NFR2/Implementation: "swaps transcript fragments
// and the state badge on each SSE event") so the two paths can never
// disagree about how a Session is projected for rendering.
func (app *App) readSession(ctx context.Context, sessionID uuid.UUID) (components.SessionView, error) {
	resp, err := app.session.Client().GetSession(ctx, &whagentpb.GetSessionRequest{SessionId: sessionID.String()})
	if err != nil {
		return components.SessionView{}, err
	}
	return sessionToView(resp.GetSession()), nil
}

// readUsage reads sessionID's current turns/cost usage against its caps
// through the api client (FR4, whagent_net/api/handlers/usage.go's
// GetSessionUsage) and converts it to components.UsageView (../convert.go).
// Shared by handleSessionDetail (the initial full-page render) and
// handlers_session_usage_live.go's sessionUsageFragment.Render (re-read on
// every usage-relevant SSE delivery, per NFR5: "re-reading the authoritative
// summed figure is required -- do not increment a ... running total from
// event payloads") so the two paths can never disagree about how a
// SessionUsage is projected for rendering.
func (app *App) readUsage(ctx context.Context, sessionID uuid.UUID) (components.UsageView, error) {
	resp, err := app.session.Client().GetSessionUsage(ctx, &whagentpb.GetSessionUsageRequest{SessionId: sessionID.String()})
	if err != nil {
		return components.UsageView{}, err
	}
	return usageToView(resp.GetUsage()), nil
}

// isSessionOwner reports whether user is the signed-in operator who may
// control the session onBehalfOf identifies (FR2's read-only gating):
// user's (iss, sub) equals onBehalfOf's, matched on the pair -- never sub
// alone (LB2). user's iss is always app.oidcIssuer, the UI's own single
// configured Keycloak issuer -- never a claim read off user.RawClaims --
// mirroring whagent_net/api/handlers/session.go's callerSubject, which
// hardcodes the deployment's configured issuer the same way rather than
// trusting a per-token iss claim; M1 has no delegated-caller/multi-issuer
// path yet (LB2). A nil user (unreachable behind RequireAuthFunc in
// practice) is never an owner.
func (app *App) isSessionOwner(user *htmxauth.UserInfo, onBehalfOf components.SubjectView) bool {
	if user == nil {
		return false
	}
	return app.oidcIssuer == onBehalfOf.Iss && user.Sub == onBehalfOf.Sub
}

// handleSessionDetail is the session detail page (FR2, NFR2, NFR3, NFR4,
// issue #2242/#2248): any signed-in operator may open any session --
// GetSession/ReadTranscript/GetSessionUsage all have no ownership check
// (session.proto's doc comments, #2237/#2238) -- and watches it live over
// the two SSE streams handlers_session_live.go's handleSessionEvents and
// handlers_session_usage_live.go's handleSessionUsageEvents serve. The
// composer/stop-control slot renders only for the session's on-behalf-of
// subject (isSessionOwner); every other signed-in operator gets the exact
// same page with that slot entirely absent.
func (app *App) handleSessionDetail(w http.ResponseWriter, r *http.Request) {
	logger := logging.Get("main")
	ctx := r.Context()

	sessionID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid session id", http.StatusBadRequest)
		return
	}

	sessionView, err := app.readSession(ctx, sessionID)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		logger.Error("failed to get session", "session_id", sessionID, "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	transcriptEvents, _, err := app.readTranscript(ctx, sessionID, 0)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		logger.Error("failed to read transcript", "session_id", sessionID, "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	usageView, err := app.readUsage(ctx, sessionID)
	if err != nil {
		if status.Code(err) == codes.NotFound {
			http.NotFound(w, r)
			return
		}
		logger.Error("failed to get session usage", "session_id", sessionID, "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	user := htmxauth.GetUser(ctx)

	layoutData := components.LayoutData{
		Title:   "Session " + sessionID.String(),
		Active:  "Sessions",
		User:    user,
		UserKey: app.voiceUserKey(ctx),
	}

	data := components.SessionDetailData{
		Layout:       layoutData,
		Session:      sessionView,
		Events:       transcriptEvents,
		Usage:        usageView,
		IsOwner:      app.isSessionOwner(user, sessionView.OnBehalfOf),
		Topics:       sessionEventTopics(sessionID, transcriptEvents),
		UsageTopics:  sessionUsageTopics(sessionID),
		TurnResponse: initialTurnResponseControls(sessionID.String(), sessionView),
	}

	if err := RenderTempl(w, r, layoutData.Title, components.SessionDetail(data)); err != nil {
		logger.Error("failed to render session detail page", "session_id", sessionID, "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}
