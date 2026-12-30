package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
)

// disallowedBodyTypes are field types an activity's INPUT must never
// carry (ARCHITECTURE.md "Activity payload discipline": "activities pass
// event IDs, not transcript bodies, so Temporal history stays small").
// []llm.Message is the assembled-context shape BuildContext computes and
// CallModel would otherwise need to receive verbatim if this discipline
// were dropped; llm.Message itself (a single message body) covers the
// same mistake made one level down (e.g. a field that smuggles one
// message's body through instead of a whole slice). []llm.ToolDefinition/
// llm.ToolDefinition cover the same discipline applied to the tool
// catalog: CallModelInput/BuildContextInput used to carry the full
// resolved tool list (JSON schemas included) verbatim, forwarded on every
// one of a turn's tool-loop model/context calls -- CallModel and
// BuildContext now re-read it via readTurnToolDefs (context.go), the same
// pattern EventIDs already follows for transcript bodies.
var disallowedBodyTypes = []reflect.Type{
	reflect.TypeOf([]llm.Message{}),
	reflect.TypeOf(llm.Message{}),
	reflect.TypeOf([]llm.ToolDefinition{}),
	reflect.TypeOf(llm.ToolDefinition{}),
}

// assertNoTranscriptBodyFields fails t if any field of v's type (a struct
// value, typically a zero-valued activity input) is, or contains as a
// slice element, one of disallowedBodyTypes.
func assertNoTranscriptBodyFields(t *testing.T, v interface{}) {
	t.Helper()
	typ := reflect.TypeOf(v)
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		for _, bad := range disallowedBodyTypes {
			assert.NotEqual(t, bad, field.Type,
				"%s.%s carries a transcript body (%s) across the activity boundary -- activities must pass event IDs, not bodies",
				typ.Name(), field.Name, bad)
		}
	}
}

// TestCallModelInput_CarriesEventIDsNotTranscriptBodies proves
// CallModelInput's shape (issue #2114's Testing phase: "Activities
// receive event IDs, not transcript bodies -- assert the activity input
// type carries no event payloads"): CallModel receives BuildContext's
// selected EventIDs and re-reads the rows itself (activities.go's doc
// comment), never the assembled llm.Message list over the activity
// boundary -- and, by the same discipline, never the resolved tool
// catalog either; it re-reads that from the turn_tool_defs row
// ActivityListToolDefinitions persisted (readTurnToolDefs, context.go).
func TestCallModelInput_CarriesEventIDsNotTranscriptBodies(t *testing.T) {
	assertNoTranscriptBodyFields(t, CallModelInput{})

	field, ok := reflect.TypeOf(CallModelInput{}).FieldByName("EventIDs")
	if assert.True(t, ok, "CallModelInput must carry the context's event-ID list") {
		assert.Equal(t, reflect.TypeOf([]uuid.UUID{}), field.Type, "EventIDs must be a []uuid.UUID, not a slice of bodies")
	}
}

// TestListToolDefinitionsResult_CarriesNoToolCatalog proves
// ListToolDefinitionsResult carries the tool catalog to nowhere across the
// workflow boundary: the activity persists it to `turn_tool_defs`
// (SaveTurnToolDefs) instead of returning it, so this result type must stay
// empty rather than regain a Tools field that processTurn would then have
// to forward into every one of a turn's CallModel/BuildContext calls again.
func TestListToolDefinitionsResult_CarriesNoToolCatalog(t *testing.T) {
	assertNoTranscriptBodyFields(t, ListToolDefinitionsResult{})
	assert.Equal(t, 0, reflect.TypeOf(ListToolDefinitionsResult{}).NumField(),
		"ListToolDefinitionsResult must stay empty -- the tool catalog is persisted via SaveTurnToolDefs, not returned")
}

// TestCommitTurnInput_CarriesEventIDsNotTranscriptBodies is the same
// assertion for CommitTurnInput: it carries BuildContext's EventIDs list
// through informationally (activities.go's doc comment) but never a
// transcript body -- Response is the turn's own freshly-produced model
// output, not a re-transmission of prior transcript events.
func TestCommitTurnInput_CarriesEventIDsNotTranscriptBodies(t *testing.T) {
	typ := reflect.TypeOf(CommitTurnInput{})
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if field.Name == "Response" {
			// The turn's own freshly-generated model response (a single
			// llm.Response) is not a "transcript body" in the sense this
			// discipline guards against -- it is the new content CommitTurn
			// exists to persist, not a re-crossing of prior events already
			// committed. Skip it explicitly rather than widen
			// disallowedBodyTypes to also flag llm.Response.
			continue
		}
		for _, bad := range disallowedBodyTypes {
			assert.NotEqual(t, bad, field.Type, "CommitTurnInput.%s carries a transcript body (%s)", field.Name, bad)
		}
	}
}

// TestBuildContextInput_CarriesNoTranscriptBodies is the same assertion
// for BuildContextInput -- it carries the turn's one new piece of input
// (a plain string) plus the bounded DefinitionID, never an assembled
// message list, and (since M4's search-mode budget accounting) never the
// resolved tool catalog either -- a search-mode BuildContext call re-reads
// that from the turn_tool_defs row via readTurnToolDefs (context.go)
// instead of receiving it as an input field.
func TestBuildContextInput_CarriesNoTranscriptBodies(t *testing.T) {
	assertNoTranscriptBodyFields(t, BuildContextInput{})
	assertNoFullAgentDefinitionFields(t, BuildContextInput{})
}

// compactResolveResult builds the compact ResolveAgentDefinitionResult the
// workflow receives for def: lookup IDs plus the bounded effective scalars
// turn control flow reads. SystemPrompt/ToolSet never cross the activity
// boundary and are deliberately dropped here.
func compactResolveResult(model string, def session.AgentDefinition) ResolveAgentDefinitionResult {
	return ResolveAgentDefinitionResult{
		DefinitionID:          def.ID,
		AgentID:               def.AgentID,
		Model:                 model,
		MaxTurns:              def.MaxTurns,
		MaxCostUSD:            def.MaxCostUSD,
		MaxToolIterations:     def.MaxToolIterations,
		ToolLoadingMode:       def.ToolLoadingMode,
		ToolResultOffloadMode: def.ToolResultOffloadMode,
		WebSearch:             def.WebSearch,
		WebSearchMaxSearches:  def.WebSearchMaxSearches,
		CodeExecution:         def.CodeExecution,
	}
}

// disallowedAgentDefinitionTypes are field types a compact activity
// payload must never carry: the workflow history holds the definition's
// lookup ID and bounded effective scalars, never the full AgentDefinition
// (SystemPrompt, ToolSet, ...).
var disallowedAgentDefinitionTypes = []reflect.Type{
	reflect.TypeOf(session.AgentDefinition{}),
	reflect.TypeOf(&session.AgentDefinition{}),
	reflect.TypeOf([]session.ToolServerRef{}),
}

// assertNoFullAgentDefinitionFields fails t if v's struct carries the full
// session.AgentDefinition (or its SystemPrompt/ToolSet parts) across the
// activity boundary.
func assertNoFullAgentDefinitionFields(t *testing.T, v interface{}) {
	t.Helper()
	typ := reflect.TypeOf(v)
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		assert.NotEqual(t, "Definition", field.Name,
			"%s.%s embeds a full AgentDefinition across the activity boundary -- carry DefinitionID instead",
			typ.Name(), field.Name)
		assert.NotEqual(t, "SystemPrompt", field.Name,
			"%s.%s carries the full system prompt across the activity boundary -- activities load it by DefinitionID",
			typ.Name(), field.Name)
		assert.NotEqual(t, "ToolSet", field.Name,
			"%s.%s carries the tool set across the activity boundary -- activities load it by DefinitionID",
			typ.Name(), field.Name)
		for _, bad := range disallowedAgentDefinitionTypes {
			assert.NotEqual(t, bad, field.Type,
				"%s.%s carries a full agent definition (%s) across the activity boundary -- carry DefinitionID instead",
				typ.Name(), field.Name, bad)
		}
	}
}

// assertJSONCarriesNoAgentDefinition marshals v (the activity input or
// result as Temporal would record it in history) and fails t if its JSON
// carries a full Definition/SystemPrompt/ToolSet object.
func assertJSONCarriesNoAgentDefinition(t *testing.T, label string, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &fields))
	for _, key := range []string{"Definition", "SystemPrompt", "ToolSet"} {
		_, ok := fields[key]
		assert.False(t, ok, "%s JSON must not carry a %q key: %s", label, key, string(raw))
	}
	return string(raw)
}

// TestResolveAgentDefinitionResult_CarriesNoFullDefinition proves FR6: the
// activity result carries the lookup ID plus bounded effective scalars,
// never a full AgentDefinition/SystemPrompt/ToolSet blob in history.
func TestResolveAgentDefinitionResult_CarriesNoFullDefinition(t *testing.T) {
	assertNoTranscriptBodyFields(t, ResolveAgentDefinitionResult{})
	assertNoFullAgentDefinitionFields(t, ResolveAgentDefinitionResult{})

	typ := reflect.TypeOf(ResolveAgentDefinitionResult{})
	field, ok := typ.FieldByName("DefinitionID")
	if assert.True(t, ok, "ResolveAgentDefinitionResult must carry the bounded definition lookup ID") {
		assert.Equal(t, reflect.TypeOf(uuid.UUID{}), field.Type)
	}

	raw := assertJSONCarriesNoAgentDefinition(t, "ResolveAgentDefinitionResult", ResolveAgentDefinitionResult{
		DefinitionID: uuid.New(),
		AgentID:      "agent-1",
		Model:        "test-model",
	})
	assert.Contains(t, raw, `"DefinitionID"`, "ResolveAgentDefinitionResult JSON must keep the compact lookup ID")
}

// TestBuildContextInput_CarriesNoFullDefinition proves FR6: BuildContextInput
// carries DefinitionID only -- no zero-valued Definition object -- so a
// BuildContext activity input stays compact in workflow history.
func TestBuildContextInput_CarriesNoFullDefinition(t *testing.T) {
	assertNoFullAgentDefinitionFields(t, BuildContextInput{})

	raw := assertJSONCarriesNoAgentDefinition(t, "BuildContextInput", BuildContextInput{
		SessionID:    uuid.New(),
		Turn:         1,
		Input:        "hello",
		DefinitionID: uuid.New(),
	})
	assert.Contains(t, raw, `"DefinitionID"`, "BuildContextInput JSON must carry the compact lookup ID")
	assert.NotContains(t, raw, `"Definition":`, "BuildContextInput JSON must not carry a zero-valued Definition object")
}
