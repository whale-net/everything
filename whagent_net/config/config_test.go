package config

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func strPtr(s string) *string { return &s }

// validAgent returns a config.AgentDefinitionConfig that passes Validate,
// for tests to copy and mutate exactly one field -- keeps each failure
// case isolated to the one rule it's proving (this task's Testing
// section: "a definition naming ... a malformed tool_set, or a missing
// agent_id fails the seeder loudly").
func validAgent() AgentDefinitionConfig {
	return AgentDefinitionConfig{
		AgentID: "test-agent",
		Scope:   strPtr("test-scope"),
		Model:   "anthropic/claude-3.5-sonnet",
		ToolSet: []ToolServerRefConfig{
			{ServerURL: "http://mcp.example.com:8081/", AllowedTools: nil},
		},
		MaxTurns:     100,
		MaxCostUSD:   1.0,
		RequiredRole: "whagent-test-agent",
	}
}

func TestValidate_AcceptsAWellFormedDefinition(t *testing.T) {
	assert.NoError(t, Validate(nil, []AgentDefinitionConfig{validAgent()}))
}

func TestValidate_MissingAgentID_FailsLoudly(t *testing.T) {
	agent := validAgent()
	agent.AgentID = ""

	err := Validate(nil, []AgentDefinitionConfig{agent})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "agent_id is required")
}

func TestValidate_DuplicateAgentID_FailsLoudly(t *testing.T) {
	agent := validAgent()
	other := validAgent()

	err := Validate(nil, []AgentDefinitionConfig{agent, other})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate agent_id")
}

// TestValidate_NilScope_Succeeds proves an entry with no `scope` key at
// all (Scope left nil) passes Validate -- scope is optional (issue #2424
// FR1, made optional): an agent definition with no scope simply carries
// no delegated-grant scoping.
func TestValidate_NilScope_Succeeds(t *testing.T) {
	agent := validAgent()
	agent.Scope = nil

	assert.NoError(t, Validate(nil, []AgentDefinitionConfig{agent}))
}

// TestValidate_EmptyStringScope_FailsLoudly proves a `scope: ""` entry --
// present but blank, distinct from omitted entirely -- still fails
// Validate: a set-but-empty scope would otherwise silently collapse onto
// grantkey.ForScope's own empty-string rejection at a much less
// informative point.
func TestValidate_EmptyStringScope_FailsLoudly(t *testing.T) {
	agent := validAgent()
	agent.Scope = strPtr("")

	err := Validate(nil, []AgentDefinitionConfig{agent})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "scope, if set, must not be empty")
}

func TestValidate_MissingModelAndModelDefinition_FailsLoudly(t *testing.T) {
	agent := validAgent()
	agent.Model = ""

	err := Validate(nil, []AgentDefinitionConfig{agent})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exactly one of model or model_definition is required")
}

func TestValidate_ModelAndModelDefinitionBothSet_FailsLoudly(t *testing.T) {
	agent := validAgent()
	agent.ModelDefinition = "shared-model"

	err := Validate([]ModelDefinitionConfig{{Name: "shared-model", Model: "anthropic/claude-3.5-sonnet"}}, []AgentDefinitionConfig{agent})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "mutually exclusive")
}

func TestValidate_ModelDefinitionNotDefined_FailsLoudly(t *testing.T) {
	agent := validAgent()
	agent.Model = ""
	agent.ModelDefinition = "does-not-exist"

	err := Validate(nil, []AgentDefinitionConfig{agent})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `model_definition "does-not-exist" is not defined`)
}

func TestValidate_AcceptsModelDefinitionReference(t *testing.T) {
	agent := validAgent()
	agent.Model = ""
	agent.ModelDefinition = "shared-model"

	err := Validate([]ModelDefinitionConfig{{Name: "shared-model", Model: "anthropic/claude-3.5-sonnet"}}, []AgentDefinitionConfig{agent})
	assert.NoError(t, err)
}

func TestValidate_ModelDefinitionMissingName_FailsLoudly(t *testing.T) {
	err := Validate([]ModelDefinitionConfig{{Model: "anthropic/claude-3.5-sonnet"}}, []AgentDefinitionConfig{validAgent()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "name is required")
}

func TestValidate_ModelDefinitionMissingModel_FailsLoudly(t *testing.T) {
	err := Validate([]ModelDefinitionConfig{{Name: "shared-model"}}, []AgentDefinitionConfig{validAgent()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "model is required")
}

func TestValidate_DuplicateModelDefinitionName_FailsLoudly(t *testing.T) {
	modelDefs := []ModelDefinitionConfig{
		{Name: "shared-model", Model: "anthropic/claude-3.5-sonnet"},
		{Name: "shared-model", Model: "openai/gpt-4o"},
	}
	err := Validate(modelDefs, []AgentDefinitionConfig{validAgent()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate name")
}

func TestValidate_EmptyToolSet_FailsLoudly(t *testing.T) {
	agent := validAgent()
	agent.ToolSet = nil

	err := Validate(nil, []AgentDefinitionConfig{agent})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tool_set must have at least one entry")
}

// TestValidate_NoToolsDeclared_Succeeds proves an agent that explicitly
// declares tools: none may omit tool_set entirely.
func TestValidate_NoToolsDeclared_Succeeds(t *testing.T) {
	agent := validAgent()
	agent.ToolSet = nil
	agent.Tools = ToolsNone

	assert.NoError(t, Validate(nil, []AgentDefinitionConfig{agent}))
}

// TestValidate_NoToolsDeclaredWithToolSet_FailsLoudly proves tools: none
// and a non-empty tool_set are mutually exclusive.
func TestValidate_NoToolsDeclaredWithToolSet_FailsLoudly(t *testing.T) {
	agent := validAgent()
	agent.Tools = ToolsNone

	err := Validate(nil, []AgentDefinitionConfig{agent})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tools: none conflicts with a non-empty tool_set")
}

// TestValidate_UnknownToolsValue_FailsLoudly proves only "none" (or unset)
// is accepted for tools, so a typo cannot silently disable tool_set checks.
func TestValidate_UnknownToolsValue_FailsLoudly(t *testing.T) {
	agent := validAgent()
	agent.ToolSet = nil
	agent.Tools = "nnone"

	err := Validate(nil, []AgentDefinitionConfig{agent})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `must be "none" or unset`)
}

// TestValidate_EmptyToolSetWithoutDeclaration_StillFails proves a missing
// tool_set stays an error unless tools: none is declared (the message
// names the escape hatch).
func TestValidate_EmptyToolSetWithoutDeclaration_StillFails(t *testing.T) {
	agent := validAgent()
	agent.ToolSet = nil
	agent.Tools = ""

	err := Validate(nil, []AgentDefinitionConfig{agent})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "tool_set must have at least one entry")
	assert.Contains(t, err.Error(), "tools: none")
}

// TestLoad_ReflectorAgentIsNoTools proves the checked-in shitposter-reflector
// definition is a base-prompt-only agent: tools: none, no tool_set, and a
// system prompt carrying the JSON op schema FCM's reflect job validates.
func TestLoad_ReflectorAgentIsNoTools(t *testing.T) {
	_, agents, err := Load()
	require.NoError(t, err)

	var reflector *AgentDefinitionConfig
	for i := range agents {
		if agents[i].AgentID == "shitposter-reflector" {
			reflector = &agents[i]
		}
	}
	require.NotNil(t, reflector, "agents.yaml must define shitposter-reflector")
	assert.Equal(t, ToolsNone, reflector.Tools)
	assert.Empty(t, reflector.ToolSet)
	assert.NotEmpty(t, reflector.SystemPrompt)
	for _, want := range []string{`"ops"`, `"add"`, `"reinforce"`, `"retire"`, `"merge"`, `"key"`, `"from_key"`, `"into_key"`, `"kind"`, `"trait"`, `"cause_refs"`} {
		assert.Contains(t, reflector.SystemPrompt, want)
	}
}

// TestLoad_WriterAgentIsNoTools proves the checked-in shitposter-writer
// definition is a base-prompt-only agent sharing the reflector's role, so
// FCM's one service account can start sessions on both.
func TestLoad_WriterAgentIsNoTools(t *testing.T) {
	_, agents, err := Load()
	require.NoError(t, err)

	byID := map[string]*AgentDefinitionConfig{}
	for i := range agents {
		byID[agents[i].AgentID] = &agents[i]
	}
	writer := byID["shitposter-writer"]
	require.NotNil(t, writer, "agents.yaml must define shitposter-writer")
	assert.Equal(t, ToolsNone, writer.Tools)
	assert.Empty(t, writer.ToolSet)
	assert.Contains(t, writer.SystemPrompt, "Reply with only the post text")
	require.NotNil(t, byID["shitposter-reflector"])
	assert.Equal(t, byID["shitposter-reflector"].RequiredRole, writer.RequiredRole)
}

// TestLoad_IdeaGeneratorAgentsAreSeparate proves the theme and novel
// generators are distinct no-tools agents on the reflector's role, each
// carrying its own entry schema in its own prompt.
func TestLoad_IdeaGeneratorAgentsAreSeparate(t *testing.T) {
	_, agents, err := Load()
	require.NoError(t, err)

	byID := map[string]*AgentDefinitionConfig{}
	for i := range agents {
		byID[agents[i].AgentID] = &agents[i]
	}
	reflector := byID["shitposter-reflector"]
	require.NotNil(t, reflector)
	theme := byID["shitposter-theme-generator"]
	novel := byID["shitposter-novel-generator"]
	require.NotNil(t, theme, "agents.yaml must define shitposter-theme-generator")
	require.NotNil(t, novel, "agents.yaml must define shitposter-novel-generator")

	for _, a := range []*AgentDefinitionConfig{theme, novel} {
		assert.Equal(t, ToolsNone, a.Tools)
		assert.Empty(t, a.ToolSet)
		assert.Equal(t, reflector.RequiredRole, a.RequiredRole)
		assert.Contains(t, a.SystemPrompt, `"entries"`)
		assert.Contains(t, a.SystemPrompt, `"text"`)
		assert.Contains(t, a.SystemPrompt, "Never name, nickname")
	}
	assert.Contains(t, theme.SystemPrompt, `"cites"`)
	assert.NotContains(t, novel.SystemPrompt, `"cites"`)
	assert.NotEqual(t, theme.SystemPrompt, novel.SystemPrompt)
}

// TestAgentDefinitionConfig_Tools_Decodes proves `tools: none` decodes 1:1
// onto AgentDefinitionConfig.Tools via the same yaml path Load uses.
func TestAgentDefinitionConfig_Tools_Decodes(t *testing.T) {
	var agent AgentDefinitionConfig
	require.NoError(t, yaml.Unmarshal([]byte("agent_id: x\nmodel: m\ntools: none\n"), &agent))
	assert.Equal(t, ToolsNone, agent.Tools)
}

func TestValidate_ToolSetMissingServerURL_FailsLoudly(t *testing.T) {
	agent := validAgent()
	agent.ToolSet = []ToolServerRefConfig{{ServerURL: "", AllowedTools: nil}}

	err := Validate(nil, []AgentDefinitionConfig{agent})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "server_url is required")
}

// TestValidate_FirstBadEntryReportedByIndex proves a multi-agent config's
// error names the OFFENDING entry's index/agent_id, not just "something is
// wrong" -- so a config author (or the seeder's caller) can tell which
// entry to fix without a half-row ever being written for the good ones
// (seed.go's "check-all-then-write-all" pass depends on Load/Validate
// failing before Seeder ever opens a transaction).
func TestValidate_FirstBadEntryReportedByIndex(t *testing.T) {
	good := validAgent()
	bad := validAgent()
	bad.AgentID = "second-agent"
	bad.Model = ""

	err := Validate(nil, []AgentDefinitionConfig{good, bad})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "second-agent")
}

// TestRequiredRoles_DedupesAndSkipsEmpty proves RequiredRoles' two rules
// directly (issue #2154, FR9): a required_role shared by more than one
// agent appears exactly once in the result, and an agent with an empty
// required_role contributes nothing -- so grpcauth.ServerConfig.DevRoles
// (whagent_net/api/main.go) never carries a duplicate or a blank entry.
func TestRequiredRoles_DedupesAndSkipsEmpty(t *testing.T) {
	shared := validAgent()
	shared.AgentID = "shared-a"
	shared.RequiredRole = "whagent-shared-role"

	sameRole := validAgent()
	sameRole.AgentID = "shared-b"
	sameRole.RequiredRole = "whagent-shared-role"

	noRole := validAgent()
	noRole.AgentID = "no-role"
	noRole.RequiredRole = ""

	roles := RequiredRoles([]AgentDefinitionConfig{shared, sameRole, noRole})
	assert.Equal(t, []string{"whagent-shared-role"}, roles)
}

// TestRequiredRoles_RealAgentsYAML proves RequiredRoles generalizes past
// hand-built fixtures to the real checked-in agents.yaml this package
// embeds -- config.Load()'s result must include the seeded
// audience-score-system-research agent's required_role, the same value
// whagent_net/api/main_test.go's TestDevRolesCarrySeededRequiredRoles
// asserts ends up in AuthModeNone's dev Claims.
func TestRequiredRoles_RealAgentsYAML(t *testing.T) {
	_, agents, err := Load()
	require.NoError(t, err)

	roles := RequiredRoles(agents)
	assert.Contains(t, roles, "whagent-audience-score-system-research")
}

// TestLoad_EmbeddedAgentsYAML_ParsesAndValidates is a sanity check that
// the real checked-in agents.yaml this package embeds is itself
// well-formed -- Load fails loudly (per this package's doc comment) on a
// malformed embed the same way it would for any other malformed config,
// so this guards against the checked-in seed data itself drifting into an
// invalid shape.
func TestLoad_EmbeddedAgentsYAML_ParsesAndValidates(t *testing.T) {
	_, agents, err := Load()
	require.NoError(t, err)
	require.NotEmpty(t, agents, "agents.yaml must seed at least one real agent definition (LB5/NFR6)")

	for _, a := range agents {
		assert.NotEmpty(t, a.AgentID)
		if a.Scope != nil {
			assert.NotEmpty(t, *a.Scope, "agent %q's scope, if set, must not be empty", a.AgentID)
		}
		assert.True(t, a.Model != "" || a.ModelDefinition != "", "agent %q must name a model or model_definition", a.AgentID)
		if a.Tools == ToolsNone {
			assert.Empty(t, a.ToolSet, "agent %q declares tools: none, so it must not carry a tool_set", a.AgentID)
		} else {
			assert.NotEmpty(t, a.ToolSet, "agent %q needs a tool_set or tools: none", a.AgentID)
		}
		for _, ref := range a.ToolSet {
			assert.True(t, strings.HasPrefix(ref.ServerURL, "http"), "tool_set server_url %q should be an http(s) URL", ref.ServerURL)
		}
	}
}

// TestAgentDefinitionConfig_ToolLoadingMode_Decodes proves a
// `tool_loading_mode: search` key decodes 1:1 onto
// AgentDefinitionConfig.ToolLoadingMode (FR1) -- the same yaml.Unmarshal
// path Load uses on the embedded agents.yaml.
func TestAgentDefinitionConfig_ToolLoadingMode_Decodes(t *testing.T) {
	var agent AgentDefinitionConfig
	require.NoError(t, yaml.Unmarshal([]byte(`
agent_id: search-agent
tool_loading_mode: search
`), &agent))
	assert.Equal(t, "search", agent.ToolLoadingMode)
}

// TestAgentDefinitionConfig_ToolLoadingMode_AbsentDecodesToEmptyString
// proves an entry with no tool_loading_mode key at all decodes to the zero
// value ("") -- distinct from an explicit "bulk" but treated identically by
// Validate and by session.ToolLoadingMode's zero-value convention.
func TestAgentDefinitionConfig_ToolLoadingMode_AbsentDecodesToEmptyString(t *testing.T) {
	var agent AgentDefinitionConfig
	require.NoError(t, yaml.Unmarshal([]byte(`
agent_id: no-mode-agent
`), &agent))
	assert.Equal(t, "", agent.ToolLoadingMode)
}

// TestValidate_ToolLoadingMode_AcceptsEmptyBulkAndSearch proves Validate's
// three accepted values (FR1: "" and "bulk" both mean bulk, "search" is the
// FR3/FR4 opt-in).
func TestValidate_ToolLoadingMode_AcceptsEmptyBulkAndSearch(t *testing.T) {
	for _, mode := range []string{"", "bulk", "search"} {
		agent := validAgent()
		agent.ToolLoadingMode = mode
		assert.NoError(t, Validate(nil, []AgentDefinitionConfig{agent}), "tool_loading_mode %q should be accepted", mode)
	}
}

// TestValidate_ToolLoadingMode_RejectsUnknownValue_NamesAgentAndValue
// proves an invalid tool_loading_mode fails Validate loudly, naming both
// the offending agent_id and the bad value, for values that could plausibly
// be a typo of a valid one (wrong case, wrong separator) or arbitrary text.
func TestValidate_ToolLoadingMode_RejectsUnknownValue_NamesAgentAndValue(t *testing.T) {
	for _, mode := range []string{"bulk_mode", "SEARCH", "arbitrary text"} {
		agent := validAgent()
		agent.AgentID = "bad-mode-agent"
		agent.ToolLoadingMode = mode

		err := Validate(nil, []AgentDefinitionConfig{agent})
		require.Error(t, err, "tool_loading_mode %q should be rejected", mode)
		assert.Contains(t, err.Error(), "bad-mode-agent")
		assert.Contains(t, err.Error(), mode)
	}
}

// TestRealAgentsYAML_ManmanV2Ops pins the manmanv2-ops agent's tool
// allowlist and required realm role.
func TestRealAgentsYAML_ManmanV2Ops(t *testing.T) {
	_, agents, err := Load()
	require.NoError(t, err)

	var got *AgentDefinitionConfig
	for i := range agents {
		if agents[i].AgentID == "manmanv2-ops" {
			got = &agents[i]
		}
	}
	require.NotNil(t, got)
	require.NotNil(t, got.Scope)
	assert.Equal(t, "manmanv2", *got.Scope)
	require.Len(t, got.ToolSet, 1)
	assert.Equal(t, []string{
		"whoami", "list_servers", "get_server", "list_deployments", "get_deployment",
		"get_connect_address", "list_pending_restarts", "get_session_actions",
		"list_action_definitions", "get_action_definition", "start_deployment",
		"stop_deployment", "restart_deployment", "execute_action",
	}, got.ToolSet[0].AllowedTools)
	assert.Contains(t, RequiredRoles(agents), "whagent-manmanv2-ops")
}

// TestRealAgentsYAML_LeafLabSetupHelp pins the setup-help agent's server
// URL, read-only and approval-gated tool allowlist, role, privacy and prompt
// rules.
func TestRealAgentsYAML_LeafLabSetupHelp(t *testing.T) {
	_, agents, err := Load()
	require.NoError(t, err)

	var got *AgentDefinitionConfig
	for i := range agents {
		if agents[i].AgentID == "leaflab-setup-help" {
			got = &agents[i]
		}
	}
	require.NotNil(t, got, "agents.yaml must define leaflab-setup-help")
	assert.Nil(t, got.Scope, "setup help is started by leaflab-ui's service account, so it has no delegated-grant scope")
	assert.Equal(t, "z-ai/glm-5.3-flash", got.Model)
	assert.False(t, got.WebSearch, "setup help must not use web search")
	assert.Equal(t, "whagent-leaflab-setup-help", got.RequiredRole)
	assert.Contains(t, RequiredRoles(agents), "whagent-leaflab-setup-help")
	assert.True(t, got.PrivateSessions, "setup help conversations must be readable only by their user")

	require.Len(t, got.ToolSet, 1)
	assert.Equal(t, "http://leaflab-mcp.leaflab-local-dev.svc.cluster.local:8082/", got.ToolSet[0].ServerURL,
		"server_url must equal leaflab-mcp's LEAFLAB_MCP_WHAGENT_AUDIENCE verbatim")
	require.NotNil(t, got.ToolSet[0].AllowedTools, "allowed_tools must be an explicit list, never null")
	assert.Equal(t, []string{
		"list_board_types", "get_board_description", "get_wiring", "troubleshoot_board",
		"diagnose_board", "list_boards", "list_shares", "get_board", "plan_mux_wiring",
		"get_board_configuration", "propose_board_change", "get_board_change_status",
	}, got.ToolSet[0].AllowedTools)
	for _, forbidden := range []string{
		"add_sensor_chip", "rewire_chip", "push_device_config", "rename_board", "set_board_region",
		"rename_sensor", "retire_sensor", "place_sensor", "create_location", "rename_location",
		"move_location", "create_enrolment_code", "create_repair_code",
		"find_locations", "find_sensors", "reading_summary", "reading_series", "list_chip_types",
		"list_sensor_changes", "get_sensor_change", "get_sensor_wiring_history", "get_enrolment_code_status",
	} {
		assert.NotContains(t, got.ToolSet[0].AllowedTools, forbidden, "setup help must not be offered %s", forbidden)
	}

	require.NotEmpty(t, got.SystemPrompt)
	prompt := strings.Join(strings.Fields(got.SystemPrompt), " ")
	for _, want := range []string{
		"ask which board it is",
		"what is visible on the board",
		"list_board_types",
		"get_board_description",
		"one step at a time",
		"what the person should see",
		"Before the phone changes network",
		"give together every step",
		"last connection and enrolment results",
		"setup page",
		"reopening setup mode if needed",
		"troubleshoot_board",
		"give its cause and next step",
		`"no network"`,
		"possible causes with how to check each",
		"without claiming which one it is",
		"Never ask for or accept a Wi-Fi password, sticker password, enrolment code",
		"never apply one yourself",
		"get_board_configuration",
		"show the board's current name, location and sensors",
		"settings that can only",
		"changed on the board itself",
		"Propose only the change the person chose",
		"propose_board_change",
		"LeafLab page link",
		"retired",
		"past readings are kept",
		"person's own control on that LeafLab page approves a change",
		"nothing said in this chat is approval",
		"one approval applies that one",
		"change once",
		"Never call a change done",
		"awaiting approval",
		"waiting on the board",
		"get_board_change_status",
		"refused",
		"LeafLab's reason",
		"setup-agent change setting is off",
		"where on LeafLab they can allow it",
		"enrolment codes, re-pair codes, firmware updates",
		"board ownership or credential actions",
		"Where the configuration and change tools are not available to you",
		"point",
		"person to LeafLab's pages for any change",
		"LeafLab's pages",
		"get_wiring",
		"unplug the board first",
		"no wiring",
		"plan_mux_wiring",
		"multiplexer connections and address",
		"channel",
		"main bus and mux position",
		"move or be retired",
		"reading history",
		"cannot be fitted",
		"unplug the board before mux wiring",
		"diagnose_board",
		"cite only its facts",
		"say which facts are unavailable",
		"cannot be determined",
		"not one the person can see",
		"say which it is",
		"general guidance for the board type",
		"summarise what you checked",
		"fenced help-summary block",
		"without secrets",
		"confirm the fix",
		"where in LeafLab to check for a first reading",
		"add a sensor by hand",
		"state what is erased",
		"re-enrolling from scratch",
		"Never mention internal files",
	} {
		assert.Contains(t, prompt, want)
	}

	// Show the current configuration before proposing, and check status only after proposing.
	configIdx := strings.Index(prompt, "get_board_configuration")
	proposeIdx := strings.Index(prompt, "propose_board_change")
	statusIdx := strings.Index(prompt, "get_board_change_status")
	require.True(t, configIdx >= 0 && proposeIdx >= 0 && statusIdx >= 0)
	assert.Less(t, configIdx, proposeIdx, "prompt must show configuration before proposing a change")
	assert.Less(t, proposeIdx, statusIdx, "prompt must propose before checking change status")

	boardFacts := regexp.MustCompile(`(?i)(GPIO\d|\bBOOT\b|\bLED\b|button|\bpins?\b|blink|flash every|Elegoo|SHT3|CCS811|BH1750|TCA9548)`)
	assert.Empty(t, boardFacts.FindString(prompt), "system prompt must hold no board facts")

	developerRefs := regexp.MustCompile(`(?i)(` +
		`[a-z0-9_./-]+\.(go|yaml|yml|md|ts|tsx|json|bazel|py|sql|proto|sh)\b` +
		`|//|github\.com|/home/|readme|makefile|repository|\brepo\b` +
		`|\b(bazel|go build|go test|npm|pnpm|cargo|docker|kubectl|esptool|idf\.py|arduino|platformio|curl|wget|git|bash|shell|terminal|command[- ]line|ssh|vscode|vs code|serial monitor|psql|postgres|database|sql|sudo|script|cli|api|json|python|node)\b` +
		`)`)
	assert.Empty(t, developerRefs.FindString(prompt), "system prompt must contain no developer-only reference")
}

func TestParse_RejectsVersionKey(t *testing.T) {
	_, _, err := Parse([]byte(`agents:
  - agent_id: a
    version: 1
    model: m
    tools: none
`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "version")
}

func TestValidate_MaxTurns_ZeroUnsetAndOneAccepted_NegativeFails(t *testing.T) {
	for _, n := range []int{0, 1, 100} {
		agent := validAgent()
		agent.MaxTurns = n
		assert.NoError(t, Validate(nil, []AgentDefinitionConfig{agent}), "max_turns=%d", n)
	}
	agent := validAgent()
	agent.MaxTurns = -1
	err := Validate(nil, []AgentDefinitionConfig{agent})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max_turns must be >= 1")
}

// max_cost_usd 0 means unset (an omitted yaml key decodes to 0) and resolves to the
// $1 platform default, so it is accepted; negatives and values above the $10 ceiling are rejected.
func TestValidate_MaxCostUSD_ZeroIsUnsetDefault_NegativeAndCeilingRejected(t *testing.T) {
	for _, c := range []float64{0, 0.5, 10} {
		agent := validAgent()
		agent.MaxCostUSD = c
		assert.NoError(t, Validate(nil, []AgentDefinitionConfig{agent}), "max_cost_usd=%g", c)
	}
	for _, c := range []float64{-1, 10.01, 50} {
		agent := validAgent()
		agent.MaxCostUSD = c
		err := Validate(nil, []AgentDefinitionConfig{agent})
		require.Error(t, err, "max_cost_usd=%g", c)
		assert.Contains(t, err.Error(), "max_cost_usd")
		assert.Contains(t, err.Error(), "ceiling 10")
	}
}

func TestValidate_IdleTimeout_AcceptsEmptyAndValidDurations(t *testing.T) {
	for _, raw := range []string{"", "24h", "90s"} {
		agent := validAgent()
		agent.IdleTimeout = raw
		assert.NoError(t, Validate(nil, []AgentDefinitionConfig{agent}), "idle_timeout %q", raw)
	}
}

func TestValidate_IdleTimeout_RejectsInvalidNamingAgentAndValue(t *testing.T) {
	for _, raw := range []string{"soon", "24", "0s", "-1h", "1.5s"} {
		agent := validAgent()
		agent.IdleTimeout = raw
		err := Validate(nil, []AgentDefinitionConfig{agent})
		require.Error(t, err, "idle_timeout %q must fail", raw)
		assert.Contains(t, err.Error(), "idle_timeout", "%q", raw)
		assert.Contains(t, err.Error(), raw, "%q", raw)
	}
}

func TestLoadAgentsYAML_IdleTimeoutDecodes(t *testing.T) {
	var agents []AgentDefinitionConfig
	err := yaml.Unmarshal([]byte("- agent_id: a\n  idle_timeout: 24h\n"), &agents)
	require.NoError(t, err)
	require.Len(t, agents, 1)
	assert.Equal(t, "24h", agents[0].IdleTimeout)
}

func TestAgentDefinitionConfig_ToolResultOffloadMode_Decodes(t *testing.T) {
	var agent AgentDefinitionConfig
	require.NoError(t, yaml.Unmarshal([]byte(`
agent_id: offload-agent
tool_result_offload_mode: always
`), &agent))
	assert.Equal(t, "always", agent.ToolResultOffloadMode)
}

func TestValidate_ToolResultOffloadMode_AcceptsValidValues(t *testing.T) {
	for _, mode := range []string{"", "off", "threshold", "always"} {
		agent := validAgent()
		agent.ToolResultOffloadMode = mode
		assert.NoError(t, Validate(nil, []AgentDefinitionConfig{agent}), "tool_result_offload_mode %q should be accepted", mode)
	}
}

func TestValidate_ToolResultOffloadMode_RejectsUnknownValue(t *testing.T) {
	for _, mode := range []string{"never", "ALWAYS", "auto"} {
		agent := validAgent()
		agent.AgentID = "bad-offload-agent"
		agent.ToolResultOffloadMode = mode

		err := Validate(nil, []AgentDefinitionConfig{agent})
		require.Error(t, err, "tool_result_offload_mode %q should be rejected", mode)
		assert.Contains(t, err.Error(), "bad-offload-agent")
		assert.Contains(t, err.Error(), mode)
	}
}

// TestRealAgentsYAML_PhoneTestAgent pins the phone test agent's privacy,
// no-tools, web search, turn and idle limits, and role (calling M1).
func TestRealAgentsYAML_PhoneTestAgent(t *testing.T) {
	_, agents, err := Load()
	require.NoError(t, err)

	var got *AgentDefinitionConfig
	for i := range agents {
		if agents[i].AgentID == "phone-test" {
			got = &agents[i]
		}
	}
	require.NotNil(t, got, "agents.yaml must define phone-test")
	assert.True(t, got.PrivateSessions, "phone-test sessions must be readable only by their user")
	assert.Equal(t, "none", got.Tools, "phone-test must declare no tools")
	assert.Empty(t, got.ToolSet, "phone-test must have no tool_set")
	assert.True(t, got.WebSearch, "phone-test must have web search on")
	assert.GreaterOrEqual(t, got.MaxTurns, 30, "phone-test must allow at least 30 turns")
	assert.Equal(t, "15m", got.IdleTimeout)
	assert.Equal(t, "whagent-phone-test", got.RequiredRole)
	assert.Contains(t, RequiredRoles(agents), "whagent-phone-test")
}
