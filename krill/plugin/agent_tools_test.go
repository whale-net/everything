// Package plugin_test checks the krill plugins' files against the server they
// connect to.
//
// An agent's `tools:` list is an allowlist, and Claude Code ignores an entry
// that matches nothing. A renamed tool or connection therefore takes tools
// away from an agent without any error, and a wildcard on the krill connection
// hands it the operator-only tools. These tests read the committed files and
// ask the real tool catalog what each connection offers.
package plugin_test

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/whale-net/everything/krill/mcp/tools"
	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
	"github.com/whale-net/everything/libs/go/auth"
)

// repoFile resolves a repository path through Bazel runfiles.
func repoFile(t *testing.T, rel string) string {
	t.Helper()
	p, err := runfiles.Rlocation("_main/" + rel)
	require.NoError(t, err)
	_, err = os.Stat(p)
	require.NoErrorf(t, err, "%s is not a data dependency of this test", rel)
	return p
}

func pluginRoot(t *testing.T) string {
	t.Helper()
	return filepath.Dir(filepath.Dir(repoFile(t, "krill/plugin/user/.mcp.json")))
}

// asOperator stands in for the bearer check the HTTP transport performs.
func asOperator(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		reflect.ValueOf(req).Elem().FieldByName("Extra").Set(reflect.ValueOf(&mcp.RequestExtra{
			TokenInfo: &sdkauth.TokenInfo{UserID: "iss|sub", Extra: map[string]any{auth.TokenInfoPersonaKey: "swarm_operator"}},
		}))
		return next(ctx, method, req)
	}
}

// servedTools returns the names of the tools /mcp?<query> offers. No database:
// listing tools never queries.
func servedTools(t *testing.T, query string) []string {
	t.Helper()
	filter, err := mcpurl.ParseFilter(query)
	require.NoError(t, err)
	entities := store.New(nil)
	querier := slice.NewQuerier(entities)
	srv := tools.NewCatalog(entities, nil, work.NewAssembler(entities.Tasks(), querier), querier).Server(filter)
	srv.AddReceivingMiddleware(asOperator)

	ctx := t.Context()
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	_, err = srv.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	defer cs.Close()

	var names []string
	for tool, err := range cs.Tools(ctx, nil) {
		require.NoError(t, err)
		names = append(names, tool.Name)
	}
	require.NotEmpty(t, names)
	return names
}

// operatorOnlyTools are the tools that only the ops set offers.
func operatorOnlyTools(t *testing.T) []string {
	t.Helper()
	others := servedTools(t, "personas=spec,design,work")
	only := slices.DeleteFunc(servedTools(t, "personas=ops"), func(name string) bool {
		return slices.Contains(others, name)
	})
	require.Contains(t, only, "release_task")
	return only
}

// toolRules is what an agent's tools list is checked against. Names are the
// full ones an agent sees, such as mcp__plugin_krill_krill__get_task.
type toolRules struct {
	prefix       string // the plugin's own part of every tool name
	provided     []string
	operatorOnly []string
}

func newToolRules(t *testing.T, plugin string, servers map[string]string) toolRules {
	t.Helper()
	rules := toolRules{prefix: "mcp__plugin_" + plugin + "_"}
	operatorOnly := operatorOnlyTools(t)
	for name, rawURL := range servers {
		_, query, _ := strings.Cut(rawURL, "?")
		for _, tool := range servedTools(t, query) {
			full := rules.prefix + name + "__" + tool
			rules.provided = append(rules.provided, full)
			if slices.Contains(operatorOnly, tool) {
				rules.operatorOnly = append(rules.operatorOnly, full)
			}
		}
	}
	return rules
}

// problems returns what is wrong with one agent file's tools list.
func (r toolRules) problems(doc string) []string {
	list, err := agentTools(doc)
	if err != nil {
		return []string{err.Error()}
	}
	var out []string
	for _, entry := range list {
		granted := func(names []string) int {
			n := 0
			for _, name := range names {
				if matchesTool(entry, name) {
					n++
				}
			}
			return n
		}
		if granted(r.operatorOnly) > 0 {
			out = append(out, fmt.Sprintf("%s grants an operator-only tool", entry))
		}
		if strings.Contains(entry, "krill") && granted(r.provided) == 0 {
			out = append(out, fmt.Sprintf("%s names no tool the plugin provides", entry))
		}
	}
	return out
}

// matchesTool reports whether a tools entry grants the tool: by name, by a
// wildcard, or by naming only the connection.
func matchesTool(entry, tool string) bool {
	if ok, err := path.Match(entry, tool); err != nil || ok {
		return true // a pattern that cannot be read is treated as the widest one
	}
	server, _, _ := strings.Cut(strings.TrimPrefix(tool, "mcp__"), "__")
	return entry == "mcp__"+server
}

// agentTools returns the tools list in an agent file's frontmatter. A missing
// or empty list is an error: it gives the agent every tool there is.
func agentTools(doc string) ([]string, error) {
	rest, ok := strings.CutPrefix(doc, "---\n")
	if !ok {
		return nil, fmt.Errorf("no frontmatter")
	}
	frontmatter, _, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return nil, fmt.Errorf("unterminated frontmatter")
	}
	var fields struct {
		Tools yaml.Node `yaml:"tools"`
	}
	if err := yaml.Unmarshal([]byte(frontmatter), &fields); err != nil {
		return nil, fmt.Errorf("frontmatter: %w", err)
	}
	var list []string
	if fields.Tools.Kind == yaml.ScalarNode {
		for _, name := range strings.Split(fields.Tools.Value, ",") {
			list = append(list, strings.TrimSpace(name))
		}
	} else if err := fields.Tools.Decode(&list); err != nil && !fields.Tools.IsZero() {
		return nil, fmt.Errorf("tools: %w", err)
	}
	list = slices.DeleteFunc(list, func(name string) bool { return name == "" })
	if len(list) == 0 {
		return nil, fmt.Errorf("no tools list, which grants every tool")
	}
	return list, nil
}

func readAgents(t *testing.T) map[string]string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(pluginRoot(t), "user", "agents", "*.md"))
	require.NoError(t, err)
	require.NotEmpty(t, files)
	docs := map[string]string{}
	for _, file := range files {
		raw, err := os.ReadFile(file)
		require.NoError(t, err)
		docs[strings.TrimSuffix(filepath.Base(file), ".md")] = string(raw)
	}
	return docs
}

func TestAgentsGetOnlyToolsThePluginProvides(t *testing.T) {
	rules := newToolRules(t, "krill", manifestServers(t, "krill/plugin/user/.mcp.json"))
	require.NotEmpty(t, rules.operatorOnly)
	for name, doc := range readAgents(t) {
		assert.Empty(t, rules.problems(doc), name)
	}
}

// Shows that each way of breaking a tools list is caught.
func TestToolRules_CatchEveryBrokenList(t *testing.T) {
	rules := newToolRules(t, "krill", map[string]string{"krill": "https://krill.example.test/mcp"})
	doc := func(tools string) string { return "---\nname: x\n" + tools + "\n---\n\nbody\n" }

	for name, tc := range map[string]struct{ tools, problem string }{
		"operator tool by name":    {"tools: [Read, mcp__plugin_krill_krill__release_task]", "operator-only"},
		"wildcard on connection":   {"tools: [Read, mcp__plugin_krill_krill__*]", "operator-only"},
		"wildcard on part of name": {"tools: [mcp__plugin_krill_krill__list_*]", "operator-only"},
		"whole connection":         {"tools: [mcp__plugin_krill_krill]", "operator-only"},
		"every MCP tool":           {"tools: [mcp__*]", "operator-only"},
		"every tool":               {`tools: ["*"]`, "operator-only"},
		"comma-separated string":   {"tools: Read, mcp__plugin_krill_krill__*", "operator-only"},
		"block list":               {"tools:\n  - Read\n  - mcp__plugin_krill_krill__cancel_task", "operator-only"},
		"no list":                  {"description: y", "no tools list"},
		"empty list":               {"tools: []", "no tools list"},
		"empty value":              {"tools:", "no tools list"},
		"unknown tool":             {"tools: [mcp__plugin_krill_krill__get_tsak]", "names no tool"},
		"unknown connection":       {"tools: [mcp__plugin_krill_krill-prod__get_task]", "names no tool"},
		"another plugin":           {"tools: [mcp__plugin_krill-readonly_krill-readonly__get_task]", "names no tool"},
		"not a plugin tool":        {"tools: [mcp__krill__get_task]", "names no tool"},
	} {
		t.Run(name, func(t *testing.T) {
			problems := rules.problems(doc(tc.tools))
			require.Len(t, problems, 1)
			assert.Contains(t, problems[0], tc.problem)
		})
	}
	assert.Empty(t, rules.problems(doc("tools: [Read, mcp__plugin_krill_krill__get_task, mcp__tilt-mcp__tilt_logs]")))
}

// Each agent's instructions tell it to call these.
func TestAgentsHaveTheToolsTheirInstructionsCall(t *testing.T) {
	agents := readAgents(t)
	for agent, needs := range map[string][]string{
		"producer":         {"init_session", "open_design_session", "append_revision_event", "create_feature", "create_requirement", "propose_entities", "amend_requirement", "create_milestone", "add_delivers", "set_milestone_status", "get_product_slice"},
		"architect":        {"init_session", "append_revision_event", "get_design_session_slice", "list_open_questions", "get_milestone", "get_product_slice"},
		"reviewer":         {"init_session", "append_revision_event", "get_design_session_slice", "list_open_questions", "get_milestone"},
		"stakeholder":      {"get_design_session", "get_design_session_slice"},
		"help":             {"get_design_session", "list_open_questions", "get_task", "list_tasks"},
		"planner":          {"init_session", "get_feature_set_slice", "get_milestone_status_history", "add_delivers", "move_delivery_scope", "set_milestone_status", "create_task", "declare_task_dependencies", "list_tasks", "transition_note_lifecycle"},
		"worker":           {"init_session", "claim_task", "heartbeat_task", "complete_task", "abandon_task", "record_note", "get_task", "get_requirement_slice"},
		"validator":        {"init_session", "claim_task", "complete_task", "abandon_task", "record_note", "get_task"},
		"mergepush":        {"get_task"},
		"system-validator": {"init_session", "get_task", "list_tasks", "get_milestone", "get_feature_set_slice", "record_note"},
		"quick-task":       {"get_scope", "list_products", "get_product_slice"},
	} {
		list, err := agentTools(agents[agent])
		require.NoError(t, err, agent)
		for _, tool := range needs {
			assert.Contains(t, list, "mcp__plugin_krill_krill__"+tool, agent)
		}
		delete(agents, agent)
	}
	assert.Empty(t, agents, "add the new agent's tools above")
}

// A lane only moves through claim_task and complete_task, so every path that
// does a task's work must mint a session and claim before acting.
func TestClaimInstructionsStayInPlace(t *testing.T) {
	root := pluginRoot(t)
	for file, wants := range map[string][]string{
		"user/skills/implement/SKILL.md": {"init_session"},
		"user/skills/work-task/SKILL.md": {"init_session", "claim_task", "complete_task"},
		"user/agents/worker.md":          {"init_session", "claim_task", "complete_task"},
		"user/agents/validator.md":       {"init_session", "claim_task", "complete_task"},
		"user/agents/quick-task.md":      {"work-task"},
	} {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
		require.NoError(t, err)
		_, body, _ := strings.Cut(strings.TrimPrefix(string(raw), "---\n"), "\n---\n")
		for _, want := range wants {
			assert.Contains(t, body, want, file)
		}
	}
}
