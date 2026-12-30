// Package tools is whagent-net worker's tool-dispatch package (issue
// #2118; ARCHITECTURE.md "Session workflow" step 4, "Domain-owned MCP
// servers and the tool contract", "Identity and auth chaining",
// "Idempotency"): it fills in the no-op hook workflow.go's processTurn
// left at the tool-call dispatch step (issue #2114), routing each of a
// turn's model-requested tool calls (llm.ToolCall) to the agent
// definition's domain-owned MCP server, carrying a per-server whagent-net
// persona credential (FR10) and a deterministic idempotency key (FR11) on
// every call.
//
// # Package layout
//
//   - client.go -- the MCP client transport half: Connect (a streamable-
//     HTTP mcp.ClientSession authenticated with a bearer credential),
//     ListTools (FR8's server-exposed tool set, keyed by name) plus
//     acceptsIdempotencyKey (FR11's read/write signal), and CallTool.
//   - keys.go -- the two "keys" every dispatched call carries:
//     idempotencyKey (FR11, wrapping whagent.DeriveIdempotencyKey) and
//     mintCredential (FR10, wrapping persona.Issuer.Issue).
//   - dispatch.go (this file) -- Dispatcher/Dispatch, the orchestration
//     seam activities.go's follow-up ExecuteActivity call (workflow.go's
//     processTurn tool-dispatch step, under a
//     workflow.GetVersion("session-workflow-tool-dispatch", ...) gate per
//     that file's NFR1 doc comment) drives per tool call.
//
// # Tool selection (FR8, C22)
//
// An agent definition's tool_set (session.ToolServerRef) is
// {server_url, allowed_tools}. A session sees the intersection of two
// filters: whatever subset of tools a server chooses to expose to it
// (enforced server-side via a pre-filtered endpoint, e.g. a scoped MCP
// path) and, when AllowedTools is non-empty, whagent-side narrowing to
// exactly those tool names (C22, allowlist.go's isAllowed) -- both
// ListToolDefinitions (what the model is offered) and resolveTarget below
// (what Dispatch will actually call) apply the identical check, so a
// server-exposed-but-not-allowed tool is never offered to the model and
// never dispatchable even if a model requests it anyway. A nil/empty
// AllowedTools means "whatever the server exposes," not "allow nothing."
//
// In search mode (FR9, session.ToolLoadingModeSearch), a third filter
// composes with the two above: resolveTarget refuses any call.Name that is
// neither SearchToolsName nor currently in the session's unlocked set
// (allowlist.go's isUnlocked), with the exact same error shape an
// allowlist refusal returns -- the same discipline ListToolDefinitions
// already applies to what a search-mode model is offered (listdefs.go), so
// a name Tools never rendered this turn is never dispatchable either.
//
// # Persona credential (FR10, NFR4)
//
// Every call carries a whagent-net-signed, short-lived credential minted
// per #2115 with aud == the one target server the call is dispatched to,
// sub/sub_iss == the session's on_behalf_of subject, act == the acting
// subject plus agent_id, and whagent_session_id == the session. Minted
// fresh per target server (keys.go's mintCredential); never reused across
// servers, and the caller's own Keycloak token is never forwarded.
//
// # Idempotency (FR11, LB4)
//
// Every mutating call carries idempotency_key
// (whagent.IdempotencyKeyArgument) derived via keys.go's idempotencyKey --
// deterministic and never regenerated on Temporal's at-least-once activity
// retry. Dispatch reserves the key in session.IdempotencyLedger before
// calling out, and records the outcome after, so a retried activity
// returns the recorded result instead of re-executing the mutation. The
// domain server's own idempotency guard (scoped on (tool, resolved
// identity, key), whagent.IdempotencyGuardScope) is independent by design.
//
// "Every mutating call" is enforced by checking the resolved tool's own
// InputSchema (client.go's acceptsIdempotencyKey) before attaching the
// key to args -- a read tool's schema never declares
// whagent.IdempotencyKeyArgument as a property, and (per the domain
// server's RegisterRead-generated schema) typically sets
// additionalProperties: false, so attaching the key unconditionally to
// every call would make every read tool call fail schema validation
// server-side rather than merely being ignored.
//
// # isError is not a whagent-net failure (FR2)
//
// A tool result the domain server returns with its own IsError flag set
// is an ordinary tool-result event -- Dispatch/Result must never
// reinterpret it as a retryable/non-retryable session failure. That
// classification is whagent-net's own judgement about the session's
// terminal outcome, made elsewhere (a follow-up cap-enforcement/terminal-
// classification task), never originated by a domain server's response.
//
// Implementation phase (issue #2118) complete: Dispatch below wires
// client.go and keys.go together into the real body this file's doc
// comment documents -- resolve target server (FR8), mint a per-server
// credential (FR10), reserve/short-circuit on the idempotency key (FR11),
// call out, and return the domain server's result verbatim (FR2). Wiring
// Dispatch into SessionWorkflow's processTurn was deferred to issue #2118's
// Scope note and closed out by issue #2121's Implementation phase --
// whagent_net/worker/activities.go's DispatchTool activity is the
// activity-boundary wrapper, called once per tool call from
// whagent_net/worker/workflow.go's processTurn, under that file's
// workflow.GetVersion("session-workflow-tool-dispatch", ...) gate.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/libs/go/whagent"
	"github.com/whale-net/everything/whagent_net/api/persona"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
)

const (
	// DefaultToolResultOffloadBytes is the default byte threshold above which
	// threshold-mode tool results are offloaded to S3 when configured.
	DefaultToolResultOffloadBytes = 20_000
	// ToolResultPreviewBytes caps the inline preview stored alongside an
	// offloaded tool result's artifact reference.
	ToolResultPreviewBytes = 512
)

// ToolResultArtifactRef is the small metadata reference embedded in a
// tool_result transcript event when the full body was persisted to S3.
type ToolResultArtifactRef struct {
	ArtifactID  string `json:"artifact_id"`
	VirtualPath string `json:"virtual_path"`
	SizeBytes   int64  `json:"size_bytes"`
	ContentType string `json:"content_type"`
}

// Result is one tool call's dispatch outcome -- the content FR2's
// tool-result transcript event is built from. IsError mirrors the domain
// server's own mcp.CallToolResult.IsError verbatim (see this file's
// package doc comment, "isError is not a whagent-net failure") -- it is
// never whagent-net's own failure classification.
type Result struct {
	// ToolCallID is the model-assigned ID (llm.ToolCall.ID) this result
	// answers -- carried through so a committed tool-result transcript
	// event can bind back to its tool-call event the same way an
	// llm.Message with RoleTool binds via ToolCallID (context.go).
	ToolCallID string
	// Name is the dispatched tool's name (llm.ToolCall.Name).
	Name string
	// Content is the domain server's raw tool result content, exactly as
	// returned -- Implementation phase decides the exact encoding (e.g.
	// concatenated text content blocks) once CallTool's *mcp.CallToolResult
	// is available to convert.
	Content string
	// IsError mirrors the domain server's own isError flag on this result
	// (FR2) -- an ordinary property of the result, not a whagent-net
	// failure signal.
	IsError bool
	// Artifacts lists session artifacts referenced by this result; new writes
	// emit only this plural list.
	Artifacts []ToolResultArtifactRef `json:"artifacts,omitempty"`
	// Artifact is the legacy singular reference kept for decoding older
	// records; new writes never populate it.
	Artifact *ToolResultArtifactRef `json:"artifact,omitempty"`
}

// DispatchInput is Dispatch's argument: everything needed to route,
// authenticate, and idempotency-guard one tool call.
type DispatchInput struct {
	// Session is the whagent-net session this call belongs to -- its
	// OnBehalfOf/Subject fields are what keys.go's mintCredential turns
	// into the persona credential's sub/sub_iss/act (FR10).
	Session *session.Session
	// AgentID is the current agent definition's ID for this turn (per
	// persona.Issuer.Issue's doc comment: passed explicitly rather than
	// read from Session, since a session's assignment can drift, SCD2).
	AgentID string
	// ToolSet is the current agent definition's tool_set (LB5) --
	// Dispatch resolves which entry exposes Call.Name (FR8) rather than
	// receiving the target server pre-selected.
	ToolSet []session.ToolServerRef
	// Turn and CallIndex, together with Session.SessionID, are
	// idempotencyKey's three derivation inputs (FR11) -- CallIndex is the
	// tool call's position within Turn's response (0-based), stable
	// across an activity retry of the same call.
	Turn      int
	CallIndex int
	// SubcallSeq, when > 0, marks this dispatch as a run_python call_tool
	// subcall so its idempotency key includes the subcall sequence and its
	// ledger reservation uses a subcall-only call_index coordinate.
	SubcallSeq int
	// Call is the model-requested tool call (llm.ToolCall) to dispatch.
	Call llm.ToolCall
	// Mode and Unlocked (FR9) are the same two values
	// tools.ListToolDefinitions resolved this turn's `Tools` from --
	// dispatch and offer must agree, the same way isAllowed already keeps
	// them in agreement for allowed_tools (C22). Mode != ToolLoadingMode
	// Search (including the zero value) leaves resolveTarget's existing
	// per-ref isAllowed check as the only gate (FR2); Mode == Search
	// additionally refuses any call.Name that is neither SearchToolsName
	// nor in Unlocked (isUnlocked, allowlist.go), before any credential is
	// minted or server connected for it.
	Mode     session.ToolLoadingMode
	Unlocked []string
	// ToolResultOffloadMode controls whether this call's result is kept
	// inline ("off"), offloaded above Dispatcher.ToolResultOffloadBytes
	// ("threshold", also the zero value), or always offloaded ("always").
	ToolResultOffloadMode session.ToolResultOffloadMode
}

// Dispatcher dispatches one turn's tool calls to the agent definition's
// domain-owned MCP server(s) (see this package's doc comment).
type Dispatcher struct {
	// Issuer mints the per-target-server persona credential every call
	// carries (FR10) -- worker's own in-process *persona.Issuer (see
	// keys.go's mintCredential doc comment).
	Issuer *persona.Issuer
	// Ledger reserves/records this call's idempotency outcome
	// (session.IdempotencyLedger, LB4/FR11) before/after dispatch.
	Ledger session.IdempotencyLedger
	// Artifacts persists offloaded tool result bodies as session-scoped S3
	// objects. Nil disables offloading gracefully (e.g. WHAGENT_S3_BUCKET unset).
	Artifacts session.ArtifactStore
	// ToolResultOffloadBytes is the byte threshold above which
	// threshold-mode tool results are offloaded. <= 0 disables threshold
	// offloading (always mode still offloads when Artifacts is configured).
	ToolResultOffloadBytes int
}

// Dispatch routes in.Call to whichever entry of in.ToolSet exposes it
// (FR8), mints a persona credential scoped to that one server (FR10),
// derives and reserves in.Call's idempotency key (FR11) before calling
// out, and returns the domain server's result verbatim (FR2) -- see this
// file's package doc comment for the full contract.
//
// Order of operations mirrors this doc comment exactly: resolve the target
// server and mint its credential (resolveTarget), reserve the idempotency
// key -- short-circuiting to the ledger's recorded outcome on a retry
// instead of re-dispatching the mutation -- then call out and record the
// outcome. A transport failure (server unreachable, timeout) is returned
// as a plain error with nothing recorded in the ledger, so a Temporal
// retry of the same call re-derives the identical key (idempotencyKey is a
// pure function of session/turn/call-index) and genuinely retries the
// call; a tool result with the domain server's own IsError set is *not* an
// error here -- it is returned as an ordinary Result, per FR2.
func (d *Dispatcher) Dispatch(ctx context.Context, in DispatchInput) (Result, error) {
	if in.Session == nil {
		return Result{}, fmt.Errorf("tools: DispatchInput.Session is nil")
	}
	if d.Issuer == nil {
		return Result{}, fmt.Errorf("tools: Dispatcher.Issuer is nil")
	}

	serverURL, cs, tool, err := resolveTarget(ctx, d.Issuer, in)
	if err != nil {
		return Result{}, err
	}
	defer cs.Close()

	key := idempotencyKey(in.Session.SessionID.String(), in.Turn, in.CallIndex)
	ledgerCallIndex := in.CallIndex
	if in.SubcallSeq > 0 {
		// A run_python call_tool subcall owns its own key coordinate and a
		// negative ledger call_index so it never collides with the outer
		// run_python call or a top-level tool call in the same turn.
		key = subcallIdempotencyKey(in.Session.SessionID.String(), in.Turn, in.CallIndex, in.SubcallSeq)
		ledgerCallIndex = subcallLedgerCallIndex(in.CallIndex, in.SubcallSeq)
	}

	if d.Ledger != nil {
		reservation, err := d.Ledger.Reserve(ctx, key, session.ToolCallReservation{
			IdempotencyKey: key,
			SessionID:      in.Session.SessionID,
			Turn:           in.Turn,
			CallIndex:      ledgerCallIndex,
			Tool:           in.Call.Name,
			ServerURL:      serverURL,
		})
		if err != nil {
			return Result{}, fmt.Errorf("tools: reserve idempotency key for call %q: %w", in.Call.Name, err)
		}
		if len(reservation.Outcome) > 0 {
			// A prior attempt already dispatched and recorded this exact
			// (session, turn, call_index) -- return its outcome verbatim
			// rather than re-executing the mutation (FR11).
			var cached Result
			if err := json.Unmarshal(reservation.Outcome, &cached); err != nil {
				return Result{}, fmt.Errorf("tools: decode cached outcome for call %q: %w", in.Call.Name, err)
			}
			normalizeLegacyResultArtifact(&cached)
			return cached, nil
		}
	}

	args, err := DecodeArguments(in.Call.Arguments)
	if err != nil {
		// Malformed arguments are the model's mistake, not a transport
		// failure and not a whagent-net fault, so they are answered to the
		// model as an ordinary IsError tool result -- the same handling
		// SearchTools gives a malformed query (worker/activities.go). A
		// hard Go error here would instead fail the whole turn and end the
		// session `failed` over one bad argument blob, and would be
		// classified non_retryable (worker/classify.go), so retrying the
		// session could never rescue it. Leaving the ledger unrecorded
		// (as before) is correct: nothing was dispatched, and re-decoding
		// the same call deterministically yields this same result.
		return Result{
			ToolCallID: in.Call.ID,
			Name:       in.Call.Name,
			Content:    fmt.Sprintf("%s: could not decode arguments as JSON: %v", in.Call.Name, err),
			IsError:    true,
		}, nil
	}
	// A write tool's InputSchema declares idempotency_key as a property
	// (the domain server's own IdempotencyKeyed classification, reflected
	// into its generated schema); a read tool's does not, and typically
	// rejects an unexpected property outright (additionalProperties:
	// false) rather than silently ignoring it. So the key is attached only
	// when the resolved tool's schema actually expects it (FR11, LB4).
	if acceptsIdempotencyKey(tool) {
		args[whagent.IdempotencyKeyArgument] = key
	}

	callRes, err := CallTool(ctx, cs, in.Call.Name, args)
	if err != nil {
		// A transport failure -- distinct from a tool-level IsError result,
		// which CallTool never turns into a Go error. Nothing was recorded
		// in the ledger above, so a retry of this same call re-dispatches.
		return Result{}, err
	}

	result := Result{
		ToolCallID: in.Call.ID,
		Name:       in.Call.Name,
		Content:    resultContent(callRes),
		IsError:    callRes.IsError,
	}

	if d.Artifacts != nil && shouldOffloadToolResult(in.ToolResultOffloadMode, len(result.Content), d.ToolResultOffloadBytes) {
		offloaded, err := d.offloadToolResult(ctx, in, result)
		if err != nil {
			return Result{}, fmt.Errorf("tools: offload tool result for call %q: %w", in.Call.Name, err)
		}
		result = offloaded
	}

	if d.Ledger != nil {
		outcome, err := json.Marshal(result)
		if err != nil {
			return Result{}, fmt.Errorf("tools: marshal outcome for call %q: %w", in.Call.Name, err)
		}
		if err := d.Ledger.RecordOutcome(ctx, key, outcome); err != nil {
			return Result{}, fmt.Errorf("tools: record outcome for call %q: %w", in.Call.Name, err)
		}
	}

	return result, nil
}

// resolveTarget finds which entry of in.ToolSet exposes in.Call.Name
// (FR8), mints a persona credential scoped to exactly that one server
// (FR10, keys.go's mintCredential), and returns an authenticated,
// connected *mcp.ClientSession to it plus the matched *mcp.Tool itself (so
// Dispatch can decide whether it expects an idempotency_key, FR11) -- the
// caller owns the returned session's lifecycle (Close). A call naming a
// tool no configured server exposes, or that a matching server exposes but
// this ref's AllowedTools excludes (C22, allowlist.go's isAllowed), returns
// an error before any CallTool is ever issued against any server -- this is
// where FR8's "a tool the server does not expose is not callable" (and now
// C22's "the agent definition does not allow it") is actually enforced. A
// credential is minted (and a connection opened) for each server tried, in
// in.ToolSet order, and is never reused across servers.
//
// In search mode (FR9), a name that is neither SearchToolsName nor in
// in.Unlocked is refused up front, before this loop even runs -- composing
// with, never replacing, the isAllowed check below: a name that is
// unlocked but no longer allowlisted still falls through to isAllowed's
// refusal in the loop.
func resolveTarget(ctx context.Context, issuer *persona.Issuer, in DispatchInput) (string, *mcp.ClientSession, *mcp.Tool, error) {
	if in.Mode == session.ToolLoadingModeSearch && in.Call.Name != SearchToolsName && !isUnlocked(in.Call.Name, in.Unlocked) {
		// FR9: a search-mode session's model was never offered this name
		// (ListToolDefinitions only rendered SearchToolsName plus
		// in.Unlocked this turn) -- refuse before minting any credential or
		// opening any connection, with the exact same error shape an
		// allowlist refusal below would return, so a model cannot
		// distinguish "not allowlisted" from "not yet unlocked" and start
		// probing.
		return "", nil, nil, fmt.Errorf("tools: call %q: no configured server exposes this tool", in.Call.Name)
	}

	for _, ref := range in.ToolSet {
		if !isAllowed(in.Call.Name, ref.AllowedTools) {
			continue
		}

		token, err := mintCredential(ctx, issuer, in.Session, in.AgentID, ref.ServerURL)
		if err != nil {
			return "", nil, nil, fmt.Errorf("tools: mint credential for %s: %w", ref.ServerURL, err)
		}

		cs, err := Connect(ctx, ref.ServerURL, token)
		if err != nil {
			return "", nil, nil, fmt.Errorf("tools: connect to %s: %w", ref.ServerURL, err)
		}

		byName, err := ListTools(ctx, cs)
		if err != nil {
			cs.Close()
			return "", nil, nil, fmt.Errorf("tools: list tools on %s: %w", ref.ServerURL, err)
		}

		if tool, ok := byName[in.Call.Name]; ok {
			return ref.ServerURL, cs, tool, nil
		}
		cs.Close()
	}
	return "", nil, nil, fmt.Errorf("tools: call %q: no configured server exposes this tool", in.Call.Name)
}

// DecodeArguments decodes a tool call's raw JSON arguments (llm.ToolCall.
// Arguments) into the map CallTool's Arguments parameter expects, treating
// an empty string as "no arguments" rather than a decode error -- a model
// may request a zero-argument tool call. Exported so SearchTools
// (activities.go) can decode a search_tools call's `query` argument with
// the identical empty-string tolerance, rather than re-implementing it.
func DecodeArguments(raw string) (map[string]any, error) {
	args := map[string]any{}
	if raw == "" {
		return args, nil
	}
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, nil
}

// resultContent flattens res's content blocks into Result.Content: M1's
// domain servers (audience_score_system/mcp) return text content, so
// joining every TextContent block's text (newline-separated) is enough for
// now -- non-text content blocks (image/audio/embedded-resource) are
// silently skipped rather than failing the whole call, since there is
// nothing in Result's string-shaped Content field to put them in yet.
func resultContent(res *mcp.CallToolResult) string {
	if res == nil {
		return ""
	}
	parts := make([]string, 0, len(res.Content))
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func shouldOffloadToolResult(mode session.ToolResultOffloadMode, bodyLen, thresholdBytes int) bool {
	switch mode {
	case session.ToolResultOffloadModeOff:
		return false
	case session.ToolResultOffloadModeAlways:
		return true
	default: // "", session.ToolResultOffloadModeThreshold
		return thresholdBytes > 0 && bodyLen > thresholdBytes
	}
}

func (d *Dispatcher) offloadToolResult(ctx context.Context, in DispatchInput, result Result) (Result, error) {
	body := []byte(result.Content)
	contentType := "text/plain; charset=utf-8"
	ext := ".txt"
	if json.Valid(body) {
		contentType = "application/json"
		ext = ".json"
	}
	coordinate := fmt.Sprintf("c%d", in.CallIndex)
	if in.SubcallSeq > 0 {
		coordinate = fmt.Sprintf("c%d_s%d", in.CallIndex, in.SubcallSeq)
	}
	virtualPath := fmt.Sprintf("/in/tool_results/t%d_%s_%s%s", in.Turn, coordinate, sanitizeVirtualPathSegment(in.Call.Name), ext)

	ref, err := d.Artifacts.PutArtifact(ctx, session.PutArtifactInput{
		SessionID:   in.Session.SessionID,
		VirtualPath: virtualPath,
		ContentType: contentType,
		Data:        body,
	})
	if err != nil {
		if errors.Is(err, session.ErrArtifactStoreNotConfigured) {
			return result, nil
		}
		return Result{}, err
	}

	artRef := ToolResultArtifactRef{
		ArtifactID:  ref.ID.String(),
		VirtualPath: ref.VirtualPath,
		SizeBytes:   ref.SizeBytes,
		ContentType: ref.ContentType,
	}
	preview := boundedPreview(result.Content, ToolResultPreviewBytes)
	result.Artifacts = []ToolResultArtifactRef{artRef}
	result.Content = formatOffloadedToolResultContent(preview, &artRef)
	return result, nil
}

// normalizeLegacyResultArtifact folds a legacy singular `artifact` field into
// the plural `artifacts` slice so callers see one uniform list.
func normalizeLegacyResultArtifact(r *Result) {
	if r.Artifact != nil && len(r.Artifacts) == 0 {
		r.Artifacts = []ToolResultArtifactRef{*r.Artifact}
	}
	r.Artifact = nil
}

func boundedPreview(content string, maxBytes int) string {
	if maxBytes <= 0 || len(content) <= maxBytes {
		return content
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(content[end]) {
		end--
	}
	return content[:end]
}

func formatOffloadedToolResultContent(preview string, ref *ToolResultArtifactRef) string {
	return fmt.Sprintf(
		"[tool result offloaded to artifact]\nartifact_id: %s\nvirtual_path: %s\nsize_bytes: %d\ncontent_type: %s\npreview:\n%s",
		ref.ArtifactID, ref.VirtualPath, ref.SizeBytes, ref.ContentType, preview,
	)
}

func sanitizeVirtualPathSegment(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "tool"
	}
	return b.String()
}
