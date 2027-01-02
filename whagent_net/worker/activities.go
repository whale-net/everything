package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/activity"

	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/monty"
	"github.com/whale-net/everything/libs/go/s3"
	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

// Activity name constants. SessionWorkflow (workflow.go) dispatches every
// activity by these string names, not by Go method value, so the workflow
// depends on this call-and-response shape rather than a concrete
// *Activities value -- the same convention
// tools/app_registry/worker/writeback.ActivityRenderEnvironmentState and
// audience_score_system/worker/sync.ActivityLoadChannelState document. main.go
// registers *Activities' methods under these same names.
const (
	ActivityResolveAgentDefinition = "ResolveAgentDefinition"
	ActivityBuildContext           = "BuildContext"
	ActivityCallModel              = "CallModel"
	ActivityCommitTurn             = "CommitTurn"
	ActivityUpdateSessionStatus    = "UpdateSessionStatus"
	// ActivitySumCost and ActivityCommitTerminalEvent are issue #2119's two
	// new activities -- FR7's cost-cap input (usage.go's UsageStore.SumCost,
	// the running committed total, never a mutable counter) and the
	// terminal transcript event a cap trip or failure commits before the
	// session's status write goes terminal (FR6/FR7/FR2). See this file's
	// SumCost/CommitTerminalEvent doc comments and caps.go/classify.go.
	ActivitySumCost             = "SumCost"
	ActivityCommitTerminalEvent = "CommitTerminalEvent"

	// ActivityListToolDefinitions and ActivityDispatchTool are issue
	// #2121's two new activities, filling in the tool-dispatch step
	// workflow.go's processTurn has left a no-op hook since #2114 (see
	// that file's package doc comment, "the follow-up tool-dispatch
	// task"): ActivityListToolDefinitions resolves what CallModel should
	// even offer the model this turn (FR8), and ActivityDispatchTool
	// routes one model-requested tool call to its target server (FR2/
	// FR8/FR10/FR11), via the already-implemented
	// whagent_net/worker/tools.Dispatcher (issue #2118). See those two
	// activities' doc comments below.
	ActivityListToolDefinitions = "ListToolDefinitions"
	ActivityDispatchTool        = "DispatchTool"

	// ActivityCommitToolLoopIteration is the inner tool-call loop's own
	// activity ("add the inner tool loop"): commits one non-final loop
	// iteration's assistant-message event (the response that requested more
	// tool calls) and resolves that iteration's own cost/token usage, so
	// processTurn (workflow.go) can count it toward the cost caps. Its usage
	// is already in the turn's turn_usage row (recorded on arrival), so only
	// an unrecorded one is added at ActivityCommitTurn. See that activity's
	// doc comment below.
	ActivityCommitToolLoopIteration = "CommitToolLoopIteration"

	// ActivityUnlockedTools is issue #2668's read-side activity for FR6's
	// sticky-unlocked tool set: derives a session's ordered,
	// de-duplicated list of every tool a search_tools call has ever
	// unlocked, by reading the tool_unlock events (context.go's
	// toolUnlockEventType/toolUnlockEventPayload) back out of the whole
	// transcript. See that activity's doc comment below.
	ActivityUnlockedTools = "UnlockedTools"

	// ActivitySearchTools is issue #2671's in-process answer to a
	// model-issued search_tools call (FR4, the write half of FR5):
	// processTurn (workflow.go) executes this instead of ActivityDispatchTool
	// whenever the requested call's name is tools.SearchToolsName and the
	// current turn's agent definition is search-mode, under the same
	// "session-workflow-tool-search-loading" change ID #2669 added. See
	// that activity's doc comment below.
	ActivitySearchTools = "SearchTools"
)

// Activities groups the per-turn activities SessionWorkflow drives
// (ARCHITECTURE.md "Session workflow") over shared dependencies. One
// Activities value per worker process (see main.go). Every method may
// perform I/O and must never be invoked directly from workflow code --
// only via workflow.ExecuteActivity (see workflow.go's package doc
// comment, "Determinism").
type Activities struct {
	// Store is the shared whagent_net/session package -- the same store
	// api imports directly (ARCHITECTURE.md "Service boundary vs. package
	// boundary": no RPC hop between api and worker).
	Store *session.Store
	// LLM is the OpenRouter client (issue #2112) CallModel calls.
	LLM *llm.Client
	// Prices is the per-model price table (WHAGENT_PRICE_TABLE_PATH,
	// ENV.md) CommitTurn uses to estimate cost when the provider omits it
	// (LB6/FR7). May be nil in a dev/test process that never exercises
	// that fallback -- resolveCost only dereferences it when the provider
	// omitted cost, see resolveCost's doc comment.
	Prices *llm.PriceTable
	// DefaultIdleTimeout is the platform idle timeout (WHAGENT_DEFAULT_IDLE_TIMEOUT,
	// ENV.md) ResolveIdleTimeout falls back to. Zero means session.DefaultIdleTimeout.
	DefaultIdleTimeout time.Duration
	// Dispatcher routes a turn's model-requested tool calls to their
	// target domain-owned MCP server (issue #2118, ARCHITECTURE.md
	// "Domain-owned MCP servers and the tool contract"). Constructed in
	// main.go from worker's own in-process *persona.Issuer (the same
	// signing-key configuration api reads, ENV.md "Persona claim
	// issuance") plus a.Store.Idempotency() -- see
	// whagent_net/worker/tools/dispatch.go's package doc comment for the
	// full contract. May be nil in a dev/test process that never
	// exercises DispatchTool, same as Prices above.
	Dispatcher *tools.Dispatcher
	// S3 is the cold-tier client RunArchiveBatch (archive.go) writes
	// through (WHAGENT_S3_BUCKET, ENV.md "S3 (cold tier)") -- may be nil
	// when unset, in which case main.go never registers ArchiveWorkflow/
	// the archive schedule at all (RunArchiveBatch never runs without it,
	// so a nil check there is only a defensive second guard).
	S3 *s3.Client
	// Monty is the optional in-worker subprocess pool used by RunPython
	// (run_python.go). Nil when WHAGENT_MONTY_BIN is unset.
	Monty *monty.Pool
	// ContextStore expands compact context references on demand inside
	// activities, backed by the shared session.CachingContextStore built in
	// main.go with session.LoadContextCacheConfigFromEnv bounds.
	ContextStore session.ContextStore
}

// ResolveAgentDefinitionResult is ResolveAgentDefinition's activity result:
// compact lookup IDs plus the bounded effective scalars turn control flow
// needs. The full session.AgentDefinition (SystemPrompt, ToolSet, etc.) is
// expanded inside activities by DefinitionID, never carried in workflow
// history.
type ResolveAgentDefinitionResult struct {
	DefinitionID uuid.UUID
	AgentID      string
	// Model is the effective model for this turn (FR5): the session's
	// ModelOverride when set, else the definition's Model or (when its
	// ModelDefinitionID is set instead) the referenced model_definition
	// row's Model.
	Model string
	// Provider is the OpenRouter provider-routing preferences that go with
	// Model, resolved from the definition's ModelDefinitionID's
	// model_definition row (converted from session.ProviderPreferences to
	// llm.ProviderPreferences -- see that type's doc comment for why the
	// two packages each carry their own copy of this shape). Nil when the
	// definition names a model directly, or when the session's
	// ModelOverride replaced the model_definition-resolved model --  a
	// caller-supplied override model has no routing preferences of its
	// own to inherit.
	Provider *llm.ProviderPreferences
	// Effective bounded settings read by turn control flow (caps, tool
	// loading/search modes, web search, run_python). SystemPrompt/ToolSet
	// are deliberately absent: activities load them by DefinitionID.
	MaxTurns              int
	MaxCostUSD            float64
	MaxToolIterations     int
	ToolLoadingMode       session.ToolLoadingMode
	ToolResultOffloadMode session.ToolResultOffloadMode
	WebSearch             bool
	WebSearchMaxSearches  int
	CodeExecution         bool
	// ResponseSettings is the pinned revision's optional response contract
	// defaults (nil when absent).
	ResponseSettings *whagentpb.ResponseSettings

	// legacySystemPrompt carries a pre-compaction result's SystemPrompt for
	// DefaultVersion replay input parity only; it is never marshaled.
	legacySystemPrompt *string
}

// UnmarshalJSON reads both the compact result shape and the legacy shape
// that embedded a full session.AgentDefinition under "Definition", so
// DefaultVersion histories replay with the same control-flow values.
func (r *ResolveAgentDefinitionResult) UnmarshalJSON(data []byte) error {
	type alias ResolveAgentDefinitionResult
	type aux struct {
		*alias
		Definition *legacyAgentDefinition `json:"Definition"`
	}
	a := aux{alias: (*alias)(r)}
	if err := json.Unmarshal(data, &a); err != nil {
		return err
	}
	if a.Definition != nil {
		l := a.Definition
		if r.DefinitionID == uuid.Nil {
			r.DefinitionID = l.ID
		}
		if r.AgentID == "" {
			r.AgentID = l.AgentID
		}
		if r.MaxTurns == 0 {
			r.MaxTurns = l.MaxTurns
		}
		if r.MaxCostUSD == 0 {
			r.MaxCostUSD = l.MaxCostUSD
		}
		if r.MaxToolIterations == 0 {
			r.MaxToolIterations = l.MaxToolIterations
		}
		if r.ToolLoadingMode == "" {
			r.ToolLoadingMode = l.ToolLoadingMode
		}
		if r.ToolResultOffloadMode == "" {
			r.ToolResultOffloadMode = l.ToolResultOffloadMode
		}
		if !r.WebSearch {
			r.WebSearch = l.WebSearch
		}
		if r.WebSearchMaxSearches == 0 {
			r.WebSearchMaxSearches = l.WebSearchMaxSearches
		}
		if !r.CodeExecution {
			r.CodeExecution = l.CodeExecution
		}
		r.legacySystemPrompt = l.SystemPrompt
	}
	return nil
}

// legacyAgentDefinition is the pre-compaction "Definition" payload subset.
type legacyAgentDefinition struct {
	ID                    uuid.UUID
	AgentID               string
	MaxTurns              int
	MaxCostUSD            float64
	MaxToolIterations     int
	ToolLoadingMode       session.ToolLoadingMode
	ToolResultOffloadMode session.ToolResultOffloadMode
	WebSearch             bool
	WebSearchMaxSearches  int
	CodeExecution         bool
	SystemPrompt          *string
}

// ResolveAgentDefinition is per-turn activity #1 (ARCHITECTURE.md "Session
// workflow"): resolves sessionID's CURRENT agent definition assignment
// fresh on every call. It is never cached in workflow state or history --
// sessions are long-lived and agent definitions drift, so the workflow
// re-executes this activity every turn rather than remembering a prior
// turn's result (the property Testing phase's "a definition changed
// between two turns is picked up on the second turn" case guards, and
// this task's red/green discipline: cache it once, watch that test go
// red, then revert).
func (a *Activities) ResolveAgentDefinition(ctx context.Context, sessionID uuid.UUID) (ResolveAgentDefinitionResult, error) {
	if a.Store == nil {
		return ResolveAgentDefinitionResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}

	assignment, err := a.Store.AgentDefinitions().CurrentAssignment(ctx, sessionID)
	if err != nil {
		return ResolveAgentDefinitionResult{}, fmt.Errorf("resolve agent definition: get current assignment: %w", err)
	}
	if assignment == nil {
		return ResolveAgentDefinitionResult{}, fmt.Errorf("resolve agent definition: session %s has no agent definition assignment", sessionID)
	}

	def, err := a.Store.AgentDefinitions().GetByID(ctx, assignment.AgentDefinitionID)
	if err != nil {
		return ResolveAgentDefinitionResult{}, fmt.Errorf("resolve agent definition: get definition: %w", err)
	}
	if def == nil {
		return ResolveAgentDefinitionResult{}, fmt.Errorf("resolve agent definition: %s definition %s not found", assignment.AgentID, assignment.AgentDefinitionID)
	}

	sess, err := a.Store.Sessions().GetByID(ctx, sessionID)
	if err != nil {
		return ResolveAgentDefinitionResult{}, fmt.Errorf("resolve agent definition: get session: %w", err)
	}
	if sess == nil {
		return ResolveAgentDefinitionResult{}, fmt.Errorf("resolve agent definition: session %s not found", sessionID)
	}

	model, provider, err := resolveModel(ctx, a.Store, *def)
	if err != nil {
		return ResolveAgentDefinitionResult{}, fmt.Errorf("resolve agent definition: %w", err)
	}
	if sess.ModelOverride != nil && *sess.ModelOverride != "" {
		model = *sess.ModelOverride
		provider = nil
	}

	effective := applyPinnedCaps(*def, sess.MaxTurnsOverride, sess.MaxCostUSDOverride)
	return ResolveAgentDefinitionResult{
		DefinitionID:          effective.ID,
		AgentID:               effective.AgentID,
		Model:                 model,
		Provider:              provider,
		MaxTurns:              effective.MaxTurns,
		MaxCostUSD:            effective.MaxCostUSD,
		MaxToolIterations:     effective.MaxToolIterations,
		ToolLoadingMode:       effective.ToolLoadingMode,
		ToolResultOffloadMode: effective.ToolResultOffloadMode,
		WebSearch:             effective.WebSearch,
		WebSearchMaxSearches:  effective.WebSearchMaxSearches,
		CodeExecution:         effective.CodeExecution,
		ResponseSettings:      effective.ResponseSettings,
	}, nil
}

// applyPinnedCaps returns a copy of def whose MaxTurns and MaxCostUSD are the
// session's pinned overrides (or the definition's value / platform default
// when unset). def itself is never mutated.
func applyPinnedCaps(def session.AgentDefinition, maxTurnsOverride *int32, maxCostOverride *float64) session.AgentDefinition {
	effective := def
	effective.MaxCostUSD = session.EffectiveMaxCostUSD(maxCostOverride, def)
	effective.MaxTurns = session.EffectiveMaxTurns(maxTurnsOverride, def)
	return effective
}

// resolveModel resolves def's effective model and OpenRouter
// provider-routing preferences (before any FR5 session ModelOverride is
// applied -- see ResolveAgentDefinition, the only caller): def.Model
// directly when set, or def.ModelDefinitionID's referenced model_definition
// row otherwise -- exactly one of the two is set, per AgentDefinition's
// doc comment.
func resolveModel(ctx context.Context, store *session.Store, def session.AgentDefinition) (string, *llm.ProviderPreferences, error) {
	if def.ModelDefinitionID == nil {
		if def.Model == nil {
			return "", nil, fmt.Errorf("agent definition %s (%s) has neither model nor model_definition_id set", def.AgentID, def.ID)
		}
		return *def.Model, nil, nil
	}

	modelDef, err := store.ModelDefinitions().GetByID(ctx, *def.ModelDefinitionID)
	if err != nil {
		return "", nil, fmt.Errorf("get model definition %s: %w", *def.ModelDefinitionID, err)
	}
	if modelDef == nil {
		return "", nil, fmt.Errorf("model definition %s not found (referenced by agent definition %s (%s))", *def.ModelDefinitionID, def.AgentID, def.ID)
	}
	return modelDef.Model, toLLMProviderPreferences(modelDef.Provider), nil
}

// toLLMProviderPreferences converts session.ProviderPreferences (a
// model_definition row's stored routing preferences) into
// llm.ProviderPreferences (the wire client's identical shape) -- the one
// call site that needs both packages, per each type's doc comment on why
// they are not the same Go type.
func toLLMProviderPreferences(p session.ProviderPreferences) *llm.ProviderPreferences {
	return &llm.ProviderPreferences{
		Only:              p.Only,
		Ignore:            p.Ignore,
		Order:             p.Order,
		Quantizations:     p.Quantizations,
		Sort:              p.Sort,
		AllowFallbacks:    p.AllowFallbacks,
		RequireParameters: p.RequireParameters,
		DataCollection:    p.DataCollection,
	}
}

// CallModelInput is CallModel's activity input. EventIDs is the ordered
// event-ID list BuildContext selected -- never transcript bodies
// (ARCHITECTURE.md "Activity payload discipline": activities pass event
// IDs, not transcript bodies, so Temporal history stays small). Model is
// carried explicitly (the session's resolved model -- agent definition
// default or FR5 per-session override, ResolveAgentDefinitionResult.Model)
// rather than re-derived from a Definition, since CallModelInput must stay
// small and self-contained the same way EventIDs does.
type CallModelInput struct {
	SessionID uuid.UUID
	Turn      int
	Model     string
	// ContextHeadID is the compact context reference for this turn's
	// context; expanded against ContextStore rather than carrying the full
	// event-ID list in workflow history.
	ContextHeadID uuid.UUID
	// ContextChainVersion gates compact context references (NFR1); zero and
	// negative are the pre-change EventIDs path.
	ContextChainVersion int
	// DefinitionID is the compact lookup identifier for the resolved agent
	// definition under ContextChainVersion >= 1.
	DefinitionID uuid.UUID
	// Provider is ResolveAgentDefinitionResult.Provider, forwarded
	// verbatim into llm.Request.Provider -- see that field's doc comment.
	Provider *llm.ProviderPreferences
	EventIDs []uuid.UUID
	// SystemPrompt is the legacy (pre-context-chain) forward of the resolved
	// definition's SystemPrompt. Under ContextChainVersion >= 1 it is nil and
	// CallModel loads the prompt by DefinitionID instead. Nil/empty means no
	// system message is prepended to the request.
	SystemPrompt *string
	// WebSearch is the agent definition's search setting; nil means off.
	WebSearch *llm.WebSearchOptions
	// ToolResultOffloadMode and CodeExecution drive metadata-only artifact
	// guidance rendered inside CallModel without crossing workflow history.
	ToolResultOffloadMode session.ToolResultOffloadMode
	CodeExecution         bool
	// ResponseContract, when non-nil, enforces a response contract for this
	// turn's answer candidates locally in the activity.
	ResponseContract *ResponseContract
	// ResponseMaxCostUSD is the turn's effective cost cap used while a
	// correction loop charges attempts against the original budget.
	ResponseMaxCostUSD float64
	// ResponsePriorCostUSD is the cost already incurred by earlier tool-loop
	// iterations of the SAME turn, so the correction cost-cap check charges
	// them against the original budget. This turn's rows are already in
	// turn_usage, so the check reads the sum without them and adds this.
	ResponsePriorCostUSD float64
}

func (in CallModelInput) searchLimit() int {
	if in.WebSearch != nil {
		return in.WebSearch.MaxSearches
	}
	return 0
}

// CallModelResult is CallModel's activity result.
type CallModelResult struct {
	Response llm.Response
	// ResponseOutcome is the sanitized terminal outcome of an enforced
	// turn's answer candidates. Rejected candidate content never appears in
	// it.
	ResponseOutcome *events.ResponseOutcome
	// Capped reports that the response contract's correction loop hit the
	// effective cost cap before generating another attempt.
	Capped  bool
	CapKind session.CapKind
	// UsageRecorded reports that this response's cost was already written to
	// model_call_usage on arrival, so the turn commits must not add it again.
	UsageRecorded bool
	// UnrecordedUsage is the priced remainder of a correction loop.
	UnrecordedUsage *session.TurnUsage
	// Failure carries an unusable response to the terminal commit without retrying the model call.
	Failure string
	// AcceptedCostAdjustment reconciles per-call charges with the accepted answer's aggregate price.
	AcceptedCostAdjustment llm.CostUSD
}

// CallModel is per-turn activity #3 (ARCHITECTURE.md "Session workflow"):
// re-reads in.EventIDs' rows from a.Store (never receives their bodies
// over the activity boundary itself -- see CallModelInput's doc comment),
// decodes them back into an llm.Request via eventsToMessages (context.go),
// prepending in.SystemPrompt as a RoleSystem message via withSystemPrompt
// (context.go) when the agent definition has one set, and re-reads in.Turn's
// tool list the same way -- ReadTurnToolDefs,
// keyed on (in.SessionID, in.Turn), the row ActivityListToolDefinitions
// persisted earlier this turn (see that activity's ListToolDefinitionsResult
// doc comment for why: this used to be a CallModelInput.Tools field
// forwarded verbatim on every call, duplicating the full tool catalog into
// workflow history on every tool-loop iteration). No row (an agent
// definition with no tool_set, or a session that predates
// ActivityListToolDefinitions entirely) means no tools are attached to the
// request -- the same no-tools-attached behavior this activity has always
// had for that case, not an error. A model response that requests tool
// calls is still recorded verbatim by CommitTurn regardless of whether they
// were ever dispatched -- see ActivityDispatchTool's doc comment for the
// dispatch step itself.
func (a *Activities) CallModel(ctx context.Context, in CallModelInput) (CallModelResult, error) {
	if activity.IsActivity(ctx) {
		// Heartbeats deliver Stop to the provider request even while it is blocked.
		hbCtx, stopHeartbeat := context.WithCancel(ctx)
		defer stopHeartbeat()
		go func() {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-hbCtx.Done():
					return
				case <-ticker.C:
					activity.RecordHeartbeat(hbCtx)
				}
			}
		}()
	}
	if a.Store == nil {
		return CallModelResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}
	if a.LLM == nil {
		return CallModelResult{}, fmt.Errorf("worker: Activities.LLM is nil")
	}

	eventIDs := in.EventIDs
	systemPrompt := in.SystemPrompt
	var artifactRecordIDs []uuid.UUID
	guidanceDef := session.AgentDefinition{
		ToolResultOffloadMode: in.ToolResultOffloadMode,
		CodeExecution:         in.CodeExecution,
	}
	if in.ContextChainVersion >= 1 {
		payload, refIDs, err := resolveTurnContextHeadRecord(ctx, a.ContextStore, in.SessionID, in.ContextHeadID)
		if err != nil {
			return CallModelResult{}, fmt.Errorf("call model: %w", err)
		}
		eventIDs = payload.EventIDs
		artifactRecordIDs = refIDs
		if in.DefinitionID != uuid.Nil {
			def, err := a.Store.AgentDefinitions().GetByID(ctx, in.DefinitionID)
			if err != nil {
				return CallModelResult{}, fmt.Errorf("call model: resolve definition %s: %w", in.DefinitionID, err)
			}
			if def == nil {
				return CallModelResult{}, fmt.Errorf("call model: definition %s not found", in.DefinitionID)
			}
			systemPrompt = def.SystemPrompt
			guidanceDef = *def
		}
	}

	evs, err := a.Store.Transcript().ReadByIDs(ctx, in.SessionID, eventIDs)
	if err != nil {
		return CallModelResult{}, fmt.Errorf("call model: read context events: %w", err)
	}

	messages, err := eventsToMessages(evs)
	if err != nil {
		return CallModelResult{}, fmt.Errorf("call model: decode context events: %w", err)
	}
	// Read inside the activity (not via workflow input) so the text stays
	// out of Temporal history; only presence/bytes are logged.
	pinned, err := a.Store.Sessions().GetPinnedContext(ctx, in.SessionID)
	if err != nil {
		return CallModelResult{}, fmt.Errorf("call model: %w", err)
	}
	if pinned != nil && *pinned != "" {
		logging.Get("worker").DebugContext(ctx, "call model with pinned context",
			"session_id", in.SessionID, "turn", in.Turn, "pinned_context_present", true, "pinned_context_bytes", len(*pinned))
	}
	messages = withSessionContext(messages, systemPrompt, pinned)
	if in.ContextChainVersion >= 1 {
		messages = withArtifactGuidance(messages, buildStaticArtifactGuidance(guidanceDef))
		artifactRefs, err := resolveArtifactReferenceRecords(ctx, a.ContextStore, in.SessionID, artifactRecordIDs)
		if err != nil {
			return CallModelResult{}, fmt.Errorf("call model: %w", err)
		}
		messages = withArtifactReferenceEntries(messages, artifactRefs)
	} else {
		artifactRefs, err := a.Store.Artifacts().ListSessionArtifacts(ctx, in.SessionID)
		if err != nil {
			return CallModelResult{}, fmt.Errorf("call model: list session artifacts: %w", err)
		}
		guidance := buildArtifactGuidance(session.AgentDefinition{
			ToolResultOffloadMode: in.ToolResultOffloadMode,
			CodeExecution:         in.CodeExecution,
		}, artifactRefs)
		messages = withArtifactGuidance(messages, guidance)
	}

	toolDefs, err := readTurnToolDefs(ctx, a.Store, in.SessionID, in.Turn)
	if err != nil {
		return CallModelResult{}, fmt.Errorf("call model: %w", err)
	}

	responseMode := llm.ResponseModeDefault
	if in.ResponseContract != nil {
		messages = withResponseContractInstruction(messages, in.ResponseContract)
		responseMode = llm.ResponseModeBuffered
	}

	resp, err := a.LLM.Complete(ctx, llm.Request{SessionID: in.SessionID.String(), Model: in.Model, Messages: messages, Tools: toolDefs, Provider: in.Provider, WebSearch: in.WebSearch, ResponseMode: responseMode})
	if err != nil {
		// A charged but unusable response still needs a terminal usage commit if recording failed.
		if hasReportedUsage(resp.Usage) && !a.recordArrivedUsage(ctx, in, resp.Usage, in.searchLimit()) {
			return CallModelResult{
				Response: llm.Response{Usage: resp.Usage},
				Failure:  "call model: unusable provider response",
			}, nil
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return CallModelResult{}, ctxErr
		}
		return CallModelResult{}, fmt.Errorf("call model: %w", err)
	}

	if in.ResponseContract != nil && len(resp.ToolCalls) == 0 {
		// The correction loop records every attempt, this one included.
		return a.enforceResponseContract(ctx, in, messages, resp)
	}

	return CallModelResult{Response: resp, UsageRecorded: a.recordArrivedUsage(ctx, in, resp.Usage, in.searchLimit())}, nil
}

// CommitTurnInput is CommitTurn's activity input.
type CommitTurnInput struct {
	SessionID uuid.UUID
	Turn      int
	// ContextHeadID is the compact context reference for the final context
	// this turn saw; expanded against ContextStore rather than carrying the
	// full event-ID list in workflow history.
	ContextHeadID uuid.UUID
	// ContextChainVersion gates compact context references (NFR1); zero and
	// negative are the pre-change EventIDs path.
	ContextChainVersion int
	// Model is the same effective model CallModel used
	// (ResolveAgentDefinitionResult.Model) -- recorded on the turn_usage
	// row and used to look up a price-table estimate when the provider
	// omits cost (resolveCost).
	Model string
	// EventIDs is BuildContext's selected list, carried through so a real
	// implementation can correlate the turn's context with what actually
	// got committed if it ever needs to (informational only -- CommitTurn
	// does not re-read these rows). For a turn that looped ("add the inner
	// tool loop"), this is the LAST BuildContext call's list -- the context
	// the turn's final response actually saw -- not the turn's original one.
	EventIDs []uuid.UUID
	Response llm.Response
	// WebSearchMaxSearches is the search limit Response was requested with;
	// 0 when search was off (resolveCost).
	WebSearchMaxSearches int
	// UsageRecorded reports that Response's cost is already in turn_usage
	// (recorded on arrival by CallModel), so this commit adds none of it.
	UsageRecorded          bool
	UnrecordedUsage        *session.TurnUsage
	AcceptedCostAdjustment llm.CostUSD

	// PriorPromptTokens/PriorCompletionTokens/PriorCostUSD/
	// PriorCostEstimated aggregate every earlier loop iteration's usage
	// within this same turn that was NOT recorded on arrival (processTurn
	// keeps those apart from the cap tally). They are added into this
	// turn's turn_usage row below, so nothing counts twice. Zero value for
	// a turn that never loops, or whose loop responses were all recorded.
	PriorPromptTokens     int64
	PriorCompletionTokens int64
	PriorCostUSD          float64
	PriorCostEstimated    bool
	// Search counts of the earlier iterations, folded in like the above.
	PriorWebSearchRequests        int64
	PriorWebSearchCountIncomplete bool
	// ResponseOutcome, when non-nil, commits this turn through the response
	// contract event instead of the ordinary assistant message payload.
	ResponseOutcome *events.ResponseOutcome
}

// CommitTurnResult is processTurn's (workflow.go) per-turn result --
// historically exactly whatever the CommitTurn activity returned, and
// still is on the ordinary (no cap trip, no failure) path. Capped/CapKind/
// Failed/ErrorCategory/ErrorDetail (issue #2119) are folded in by
// processTurn's cappedTurn/failTurn helpers (workflow.go), never set by
// the CommitTurn activity itself -- checkCaps/classifyError are pure,
// I/O-free workflow code, not activities, so there is no second activity
// result type to define; a real CommitTurn invocation that neither caps
// nor fails always returns these five fields at their zero value.
type CommitTurnResult struct {
	// Done reports whether the agent finished the whole session (session
	// -> `done`) as opposed to waiting for the next turn (session ->
	// `awaiting_input`, ARCHITECTURE.md "Session workflow" step 6).
	// Terminal classification -- deciding when the agent itself has
	// finished the task, as opposed to merely finishing one turn -- is a
	// follow-up task per the issue body ("Tool dispatch, cap enforcement,
	// and terminal classification land in follow-up tasks"), so this is
	// always false in this task: every turn ends in `awaiting_input`,
	// waiting for the next signalled turn, until a future task teaches
	// CommitTurn to recognize a real finish signal.
	Done bool

	// DoneReason is events.StatusChangeReasonSingleTurn when Done ends a
	// single-turn session; empty otherwise.
	DoneReason string

	// Capped and CapKind report a tripped turn or cost cap (FR6/FR7):
	// SessionWorkflow's loop (workflow.go) writes session.StatusCapped
	// with CapKind in the terminal reason when Capped is true. CapKind is
	// only meaningful when Capped is true.
	Capped  bool
	CapKind session.CapKind

	// Failed, ErrorCategory, and ErrorDetail report a session-ending
	// failure (FR2/FR3): SessionWorkflow's loop writes
	// session.StatusFailed with ErrorCategory/ErrorDetail in the terminal
	// reason when Failed is true -- the exact same (category, detail)
	// pair failTurn (workflow.go) already committed to the failure
	// transcript event via classifyError, never independently
	// recomputed. ErrorCategory/ErrorDetail are only meaningful when
	// Failed is true.
	Failed        bool
	ErrorCategory session.ErrorCategory
	ErrorDetail   string
}

// CommitTurn is per-turn activity #5 (ARCHITECTURE.md "Session workflow"):
// commits the turn's model-response event and usage record together via
// a.Store.CommitTurn (session/turn_commit.go) -- one atomic, retry-safe
// operation (Testing phase: "a turn whose commit activity fails once and
// is retried commits exactly one set of events"). Session status
// transitions (awaiting_input/done) are written by the workflow itself
// (workflow.go's updateSessionStatus) after this activity returns, not
// here -- keeping this activity scoped to exactly ARCHITECTURE.md's step
// 5 ("commit turn events... publish... commit usage record") makes its
// own retry-safety story self-contained, independent of the session
// status write's.
func (a *Activities) CommitTurn(ctx context.Context, in CommitTurnInput) (CommitTurnResult, error) {
	if a.Store == nil {
		return CommitTurnResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}

	own, err := responseTurnUsage(a.Prices, in.Response.Usage, in.Model, in.WebSearchMaxSearches, in.UsageRecorded, in.UnrecordedUsage)
	if err != nil {
		return CommitTurnResult{}, fmt.Errorf("commit turn: resolve cost: %w", err)
	}

	var payload json.RawMessage
	if in.ResponseOutcome == nil {
		payload, err = marshalMessagePayload(in.Response.Message)
		if err != nil {
			return CommitTurnResult{}, fmt.Errorf("commit turn: marshal model response: %w", err)
		}
	}

	// Fold in every earlier loop iteration's usage (CommitTurnInput's doc
	// comment): a turn that never looped has all four Prior* fields at
	// their zero value, so this is exactly this call's own cost/tokens,
	// unchanged from before "add the inner tool loop".
	_, err = a.Store.CommitTurn(ctx, session.CommitTurnParams{
		SessionID:       in.SessionID,
		Turn:            in.Turn,
		EventType:       events.EventTypeAssistantMessage,
		Payload:         payload,
		ResponseOutcome: in.ResponseOutcome,
		Usage: session.TurnUsage{
			Model:            in.Model,
			PromptTokens:     own.PromptTokens + in.PriorPromptTokens,
			CompletionTokens: own.CompletionTokens + in.PriorCompletionTokens,
			CostUSD:          own.CostUSD + in.PriorCostUSD + in.AcceptedCostAdjustment.Float64(),
			CostEstimated:    own.CostEstimated || in.PriorCostEstimated,
			GenerationID:     own.GenerationID,

			WebSearchRequests:        own.WebSearchRequests + in.PriorWebSearchRequests,
			WebSearchCountIncomplete: own.WebSearchCountIncomplete || in.PriorWebSearchCountIncomplete,
		},
	})
	if err != nil {
		return CommitTurnResult{}, fmt.Errorf("commit turn: %w", err)
	}

	return CommitTurnResult{Done: false}, nil
}

// CommitToolLoopIterationInput is CommitToolLoopIteration's activity input.
type CommitToolLoopIterationInput struct {
	SessionID uuid.UUID
	Turn      int
	// Iteration is this non-final loop iteration's 0-based index within the
	// turn (workflow.go's processTurn) -- assistantMessageEventType's input
	// (context.go).
	Iteration int
	// Model is the same effective model CallModel used, same role as
	// CommitTurnInput.Model.
	Model string
	// Response is this iteration's model response -- always carries
	// ToolCalls (processTurn only reaches this activity when the model
	// requested more tool calls; a response with none is this turn's FINAL
	// iteration, committed via ActivityCommitTurn instead, never this one).
	Response llm.Response
	// WebSearchMaxSearches is as on CommitTurnInput.
	WebSearchMaxSearches int
}

// CommitToolLoopIterationResult is CommitToolLoopIteration's activity
// result: this iteration's own usage, for processTurn to accumulate for the
// cost caps. processTurn also adds it to CommitTurnInput's Prior* fields when
// the iteration's response was not recorded on arrival.
type CommitToolLoopIterationResult struct {
	PromptTokens     int64
	CompletionTokens int64
	CostUSD          float64
	CostEstimated    bool

	WebSearchRequests        int64
	WebSearchCountIncomplete bool
}

// CommitToolLoopIteration is the inner tool-call loop's per-iteration
// commit step ("add the inner tool loop", ActivityCommitToolLoopIteration's
// doc comment): appends in.Response's message as a transcript event under
// assistantMessageEventType(in.Iteration) -- context.go's doc comment on
// why this never collides with the turn's final EventTypeAssistantMessage
// event -- via AppendIfAbsent, the same retry-safe path CommitTerminalEvent
// and DispatchTool's own two events already use, then resolves this
// iteration's own cost via the same resolveCost CommitTurn uses. Unlike
// CommitTurn, this never writes a turn_usage row itself. The iteration's
// cost was recorded on arrival by CallModel (model_call_usage, folded into
// the turn's turn_usage row there), so this result is the full usage for
// processTurn's cap tally; only an unrecorded iteration's usage is added at
// commit (CommitTurnInput's Prior* fields). A per-iteration turn_usage row
// here would double the turn's `turns_used` count in usage.go's
// UsageSummary/GetSessionUsage, which counts turn_usage rows, not model calls.
func (a *Activities) CommitToolLoopIteration(ctx context.Context, in CommitToolLoopIterationInput) (CommitToolLoopIterationResult, error) {
	if a.Store == nil {
		return CommitToolLoopIterationResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}

	payload, err := marshalMessagePayload(in.Response.Message)
	if err != nil {
		return CommitToolLoopIterationResult{}, fmt.Errorf("commit tool loop iteration: marshal model response: %w", err)
	}
	if _, err := a.Store.Transcript().AppendIfAbsent(ctx, in.SessionID, in.Turn, assistantMessageEventType(in.Iteration), payload); err != nil {
		return CommitToolLoopIterationResult{}, fmt.Errorf("commit tool loop iteration: commit message event: %w", err)
	}

	cost, estimated, err := resolveCost(a.Prices, in.Response.Usage, in.Model, in.WebSearchMaxSearches)
	if err != nil {
		return CommitToolLoopIterationResult{}, fmt.Errorf("commit tool loop iteration: resolve cost: %w", err)
	}

	searches, searchesIncomplete := webSearchCount(in.Response.Usage, in.WebSearchMaxSearches)
	return CommitToolLoopIterationResult{
		WebSearchRequests:        searches,
		WebSearchCountIncomplete: searchesIncomplete,

		PromptTokens:     in.Response.Usage.PromptTokens,
		CompletionTokens: in.Response.Usage.CompletionTokens,
		CostUSD:          cost.Float64(),
		CostEstimated:    estimated,
	}, nil
}

// webSearchCount is one received response's reported search count; incomplete
// when the call could search (searchLimit > 0) but reported none either way.
func webSearchCount(usage llm.UsageReport, searchLimit int) (count int64, incomplete bool) {
	if usage.WebSearchRequests != nil {
		return *usage.WebSearchRequests, false
	}
	return 0, searchLimit > 0
}

// resolveCost is CommitTurn's (and, per model call, CommitToolLoopIteration's)
// cost-resolution step (FR7/LB6): the
// provider-reported cost when usage supplies one, otherwise an estimate
// from prices (FR7's fail-open guard against a silent zero/free cost when
// neither is available). Safe to call with a nil prices whenever
// usage.ProviderCostUSD is non-nil -- llm.PriceTable.ResolveCost returns
// before ever dereferencing its receiver in that case -- but a nil prices
// with no provider cost is reported as an explicit error here rather than
// panicking inside ResolveCost's *PriceTable.Lookup.
func resolveCost(prices *llm.PriceTable, usage llm.UsageReport, model string, searchLimit int) (llm.CostUSD, bool, error) {
	if usage.ProviderCostUSD == nil && prices == nil {
		return 0, false, fmt.Errorf("provider omitted cost and no price table is configured for model %q", model)
	}
	return prices.ResolveCost(usage, model, searchLimit)
}

// modelCallUsageWriteAttempts bounds recordArrivedUsage's retries; each retry
// waits one step longer than the last.
const (
	modelCallUsageWriteAttempts = 3
	modelCallUsageWriteTimeout  = 2 * time.Second
)

// recordArrivedUsage writes one model response's cost to model_call_usage as
// soon as the response arrives, so a turn that later fails, is stopped or
// trips a limit keeps the cost of every response it received. It reports
// whether the write landed; false leaves the cost for the turn's commit to
// add. The write runs on a context that survives cancellation: a response
// that arrives after Stop is still a charge. A failed write is logged, not
// returned, since failing the activity would buy the model call again.
func (a *Activities) recordArrivedUsage(ctx context.Context, in CallModelInput, usage llm.UsageReport, searchLimit int) bool {
	log := logging.Get("worker")
	if a.Store == nil {
		log.ErrorContext(ctx, "model call usage not recorded: store is nil", "session_id", in.SessionID, "turn", in.Turn)
		return false
	}
	cost, estimated, err := resolveCost(a.Prices, usage, in.Model, searchLimit)
	if err != nil {
		log.ErrorContext(ctx, "model call usage not recorded: resolve cost", "session_id", in.SessionID, "turn", in.Turn, "error", err)
		return false
	}
	callID, err := uuid.NewV7()
	if err != nil {
		log.ErrorContext(ctx, "model call usage not recorded: mint call id", "session_id", in.SessionID, "turn", in.Turn, "error", err)
		return false
	}
	searches, searchesIncomplete := webSearchCount(usage, searchLimit)
	var generationID *string
	if usage.GenerationID != "" {
		genID := usage.GenerationID
		generationID = &genID
	}
	call := session.ModelCallUsage{
		CallID:                   callID,
		SessionID:                in.SessionID,
		Turn:                     in.Turn,
		Model:                    in.Model,
		PromptTokens:             usage.PromptTokens,
		CompletionTokens:         usage.CompletionTokens,
		CostUSD:                  cost.Float64(),
		CostEstimated:            estimated,
		GenerationID:             generationID,
		WebSearchRequests:        searches,
		WebSearchCountIncomplete: searchesIncomplete,
	}

	writeCtx := context.WithoutCancel(ctx)
	var attempt int
	for attempt = 1; ; attempt++ {
		attemptCtx, cancel := context.WithTimeout(writeCtx, modelCallUsageWriteTimeout)
		err = a.Store.Usage().RecordModelCall(attemptCtx, call)
		cancel()
		if err == nil {
			return true
		}
		if attempt >= modelCallUsageWriteAttempts {
			break
		}
		time.Sleep(time.Duration(attempt) * 100 * time.Millisecond)
	}
	log.ErrorContext(ctx, "model call usage not recorded", "session_id", in.SessionID, "turn", in.Turn, "attempts", attempt, "error", err)
	return false
}

// hasReportedUsage reports whether a response carries any usage the provider
// reported, so a failed call that still charged is recorded.
func hasReportedUsage(usage llm.UsageReport) bool {
	return usage.PromptTokens > 0 || usage.CompletionTokens > 0 || usage.ProviderCostUSD != nil || usage.WebSearchRequests != nil || usage.GenerationID != ""
}

// responseTurnUsage returns only usage not already recorded on arrival.
// Correction loops can supply their pre-priced unrecorded remainder.
func responseTurnUsage(prices *llm.PriceTable, usage llm.UsageReport, model string, searchLimit int, recorded bool, remainder *session.TurnUsage) (session.TurnUsage, error) {
	if remainder != nil {
		return *remainder, nil
	}
	out := session.TurnUsage{Model: model}
	if usage.GenerationID != "" {
		genID := usage.GenerationID
		out.GenerationID = &genID
	}
	if recorded {
		return out, nil
	}
	cost, estimated, err := resolveCost(prices, usage, model, searchLimit)
	if err != nil {
		return session.TurnUsage{}, err
	}
	searches, searchesIncomplete := webSearchCount(usage, searchLimit)
	out.PromptTokens = usage.PromptTokens
	out.CompletionTokens = usage.CompletionTokens
	out.CostUSD = cost.Float64()
	out.CostEstimated = estimated
	out.WebSearchRequests = searches
	out.WebSearchCountIncomplete = searchesIncomplete
	return out, nil
}

// UpdateSessionStatusInput is UpdateSessionStatus's activity input.
type UpdateSessionStatusInput struct {
	SessionID uuid.UUID
	Status    session.Status
	// Terminal carries cap_kind/error_category/error_detail for a capped
	// or failed transition (session.TerminalReason) -- nil for every
	// non-terminal transition (running/awaiting_input) and for done/
	// stopped, populated by workflow.go's updateSessionStatus only for
	// the capped/failed calls (issue #2119).
	Terminal *session.TerminalReason
}

// UpdateSessionStatusResult is UpdateSessionStatus's activity result --
// empty; the workflow only needs to know the call succeeded.
type UpdateSessionStatusResult struct{}

// UpdateSessionStatus is SessionWorkflow's session-status write path (step
// 6, ARCHITECTURE.md "Session workflow"): a thin wrapper over
// a.Store.Sessions().UpdateStatus's compare-and-swap. A session already at
// a terminal status (session.ErrTerminalStatus) is not surfaced as an
// activity failure -- the compare-and-swap already refused to overwrite
// whichever terminal status is already recorded (e.g. a concurrent
// StopSession call landed first), and that outcome is correct, not an
// error this activity should fail the workflow over.
func (a *Activities) UpdateSessionStatus(ctx context.Context, in UpdateSessionStatusInput) (UpdateSessionStatusResult, error) {
	if a.Store == nil {
		return UpdateSessionStatusResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}

	err := a.Store.Sessions().UpdateStatus(ctx, in.SessionID, in.Status, in.Terminal)
	if err != nil {
		if errors.Is(err, session.ErrTerminalStatus) {
			return UpdateSessionStatusResult{}, nil
		}
		return UpdateSessionStatusResult{}, fmt.Errorf("update session status: %w", err)
	}
	return UpdateSessionStatusResult{}, nil
}

// SumCostInput is SumCost's activity input.
type SumCostInput struct {
	SessionID uuid.UUID
	// ExcludeTurn, when positive, leaves that turn's own turn_usage row out
	// of the sum: its in-flight responses are already there (RecordModelCall),
	// and the caller adds its own tally instead.
	ExcludeTurn int
}

// SumCostResult is SumCost's activity result.
type SumCostResult struct {
	// CostUSD is a.Store.Usage().SumCost's committed running total (LB6,
	// FR7) -- includes every turn_usage row for the session, estimated or
	// provider-reported alike (usage.go's TurnUsage.CostEstimated doc
	// comment: "unknown cost is never treated as free").
	CostUSD float64
}

// SumCost is FR7's cost-cap input activity: a fresh read of
// a.Store.Usage().SumCost on every call, never a value cached in workflow
// state (caps.go's package doc comment: "never a separately-mutated
// counter"). SessionWorkflow's evaluateCaps (workflow.go) calls this both
// before and after each turn, then evaluates the result via caps.go's
// checkCaps.
func (a *Activities) SumCost(ctx context.Context, in SumCostInput) (SumCostResult, error) {
	if a.Store == nil {
		return SumCostResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}
	var (
		total float64
		err   error
	)
	if in.ExcludeTurn > 0 {
		total, err = a.Store.Usage().SumCostExcludingTurn(ctx, in.SessionID, in.ExcludeTurn)
	} else {
		total, err = a.Store.Usage().SumCost(ctx, in.SessionID)
	}
	if err != nil {
		return SumCostResult{}, fmt.Errorf("sum cost: %w", err)
	}
	return SumCostResult{CostUSD: total}, nil
}

// CommitTerminalEventInput is CommitTerminalEvent's activity input.
// EventType must be events.EventTypeCapped, events.EventTypeFailure, or
// one of the four events.StatusChangeEventType(...)-derived types
// (running/awaiting_input/done/stopped) (events.go) -- this activity is
// the one commit path every one of those events shares, mirroring how
// CommitTurn is the one commit path every per-turn model-response event
// shares.
type CommitTerminalEventInput struct {
	SessionID uuid.UUID
	Turn      int
	EventType string
	Payload   json.RawMessage
	// Usage, when non-nil, records the turn's usage atomically with this
	// terminal event when a charged response could not be recorded on arrival.
	Usage *TerminalTurnUsage
	// Cause is the turn-end record's cause label (turn_end_record.go). Set
	// by failTurn and cappedTurn; the activity logs it after the commit.
	Cause events.RecordCause
}

// TerminalTurnUsage is the usage metadata CommitTerminalEvent folds into a
// turn_usage row alongside a terminal event.
type TerminalTurnUsage struct {
	Model                string
	Usage                llm.UsageReport
	WebSearchMaxSearches int
	// UsageRecorded reports that Usage's cost is already in turn_usage
	// (recorded on arrival), so only the Prior* amounts are added here.
	UsageRecorded   bool
	UnrecordedUsage *session.TurnUsage

	PriorPromptTokens             int64
	PriorCompletionTokens         int64
	PriorCostUSD                  float64
	PriorCostEstimated            bool
	PriorWebSearchRequests        int64
	PriorWebSearchCountIncomplete bool
}

// CommitTerminalEventResult is CommitTerminalEvent's activity result --
// empty; the workflow only needs to know the commit succeeded before it
// writes the session's terminal status.
type CommitTerminalEventResult struct{}

// CommitTerminalEvent commits the terminal transcript event a cap trip
// (FR6/FR7) or a session failure (FR2) writes before the session's status
// write goes terminal (issue body: "Tripping either cap writes its own
// transcript event before the session goes terminal... It is committed
// and published like any other event"). SessionWorkflow calls this before
// updateSessionStatus's terminal write, never after -- a consumer reading
// the transcript must be able to see why a session ended by the time
// GetSession reports it as ended.
//
// Goes through a.Store.Transcript().AppendIfAbsent, not Append: the same
// retry-safe, publish-after-commit path (NFR2) every other transcript
// event already uses, so a re-invoked activity (Temporal's at-least-once
// execution) commits the terminal event exactly once (keyed on
// (SessionID, Turn, EventType), same as CommitTurn's own event) rather
// than duplicating it. When Usage is set, the event and turn_usage row are
// committed together atomically through Store.CommitTurn under the same
// idempotency key.
func (a *Activities) CommitTerminalEvent(ctx context.Context, in CommitTerminalEventInput) (CommitTerminalEventResult, error) {
	if a.Store == nil {
		return CommitTerminalEventResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}
	if in.Usage != nil {
		own, err := responseTurnUsage(a.Prices, in.Usage.Usage, in.Usage.Model, in.Usage.WebSearchMaxSearches, in.Usage.UsageRecorded, in.Usage.UnrecordedUsage)
		if err != nil {
			return CommitTerminalEventResult{}, fmt.Errorf("commit terminal event: resolve turn cost: %w", err)
		}
		_, err = a.Store.CommitTurn(ctx, session.CommitTurnParams{
			SessionID: in.SessionID,
			Turn:      in.Turn,
			EventType: in.EventType,
			Payload:   in.Payload,
			Usage: session.TurnUsage{
				Model:                    in.Usage.Model,
				PromptTokens:             own.PromptTokens + in.Usage.PriorPromptTokens,
				CompletionTokens:         own.CompletionTokens + in.Usage.PriorCompletionTokens,
				CostUSD:                  own.CostUSD + in.Usage.PriorCostUSD,
				CostEstimated:            own.CostEstimated || in.Usage.PriorCostEstimated,
				GenerationID:             own.GenerationID,
				WebSearchRequests:        own.WebSearchRequests + in.Usage.PriorWebSearchRequests,
				WebSearchCountIncomplete: own.WebSearchCountIncomplete || in.Usage.PriorWebSearchCountIncomplete,
			},
		})
		if err != nil {
			return CommitTerminalEventResult{}, fmt.Errorf("commit terminal event: %w", err)
		}
		a.recordTurnEnd(ctx, in)
		return CommitTerminalEventResult{}, nil
	}
	if _, err := a.Store.Transcript().AppendIfAbsent(ctx, in.SessionID, in.Turn, in.EventType, in.Payload); err != nil {
		return CommitTerminalEventResult{}, fmt.Errorf("commit terminal event: %w", err)
	}
	a.recordTurnEnd(ctx, in)
	return CommitTerminalEventResult{}, nil
}

// ListToolDefinitionsInput is ListToolDefinitions' activity input.
type ListToolDefinitionsInput struct {
	SessionID uuid.UUID
	// Turn is the current turn number -- the key (with SessionID) this
	// activity persists its resolved tool list under in `turn_tool_defs`
	// (see ListToolDefinitionsResult's doc comment).
	Turn int
	// AgentID is the current turn's agent definition ID, passed through
	// like DispatchToolInput.AgentID below (persona.Issuer.Issue's doc
	// comment: a session's assignment can drift, SCD2, so this is always
	// supplied explicitly rather than re-derived from the session row).
	AgentID string
	// DefinitionID is the compact lookup identifier for the resolved agent
	// definition; ListToolDefinitions loads its ToolSet inside the activity
	// instead of receiving it across workflow history.
	DefinitionID uuid.UUID
	// Mode is the current agent definition's ToolLoadingMode
	// (ResolveAgentDefinitionResult.ToolLoadingMode). The zero
	// value behaves as session.ToolLoadingModeBulk (FR2) -- workflow.go's
	// pre-M4 callers (a run replaying from before the
	// "session-workflow-tool-search-loading" change ID) leave this unset.
	Mode session.ToolLoadingMode
	// Unlocked is FR6's sticky-unlocked tool-name set for this session, in
	// unlock order (UnlockedToolsResult.ToolNames, activities.go below) --
	// only consulted when Mode == session.ToolLoadingModeSearch. A bulk
	// session's workflow caller never populates this (workflow.go never
	// even executes ActivityUnlockedTools for one), so it stays nil there.
	Unlocked []string
	// CodeExecution includes the built-in run_python tool definition when true (LB5).
	CodeExecution bool
}

// ListToolDefinitionsResult is ListToolDefinitions' activity result. It
// deliberately carries no tool data itself -- earlier, it returned the full
// []llm.ToolDefinition list verbatim here, which processTurn then forwarded
// into CallModelInput.Tools (and, since M4's search-mode budget, also
// BuildContextInput.Tools) on every model/context call a turn's tool loop
// made, duplicating the full tool catalog (JSON schemas included) into
// Temporal workflow history up to several times per turn. This activity
// instead persists that list to a `turn_tool_defs` row
// (session.TranscriptStore.SaveTurnToolDefs, keyed on (in.SessionID,
// in.Turn), the same shape as `turn_context`) and returns nothing; CallModel
// and BuildContext each re-read it via ReadTurnToolDefs using the
// SessionID/Turn they already carry -- an activity-internal read, invisible
// to workflow history (ARCHITECTURE.md "Activity payload discipline").
type ListToolDefinitionsResult struct{}

// ListToolDefinitions is per-turn activity #2.5 (ARCHITECTURE.md "Session
// workflow" step 3, immediately ahead of CallModel): resolves FR8's
// "which tools may this turn's model call" by connecting to every server
// in the definition's ToolSet (loaded by DefinitionID) and listing its
// exposed tools, mirroring
// whagent_net/worker/tools/dispatch.go's resolveTarget -- a fresh
// credential minted per server (FR10), never reused across servers, and
// narrowed to a non-empty ToolServerRef.AllowedTools when set (C22,
// dispatch.go's package doc comment "Tool selection").
//
// Implemented via whagent_net/worker/tools.ListToolDefinitions
// (listdefs.go), over a.Dispatcher.Issuer (minting) -- this activity is a
// thin activity-boundary wrapper: read in.SessionID's *session.Session
// (needed by mintCredential's sub/sub_iss/act derivation, keys.go), delegate,
// then persist the result via SaveTurnToolDefs (see ListToolDefinitionsResult's
// doc comment) instead of returning it.
func (a *Activities) ListToolDefinitions(ctx context.Context, in ListToolDefinitionsInput) (ListToolDefinitionsResult, error) {
	if a.Dispatcher == nil {
		return ListToolDefinitionsResult{}, fmt.Errorf("worker: Activities.Dispatcher is nil")
	}
	if a.Store == nil {
		return ListToolDefinitionsResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}

	sess, err := a.Store.Sessions().GetByID(ctx, in.SessionID)
	if err != nil {
		return ListToolDefinitionsResult{}, fmt.Errorf("list tool definitions: get session: %w", err)
	}
	if sess == nil {
		return ListToolDefinitionsResult{}, fmt.Errorf("list tool definitions: session %s not found", in.SessionID)
	}

	def, err := a.Store.AgentDefinitions().GetByID(ctx, in.DefinitionID)
	if err != nil {
		return ListToolDefinitionsResult{}, fmt.Errorf("list tool definitions: resolve definition %s: %w", in.DefinitionID, err)
	}
	if def == nil {
		return ListToolDefinitionsResult{}, fmt.Errorf("list tool definitions: definition %s not found", in.DefinitionID)
	}

	defs, err := tools.ListToolDefinitions(ctx, a.Dispatcher.Issuer, sess, in.AgentID, def.ToolSet, in.Mode, in.Unlocked)
	if err != nil {
		return ListToolDefinitionsResult{}, fmt.Errorf("list tool definitions: %w", err)
	}
	if in.CodeExecution {
		defs = withRunPythonDefinition(defs, in.Mode)
	}

	encoded, err := json.Marshal(defs)
	if err != nil {
		return ListToolDefinitionsResult{}, fmt.Errorf("list tool definitions: encode tools: %w", err)
	}
	if err := a.Store.Transcript().SaveTurnToolDefs(ctx, in.SessionID, in.Turn, encoded); err != nil {
		return ListToolDefinitionsResult{}, fmt.Errorf("list tool definitions: %w", err)
	}
	return ListToolDefinitionsResult{}, nil
}

// withRunPythonDefinition inserts run_python right after search_tools in search
// mode so dynamically unlocked tools do not shift its index (prompt cache stability),
// and appends it in bulk mode.
func withRunPythonDefinition(defs []llm.ToolDefinition, mode session.ToolLoadingMode) []llm.ToolDefinition {
	rp := tools.RunPythonDefinition()
	if mode == session.ToolLoadingModeSearch && len(defs) > 0 && defs[0].Name == tools.SearchToolsName {
		out := make([]llm.ToolDefinition, 0, len(defs)+1)
		out = append(out, defs[0], rp)
		out = append(out, defs[1:]...)
		return out
	}
	return append(defs, rp)
}

// DispatchToolInput is DispatchTool's activity input.
type DispatchToolInput struct {
	SessionID uuid.UUID
	// AgentID and DefinitionID are the current turn's compact resolved
	// definition lookup fields; ToolSet is expanded from DefinitionID inside
	// the activity (tools.DispatchInput needs it).
	AgentID      string
	DefinitionID uuid.UUID
	// Turn and CallIndex are tools.DispatchInput's idempotency-key
	// derivation inputs (FR11) -- CallIndex is a running count across the
	// whole turn (context.go's toolCallEventType doc comment: turn-scoped,
	// not reset per model response, since "add the inner tool loop" made a
	// turn capable of more than one), stable across an activity retry of
	// the same call.
	Turn      int
	CallIndex int
	// Call is the model-requested tool call (llm.ToolCall,
	// modelResult.Response.ToolCalls[CallIndex]) to dispatch.
	Call llm.ToolCall
	// Mode and Unlocked (FR9) are tools.DispatchInput's search-mode gate
	// inputs, populated from the exact same ListToolDefinitionsInput.Mode/
	// .Unlocked values workflow.go resolved this turn's Tools from -- never
	// re-derived independently, so "offered" and "dispatchable" cannot
	// diverge within one turn (dispatch.go's package doc comment, "Tool
	// selection"). A bulk-mode turn leaves both at their zero value, the
	// same as ListToolDefinitionsInput's own doc comment.
	Mode     session.ToolLoadingMode
	Unlocked []string
	// ToolResultOffloadMode is passed through from
	// ResolveAgentDefinitionResult.ToolResultOffloadMode.
	ToolResultOffloadMode session.ToolResultOffloadMode
}

// DispatchToolResult is DispatchTool's activity result: exactly
// tools.Dispatcher.Dispatch's Result (dispatch.go) -- this activity is a
// thin activity-boundary wrapper over that already-implemented (issue
// #2118) call, not a second copy of its logic.
type DispatchToolResult struct {
	Result tools.Result
}

// DispatchTool is per-turn activity #4 (ARCHITECTURE.md "Session
// workflow" step 4): routes one model-requested tool call to its target
// domain-owned MCP server via a.Dispatcher.Dispatch (issue #2118, fully
// implemented -- see whagent_net/worker/tools/dispatch.go). Called once
// per entry of modelResult.Response.ToolCalls from processTurn
// (workflow.go), under this task's own
// workflow.GetVersion("session-workflow-tool-dispatch", ...) gate per
// that file's NFR1 doc comment.
//
// Commits an events.EventTypeToolCall transcript event for in.Call before
// dispatch (a.Store.Transcript().AppendIfAbsent, retry-safe the same way
// CommitTerminalEvent above is), looks up in.SessionID's *session.Session
// (a.Store.Sessions().GetByID) to build tools.DispatchInput and call
// a.Dispatcher.Dispatch, then commits the matching
// events.EventTypeToolResult event carrying the returned tools.Result --
// both events go through the same AppendIfAbsent path every other
// transcript event uses, so a re-invoked activity (Temporal's
// at-least-once execution) commits each exactly once rather than
// duplicating it, and a tool result's own IsError never gets reinterpreted
// as a whagent-net failure (dispatch.go's package doc comment, "isError
// is not a whagent-net failure").
//
// AppendIfAbsent's idempotency key is (session_id, turn, type) only --
// see TranscriptStore.AppendIfAbsent's doc comment -- so a turn with more
// than one tool call cannot commit two events both literally typed
// "tool_call"/"tool_result": the second AppendIfAbsent call would find the
// first call's row already present for that (session, turn, type) and
// silently return it unchanged, dropping the second call's own event.
// toolCallEventType/toolResultEventType (context.go) fold in.CallIndex
// into the stored `type` column (e.g. "tool_call:1") to keep each call's
// event distinct while remaining exactly as retry-safe per call --a
// retried DispatchTool activity for the same (session, turn, call_index)
// still dedupes correctly, since CallIndex is stable across a Temporal
// retry of the same call (DispatchToolInput's doc comment).
func (a *Activities) DispatchTool(ctx context.Context, in DispatchToolInput) (DispatchToolResult, error) {
	if a.Store == nil {
		return DispatchToolResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}
	if a.Dispatcher == nil {
		return DispatchToolResult{}, fmt.Errorf("worker: Activities.Dispatcher is nil")
	}

	callPayload, err := marshalToolCallPayload(in.Call)
	if err != nil {
		return DispatchToolResult{}, fmt.Errorf("dispatch tool: marshal tool call payload: %w", err)
	}
	if _, err := a.Store.Transcript().AppendIfAbsent(ctx, in.SessionID, in.Turn, toolCallEventType(in.CallIndex), callPayload); err != nil {
		return DispatchToolResult{}, fmt.Errorf("dispatch tool: commit tool call event: %w", err)
	}

	sess, err := a.Store.Sessions().GetByID(ctx, in.SessionID)
	if err != nil {
		return DispatchToolResult{}, fmt.Errorf("dispatch tool: get session: %w", err)
	}
	if sess == nil {
		return DispatchToolResult{}, fmt.Errorf("dispatch tool: session %s not found", in.SessionID)
	}

	def, err := a.Store.AgentDefinitions().GetByID(ctx, in.DefinitionID)
	if err != nil {
		return DispatchToolResult{}, fmt.Errorf("dispatch tool: resolve definition %s: %w", in.DefinitionID, err)
	}
	if def == nil {
		return DispatchToolResult{}, fmt.Errorf("dispatch tool: definition %s not found", in.DefinitionID)
	}

	result, err := a.Dispatcher.Dispatch(ctx, tools.DispatchInput{
		Session:               sess,
		AgentID:               in.AgentID,
		ToolSet:               def.ToolSet,
		Turn:                  in.Turn,
		CallIndex:             in.CallIndex,
		Call:                  in.Call,
		Mode:                  in.Mode,
		Unlocked:              in.Unlocked,
		ToolResultOffloadMode: in.ToolResultOffloadMode,
	})
	if err != nil {
		return DispatchToolResult{}, fmt.Errorf("dispatch tool: %w", err)
	}

	resultPayload, err := marshalToolResultPayload(result)
	if err != nil {
		return DispatchToolResult{}, fmt.Errorf("dispatch tool: marshal tool result payload: %w", err)
	}
	resultEvent, err := a.Store.Transcript().AppendIfAbsent(ctx, in.SessionID, in.Turn, toolResultEventType(in.CallIndex), resultPayload)
	if err != nil {
		return DispatchToolResult{}, fmt.Errorf("dispatch tool: commit tool result event: %w", err)
	}
	if len(result.Artifacts) > 0 {
		artifactIDs := make([]uuid.UUID, len(result.Artifacts))
		for i, ref := range result.Artifacts {
			id, err := uuid.Parse(ref.ArtifactID)
			if err != nil {
				return DispatchToolResult{}, fmt.Errorf("dispatch tool: parse artifact id %q: %w", ref.ArtifactID, err)
			}
			artifactIDs[i] = id
		}
		if err := a.Store.Artifacts().LinkArtifactsToEvent(ctx, in.SessionID, resultEvent.EventID, artifactIDs); err != nil {
			return DispatchToolResult{}, fmt.Errorf("dispatch tool: link artifacts to event: %w", err)
		}
	}

	return DispatchToolResult{Result: result}, nil
}

// SearchToolsInput is SearchTools' activity input.
type SearchToolsInput struct {
	SessionID uuid.UUID
	// AgentID and DefinitionID mirror DispatchToolInput's own fields above --
	// SearchTools resolves the same candidate pool ListToolDefinitions'
	// search branch matches unlocked names against (tools.Candidates,
	// listdefs.go), narrowed by the definition's ToolSet/AllowedTools the
	// identical way (FR4, NFR2).
	AgentID      string
	DefinitionID uuid.UUID
	// Turn and CallIndex are DispatchToolInput's own idempotency-key-
	// shaped fields, reused here for the identical reason: CallIndex is a
	// running count across the whole external turn (context.go's
	// toolCallEventType doc comment), stable across a Temporal retry of
	// this activity for the same call.
	Turn      int
	CallIndex int
	// Call is the model-requested search_tools call (llm.ToolCall) to
	// answer in-process.
	Call llm.ToolCall
}

// SearchToolsResult is SearchTools' activity result.
type SearchToolsResult struct {
	// Matched is every tool name the query matched (tools.Match), in
	// candidate order -- the same names committed into the
	// tool_result/tool_unlock event pair below. Empty (never nil) on a
	// malformed/absent query or a zero-match search alike.
	Matched []string
}

// SearchTools is search-mode tool loading's in-process answer to a
// model-issued search_tools call (FR4, the write half of FR5): unlike
// DispatchTool above, this never dispatches to a domain server (never
// calls mcp.ClientSession.CallTool) -- the whole call is answered from the
// current turn's candidate pool (tools.Candidates), matched via
// tools.Match, entirely inside this activity.
//
// Commits, all via AppendIfAbsent (retry-safe the same way DispatchTool's
// pair is -- TranscriptStore.AppendIfAbsent's (session_id, turn, type)
// idempotency key, so a Temporal retry after a partial prior attempt
// commits no duplicate events):
//
//  1. The ordinary tool_call:<CallIndex> event, via the same
//     marshalToolCallPayload DispatchTool commits -- byte-identical in
//     shape to a dispatched call's own tool_call event, so
//     eventsToMessages' assistant-message-then-tool-result pairing
//     requirement is satisfied the same way (FR4).
//  2. The tool_result:<CallIndex> event, naming every matched tool (FR4).
//     On a malformed/absent `query` argument, this is instead an
//     IsError: true result carrying a message the model can act on --
//     not a session failure (dispatch.go's package doc comment, "isError
//     is not a whagent-net failure") -- and step 3 is skipped, since no
//     search actually ran.
//  3. In addition to, never instead of, step 2: the tool_unlock:<CallIndex>
//     event (FR5/FR6) carrying every matched name plus the query, even
//     when nothing matched -- the search happened, so the transcript
//     says so.
func (a *Activities) SearchTools(ctx context.Context, in SearchToolsInput) (SearchToolsResult, error) {
	if a.Store == nil {
		return SearchToolsResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}
	if a.Dispatcher == nil {
		return SearchToolsResult{}, fmt.Errorf("worker: Activities.Dispatcher is nil")
	}

	callPayload, err := marshalToolCallPayload(in.Call)
	if err != nil {
		return SearchToolsResult{}, fmt.Errorf("search tools: marshal tool call payload: %w", err)
	}
	if _, err := a.Store.Transcript().AppendIfAbsent(ctx, in.SessionID, in.Turn, toolCallEventType(in.CallIndex), callPayload); err != nil {
		return SearchToolsResult{}, fmt.Errorf("search tools: commit tool call event: %w", err)
	}

	query, queryErr := decodeSearchQuery(in.Call.Arguments)
	if queryErr != nil {
		resultPayload, err := marshalToolResultPayload(tools.Result{
			ToolCallID: in.Call.ID,
			Name:       tools.SearchToolsName,
			Content:    fmt.Sprintf("search_tools: %s", queryErr),
			IsError:    true,
		})
		if err != nil {
			return SearchToolsResult{}, fmt.Errorf("search tools: marshal tool result payload: %w", err)
		}
		if _, err := a.Store.Transcript().AppendIfAbsent(ctx, in.SessionID, in.Turn, toolResultEventType(in.CallIndex), resultPayload); err != nil {
			return SearchToolsResult{}, fmt.Errorf("search tools: commit tool result event: %w", err)
		}
		return SearchToolsResult{}, nil
	}

	sess, err := a.Store.Sessions().GetByID(ctx, in.SessionID)
	if err != nil {
		return SearchToolsResult{}, fmt.Errorf("search tools: get session: %w", err)
	}
	if sess == nil {
		return SearchToolsResult{}, fmt.Errorf("search tools: session %s not found", in.SessionID)
	}

	def, err := a.Store.AgentDefinitions().GetByID(ctx, in.DefinitionID)
	if err != nil {
		return SearchToolsResult{}, fmt.Errorf("search tools: resolve definition %s: %w", in.DefinitionID, err)
	}
	if def == nil {
		return SearchToolsResult{}, fmt.Errorf("search tools: definition %s not found", in.DefinitionID)
	}

	candidates, err := tools.Candidates(ctx, a.Dispatcher.Issuer, sess, in.AgentID, def.ToolSet)
	if err != nil {
		return SearchToolsResult{}, fmt.Errorf("search tools: %w", err)
	}

	matched := tools.Match(candidates, query)

	resultPayload, err := marshalToolResultPayload(tools.Result{
		ToolCallID: in.Call.ID,
		Name:       tools.SearchToolsName,
		Content:    tools.RenderMatchResult(matched, candidates),
		IsError:    false,
	})
	if err != nil {
		return SearchToolsResult{}, fmt.Errorf("search tools: marshal tool result payload: %w", err)
	}
	if _, err := a.Store.Transcript().AppendIfAbsent(ctx, in.SessionID, in.Turn, toolResultEventType(in.CallIndex), resultPayload); err != nil {
		return SearchToolsResult{}, fmt.Errorf("search tools: commit tool result event: %w", err)
	}

	unlockPayload, err := marshalToolUnlockPayload(matched, query)
	if err != nil {
		return SearchToolsResult{}, fmt.Errorf("search tools: marshal tool unlock payload: %w", err)
	}
	if _, err := a.Store.Transcript().AppendIfAbsent(ctx, in.SessionID, in.Turn, toolUnlockEventType(in.CallIndex), unlockPayload); err != nil {
		return SearchToolsResult{}, fmt.Errorf("search tools: commit tool unlock event: %w", err)
	}

	return SearchToolsResult{Matched: matched}, nil
}

// decodeSearchQuery decodes a search_tools call's `query` argument out of
// its raw JSON arguments (llm.ToolCall.Arguments), reusing
// tools.DecodeArguments' empty-string tolerance (an empty Arguments string
// decodes to an empty map, not a decode error -- the missing-argument
// check below is what actually reports it). The returned error, when
// non-nil, is exactly the message SearchTools commits into its IsError
// tool_result content -- never wrapped with additional context here.
func decodeSearchQuery(raw string) (string, error) {
	args, err := tools.DecodeArguments(raw)
	if err != nil {
		return "", fmt.Errorf("malformed arguments: %v", err)
	}
	v, ok := args["query"]
	if !ok {
		return "", fmt.Errorf("missing required argument %q", "query")
	}
	q, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("argument %q must be a string", "query")
	}
	return q, nil
}

// UnlockedToolsInput is UnlockedTools' activity input.
type UnlockedToolsInput struct {
	SessionID uuid.UUID
}

// UnlockedToolsResult is UnlockedTools' activity result.
type UnlockedToolsResult struct {
	// ToolNames is every tool name a search_tools call has ever unlocked
	// for this session (FR6), in first-unlock order with duplicates
	// removed -- a name unlocked again on a later turn keeps its original
	// position. See UnlockedTools' doc comment for why this ordering is
	// load-bearing rather than incidental.
	ToolNames []string
}

// UnlockedTools is issue #2668's read side of FR6's sticky-unlocked tool
// set: reads sessionID's WHOLE transcript (readWholeTranscript, context.go
// -- never the context-budgeted projection BuildContext selects, since an
// unlock must stay effective for the life of the session even once its
// originating tool_unlock event ages out of a turn's maxContextEvents
// window), selects every event whose Type carries the
// events.EventTypeToolUnlock prefix (toolUnlockEventType, context.go) in
// seq order, decodes each toolUnlockEventPayload, and folds every payload's
// ToolNames into one de-duplicated slice.
//
// Ordering is load-bearing, not incidental: this slice is what issue
// #2669 renders a search-mode session's Tools from, and the root plan's
// scope note (#2602) requires that list to be byte-stable turn-over-turn
// for prompt-cache prefix matching. A name's position is fixed the first
// time it is unlocked; a later re-unlock of the same name is a no-op for
// ordering purposes. Never build the result from a Go map's iteration
// order, never sort it, and never re-derive it from anything whose order
// depends on later session state -- any of those would make the returned
// slice non-deterministic across calls or across a workflow replay.
func (a *Activities) UnlockedTools(ctx context.Context, in UnlockedToolsInput) (UnlockedToolsResult, error) {
	if a.Store == nil {
		return UnlockedToolsResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}

	evs, err := readWholeTranscript(ctx, a.Store, in.SessionID)
	if err != nil {
		return UnlockedToolsResult{}, fmt.Errorf("unlocked tools: read transcript: %w", err)
	}

	seen := make(map[string]bool)
	names := make([]string, 0)
	for _, ev := range evs {
		if !strings.HasPrefix(ev.Type, events.EventTypeToolUnlock+":") {
			continue
		}
		var payload toolUnlockEventPayload
		if err := json.Unmarshal(ev.Payload, &payload); err != nil {
			return UnlockedToolsResult{}, fmt.Errorf("unlocked tools: unmarshal tool unlock payload for event %s: %w", ev.EventID, err)
		}
		for _, name := range payload.ToolNames {
			if seen[name] {
				continue
			}
			seen[name] = true
			names = append(names, name)
		}
	}

	return UnlockedToolsResult{ToolNames: names}, nil
}
