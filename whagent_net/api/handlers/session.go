// Package handlers implements whagent-net's SessionServiceServer
// (whagent_net/protos/session.proto, issue #2113). Issue #2113's
// Implementation phase filled in the two read paths -- GetSession (FR3) and
// ReadTranscript (FR2) -- against whagent_net/session.Store directly (no
// Temporal round trip, ARCHITECTURE.md "Service boundary vs. package
// boundary"). This file (session.go) owns the SessionServer type itself,
// those two read RPCs, ListSessions, and the proto-mapping helpers every
// handler file shares; the three write RPCs live in their own files per
// issue #2117's Scaffold split -- start.go (StartSession), send.go
// (SendTurn), stop.go (StopSession) -- and are real as of #2117's
// Implementation phase: each drives the SessionWorkflow #2114 built,
// through the Temporal client and model catalogue wired onto SessionServer
// (see NewSessionServer below). ListSessions (FR3/C15, issue #2241) filters/
// paginates over session.SessionStore.List, applying #2237's read-any-
// session rule -- any authenticated caller may list any session, there is
// no owner filter.
package handlers

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"

	"github.com/google/uuid"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/rmq"
	temporalclient "go.temporal.io/sdk/client"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// defaultTranscriptLimit and maxTranscriptLimit bound ReadTranscript's
// page size (FR2's pagination): 0 in the request means "server default",
// and no caller can force an unbounded single-page read.
const (
	defaultTranscriptLimit = 100
	maxTranscriptLimit     = 500
)

// sessionWorkflowTaskQueue is the Temporal task queue StartSession starts
// (and SendTurn/StopSession signal) SessionWorkflow executions on. Must
// match whagent_net/worker/workflow.go's TaskQueue constant exactly --
// duplicated rather than imported because that constant lives in a Go
// `package main` (the worker binary), which nothing outside it can
// import; kept here as the single place `api` itself needs the name.
const sessionWorkflowTaskQueue = "whagent-net-session"

// sessionWorkflowName is the Temporal workflow type StartSession starts.
// Temporal's SDK registers a workflow function under its bare Go function
// name when no explicit name is passed to worker.Worker.RegisterWorkflow
// (go.temporal.io/sdk/internal.getFunctionName: the last "."-separated
// element of the function's fully-qualified runtime name) -- worker/
// main.go calls `w.RegisterWorkflow(SessionWorkflow)` with no override, so
// this string must track that function's name exactly. Duplicated (not
// imported) for the same `package main` reason as sessionWorkflowTaskQueue
// above.
const sessionWorkflowName = "SessionWorkflow"

// Signal name constants start.go/send.go/stop.go signal a running
// SessionWorkflow with. Must match worker/workflow.go's SignalSendTurn/
// SignalStop constants exactly -- duplicated for the same `package main`
// reason as sessionWorkflowTaskQueue above.
const (
	signalSendTurn = "SendTurn"
	signalStop     = "Stop"
)

// SessionServer implements pb.SessionServiceServer over a
// *session.Store -- the same store package `worker` will import directly
// (ARCHITECTURE.md "Service boundary vs. package boundary": no RPC hop
// between api and worker) -- plus a Temporal client (issue #2117's
// Scaffold) the write RPCs (start.go/send.go/stop.go) use to start and
// signal each session's SessionWorkflow (#2114).
// sessionStore is the subset of *session.Store the handlers read through;
// unit tests substitute in-memory fakes for it.
type sessionStore interface {
	Sessions() session.SessionStore
	AgentDefinitions() session.AgentDefinitionStore
	ModelDefinitions() session.ModelDefinitionStore
	Transcript() session.TranscriptStore
	Usage() session.UsageStore
	GetDashboardSummary(ctx context.Context, utcDate string) (*session.DashboardSummary, error)
}

var _ sessionStore = (*session.Store)(nil)

type SessionServer struct {
	pb.UnimplementedSessionServiceServer

	store sessionStore
	// issuer is the Keycloak realm issuer URL every verified token's `iss`
	// claim matches (grpcauth.ServerConfig.IssuerURL in main.go) --
	// grpcauth.Claims itself carries only Subject (the `sub` claim), so
	// this is what lets callerSubject reconstruct the full (iss, sub)
	// identity pair a stored session.Subject is compared against.
	issuer string
	// temporalClient is the //libs/go/temporal-constructed client
	// (main.go) StartSession/SendTurn/StopSession drive SessionWorkflow
	// through. Unused by the two read RPCs (GetSession/ReadTranscript),
	// which read the `sessions`/`transcript_event` tables directly and
	// never round-trip through Temporal.
	temporalClient temporalclient.Client
	// taskQueue is the Temporal task queue to start/signal
	// SessionWorkflow executions on.
	taskQueue string
	// catalog is StartSession's FR5 gate: the OpenRouter model catalogue a
	// requested model_override is checked against before any session row is
	// written. nil is tolerated only by tests that never exercise
	// StartSession's override path (e.g. the read-path integration
	// coverage in session_integration_test.go) -- main.go always
	// constructs a real one.
	catalog *llm.Catalog
	// onBehalfOfAllowlist is the set of Keycloak client_ids permitted to set
	// StartSessionRequest.on_behalf_of (FR9/FR11/FR12, NFR1) -- a delegated
	// session is only ever created when the authenticated caller's own
	// grpcauth.Claims.ClientID is a member (see clientAllowlisted). An empty
	// set (the default, and the checked-in local-dev configuration) fails
	// closed: any request carrying on_behalf_of is PermissionDenied, never
	// silently treated as a non-delegated start. Nil and empty are equivalent
	// here -- the membership test below never mutates the map.
	onBehalfOfAllowlist map[string]struct{}

	// agentAdminRole is the token role required for agent definition history
	// and updates. Empty fails closed: nobody is an agent admin.
	agentAdminRole string
	// defaultIdleTimeout is the platform idle timeout (WHAGENT_DEFAULT_IDLE_TIMEOUT);
	// zero means session.DefaultIdleTimeout.
	defaultIdleTimeout time.Duration
	// eventsConsumer is StreamEvents' (issue #2239) shared, per-process
	// subscription onto the whagent/events exchange -- declared/bound
	// once at api startup (main.go's initializeEventsConsumer), mirroring
	// tools/app_registry/ui/main.go's initializeSSEHub attach shape,
	// rather than per-stream, so no RPC call ever needs its own broker
	// credentials or connection (C17). nil when RABBITMQ_URL is unset or
	// the broker is unreachable at startup (same non-fatal-construction
	// convention as worker/main.go's initializePublisher) -- StreamEvents
	// must report UNAVAILABLE rather than block when this is nil. Unused
	// by every other RPC.
	eventsConsumer *rmq.Consumer
	// broadcaster is the in-process fan-out (broadcast.go) that turns
	// eventsConsumer's single shared subscription into however many
	// concurrent StreamEvents calls are tailing a session -- see
	// eventBroadcaster's doc comment. Wired to eventsConsumer as
	// eventsConsumer's sole handler and started, both by NewSessionServer
	// below, exactly when eventsConsumer is non-nil; nil (and unused by
	// StreamEvents, which checks eventsConsumer instead) otherwise.
	broadcaster *eventBroadcaster
	// speechStore backs the speech usage read/write paths.
	speechStore session.SpeechUsageStore
	// speechClient and speechConfig back TranscribeSpeech (speech.go).
	speechClient SpeechClient
	speechConfig SpeechConfig
	// contextStore is the read-only Context API's shared CachingContextStore
	// (context.go). Wired by main.go after NewSessionServer so existing
	// callers/tests keep their constructor signature.
	contextStore session.ContextStore
	// contextChainLimits bounds head-chain traversal; zero uses
	// session.DefaultChainLimits.
	contextChainLimits session.ChainLimits
}

var _ pb.SessionServiceServer = (*SessionServer)(nil)

// NewSessionServer returns a SessionServer backed by store, authenticating
// callers against issuer (see SessionServer.issuer), starting/signalling
// SessionWorkflow executions through temporalClient on taskQueue, checking
// StartSession's FR5 model_override against catalog, permitting delegated
// StartSession calls (on_behalf_of) only for the client_ids in
// onBehalfOfAllowedClientIDs (see SessionServer.onBehalfOfAllowlist), and
// serving StreamEvents (issue #2239) off eventsConsumer -- nil is fine (see
// SessionServer.eventsConsumer). When eventsConsumer is non-nil,
// NewSessionServer registers a fresh eventBroadcaster as its sole handler
// and starts it against ctx (rmq.Consumer.Start's doc comment: it launches
// its own background goroutine and self-heals broker-side failures
// forever, until ctx is cancelled -- so ctx here must be the server's own
// run-scoped lifetime context, main.go's, never a per-request one). If
// Start fails, eventsConsumer/broadcaster are both discarded (set nil) so
// StreamEvents reports UNAVAILABLE rather than ever trying to read from a
// consumer that never started -- the same non-fatal-construction
// convention main.go's initializeEventsConsumer already applies to every
// earlier setup failure (RABBITMQ_URL unset, connect failed, exchange
// declare failed).
//
// An empty taskQueue defaults to sessionWorkflowTaskQueue -- main.go
// passes //libs/go/temporal's Config.TaskQueue (TEMPORAL_TASK_QUEUE)
// straight through unchanged, mirroring whagent_net/worker/main.go's
// identical "env value if set, else the package's own default" fallback
// for the same setting on the other side of this same queue.
//
// onBehalfOfAllowedClientIDs is the already-parsed Keycloak client_id
// allowlist (main.go reads and splits the WHAGENT_ON_BEHALF_OF_ALLOWED_CLIENT_IDS
// env var before calling here). An empty/nil slice means no caller may ever
// set on_behalf_of -- every such request is PermissionDenied (NFR1's
// fail-closed rule) -- which is the correct default for a deployment that
// has not opted a client in.
func NewSessionServer(ctx context.Context, store *session.Store, issuer string, temporalClient temporalclient.Client, taskQueue string, catalog *llm.Catalog, eventsConsumer *rmq.Consumer, onBehalfOfAllowedClientIDs []string) *SessionServer {
	if taskQueue == "" {
		taskQueue = sessionWorkflowTaskQueue
	}

	allowlist := make(map[string]struct{}, len(onBehalfOfAllowedClientIDs))
	for _, id := range onBehalfOfAllowedClientIDs {
		allowlist[id] = struct{}{}
	}

	var broadcaster *eventBroadcaster
	if eventsConsumer != nil {
		broadcaster = newEventBroadcaster()
		eventsConsumer.RegisterHandler("#", broadcaster.HandleMessage)
		if err := eventsConsumer.Start(ctx); err != nil {
			logging.Get("streamevents").Warn("failed to start events consumer; StreamEvents will be unavailable", "error", err)
			eventsConsumer = nil
			broadcaster = nil
		}
	}

	return &SessionServer{
		store:               store,
		issuer:              issuer,
		temporalClient:      temporalClient,
		taskQueue:           taskQueue,
		catalog:             catalog,
		onBehalfOfAllowlist: allowlist,
		eventsConsumer:      eventsConsumer,
		broadcaster:         broadcaster,
	}
}

// SetAgentAdminRole configures the role isAgentAdmin checks; empty fails closed.
func (s *SessionServer) SetAgentAdminRole(role string) { s.agentAdminRole = strings.TrimSpace(role) }

// SetDefaultIdleTimeout sets the platform idle timeout used when neither a
// session override nor the definition sets one. Zero keeps session.DefaultIdleTimeout.
func (s *SessionServer) SetDefaultIdleTimeout(d time.Duration) { s.defaultIdleTimeout = d }

// SetContextStore wires the read-only Context API's backing store.
func (s *SessionServer) SetContextStore(store session.ContextStore) { s.contextStore = store }

// SetSpeechStore wires the speech usage store.
func (s *SessionServer) SetSpeechStore(store session.SpeechUsageStore) { s.speechStore = store }

// SetContextChainLimits configures the head-chain traversal bounds GetContext uses.
func (s *SessionServer) SetContextChainLimits(limits session.ChainLimits) {
	s.contextChainLimits = limits
}

func (s *SessionServer) contextChainLimitsOrDefault() session.ChainLimits {
	if s.contextChainLimits.MaxHops == 0 && s.contextChainLimits.MaxBytes == 0 {
		return session.DefaultChainLimits()
	}
	return s.contextChainLimits
}

// platformIdleTimeout is the configured platform default, or session.DefaultIdleTimeout.
func (s *SessionServer) platformIdleTimeout() time.Duration {
	if s.defaultIdleTimeout > 0 {
		return s.defaultIdleTimeout
	}
	return session.DefaultIdleTimeout
}

// GetSession is a read path (FR3): reads the `sessions` row
// (session.Store.Sessions().GetByID) and maps it to a Session proto --
// NOT_FOUND for an unknown session id. Any authenticated caller may read
// any session, whoever started or controls it (FR2/C14: on-call viewers are
// the point) -- there is no ownership check here, only the
// RequireClaimsUnaryInterceptor-enforced requirement that the caller be
// authenticated at all. See canControl for the (unrelated, stricter) rule
// that gates SendTurn/StopSession.
func (s *SessionServer) GetSession(ctx context.Context, req *pb.GetSessionRequest) (*pb.GetSessionResponse, error) {
	id, err := uuid.Parse(req.GetSessionId())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid session_id: %v", err)
	}

	sess, err := s.store.Sessions().GetByID(ctx, id)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get session: %v", err)
	}
	if sess == nil {
		return nil, status.Error(codes.NotFound, "session not found")
	}
	if !s.canReadContext(ctx, sess) {
		return nil, status.Error(codes.NotFound, "session not found")
	}

	resp := &pb.GetSessionResponse{Session: sessionToProto(sess)}
	def, err := s.currentDefinition(ctx, id)
	if err != nil {
		return nil, err
	}
	// The pinned definition revision's response settings travel on the
	// session read path; a nil definition or absent settings stays unset.
	if settings := agentResponseSettingsToProto(def.ResponseSettings); settings != nil {
		resp.Session.ResponseSettings = settings
	}
	resp.EffectiveMaxTurns = int32(session.EffectiveMaxTurns(sess.MaxTurnsOverride, def))
	resp.EffectiveMaxCostUsd = session.EffectiveMaxCostUSD(sess.MaxCostUSDOverride, def)
	resp.EffectiveIdleTimeout = session.FormatIdleTimeout(session.IdleTimeoutSeconds(
		session.EffectiveIdleTimeout(sess.IdleTimeoutOverride, def, s.platformIdleTimeout())))
	// Text is returned only on request, and never logged (presence/bytes are on Session).
	if req.GetIncludePinnedContext() && sess.PinnedContextBytes > 0 {
		text, err := s.store.Sessions().GetPinnedContext(ctx, id)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "get pinned context: %v", err)
		}
		resp.PinnedContext = text
	}
	return resp, nil
}

// currentDefinition returns the agent definition assigned to sessionID, or a
// zero-valued definition when none is assigned, so the effective-limit
// resolvers fall back to their platform defaults.
func (s *SessionServer) currentDefinition(ctx context.Context, sessionID uuid.UUID) (session.AgentDefinition, error) {
	assignment, err := s.store.AgentDefinitions().CurrentAssignment(ctx, sessionID)
	if err != nil {
		return session.AgentDefinition{}, status.Errorf(codes.Internal, "get current agent assignment: %v", err)
	}
	if assignment == nil {
		return session.AgentDefinition{}, nil
	}
	def, err := s.store.AgentDefinitions().GetByID(ctx, assignment.AgentDefinitionID)
	if err != nil {
		return session.AgentDefinition{}, status.Errorf(codes.Internal, "get agent definition: %v", err)
	}
	if def == nil {
		return session.AgentDefinition{}, nil
	}
	return *def, nil
}

// ListSessions returns sessions matching req's filters, keyset-paginated
// (FR3/C15, issue #2241). Authorization follows #2237's read rule: any
// authenticated caller (already guaranteed by RequireClaimsUnaryInterceptor
// -- there is no anonymous path) may list any session, whoever started it --
// there is no owner filter applied here, unlike GetSession/ReadTranscript's
// pre-#2237 per-row check.
func (s *SessionServer) ListSessions(ctx context.Context, req *pb.ListSessionsRequest) (*pb.ListSessionsResponse, error) {
	filter := session.SessionFilter{}
	vis := s.requestVisibility(ctx)
	filter.Visibility = &vis
	if req.AgentId != nil {
		filter.AgentID = req.AgentId
	}
	if req.State != nil {
		st := statusFromProto(*req.State)
		filter.State = &st
	}
	if req.StartedByKind != nil {
		sk := subjectKindFromProto(*req.StartedByKind)
		filter.StartedByKind = &sk
	}
	if req.StartedAfter != nil {
		t := req.StartedAfter.AsTime()
		filter.StartedAfter = &t
	}
	if req.StartedBefore != nil {
		t := req.StartedBefore.AsTime()
		filter.StartedBefore = &t
	}

	page := session.SessionPage{
		PageSize:  int(req.GetPageSize()),
		PageToken: req.GetPageToken(),
	}

	sessions, pageInfo, err := s.store.Sessions().List(ctx, filter, page)
	if err != nil {
		if errors.Is(err, session.ErrInvalidPageToken) {
			return nil, status.Error(codes.InvalidArgument, "invalid page_token")
		}
		return nil, status.Errorf(codes.Internal, "list sessions: %v", err)
	}

	pbSessions := make([]*pb.Session, len(sessions))
	for i, sess := range sessions {
		pbSessions[i] = sessionToProto(sess)
	}

	return &pb.ListSessionsResponse{
		Sessions:      pbSessions,
		NextPageToken: pageInfo.NextPageToken,
		PrevPageToken: pageInfo.PrevPageToken,
	}, nil
}

// ReadTranscript is a read path (FR2): pages through
// session.Store.Transcript().Read in commit order (seq), mapping each
// Event to a TranscriptEvent proto. Works identically for a running or
// ended session -- Read has no status filter, it just returns whatever has
// been committed so far. NOT_FOUND follows the same rule as GetSession; so
// does the absence of any ownership check -- any authenticated caller may
// read any session's transcript (FR2/C14), see GetSession's doc comment.
func (s *SessionServer) ReadTranscript(ctx context.Context, req *pb.ReadTranscriptRequest) (*pb.ReadTranscriptResponse, error) {
	id, _, err := s.authorizeTranscriptRead(ctx, req.GetSessionId())
	if err != nil {
		return nil, err
	}

	limit := int(req.GetLimit())
	switch {
	case limit <= 0:
		limit = defaultTranscriptLimit
	case limit > maxTranscriptLimit:
		limit = maxTranscriptLimit
	}

	transcriptEvents, err := s.store.Transcript().Read(ctx, id, req.GetFromSeq(), limit)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read transcript: %v", err)
	}

	// next_from_seq resumes exactly after the last event returned -- no
	// gap, no duplicate (FR2). When nothing new was read, it echoes the
	// request's from_seq back unchanged (nothing to resume past yet).
	nextFromSeq := req.GetFromSeq()
	pbEvents := make([]*pb.TranscriptEvent, len(transcriptEvents))
	for i, ev := range transcriptEvents {
		pbEvents[i] = transcriptEventToProto(ev)
		if ev.Seq >= nextFromSeq {
			nextFromSeq = ev.Seq + 1
		}
	}

	return &pb.ReadTranscriptResponse{
		Events:      pbEvents,
		NextFromSeq: nextFromSeq,
	}, nil
}

// authorizeTranscriptRead is the gate shared by ReadTranscript and
// SpeakReply: the session id parses, the session exists, and the caller may
// read it. A session that is missing or unreadable is NOT_FOUND either way.
func (s *SessionServer) authorizeTranscriptRead(ctx context.Context, sessionID string) (uuid.UUID, *session.Session, error) {
	id, err := uuid.Parse(sessionID)
	if err != nil {
		return uuid.Nil, nil, status.Errorf(codes.InvalidArgument, "invalid session_id: %v", err)
	}

	sess, err := s.store.Sessions().GetByID(ctx, id)
	if err != nil {
		return uuid.Nil, nil, status.Errorf(codes.Internal, "get session: %v", err)
	}
	if sess == nil {
		return uuid.Nil, nil, status.Error(codes.NotFound, "session not found")
	}
	if !s.canReadContext(ctx, sess) {
		return uuid.Nil, nil, status.Error(codes.NotFound, "session not found")
	}
	return id, sess, nil
}

// callerSubject reconstructs the authenticated caller's session.Subject
// from the grpcauth.Claims RequireClaimsUnaryInterceptor already
// guarantees are present by the time any handler runs. Kind is derived from
// claims.IsServiceAccount (FR6/#2243) -- grpcauth classifies a Keycloak
// client-credentials caller from its token's preferred_username
// (libs/go/grpcauth/KEYCLOAK.md § "Service accounts") -- rather than
// hardcoded to SubjectKindHuman: a human token's IsServiceAccount is always
// false, so this is a strict widening of what StartSession can record, not
// a behavior change for existing human callers.
func (s *SessionServer) callerSubject(ctx context.Context) (session.Subject, error) {
	claims, ok := grpcauth.ClaimsFromContext(ctx)
	if !ok {
		// Unreachable in practice: RequireClaimsUnaryInterceptor/
		// RequireClaimsStreamInterceptor (auth.go) already reject any call
		// with no claims before a handler runs. Guarded here so this
		// method never silently treats a missing-claims bug as "caller has
		// no subject" and leaks a PERMISSION_DENIED that looks like an
		// ownership check instead of an auth wiring bug.
		return session.Subject{}, status.Error(codes.Unauthenticated, "authentication required")
	}
	kind := session.SubjectKindHuman
	if claims.IsServiceAccount {
		kind = session.SubjectKindService
	}
	return session.Subject{
		Iss:  s.issuer,
		Sub:  claims.Subject,
		Kind: kind,
	}, nil
}

// callerIdentity is callerSubject plus the authenticated caller's own
// Keycloak client_id (grpcauth.Claims.ClientID -- the `azp`/`client_id` the
// token was issued to), which callerSubject alone discards. StartSession's
// delegated on_behalf_of path (FR9/FR11/FR12) needs both halves: the
// reconstructed session.Subject to record as the acting identity, and the
// client_id to check against the on_behalf_of allowlist. Keeping this a
// sibling of callerSubject (rather than changing it) leaves every existing
// caller -- and the fail-closed "no claims" Unauthenticated guard -- exactly
// as it was.
func (s *SessionServer) callerIdentity(ctx context.Context) (session.Subject, string, error) {
	claims, ok := grpcauth.ClaimsFromContext(ctx)
	if !ok {
		// Same reasoning and same Unauthenticated status as callerSubject --
		// an auth-wiring bug, never an ownership verdict.
		return session.Subject{}, "", status.Error(codes.Unauthenticated, "authentication required")
	}
	kind := session.SubjectKindHuman
	if claims.IsServiceAccount {
		kind = session.SubjectKindService
	}
	return session.Subject{
		Iss:  s.issuer,
		Sub:  claims.Subject,
		Kind: kind,
	}, claims.ClientID, nil
}

// clientAllowlisted reports whether clientID (the authenticated caller's own
// Keycloak client_id) may create a delegated session by setting
// StartSessionRequest.on_behalf_of. An empty allowlist -- nil, or one built
// from an unset/empty env var -- contains no members, so the answer is false
// for every client and the delegated path fails closed (NFR1).
func (s *SessionServer) clientAllowlisted(clientID string) bool {
	_, ok := s.onBehalfOfAllowlist[clientID]
	return ok
}

// subjectsEqual compares identity only -- (iss, sub) -- not Kind, which is
// metadata about the identity rather than part of it.
func subjectsEqual(a, b session.Subject) bool {
	return a.Iss == b.Iss && a.Sub == b.Sub
}

// canControl reports whether caller may send turns to or stop sess (FR1/
// C13, FR10). Control is granted by either of two independent rules:
//
//	(a) caller is (or is acting for) sess.OnBehalfOf -- the identity the
//	  session runs as; or
//	(b) caller is sess.Subject, the identity that actually started the
//	  session, AND the current call's own Keycloak client_id is on the
//	  on-behalf-of allowlist. This lets the client that started a delegated
//	  session keep driving it after handing it off, without ever widening
//	  the rule to arbitrary callers.
//
// clientID is the authenticated caller's client_id (grpcauth.Claims.
// ClientID), read fresh from every call's claims -- never persisted on the
// session row and never cached, so removing a client from the allowlist
// takes effect on the very next call. The allowlist is the same fail-closed
// set StartSession's delegated path uses (see clientAllowlisted), so an
// empty allowlist means branch (b) never grants.
//
// Reads have no such check at all (see GetSession/ReadTranscript) -- this
// is deliberately the only place a control decision is made, so no later
// UI/MCP task re-derives it. There is no admin override in M1: a caller who
// is neither the session's on-behalf-of subject nor an allowlisted starter
// simply cannot control it.
func (s *SessionServer) canControl(sess *session.Session, caller session.Subject, clientID string) bool {
	if subjectsEqual(sess.OnBehalfOf, caller) {
		return true
	}
	return subjectsEqual(sess.Subject, caller) && s.clientAllowlisted(clientID)
}

// canRead reports whether caller may read sess's content and identity. A
// non-private session keeps the read-any-session rule; a private session is
// readable only by its on_behalf_of subject, or by the subject that started
// it while calling from an allowlisted client. Parent/derived sessions inherit
// the restriction fail-closed.
func (s *SessionServer) canRead(ctx context.Context, sess *session.Session, caller session.Subject, clientID string) bool {
	if sess == nil {
		return false
	}
	vis := session.SessionVisibility{Caller: caller, Allowlisted: s.clientAllowlisted(clientID)}
	cur := sess
	for i := 0; i < 32 && cur != nil; i++ {
		if !vis.Allows(cur) {
			return false
		}
		if cur.ParentSessionID == nil {
			return true
		}
		if s.store == nil {
			return false
		}
		parent, err := s.store.Sessions().GetByID(ctx, *cur.ParentSessionID)
		if err != nil {
			return false
		}
		if parent == nil {
			return true
		}
		cur = parent
	}
	return false
}

// canReadContext enforces canRead for handler callers, returning true for a
// non-private/rootless session without requiring claims context.
func (s *SessionServer) canReadContext(ctx context.Context, sess *session.Session) bool {
	if sess == nil {
		return false
	}
	if !sess.PrivateSessions && sess.ParentSessionID == nil {
		return true
	}
	caller, clientID, err := s.callerIdentity(ctx)
	if err != nil {
		return false
	}
	return s.canRead(ctx, sess, caller, clientID)
}

// requestVisibility builds the SQL/list private-session filter for the
// current caller. Missing claims fail closed (no private sessions visible).
func (s *SessionServer) requestVisibility(ctx context.Context) session.SessionVisibility {
	caller, clientID, err := s.callerIdentity(ctx)
	if err != nil {
		return session.SessionVisibility{}
	}
	return session.SessionVisibility{Caller: caller, Allowlisted: s.clientAllowlisted(clientID)}
}

// hasRole reports whether required is present in roles (FR9's role check:
// StartSession requires the caller's Keycloak realm/client roles --
// grpcauth.Claims.Roles -- to include an agent definition's required_role
// verbatim; there is no whagent-side ACL table or role hierarchy, LB5).
func hasRole(roles []string, required string) bool {
	for _, r := range roles {
		if r == required {
			return true
		}
	}
	return false
}

// sessionToProto maps a `sessions` row to its wire shape (FR3), translating
// Status/CapKind/ErrorCategory to their proto enums. The terminal-reason
// fields (CapKind/ErrorCategory/ErrorDetail) are left unset on the proto
// whenever they're nil on sess -- never coerced to a zero-value enum or
// empty string -- so a caller's has_cap_kind/has_error_category check is
// meaningful (issue body, "Session" message doc).
func sessionToProto(sess *session.Session) *pb.Session {
	out := &pb.Session{
		SessionId:  sess.SessionID.String(),
		State:      statusToProto(sess.Status),
		AgentId:    sess.AgentID,
		Model:      sess.Model,
		Subject:    subjectToProto(sess.Subject),
		OnBehalfOf: subjectToProto(sess.OnBehalfOf),
		CreatedAt:  timestamppb.New(sess.CreatedAt),
		UpdatedAt:  timestamppb.New(sess.UpdatedAt),

		// Presence and size only; the text is never put on the wire here.
		PinnedContextPresent: sess.PinnedContextBytes > 0,
		PinnedContextBytes:   int32(sess.PinnedContextBytes),

		// Snapshot from start; absent on the wire reads as false.
		PrivateSessions: sess.PrivateSessions,
	}
	if sess.ParentSessionID != nil {
		out.ParentSessionId = sess.ParentSessionID.String()
	}
	if sess.CapKind != nil {
		ck := capKindToProto(*sess.CapKind)
		out.CapKind = &ck
	}
	if sess.ErrorCategory != nil {
		ec := errorCategoryToProto(*sess.ErrorCategory)
		out.ErrorCategory = &ec
	}
	if sess.ErrorDetail != nil {
		out.ErrorDetail = sess.ErrorDetail
	}
	return out
}

// transcriptEventToProto maps a `transcript_event` row to its wire shape
// (FR2). Payload is carried verbatim -- a tool-result event's own
// domain-server `isError` flag lives inside this JSON body unchanged, so
// FR2's distinction (a domain-server error is an ordinary tool-result
// event, never the session's own failure event) falls out of `type` never
// being rewritten here, not out of any special-casing in this mapping.
func transcriptEventToProto(ev events.Event) *pb.TranscriptEvent {
	progress, outcome := responseEventFields(ev)
	return &pb.TranscriptEvent{
		EventId:          ev.EventID.String(),
		Seq:              ev.Seq,
		Turn:             int32(ev.Turn),
		Type:             ev.Type,
		Payload:          []byte(ev.Payload),
		CommittedAt:      timestamppb.New(ev.CommittedAt),
		ResponseProgress: progress,
		ResponseOutcome:  outcome,
	}
}

func subjectToProto(sub session.Subject) *pb.Subject {
	return &pb.Subject{
		Iss:  sub.Iss,
		Sub:  sub.Sub,
		Kind: subjectKindToProto(sub.Kind),
	}
}

func statusToProto(st session.Status) pb.SessionState {
	switch st {
	case session.StatusRunning:
		return pb.SessionState_SESSION_STATE_RUNNING
	case session.StatusAwaitingInput:
		return pb.SessionState_SESSION_STATE_AWAITING_INPUT
	case session.StatusDone:
		return pb.SessionState_SESSION_STATE_DONE
	case session.StatusStopped:
		return pb.SessionState_SESSION_STATE_STOPPED
	case session.StatusFailed:
		return pb.SessionState_SESSION_STATE_FAILED
	case session.StatusCapped:
		return pb.SessionState_SESSION_STATE_CAPPED
	case session.StatusExpired:
		return pb.SessionState_SESSION_STATE_EXPIRED
	default:
		return pb.SessionState_SESSION_STATE_UNSPECIFIED
	}
}

func capKindToProto(ck session.CapKind) pb.CapKind {
	switch ck {
	case session.CapKindTurns:
		return pb.CapKind_CAP_KIND_TURNS
	case session.CapKindCost:
		return pb.CapKind_CAP_KIND_COST
	case session.CapKindToolIterations:
		return pb.CapKind_CAP_KIND_TOOL_ITERATIONS
	default:
		return pb.CapKind_CAP_KIND_UNSPECIFIED
	}
}

func errorCategoryToProto(ec session.ErrorCategory) pb.ErrorCategory {
	switch ec {
	case session.ErrorCategoryRetryable:
		return pb.ErrorCategory_ERROR_CATEGORY_RETRYABLE
	case session.ErrorCategoryNonRetryable:
		return pb.ErrorCategory_ERROR_CATEGORY_NON_RETRYABLE
	default:
		return pb.ErrorCategory_ERROR_CATEGORY_UNSPECIFIED
	}
}

func subjectKindToProto(k session.SubjectKind) pb.SubjectKind {
	switch k {
	case session.SubjectKindHuman:
		return pb.SubjectKind_SUBJECT_KIND_HUMAN
	case session.SubjectKindService:
		return pb.SubjectKind_SUBJECT_KIND_SERVICE
	default:
		return pb.SubjectKind_SUBJECT_KIND_UNSPECIFIED
	}
}

// subjectFromProto is subjectToProto's inverse, for a StartSession request's
// asserted on_behalf_of. Every field is load-bearing -- the sessions table
// stores iss/sub/kind verbatim and a CHECK constraint on kind means a
// half-filled subject would otherwise surface as an opaque write error -- so
// this validates all three and reports a single InvalidArgument naming the
// missing field. An unset SubjectKind (SUBJECT_KIND_UNSPECIFIED, or any value
// this build does not know) maps to the empty SubjectKind here and fails the
// same check.
func subjectFromProto(sub *pb.Subject) (session.Subject, error) {
	if sub.GetIss() == "" {
		return session.Subject{}, status.Error(codes.InvalidArgument, "on_behalf_of.iss is required")
	}
	if sub.GetSub() == "" {
		return session.Subject{}, status.Error(codes.InvalidArgument, "on_behalf_of.sub is required")
	}
	kind := subjectKindFromProto(sub.GetKind())
	if kind == "" {
		return session.Subject{}, status.Errorf(codes.InvalidArgument, "on_behalf_of.kind must be %s or %s", pb.SubjectKind_SUBJECT_KIND_HUMAN, pb.SubjectKind_SUBJECT_KIND_SERVICE)
	}
	return session.Subject{
		Iss:  sub.GetIss(),
		Sub:  sub.GetSub(),
		Kind: kind,
	}, nil
}

// statusFromProto is statusToProto's inverse, for ListSessions' state
// filter (FR3/C15). SESSION_STATE_UNSPECIFIED maps to the zero Status --
// ListSessions never calls this unless req.State is set, so that case
// does not arise in practice.
func statusFromProto(st pb.SessionState) session.Status {
	switch st {
	case pb.SessionState_SESSION_STATE_RUNNING:
		return session.StatusRunning
	case pb.SessionState_SESSION_STATE_AWAITING_INPUT:
		return session.StatusAwaitingInput
	case pb.SessionState_SESSION_STATE_DONE:
		return session.StatusDone
	case pb.SessionState_SESSION_STATE_STOPPED:
		return session.StatusStopped
	case pb.SessionState_SESSION_STATE_FAILED:
		return session.StatusFailed
	case pb.SessionState_SESSION_STATE_CAPPED:
		return session.StatusCapped
	case pb.SessionState_SESSION_STATE_EXPIRED:
		return session.StatusExpired
	default:
		return ""
	}
}

// subjectKindFromProto is subjectKindToProto's inverse, for ListSessions'
// started_by_kind filter (FR3/C15/NFR3).
func subjectKindFromProto(k pb.SubjectKind) session.SubjectKind {
	switch k {
	case pb.SubjectKind_SUBJECT_KIND_HUMAN:
		return session.SubjectKindHuman
	case pb.SubjectKind_SUBJECT_KIND_SERVICE:
		return session.SubjectKindService
	default:
		return ""
	}
}
