package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/manmanv2/events"
	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// ActivityPageData holds data for the /activity page. Aliased from
// pages.ActivityPageData (pages/activity.templ) the same way
// SessionsPageData aliases pages.SessionsPageData in handlers_sessions.go.
type ActivityPageData = pages.ActivityPageData

// ActivityLiveRow and ActivityHistoryRow mirror the pages package's
// row types -- see pages/activity.templ for field-level doc comments,
// including the ground-truth note on TerminalStatus reading
// Session.status directly.
type ActivityLiveRow = pages.ActivityLiveRow
type ActivityHistoryRow = pages.ActivityHistoryRow

// activityTerminalStatuses is the complement of the live_only status set the
// API enforces server-side (postgres/session.go: "pending", "starting",
// "running", "stopping") -- i.e. Session.status values a session reaches
// once it is no longer live. History's default (unfiltered) query narrows
// to exactly this set so it never shows an in-flight session twice (once in
// Live, once in History).
var activityTerminalStatuses = []string{"stopped", "crashed", "completed"}

// resolveFleetWideActivitySet builds the fleet-wide authorized
// ServerGameConfig set (NFR10) Activity is scoped to: every SGC on every
// server, not the request's selected-server scope
// resolveScopedServerGameConfigs (handlers_sessions.go) resolves for
// /sessions and its SSE stream. Activity must define this explicitly rather
// than inherit that server-scoped derivation, per the issue's NFR10 note.
//
// A per-server ListServerGameConfigs failure is logged as a WARNING and
// skipped -- a degrade-per-server posture -- so one bad server never blanks the
// whole fleet-wide view. An empty return (nil maps) is a valid, handled
// result: handleActivity renders an empty page for it, never a panic.
func (app *App) resolveFleetWideActivitySet(ctx context.Context, servers []*manmanpb.Server) (sgcByID map[int64]*manmanpb.ServerGameConfig, serverByID map[int64]*manmanpb.Server) {
	serverByID = make(map[int64]*manmanpb.Server, len(servers))
	for _, server := range servers {
		serverByID[server.ServerId] = server
	}

	sgcByID = make(map[int64]*manmanpb.ServerGameConfig)
	for _, server := range servers {
		sgcs, err := app.grpc.ListServerGameConfigs(ctx, server.ServerId)
		if err != nil {
			log.Printf("WARNING: activity: failed to list server game configs for server %d: %v", server.ServerId, err)
			continue
		}
		for _, sgc := range sgcs {
			sgcByID[sgc.ServerGameConfigId] = sgc
		}
	}
	return sgcByID, serverByID
}

// activityDisplayNames resolves the Game/GameConfig display names for the
// fleet-wide authorized SGC set, batched and deduplicated by config/game id
// -- one
// GetGameConfig/GetGame call per distinct id, not one per SGC or session. A
// resolution failure for a single config/game is logged as a WARNING and
// that entry is simply absent from the returned maps; callers fall back to
// a placeholder display name rather than failing the page (FR2: no raw SGC
// id ever reaches display text, so the fallback still can't leak one).
func (app *App) activityDisplayNames(ctx context.Context, sgcByID map[int64]*manmanpb.ServerGameConfig) (gameConfigByID map[int64]*manmanpb.GameConfig, gameByID map[int64]*manmanpb.Game) {
	gameConfigByID = make(map[int64]*manmanpb.GameConfig)
	gameByID = make(map[int64]*manmanpb.Game)
	for _, sgc := range sgcByID {
		if _, ok := gameConfigByID[sgc.GameConfigId]; ok {
			continue
		}
		gc, err := app.grpc.GetGameConfig(ctx, sgc.GameConfigId)
		if err != nil {
			log.Printf("WARNING: activity: failed to get game config %d: %v", sgc.GameConfigId, err)
			continue
		}
		gameConfigByID[gc.ConfigId] = gc
		if _, ok := gameByID[gc.GameId]; ok {
			continue
		}
		game, err := app.grpc.GetGame(ctx, gc.GameId)
		if err != nil {
			log.Printf("WARNING: activity: failed to get game %d: %v", gc.GameId, err)
			continue
		}
		gameByID[game.GameId] = game
	}
	return gameConfigByID, gameByID
}

// activitySessionUptime computes an in-progress session's uptime from its
// own start timestamp (NFR6/LB2: uptime is derived from the session's own
// start, not from any container/direct-attach liveness concept). Zero when
// the session never recorded a start.
func activitySessionUptime(session *manmanpb.Session) time.Duration {
	if session.GetStartedAt() == 0 {
		return 0
	}
	return time.Since(time.Unix(session.GetStartedAt(), 0))
}

// activitySessionDuration computes a concluded session's run duration from
// its recorded start/end timestamps. Falls back to elapsed-since-start when
// the session has a start but no recorded end yet (e.g. a status transition
// raced the read), and to zero when it never started.
func activitySessionDuration(session *manmanpb.Session) time.Duration {
	if session.GetStartedAt() == 0 {
		return 0
	}
	start := time.Unix(session.GetStartedAt(), 0)
	if session.GetEndedAt() == 0 {
		return time.Since(start)
	}
	return time.Unix(session.GetEndedAt(), 0).Sub(start)
}

// handleActivity serves /activity (FR14, NFR6, NFR10, WD2, task #2271): a
// fleet-wide, observation-only view of what is running now (Live) and what
// ran before (History), built on ListSessions's live_only/status_filter
// filters -- never on resolveScopedServerGameConfigs's server-scoped
// derivation (handlers_sessions.go), which /sessions and its SSE stream
// use. FR15 requires this page be correct without the live stream, so
// handleActivity never depends on app.sseHub.
//
// NFR10: Live/History are filtered to resolveFleetWideActivitySet's
// authorized SGC set before rendering, defence-in-depth against a session
// whose SGC fell outside that set (deleted mid-request, etc.) ever
// reaching the page. An empty authorized set naturally yields empty
// Live/History slices -- a handled response, not a panic or error.
func (app *App) handleActivity(w http.ResponseWriter, r *http.Request) {
	user := htmxauth.GetUser(r.Context())

	data := app.buildActivityPageData(r.Context(), r)
	data.HeartbeatIntervalMs = heartbeatIntervalMs(app.config)
	data.LiveUpdatesEnabled = app.sseHub != nil && len(data.LiveTopics) > 0

	breadcrumbs := []components.Breadcrumb{
		{Label: "Activity", URL: "/activity"},
	}

	layoutData, err := app.buildTemplLayoutData(r, "Activity", "Activity", user, breadcrumbs)
	if err != nil {
		log.Printf("Error building layout data: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	if err := RenderTempl(w, r, "Activity", pages.Activity(layoutData, data)); err != nil {
		log.Printf("Error rendering template: %v", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
	}
}

// activityHistoryPageSize is one page of the History table.
const activityHistoryPageSize = 25

// activityHistoryMaxPage caps ?page= so a crafted URL can't walk the whole
// session table.
const activityHistoryMaxPage = 200

// activityHistoryScanPageSize is how many sessions each ListSessions call
// reads while History walks forward to the requested page.
const activityHistoryScanPageSize = 100

// activityHistoryMaxScans bounds the ListSessions calls one History page makes.
const activityHistoryMaxScans = 60

// activityQueryParams reads /activity's ?game_id=, ?status= and ?page=.
// An unknown status or a bad page falls back to all sessions on page 1.
func activityQueryParams(r *http.Request) (gameID int64, status string, page int) {
	q := r.URL.Query()
	if id, err := strconv.ParseInt(strings.TrimSpace(q.Get("game_id")), 10, 64); err == nil && id > 0 {
		gameID = id
	}
	status = strings.TrimSpace(q.Get("status"))
	if !pages.ValidDeploymentSessionFilter(status) {
		status = ""
	}
	page, err := strconv.Atoi(q.Get("page"))
	if err != nil || page < 1 {
		page = 1
	}
	return gameID, status, min(page, activityHistoryMaxPage)
}

// ListSessionsPage is ListSessionsWithFilters that also returns the next
// page token.
func (c *ControlClient) ListSessionsPage(ctx context.Context, req *manmanpb.ListSessionsRequest) ([]*manmanpb.Session, string, error) {
	resp, err := c.api.ListSessions(ctx, req)
	if err != nil {
		return nil, "", fmt.Errorf("failed to list sessions: %w", err)
	}
	return resp.GetSessions(), resp.GetNextPageToken(), nil
}

// activityHistoryPage walks the fleet's sessions in the API's order (newest
// first), keeping those keep accepts, and returns page (1-based) of size
// rows. A page past the end serves the last page; the page served is
// returned. keep runs client-side because ListSessions has no game filter.
func (app *App) activityHistoryPage(ctx context.Context, statuses []string, keep func(*manmanpb.Session) bool, page, size int) ([]*manmanpb.Session, int, bool, error) {
	want := page*size + 1
	var kept []*manmanpb.Session
	token := ""
	for scans := 0; scans < activityHistoryMaxScans; scans++ {
		sessions, next, err := app.grpc.ListSessionsPage(ctx, &manmanpb.ListSessionsRequest{
			StatusFilter: statuses,
			PageSize:     activityHistoryScanPageSize,
			PageToken:    token,
		})
		if err != nil {
			return nil, 1, false, err
		}
		for _, s := range sessions {
			if keep(s) {
				kept = append(kept, s)
			}
		}
		if next == "" || len(kept) >= want {
			break
		}
		token = next
	}
	if last := max(1, (len(kept)+size-1)/size); page > last {
		page = last
	}
	start := min((page-1)*size, len(kept))
	end := min(start+size, len(kept))
	return kept[start:end], page, len(kept) > end, nil
}

// activityTodayStart is local midnight of now's day, as unix seconds.
func activityTodayStart(now time.Time) int64 {
	y, m, d := now.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, now.Location()).Unix()
}

// countSessionsCrashedToday is the "crashed today" rule shared by the
// sidebar's Activity badge and the Activity page: a crashed session whose
// end (or, without one, its start) falls on or after local midnight.
func countSessionsCrashedToday(sessions []*manmanpb.Session, now time.Time) int {
	today := activityTodayStart(now)
	n := 0
	for _, s := range sessions {
		if s.GetStatus() != "crashed" {
			continue
		}
		at := s.GetEndedAt()
		if at == 0 {
			at = s.GetStartedAt()
		}
		if at >= today {
			n++
		}
	}
	return n
}

// listCrashedSessions reads the recent crashed sessions behind the
// crashed-today count, the same query the sidebar badge uses.
func (app *App) listCrashedSessions(ctx context.Context) ([]*manmanpb.Session, error) {
	return app.grpc.ListSessionsWithFilters(ctx, &manmanpb.ListSessionsRequest{
		StatusFilter: []string{"crashed"},
		PageSize:     100,
	})
}

// buildActivityPageData assembles ActivityPageData: the fleet-wide
// authorized set (NFR10), the Live rows and one page of History built from
// it, the crashed-today count, and the live-topic set handleActivityLiveSSE
// also derives. Never returns an error: every upstream RPC failure degrades
// to an empty/partial result with a WARNING log, so one flaky call never
// blanks the page or ends a live stream that shares this function.
func (app *App) buildActivityPageData(ctx context.Context, r *http.Request) ActivityPageData {
	filterGameID, filterStatus, page := activityQueryParams(r)
	now := shellNow()

	servers, err := app.grpc.ListServers(ctx)
	if err != nil {
		log.Printf("WARNING: activity: failed to list servers: %v", err)
		servers = []*manmanpb.Server{}
	}

	sgcByID, serverByID := app.resolveFleetWideActivitySet(ctx, servers)
	gameConfigByID, gameByID := app.activityDisplayNames(ctx, sgcByID)

	// activityLabels names one deployment's game / config / server. ok is
	// false when the session's deployment fell outside the authorized set
	// (NFR10) or the game filter excludes it; ListSessions has no game
	// filter, so that one is applied here.
	type activityLabels struct {
		gameID, configID, serverID int64
		gameName, configName       string
		serverName, hostAddress    string
		sgc                        *manmanpb.ServerGameConfig
	}
	labelsFor := func(session *manmanpb.Session) (activityLabels, bool) {
		sgc, found := sgcByID[session.ServerGameConfigId]
		if !found {
			return activityLabels{}, false
		}
		gc := gameConfigByID[sgc.GameConfigId]
		if filterGameID > 0 && (gc == nil || gc.GameId != filterGameID) {
			return activityLabels{}, false
		}
		l := activityLabels{configName: "Unknown Config", gameName: "Unknown Game", serverName: "Unknown Server", serverID: sgc.ServerId, sgc: sgc}
		if gc != nil {
			l.configName, l.configID, l.gameID = gc.Name, gc.ConfigId, gc.GameId
			if game, ok := gameByID[gc.GameId]; ok {
				l.gameName = game.Name
			}
		}
		if server, ok := serverByID[sgc.ServerId]; ok {
			l.serverName, l.hostAddress = server.Name, server.GetHostPublicAddress()
		}
		return l, true
	}

	// Crashed-today first: it is fleet-wide and filter-independent, like
	// the sidebar badge it mirrors.
	crashed, err := app.listCrashedSessions(ctx)
	if err != nil {
		log.Printf("WARNING: activity: failed to list crashed sessions: %v", err)
	}
	crashedToday := countSessionsCrashedToday(crashed, now)

	// Live now: ListSessions(live_only=true), fleet-wide (no ServerId).
	var liveRows []ActivityLiveRow
	liveSessions, err := app.grpc.ListSessionsWithFilters(ctx, &manmanpb.ListSessionsRequest{PageSize: 200, LiveOnly: true})
	if err != nil {
		log.Printf("WARNING: activity: failed to list live sessions: %v", err)
	}
	for _, session := range liveSessions {
		l, ok := labelsFor(session)
		if !ok {
			continue
		}
		liveRows = append(liveRows, ActivityLiveRow{
			GameID:       l.gameID,
			GameName:     l.gameName,
			ConfigID:     l.configID,
			ConfigName:   l.configName,
			ServerID:     l.serverID,
			ServerName:   l.serverName,
			Uptime:       activitySessionUptime(session),
			SessionID:    session.SessionId,
			Status:       session.Status,
			DeploymentID: session.ServerGameConfigId,
			Connect:      components.BuildConnectAddressView(l.hostAddress, l.sgc.GetPortBindings()),
		})
	}

	// History: one page of terminal sessions. Without a status chip it
	// narrows to activityTerminalStatuses so a live session never shows twice.
	statuses := activityTerminalStatuses
	if filterStatus != "" {
		statuses = []string{filterStatus}
	}
	keep := func(s *manmanpb.Session) bool { _, ok := labelsFor(s); return ok }
	historySessions, servedPage, hasNext, err := app.activityHistoryPage(ctx, statuses, keep, page, activityHistoryPageSize)
	if err != nil {
		log.Printf("WARNING: activity: failed to list history sessions: %v", err)
	}
	var historyRows []ActivityHistoryRow
	for _, session := range historySessions {
		l, _ := labelsFor(session)
		historyRows = append(historyRows, ActivityHistoryRow{
			GameID:         l.gameID,
			GameName:       l.gameName,
			ConfigID:       l.configID,
			ConfigName:     l.configName,
			ServerID:       l.serverID,
			ServerName:     l.serverName,
			TerminalStatus: session.Status,
			StartTime:      components.UnixTime(session.GetStartedAt()),
			Duration:       activitySessionDuration(session),
			SessionID:      session.SessionId,
			ExitCode:       session.GetExitCode(),
			CrashReason:    pages.SessionCrashReason(session.Status, session.GetExitCode()),
			DeploymentID:   session.ServerGameConfigId,
		})
	}

	// LiveTopics: the authorized set's deployment topics, sorted for a
	// deterministic attribute -- the same set handleActivityLiveSSE derives,
	// so the page's subscription and the stream can never drift apart.
	liveTopics := make([]string, 0, len(sgcByID))
	for id := range sgcByID {
		liveTopics = append(liveTopics, events.TopicForDeployment(id))
	}
	sort.Strings(liveTopics)

	gameOptions := make([]pages.ActivityGameOption, 0, len(gameByID))
	for _, game := range gameByID {
		gameOptions = append(gameOptions, pages.ActivityGameOption{ID: game.GameId, Name: game.Name})
	}
	sort.Slice(gameOptions, func(i, j int) bool {
		if gameOptions[i].Name != gameOptions[j].Name {
			return gameOptions[i].Name < gameOptions[j].Name
		}
		return gameOptions[i].ID < gameOptions[j].ID
	})

	return ActivityPageData{
		Live:         liveRows,
		History:      historyRows,
		FilterGameID: filterGameID,
		FilterStatus: filterStatus,
		Page:         servedPage,
		HasNext:      hasNext,
		CrashedToday: crashedToday,
		Now:          now,
		GameOptions:  gameOptions,
		LiveTopics:   liveTopics,
	}
}

// computeUptime formats a session's running time from its start unix time.
func computeUptime(startedAt int64) string {
	if startedAt == 0 {
		return "—"
	}
	d := time.Since(time.Unix(startedAt, 0))
	if d < time.Minute {
		return "< 1m"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	hours := int(d.Hours())
	mins := int(d.Minutes()) % 60
	if hours < 24 {
		return fmt.Sprintf("%dh %dm", hours, mins)
	}
	days := hours / 24
	hours = hours % 24
	return fmt.Sprintf("%dd %dh", days, hours)
}
