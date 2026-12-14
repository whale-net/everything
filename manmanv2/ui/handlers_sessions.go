package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// resolveScopedServerGameConfigs determines the request's selected server
// (query param server_id > cookie > default, mirroring getSelectedServerID)
// and lists the ServerGameConfigs scoped to it -- the exact SGC set
// handleSessions renders deployment rows for.
//
// handleDeploymentsLiveSSE (handlers_sessions_live.go, #1724, FR7) calls this
// same helper to compute its per-connection topic set. Factoring the
// resolution here rather than duplicating it means the live stream's
// authorized SGCs can never drift from -- or leak beyond -- what the
// server-rendered page itself would show.
//
// selectedServerID is 0 (with a nil configs slice and nil error) when no
// server is selected and none of servers is marked default -- callers must
// treat that as "no scope", not an error.
func (app *App) resolveScopedServerGameConfigs(ctx context.Context, r *http.Request, servers []*manmanpb.Server) (selectedServerID int64, serverConfigs []*manmanpb.ServerGameConfig, err error) {
	selectedServerIDStr := strings.TrimSpace(r.URL.Query().Get("server_id"))
	if selectedServerIDStr != "" {
		if id, parseErr := strconv.ParseInt(selectedServerIDStr, 10, 64); parseErr == nil {
			selectedServerID = id
		}
	}
	if selectedServerID == 0 {
		selectedServerID = app.getSelectedServerID(r, servers)
	}
	if selectedServerID == 0 {
		return 0, nil, nil
	}

	configsResp, err := app.grpc.GetAPI().ListServerGameConfigs(ctx, &manmanpb.ListServerGameConfigsRequest{
		ServerId: selectedServerID,
		PageSize: 100,
	})
	if err != nil {
		return selectedServerID, nil, err
	}
	return selectedServerID, configsResp.Configs, nil
}

// heartbeatIntervalMs resolves the #1726 Not-Live debounce interval from
// config, in milliseconds. Returns 0 for a nil config (test-constructed
// *App values that never called NewApp) rather than dereferencing --
// SessionsPageData.LiveUpdatesEnabled is false in every such case (sseHub
// is nil too), so the value is never actually rendered into live-connection
// markup.
func heartbeatIntervalMs(config *Config) int {
	if config == nil {
		return 0
	}
	return int(config.SSEHeartbeatInterval.Milliseconds())
}

// Note: handleSessions (the "/sessions" list page's own handler,
// SessionsPageData/SGCDisplayInfo, and splitCSV, which only it used)
// retired along with pages/sessions.templ's Sessions() templ by task #2372
// (M6 navigation/disposition, FR17) -- "/sessions" now redirects to
// "/activity" (handlers_navigation_redirects.go). resolveScopedServerGameConfigs
// and heartbeatIntervalMs above survive unchanged: both are still called by
// handlers_sessions_live.go's handleDeploymentsLiveSSE
// (/api/live/deployments, an SSE action endpoint independent of the
// retired list page) and handlers_activity.go respectively.

func (app *App) handleSessionDetail(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())

	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 2 {
		http.Error(w, "Invalid session ID", http.StatusBadRequest)
		return
	}

	sessionIDStr := pathParts[1]
	sessionID, err := strconv.ParseInt(sessionIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid session ID", http.StatusBadRequest)
		return
	}

	if len(pathParts) > 2 && pathParts[2] == "stop" {
		app.handleSessionStop(w, r, sessionID)
		return
	}

	if len(pathParts) > 3 && pathParts[2] == "actions" && pathParts[3] == "execute" {
		app.handleExecuteAction(w, r)
		return
	}

	if len(pathParts) > 3 && pathParts[2] == "logs" && pathParts[3] == "stream" {
		app.handleSessionLogsStream(w, r)
		return
	}

	if len(pathParts) > 3 && pathParts[2] == "logs" && pathParts[3] == "histogram" {
		app.handleLogHistogram(w, r)
		return
	}

	if len(pathParts) > 3 && pathParts[2] == "logs" && pathParts[3] == "download" {
		app.handleSessionLogsDownload(w, r, sessionID)
		return
	}

	ctx := r.Context()
	sessionResp, err := app.grpc.GetSession(ctx, &manmanpb.GetSessionRequest{
		SessionId: sessionID,
	})
	if err != nil {
		log.Printf("Error fetching session: %v", err)
		http.Error(w, "Session not found", http.StatusNotFound)
		return
	}
	session := sessionResp.GetSession()
	now := time.Now()

	layoutData, err := app.buildTemplLayoutData(r, pages.SessionTitle(session, now), "Activity", user, nil)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	pageData := pages.SessionDetailPageData{Layout: layoutData, Session: session, Now: now}
	app.loadSessionDeployment(ctx, &pageData, user)
	pageData.Logs = app.loadSessionLogs(ctx, session, r.URL.Query(), now)

	RenderTempl(w, r, pages.SessionTitle(session, now), pages.SessionDetail(pageData))
}

// loadSessionDeployment fills the session's deployment, config, game, host
// name and the shared deployment rail. Each part degrades with a warning so
// the page still shows the session and its logs.
func (app *App) loadSessionDeployment(ctx context.Context, d *pages.SessionDetailPageData, user *htmxauth.UserInfo) {
	sgcID := d.Session.GetServerGameConfigId()
	if sgcID == 0 {
		return
	}
	sgcResp, err := app.grpc.GetAPI().GetServerGameConfig(ctx, &manmanpb.GetServerGameConfigRequest{ServerGameConfigId: sgcID})
	if err != nil {
		log.Printf("WARNING: session %d: get deployment %d: %v", d.Session.GetSessionId(), sgcID, err)
		return
	}
	d.SGC = sgcResp.GetConfig()
	if d.SGC.GetGameConfigId() == 0 {
		return
	}
	gc, err := app.grpc.GetGameConfig(ctx, d.SGC.GetGameConfigId())
	if err != nil {
		log.Printf("WARNING: session %d: get config %d: %v", d.Session.GetSessionId(), d.SGC.GetGameConfigId(), err)
		return
	}
	d.GameConfig = gc

	v, err := app.loadDeploymentView(ctx, d.SGC, gc)
	if err != nil {
		log.Printf("WARNING: session %d: load deployment %d: %v", d.Session.GetSessionId(), sgcID, err)
		return
	}
	d.Game = &manmanpb.Game{GameId: gc.GetGameId(), Name: v.gameName}
	d.ServerName = v.serverName()
	backups, _, err := app.deploymentBackups(ctx, sgcID, gc.GetConfigId())
	if err != nil {
		log.Printf("WARNING: session %d: deployment %d last backup: %v", d.Session.GetSessionId(), sgcID, err)
	}
	rail := v.rail(pages.DeploymentOverview{Backups: backups}, user)
	if !components.HasAdminRole(user) {
		// Only roles that can open Servers get the host link.
		rail.ServerURL = ""
	}
	d.Rail = &rail
}

// loadSessionLogs loads the Logs card for the requested range and filters:
// the histogram over the whole session and the matching lines in range.
func (app *App) loadSessionLogs(ctx context.Context, s *manmanpb.Session, q url.Values, now time.Time) pages.SessionLogsView {
	v := pages.SessionLogsView{
		SessionID:    s.GetSessionId(),
		Level:        pages.NormalizeSessionLogLevel(q.Get("level")),
		Query:        strings.TrimSpace(q.Get("q")),
		SessionStart: s.GetStartedAt(),
	}
	v.Start, v.End = sessionLogRange(s, q, now)

	if hist, err := app.grpc.GetLogHistogram(ctx, &manmanpb.GetLogHistogramRequest{SessionId: s.GetSessionId()}); err != nil {
		log.Printf("WARNING: session %d: log histogram: %v", s.GetSessionId(), err)
	} else {
		v.Histogram = pages.BuildSessionLogHistogram(v, s, hist.GetBuckets(), hist.GetGranularity(), now)
	}

	resp, err := app.grpc.GetHistoricalLogs(ctx, &manmanpb.GetHistoricalLogsRequest{
		SessionId:      s.GetSessionId(),
		StartTimestamp: v.Start,
		EndTimestamp:   v.End,
		Limit:          sessionLogFetchLimit,
	})
	if err != nil {
		log.Printf("WARNING: session %d: historical logs: %v", s.GetSessionId(), err)
		v.Err = "Logs could not be loaded right now. Reload the page to try again."
		return v
	}
	lines := pages.FilterSessionLogLines(pages.SessionLogLinesFromBatches(resp.GetBatches()), v.Level, v.Query)
	if len(lines) > pages.SessionLogMaxLines {
		lines = lines[len(lines)-pages.SessionLogMaxLines:]
		v.Truncated = true
	}
	v.Lines = lines
	return v
}

// sessionLogFetchLimit bounds the lines fetched for one page render.
const sessionLogFetchLimit = 20000

// sessionLogRange is the requested start/end, defaulting to the session's
// last 30 minutes; an inverted or partial range falls back to the default.
func sessionLogRange(s *manmanpb.Session, q url.Values, now time.Time) (int64, int64) {
	start, end := pages.SessionLogWindow(s, now)
	qs, errS := strconv.ParseInt(q.Get("start"), 10, 64)
	qe, errE := strconv.ParseInt(q.Get("end"), 10, 64)
	if errS == nil && errE == nil && qs > 0 && qe > qs {
		return qs, qe
	}
	return start, end
}

// sessionLogDownloadPageSize is the page size the log download reads with.
var sessionLogDownloadPageSize int32 = 10000

// handleSessionLogsDownload streams the session's whole log as a text file.
func (app *App) handleSessionLogsDownload(w http.ResponseWriter, r *http.Request, sessionID int64) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	ctx := r.Context()
	sessionResp, err := app.grpc.GetSession(ctx, &manmanpb.GetSessionRequest{SessionId: sessionID})
	if err != nil {
		log.Printf("Error fetching session %d for log download: %v", sessionID, err)
		http.Error(w, "Session not found", http.StatusNotFound)
		return
	}
	s := sessionResp.GetSession()
	start, end := s.GetStartedAt(), s.GetEndedAt()
	if end == 0 {
		end = time.Now().Unix()
	}

	wroteHeader := false
	var offset int32
	for {
		resp, err := app.grpc.GetHistoricalLogs(ctx, &manmanpb.GetHistoricalLogsRequest{
			SessionId:      sessionID,
			StartTimestamp: start,
			EndTimestamp:   end,
			Offset:         offset,
			Limit:          sessionLogDownloadPageSize,
		})
		if err != nil {
			log.Printf("ERROR: session %d: log download at offset %d: %v", sessionID, offset, err)
			if !wroteHeader {
				http.Error(w, "Failed to load logs", http.StatusBadGateway)
			}
			return
		}
		if !wroteHeader {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="session-%d.log"`, sessionID))
			wroteHeader = true
		}
		var lines int32
		for _, b := range sortedLogBatches(resp.GetBatches()) {
			content := b.GetContent()
			if content != "" && !strings.HasSuffix(content, "\n") {
				content += "\n"
			}
			io.WriteString(w, content)
			lines += b.GetLineCount()
		}
		if !resp.GetHasMore() || lines == 0 {
			return
		}
		offset += lines
	}
}

// sortedLogBatches orders batches oldest first.
func sortedLogBatches(batches []*manmanpb.HistoricalLogBatch) []*manmanpb.HistoricalLogBatch {
	out := append([]*manmanpb.HistoricalLogBatch(nil), batches...)
	sort.SliceStable(out, func(i, j int) bool { return out[i].GetMinuteTimestamp() < out[j].GetMinuteTimestamp() })
	return out
}

func (app *App) handleSessionStop(w http.ResponseWriter, r *http.Request, sessionID int64) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	ctx := r.Context()
	_, err := app.grpc.StopSession(ctx, sessionID)
	if err != nil {
		log.Printf("Error stopping session: %v", err)
		http.Error(w, "Failed to stop session", http.StatusInternalServerError)
		return
	}

	// Redirects to /activity, not /sessions -- the list page retired to a
	// redirect onto Activity itself (task #2372, FR17); pointing here
	// directly avoids chaining through that redirect a second time.
	redirectURL := "/activity"
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", redirectURL)
		w.WriteHeader(http.StatusOK)
		return
	}

	http.Redirect(w, r, redirectURL, http.StatusSeeOther)
}

func (app *App) handleExecuteAction(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Parse form data
	if err := r.ParseForm(); err != nil {
		http.Error(w, "Failed to parse form", http.StatusBadRequest)
		return
	}

	// Extract session ID from URL path: /sessions/{id}/actions/execute
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 2 {
		http.Error(w, "Invalid session ID", http.StatusBadRequest)
		return
	}

	sessionID, err := strconv.ParseInt(pathParts[1], 10, 64)
	if err != nil {
		http.Error(w, "Invalid session ID", http.StatusBadRequest)
		return
	}

	// Get action ID
	actionIDStr := r.FormValue("action_id")
	if actionIDStr == "" {
		http.Error(w, "Missing action_id", http.StatusBadRequest)
		return
	}

	actionID, err := strconv.ParseInt(actionIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid action_id", http.StatusBadRequest)
		return
	}

	// Collect input values (all form fields except action_id)
	inputValues := make(map[string]string)
	for key, values := range r.Form {
		if key != "action_id" && len(values) > 0 {
			inputValues[key] = values[0]
		}
	}

	// Execute the action
	ctx := r.Context()
	resp, err := app.grpc.ExecuteAction(ctx, sessionID, actionID, inputValues)
	if err != nil {
		log.Printf("Error executing action: %v", err)

		// Return error message for HTMX
		if r.Header.Get("HX-Request") != "" {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			fmt.Fprintf(w, `<div class="alert alert-danger" role="alert">Error: %s</div>`, err.Error())
			return
		}

		http.Error(w, fmt.Sprintf("Failed to execute action: %v", err), http.StatusInternalServerError)
		return
	}

	// Check if action execution succeeded
	if !resp.Success {
		log.Printf("Action execution failed: %s", resp.ErrorMessage)

		if r.Header.Get("HX-Request") != "" {
			w.Header().Set("Content-Type", "text/html")
			w.WriteHeader(http.StatusOK)
			fmt.Fprintf(w, `<div class="alert alert-warning" role="alert">%s</div>`, resp.ErrorMessage)
			return
		}

		http.Error(w, resp.ErrorMessage, http.StatusBadRequest)
		return
	}

	// Success response
	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(http.StatusOK)
		fmt.Fprintf(w, `<div class="alert alert-success" role="alert">Command sent: <code>%s</code></div>`, resp.RenderedCommand)
		return
	}

	// Non-HTMX redirect back to session detail
	http.Redirect(w, r, fmt.Sprintf("/sessions/%d", sessionID), http.StatusSeeOther)
}

func (app *App) handleSessionStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if err := r.ParseForm(); err != nil {
		http.Error(w, "Invalid form data", http.StatusBadRequest)
		return
	}

	serverGameConfigIDStr := strings.TrimSpace(r.FormValue("server_game_config_id"))
	selectedServerIDStr := strings.TrimSpace(r.FormValue("server_id"))
	if serverGameConfigIDStr == "" {
		http.Error(w, "Missing server_game_config_id", http.StatusBadRequest)
		return
	}

	serverGameConfigID, err := strconv.ParseInt(serverGameConfigIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid server_game_config_id", http.StatusBadRequest)
		return
	}

	force := r.FormValue("force") == "true"

	ctx := r.Context()
	session, err := app.grpc.StartSession(ctx, serverGameConfigID, force)
	if err != nil {
		log.Printf("Error starting session: %v", err)

		errMsg := err.Error()
		showForceOption := false
		if strings.Contains(errMsg, "active session") {
			errMsg = "Session is already active. You can attempt to force start a new session, which will attempt to stop the existing one first."
			showForceOption = true
		}

		redirectURL := "/sessions?start_error=" + url.QueryEscape(errMsg)
		if showForceOption {
			redirectURL += "&show_force=1&sgc_id=" + serverGameConfigIDStr
		}
		if selectedServerIDStr != "" {
			redirectURL += "&server_id=" + selectedServerIDStr
		}
		if r.Header.Get("HX-Request") != "" {
			w.Header().Set("HX-Redirect", redirectURL)
			w.WriteHeader(http.StatusOK)
			return
		}
		http.Redirect(w, r, redirectURL, http.StatusSeeOther)
		return
	}

	redirectURL := "/sessions/" + strconv.FormatInt(session.SessionId, 10)
	if selectedServerIDStr != "" {
		redirectURL += "?server_id=" + selectedServerIDStr
	}

	if r.Header.Get("HX-Request") != "" {
		w.Header().Set("HX-Redirect", redirectURL)
		w.WriteHeader(http.StatusOK)
		return
	}

	http.Redirect(w, r, redirectURL, http.StatusSeeOther)
}

// handleCheckActiveSession returns an HTML fragment indicating if there's an active session for the given SGC.
func (app *App) handleCheckActiveSession(w http.ResponseWriter, r *http.Request) {
	sgcIDStr := strings.TrimSpace(r.URL.Query().Get("server_game_config_id"))

	if sgcIDStr == "" {
		w.WriteHeader(http.StatusOK)
		return
	}

	sgcID, err := strconv.ParseInt(sgcIDStr, 10, 64)
	if err != nil {
		w.WriteHeader(http.StatusOK)
		return
	}

	ctx := r.Context()

	// Check for active sessions on this SGC
	req := &manmanpb.ListSessionsRequest{
		PageSize:           10,
		ServerGameConfigId: sgcID,
		LiveOnly:           true,
	}
	sessions, err := app.grpc.ListSessionsWithFilters(ctx, req)
	if err != nil {
		log.Printf("Error checking active sessions: %v", err)
		w.WriteHeader(http.StatusOK)
		return
	}

	if len(sessions) == 0 {
		// No active sessions - return empty (clears the warning div)
		w.WriteHeader(http.StatusOK)
		return
	}

	// Found active session(s) - return warning HTML
	session := sessions[0]
	w.Header().Set("Content-Type", "text/html")
	w.WriteHeader(http.StatusOK)

	warningHTML := `<div style="margin-top: 0.75rem; padding: 0.75rem; border-left: 4px solid #f39c12; background: #fff8e1;">
    <strong>⚠️ Active Session Detected</strong>
    <p style="margin: 0.5rem 0 0 0;">Session ` + strconv.FormatInt(session.SessionId, 10) + ` is currently ` + session.Status + ` for this config.</p>
    <p style="margin: 0.5rem 0 0 0; font-size: 0.9rem; color: #666;">
        You may need to check the <strong>Force start</strong> option below to stop the existing session and start a new one.
    </p>
</div>`

	w.Write([]byte(warningHTML))
}

// handleSessionLogsStream streams logs for a session via Server-Sent Events (SSE)
func (app *App) handleSessionLogsStream(w http.ResponseWriter, r *http.Request) {
	// Extract session ID from URL path
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 4 || pathParts[2] != "logs" || pathParts[3] != "stream" {
		http.Error(w, "Invalid URL", http.StatusBadRequest)
		return
	}

	sessionIDStr := pathParts[1]
	sessionID, err := strconv.ParseInt(sessionIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid session ID", http.StatusBadRequest)
		return
	}

	// Set SSE headers
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // Disable nginx buffering

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	// Disable the server-level WriteTimeout for this long-lived SSE connection.
	// WriteTimeout applies to the entire handler duration, which would kill the
	// stream after 15s. The SSE keepalive comment handles proxy idle timeouts.
	rc := http.NewResponseController(w)
	if err := rc.SetWriteDeadline(time.Time{}); err != nil {
		log.Printf("Failed to disable write deadline for SSE stream (session %d): %v", sessionID, err)
	}

	// Parse optional after_sequence_number for reconnect deduplication
	var afterSequenceNumber int64
	if s := r.URL.Query().Get("after_sequence_number"); s != "" {
		afterSequenceNumber, _ = strconv.ParseInt(s, 10, 64)
	}

	// Create gRPC stream directly to log-processor
	stream, err := app.logProcessor.StreamSessionLogs(r.Context(), &manmanpb.StreamSessionLogsRequest{
		SessionId:           sessionID,
		AfterSequenceNumber: afterSequenceNumber,
	})
	if err != nil {
		log.Printf("Failed to create log stream for session %d: %v", sessionID, err)
		http.Error(w, "Failed to start log stream", http.StatusInternalServerError)
		return
	}

	// Send connection acknowledgment
	fmt.Fprintf(w, "data: {\"type\":\"connected\"}\n\n")
	flusher.Flush()

	// Receive gRPC messages in a goroutine so we can interleave with keepalive ticks.
	type recvResult struct {
		msg *manmanpb.LogMessage
		err error
	}
	recvCh := make(chan recvResult, 1)
	go func() {
		for {
			msg, err := stream.Recv()
			recvCh <- recvResult{msg, err}
			if err != nil {
				return
			}
		}
	}()

	keepalive := time.NewTicker(30 * time.Second)
	defer keepalive.Stop()

	// Stream logs as SSE events
	for {
		select {
		case <-r.Context().Done():
			return
		case <-keepalive.C:
			// SSE comment keeps the connection alive through proxies
			fmt.Fprintf(w, ": keepalive\n\n")
			flusher.Flush()
		case result := <-recvCh:
			if result.err != nil {
				if result.err == io.EOF {
					log.Printf("Log stream closed for session %d", sessionID)
				} else if r.Context().Err() == nil {
					// Only log if it wasn't a client disconnect
					log.Printf("Error receiving log for session %d: %v", sessionID, result.err)
				}
				return
			}

			// Format as JSON for easier client parsing
			data := map[string]interface{}{
				"timestamp":       result.msg.Timestamp,
				"source":          result.msg.Source,
				"message":         result.msg.Message,
				"sequence_number": result.msg.SequenceNumber,
			}
			jsonData, err := json.Marshal(data)
			if err != nil {
				log.Printf("Failed to marshal log message: %v", err)
				continue
			}

			fmt.Fprintf(w, "data: %s\n\n", jsonData)
			flusher.Flush()
		}
	}
}

// handleHistoricalLogs handles API requests for historical logs
func (app *App) handleHistoricalLogs(w http.ResponseWriter, r *http.Request) {
	// Parse query parameters
	sessionIDStr := r.URL.Query().Get("session_id")
	startStr := r.URL.Query().Get("start")
	endStr := r.URL.Query().Get("end")

	if sessionIDStr == "" || startStr == "" || endStr == "" {
		http.Error(w, "Missing required parameters: session_id, start, end", http.StatusBadRequest)
		return
	}

	sessionID, err := strconv.ParseInt(sessionIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid session_id", http.StatusBadRequest)
		return
	}

	startTimestamp, err := strconv.ParseInt(startStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid start timestamp", http.StatusBadRequest)
		return
	}

	endTimestamp, err := strconv.ParseInt(endStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid end timestamp", http.StatusBadRequest)
		return
	}

	ctx := r.Context()

	// Call gRPC GetHistoricalLogs directly with session ID
	resp, err := app.grpc.GetHistoricalLogs(ctx, &manmanpb.GetHistoricalLogsRequest{
		SessionId:      sessionID,
		StartTimestamp: startTimestamp,
		EndTimestamp:   endTimestamp,
	})
	if err != nil {
		log.Printf("Error fetching historical logs for session %d: %v", sessionID, err)
		http.Error(w, "Failed to fetch historical logs", http.StatusInternalServerError)
		return
	}

	// Return JSON response
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("Error encoding response: %v", err)
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
		return
	}
}

// handleLogHistogram handles API requests for log histogram data
func (app *App) handleLogHistogram(w http.ResponseWriter, r *http.Request) {
	// Extract session ID from URL path: /sessions/{id}/logs/histogram
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 2 {
		http.Error(w, "Invalid URL path", http.StatusBadRequest)
		return
	}

	sessionID, err := strconv.ParseInt(pathParts[1], 10, 64)
	if err != nil {
		http.Error(w, "Invalid session_id", http.StatusBadRequest)
		return
	}

	// Check for optional zoom range parameters
	startStr := r.URL.Query().Get("start")
	endStr := r.URL.Query().Get("end")

	ctx := r.Context()

	histReq := &manmanpb.GetLogHistogramRequest{
		SessionId: sessionID,
	}

	if startStr != "" {
		startTime, err := strconv.ParseInt(startStr, 10, 64)
		if err != nil {
			http.Error(w, "Invalid start timestamp", http.StatusBadRequest)
			return
		}
		histReq.StartTimestamp = startTime
	}

	if endStr != "" {
		endTime, err := strconv.ParseInt(endStr, 10, 64)
		if err != nil {
			http.Error(w, "Invalid end timestamp", http.StatusBadRequest)
			return
		}
		histReq.EndTimestamp = endTime
	}

	// Call gRPC GetLogHistogram
	resp, err := app.grpc.GetLogHistogram(ctx, histReq)
	if err != nil {
		log.Printf("Error fetching log histogram for session %d: %v", sessionID, err)
		http.Error(w, fmt.Sprintf("Failed to fetch log histogram: %v", err), http.StatusInternalServerError)
		return
	}

	// Return JSON response
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(resp); err != nil {
		log.Printf("Error encoding response: %v", err)
		http.Error(w, "Failed to encode response", http.StatusInternalServerError)
		return
	}
}

// handleSessionStdin handles API requests to send stdin to a session
func (app *App) handleSessionStdin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Extract session ID from URL path
	pathParts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(pathParts) < 3 || pathParts[0] != "api" || pathParts[1] != "sessions" {
		http.Error(w, "Invalid URL", http.StatusBadRequest)
		return
	}

	sessionIDStr := pathParts[2]
	sessionID, err := strconv.ParseInt(sessionIDStr, 10, 64)
	if err != nil {
		http.Error(w, "Invalid session ID", http.StatusBadRequest)
		return
	}

	// Parse JSON body
	var req struct {
		Input string `json:"input"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Invalid JSON body", http.StatusBadRequest)
		return
	}

	if req.Input == "" {
		http.Error(w, "Input cannot be empty", http.StatusBadRequest)
		return
	}

	// Add newline to input if not present (common for stdin)
	input := req.Input
	if !strings.HasSuffix(input, "\n") {
		input += "\n"
	}

	// Call gRPC SendInput with 10s timeout
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()

	_, err = app.grpc.SendInput(ctx, sessionID, []byte(input))
	if err != nil {
		log.Printf("Error sending input to session %d: %v", sessionID, err)
		http.Error(w, fmt.Sprintf("Failed to send input: %v", err), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}
