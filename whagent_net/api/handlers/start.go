// StartSession (issue #2117's write path, FR1/FR5/FR9/NFR3). Every failure
// below is fail-closed: no `sessions` row, no `session_agent` row, and no
// Temporal workflow are created (issue body's ordered StartSession steps).
package handlers

import (
	"context"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/logging"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"

	temporalclient "go.temporal.io/sdk/client"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// StartSession creates a new session and starts its SessionWorkflow, in the
// order the issue body fixes so every failure below stays fail-closed:
//
//  1. authenticate the caller (already done by the interceptor chain by the
//     time this handler runs; callerIdentity reconstructs the identity and the
//     caller's own client_id, which gates a delegated on_behalf_of start)
//  2. resolve the named agent's current definition
//  3. FR9 -- the definition's required_role, if any, gates the call
//  4. FR5 -- a requested model_override is checked against the provider
//     catalogue
//  5. insert the `sessions` row
//  6. write the SCD2 `session_agent` assignment row
//  7. start the Temporal workflow, workflow ID == session ID (LB2)
//
// max_turns_override (>=1), max_cost_usd_override (in (0, $10]) and
// idle_timeout_override (a positive whole-second Go duration) are pinned on the
// sessions row; an out-of-range value is rejected (InvalidArgument) before any
// of the steps above run. The effective idle timeout is resolved once here and
// carried in the workflow input so it is fixed in workflow history.
func (s *SessionServer) StartSession(ctx context.Context, req *pb.StartSessionRequest) (*pb.StartSessionResponse, error) {
	agentID := req.GetAgentId()
	if agentID == "" {
		return nil, status.Error(codes.InvalidArgument, "agent_id is required")
	}
	var maxTurnsOverride *int32
	if req.MaxTurnsOverride != nil {
		if v := req.GetMaxTurnsOverride(); v < 1 {
			return nil, status.Errorf(codes.InvalidArgument, "max_turns_override must be >= 1: supplied %d", v)
		}
		v := req.GetMaxTurnsOverride()
		maxTurnsOverride = &v
	}
	var maxCostUSDOverride *float64
	if req.MaxCostUsdOverride != nil {
		v := req.GetMaxCostUsdOverride()
		if err := session.ValidateMaxCostUSD("max_cost_usd_override", v); err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		maxCostUSDOverride = &v
	}

	var idleTimeoutOverride *int32
	if req.IdleTimeoutOverride != nil {
		d, err := session.ParseIdleTimeout("idle_timeout_override", req.GetIdleTimeoutOverride())
		if err != nil {
			return nil, status.Error(codes.InvalidArgument, err.Error())
		}
		secs := session.IdleTimeoutSeconds(d)
		idleTimeoutOverride = &secs
	}

	// Empty pinned_context is the same as absent. Validated before any row exists.
	var pinnedContext *string
	if pc := req.GetPinnedContext(); pc != "" {
		if !utf8.ValidString(pc) {
			return nil, status.Error(codes.InvalidArgument, "pinned_context is not valid UTF-8")
		}
		if len(pc) > session.MaxPinnedContextBytes {
			return nil, status.Errorf(codes.InvalidArgument, "pinned_context exceeds the %d-byte limit: supplied %d bytes", session.MaxPinnedContextBytes, len(pc))
		}
		pinnedContext = &pc
	}

	// Step 1: authenticate the caller. RequireClaimsUnaryInterceptor
	// (auth.go) already rejected any call with no verified claims before
	// this handler ran; callerIdentity just reconstructs the (iss, sub,
	// kind) triple and reads back the caller's own client_id. The optional
	// on_behalf_of field is read here (FR9/FR11/FR12): when set, the
	// caller's own client_id must be on the allowlist (see
	// callerIdentity/clientAllowlisted). parent_session_id is still reserved
	// for M3 and is not read here -- every session is written with
	// parent_session_id NULL regardless of what the request carries.
	caller, callerClientID, err := s.callerIdentity(ctx)
	if err != nil {
		return nil, err
	}

	// A request that leaves on_behalf_of unset is non-delegated and behaves
	// exactly as before: the session runs as the caller. A request that sets
	// it asks to create a delegated session, and both halves are checked here,
	// before anything is written.
	onBehalfOf := caller
	if req.OnBehalfOf != nil {
		// The gate is on the caller's own client_id, never on anything in the
		// request: an authenticated human is not thereby allowed to assert
		// someone else's identity, only an opted-in client is. An unset or
		// empty allowlist contains no members, so this fails closed for every
		// caller.
		if !s.clientAllowlisted(callerClientID) {
			return nil, status.Error(codes.PermissionDenied, "caller is not permitted to start a session on behalf of another subject")
		}
		asserted, err := subjectFromProto(req.GetOnBehalfOf())
		if err != nil {
			return nil, err
		}
		onBehalfOf = asserted
	}

	// Step 2: resolve the named agent's current definition.
	def, err := s.store.AgentDefinitions().GetCurrent(ctx, agentID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get agent definition: %v", err)
	}
	if def == nil {
		return nil, status.Errorf(codes.NotFound, "agent %q not found", agentID)
	}

	// Step 3 (FR9): a definition with no required_role is runnable by any
	// authenticated caller. A definition that names one requires the
	// caller's Keycloak realm/client roles to include it verbatim -- no
	// whagent-side ACL table, no role hierarchy (LB5).
	if def.RequiredRole != nil {
		claims, ok := grpcauth.ClaimsFromContext(ctx)
		if !ok {
			// Unreachable in practice -- see callerSubject's identical guard
			// below for why this is checked anyway rather than assumed.
			return nil, status.Error(codes.Unauthenticated, "authentication required")
		}
		if !hasRole(claims.Roles, *def.RequiredRole) {
			// The role is checked on the acting caller, never on_behalf_of, so a
			// delegated start needs the role on the delegating client itself.
			if req.OnBehalfOf != nil {
				return nil, status.Errorf(codes.PermissionDenied, "caller lacks required role %q for agent %q: on a delegated start the role is checked on the calling client %q (grant it to that client's service account), not the on_behalf_of user", *def.RequiredRole, agentID, callerClientID)
			}
			return nil, status.Errorf(codes.PermissionDenied, "caller lacks required role %q for agent %q", *def.RequiredRole, agentID)
		}
	}

	// Step 4 (FR5): an operator-specified model overrides the definition's
	// default for this session only -- the agent definition row itself is
	// never mutated. A model the configured provider does not serve fails
	// here, before any session row exists, mirroring FR9's fail-closed
	// shape -- it must never surface later as a first-turn LLM error.
	//
	// def.Model and def.ModelDefinitionID are mutually exclusive
	// (migration 006's CHECK constraint; session.AgentDefinition's doc
	// comment): when ModelDefinitionID is set, sessions.model still needs
	// a concrete model id, resolved from the referenced model_definition
	// row -- the sessions table has no model_definition_id column of its
	// own (LB2/NFR3's session shape is fixed at what M1 needs; a session
	// records what model it actually used, not how that was decided).
	var resolvedModel string
	if def.Model != nil {
		resolvedModel = *def.Model
	} else {
		modelDef, err := s.store.ModelDefinitions().GetByID(ctx, *def.ModelDefinitionID)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "get model definition: %v", err)
		}
		if modelDef == nil {
			return nil, status.Errorf(codes.Internal, "model definition %s not found (referenced by agent %q)", *def.ModelDefinitionID, agentID)
		}
		resolvedModel = modelDef.Model
	}
	var modelOverride *string
	if req.ModelOverride != nil {
		requested := req.GetModelOverride()
		if s.catalog == nil {
			return nil, status.Error(codes.Internal, "model catalogue is not configured")
		}
		// Supports (whagent_net/llm/catalog.go) fails closed itself: a
		// catalogue fetch error is never treated as "supported", so this
		// Internal branch is reachable (e.g. OpenRouter unavailable) and is
		// distinct from -- never conflated with -- the FailedPrecondition
		// below for a catalogue that answered "no".
		supported, err := s.catalog.Supports(ctx, requested)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "check model catalogue: %v", err)
		}
		if !supported {
			return nil, status.Errorf(codes.FailedPrecondition, "model %q is not served by the configured provider", requested)
		}
		resolvedModel = requested
		modelOverride = &requested
	}

	// The effective idle timeout pins the definition version assigned below
	// (step 6), so it is resolved from the same def this call read.
	idleTimeoutSeconds := session.IdleTimeoutSeconds(
		session.EffectiveIdleTimeout(idleTimeoutOverride, *def, s.platformIdleTimeout()))

	// Step 5: insert the `sessions` row. subject_* is always the
	// authenticated caller; on_behalf_of_* is the subject the session runs
	// as, which equals the caller unless this was a delegated start.
	// parent_session_id is always NULL in M1.
	sessionID := uuid.New()
	sess := &session.Session{
		SessionID:           sessionID,
		Subject:             caller,
		OnBehalfOf:          onBehalfOf,
		AgentID:             agentID,
		Model:               resolvedModel,
		ModelOverride:       modelOverride,
		MaxTurnsOverride:    maxTurnsOverride,
		MaxCostUSDOverride:  maxCostUSDOverride,
		IdleTimeoutOverride: idleTimeoutOverride,
		PinnedContext:       pinnedContext,
		PrivateSessions:     def.PrivateSessions,
		Status:              session.StatusRunning,
	}
	if err := s.store.Sessions().Create(ctx, sess); err != nil {
		return nil, status.Errorf(codes.Internal, "create session: %v", err)
	}
	if pinnedContext != nil {
		// Presence and size only, never the text.
		logging.Get("startsession").InfoContext(ctx, "session started with pinned context",
			"session_id", sessionID.String(),
			"pinned_context_present", true,
			"pinned_context_bytes", sess.PinnedContextBytes)
	}
	if req.OnBehalfOf != nil {
		// A delegated start is the one case where the two identity columns
		// deliberately differ, so it is worth a line on its own: the caller's
		// client_id plus the identity the session runs as. Info, not a warning
		// -- the allowlist check above is what makes this an expected, allowed
		// shape rather than a deviation.
		logging.Get("startsession").InfoContext(ctx, "started delegated session on behalf of asserted subject",
			"session_id", sessionID.String(),
			"caller_client_id", callerClientID,
			"on_behalf_of_iss", onBehalfOf.Iss,
			"on_behalf_of_sub", onBehalfOf.Sub)
	}

	// Step 6 (LB5/NFR6): pin the resolved definition row by id. AssignToSession
	// always opens a fresh row on a brand-new session (there is nothing to
	// close yet), so exactly one `session_agent` row with valid_to IS NULL
	// exists afterwards.
	if err := s.store.AgentDefinitions().AssignToSession(ctx, sessionID, def.ID); err != nil {
		return nil, status.Errorf(codes.Internal, "assign agent definition: %v", err)
	}

	// Step 7 (LB2): start the workflow with workflow ID == session ID.
	if _, err := s.temporalClient.ExecuteWorkflow(ctx, temporalclient.StartWorkflowOptions{
		ID:        sessionID.String(),
		TaskQueue: s.taskQueue,
	}, sessionWorkflowName, sessionWorkflowInput{SessionID: sessionID, IdleTimeoutSeconds: idleTimeoutSeconds}); err != nil {
		return nil, status.Errorf(codes.Internal, "start session workflow: %v", err)
	}

	return &pb.StartSessionResponse{Session: sessionToProto(sess)}, nil
}

// sessionWorkflowInput mirrors worker.SessionWorkflowInput
// (whagent_net/worker/workflow.go) exactly -- duplicated here for the same
// `package main` reason as sessionWorkflowName (session.go): worker is a Go
// binary's package main and cannot be imported. Temporal's default JSON
// data converter serializes by field name, so the two types must keep
// identical exported field names, not identical Go types.
type sessionWorkflowInput struct {
	SessionID uuid.UUID
	// IdleTimeoutSeconds is the effective idle timeout resolved at StartSession
	// (override > pinned definition > platform default).
	IdleTimeoutSeconds int32
}
