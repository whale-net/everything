package tools

import (
	"context"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// StartSessionInput is start_session's argument schema (issue #2120,
// FR1/FR5): an agent id, an optional first turn (sent as this session's
// first SendTurn once StartSession has returned -- see startSessionTool.
// call's doc comment for why this is two RPC calls, not one), and an
// optional model override checked against the provider catalogue by
// `api` (FR5) before any session row is written.
type StartSessionInput struct {
	AgentID             string                `json:"agent_id" jsonschema:"The agent definition to start a session from"`
	FirstTurn           string                `json:"first_turn,omitempty" jsonschema:"Optional first turn to send once the session has started; omit to start the session with no turn queued yet"`
	ModelOverride       string                `json:"model_override,omitempty" jsonschema:"Optional model id overriding the agent definition's default; rejected with FAILED_PRECONDITION if the provider catalogue does not serve it (FR5)"`
	MaxTurnsOverride    *int32                `json:"max_turns_override,omitempty" jsonschema:"Optional turn cap for this session, overriding the agent definition's max_turns; must be >0"`
	MaxCostUSDOverride  *float64              `json:"max_cost_usd_override,omitempty" jsonschema:"Optional cost cap in USD for this session, overriding the agent definition's max_cost_usd; must be >0 and <=10"`
	PinnedContext       string                `json:"pinned_context,omitempty" jsonschema:"Optional system-level context shown to the model on every turn after the agent definition prompt; max 32,000 UTF-8 bytes (bytes, not characters) and must be valid UTF-8; immutable for the session; never a transcript event. The text stays in the calling parent's own transcript as this tool argument."`
	IdleTimeoutOverride string                `json:"idle_timeout_override,omitempty" jsonschema:"Optional idle timeout for this session only, as a Go duration string such as \"24h\" (positive, whole seconds); overrides the agent definition's idle timeout. When omitted, the agent definition's idle timeout applies, else the platform default WHAGENT_DEFAULT_IDLE_TIMEOUT (24h). Rejected with INVALID_ARGUMENT naming the field and value when invalid"`
	ResponseOverride    *turnResponseOverride `json:"response_override,omitempty" jsonschema:"Optional one-turn response contract override applied only to first_turn (requires first_turn; never persisted into later turns)"`
}

// StartSessionOutput is start_session's structured result: the started
// session's id and current state, mirroring pb.Session's caller-relevant
// fields.
type StartSessionOutput struct {
	SessionID            string                     `json:"session_id" jsonschema:"The started session's id, as a UUID string"`
	State                string                     `json:"state" jsonschema:"The session's current state (see SessionState)"`
	PinnedContextPresent bool                       `json:"pinned_context_present" jsonschema:"True when the session was started with a pinned context; the text itself is never returned"`
	PinnedContextBytes   int32                      `json:"pinned_context_bytes" jsonschema:"UTF-8 byte length of the session's pinned context; 0 when none"`
	Turn                 int32                      `json:"turn,omitempty" jsonschema:"First-turn correlation when first_turn was sent; read typed results for this turn from read_transcript or the session stream"`
	ResponseOutcome      *turnResponseOutcomeOutput `json:"response_outcome,omitempty" jsonschema:"Terminal response contract outcome for the first turn when the server already has one; async acceptance normally returns none"`
}

// startSessionTool holds the SessionService client this tool is a
// pass-through to (issue #2120's Implementation section, "Tools --
// one per gRPC RPC, no more").
//
// scopeResolver/grant are FR7/FR8's dispatch-time resolution seams
// (scope.go, grant.go): call resolves in.AgentID's scope and acquires a
// token via grant.TokenSource before forwarding (dispatch.go's
// resolveGrantTokenForAgent), for the browser-OAuth2 path only -- see
// dispatch.go's own doc comment for the manual-token-path no-op case.
type startSessionTool struct {
	client        pb.SessionServiceClient
	scopeResolver ScopeResolver
	grant         GrantSource
}

// RegisterStartSession registers the start_session tool on srv.
func RegisterStartSession(srv *mcp.Server, client pb.SessionServiceClient, scopeResolver ScopeResolver, grant GrantSource) {
	t := &startSessionTool{client: client, scopeResolver: scopeResolver, grant: grant}
	mcp.AddTool(srv, &mcp.Tool{
		Name:        "start_session",
		Description: "Start a new whagent-net agent session, optionally sending its first turn. The definition system prompt (and pinned context) is charged against the context budget in both search and bulk modes, reducing kept history for long-prompt definitions. Returns once the session has started -- see send_turn for how a later turn's completion is observed.",
	}, t.call)
}

// call wires start_session to t.client.StartSession, then, only when
// in.FirstTurn is non-empty, t.client.SendTurn on the session just
// started (issue #2120's Implementation section, "Design question:
// first_turn" -- StartSessionRequest carries no first-turn field of its
// own, so this is two RPC calls under the hood, not one; see
// ../../ARCHITECTURE.md "Open items" for the recorded decision). The
// caller's bearer token travels on ctx -- either placed there directly by
// ../server/auth.go's AuthMiddleware (the manual-token path), or acquired
// just above via resolveGrantTokenForAgent (the browser-OAuth2 path,
// FR7/FR8) -- grpcauth's user token dial option (main.go) reads it back
// off ctx for both calls, so both reach api as the same operator identity.
// If SendTurn fails after
// StartSession already succeeded, the error says so explicitly (the
// session was created, but its first turn was not queued) rather than
// looking like start_session failed outright -- an operator seeing this
// should retry with send_turn against the returned session_id, not
// start_session again.
func (t *startSessionTool) call(ctx context.Context, req *mcp.CallToolRequest, in StartSessionInput) (*mcp.CallToolResult, StartSessionOutput, error) {
	override, err := in.ResponseOverride.validatedProto()
	if err != nil {
		return nil, StartSessionOutput{}, err
	}
	if in.ResponseOverride != nil && in.FirstTurn == "" {
		return nil, StartSessionOutput{}, fmt.Errorf("response_override requires first_turn")
	}
	ctx, err = resolveGrantTokenForAgent(ctx, t.scopeResolver, t.grant, in.AgentID)
	if err != nil {
		return nil, StartSessionOutput{}, err
	}

	startReq := &pb.StartSessionRequest{AgentId: in.AgentID}
	if in.ModelOverride != "" {
		startReq.ModelOverride = &in.ModelOverride
	}
	if in.PinnedContext != "" {
		startReq.PinnedContext = &in.PinnedContext
	}
	// Cap overrides pass through unchanged; api validates them (FR5/C6) and
	// its InvalidArgument message names the field, value and ceiling.
	startReq.MaxTurnsOverride = in.MaxTurnsOverride
	startReq.MaxCostUsdOverride = in.MaxCostUSDOverride
	if in.IdleTimeoutOverride != "" {
		startReq.IdleTimeoutOverride = &in.IdleTimeoutOverride
	}

	startResp, err := t.client.StartSession(ctx, startReq)
	if err != nil {
		return nil, StartSessionOutput{}, toolError("StartSession", err)
	}
	sess := startResp.GetSession()

	if in.FirstTurn == "" {
		return nil, StartSessionOutput{
			SessionID:            sess.GetSessionId(),
			State:                sessionStateString(sess.GetState()),
			PinnedContextPresent: sess.GetPinnedContextPresent(),
			PinnedContextBytes:   sess.GetPinnedContextBytes(),
		}, nil
	}

	turnResp, err := t.client.SendTurn(ctx, &pb.SendTurnRequest{
		SessionId:        sess.GetSessionId(),
		Input:            in.FirstTurn,
		ResponseOverride: override,
	})
	if err != nil {
		return nil, StartSessionOutput{}, fmt.Errorf(
			"start_session: session %s was started but its first turn was not queued: %w",
			sess.GetSessionId(), toolError("SendTurn", err),
		)
	}

	return nil, StartSessionOutput{
		SessionID:            sess.GetSessionId(),
		State:                sessionStateString(turnResp.GetSession().GetState()),
		PinnedContextPresent: sess.GetPinnedContextPresent(),
		PinnedContextBytes:   sess.GetPinnedContextBytes(),
		Turn:                 turnResp.GetTurn(),
		ResponseOutcome:      turnResponseOutcomeOutputFromProto(turnResp.GetResponseOutcome()),
	}, nil
}
