package tools_test

import (
	"context"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/mcp/tools"
	"github.com/whale-net/everything/krill/mcpurl"
	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
	libauth "github.com/whale-net/everything/libs/go/auth"
)

var catalogPersonas = []string{"design", "ops", "spec", "work"}

// catalogReadOnlyTools is each persona's read-only tools, spelled out so that
// offering one more tool in read-only mode is always a deliberate edit.
var catalogReadOnlyTools = map[string][]string{
	"spec": {"get_feature_set_slice", "get_feature_slice", "get_requirement_slice", "get_product_slice"},
	"design": {
		"get_scope", "list_products", "get_product_current_state", "list_personas", "list_non_goals",
		"list_void_events", "list_non_goal_promotions", "list_protecting_decisions", "list_entity_notes",
		"get_design_session", "get_design_session_slice", "list_open_questions", "list_product_design_sessions",
		"get_milestone", "list_milepebbles", "list_product_delivery", "get_milestone_status",
		"get_milestone_status_history", "get_delivery_breakdown", "get_task", "list_tasks",
	},
	"work": {
		"get_scope", "list_products", "get_milestone", "list_milepebbles", "list_product_delivery",
		"get_milestone_status", "get_milestone_status_history", "get_task", "list_tasks",
		"list_product_tasks", "get_product_task_progress", "count_product_tasks",
	},
	"ops": {
		"list_claimed_tasks", "list_cancelled_tasks", "list_open_notes", "list_escalated_tasks",
		"count_claimed_tasks", "count_cancelled_tasks", "count_escalated_tasks", "count_open_notes",
		"console_overview_counts",
	},
}

var operatorTaskActions = []string{"requeue_task", "release_task", "cancel_task", "escalate_task"}

// catalogFixture's store has no database: listing tools and refusing calls
// never reach it, and a call that did would panic.
type catalogFixture struct {
	entities  *store.Store
	querier   *slice.Querier
	assembler *work.Assembler
}

func newCatalogFixture() catalogFixture {
	entities := store.New(nil)
	querier := slice.NewQuerier(entities)
	return catalogFixture{entities, querier, work.NewAssembler(entities.Tasks(), querier)}
}

func (fx catalogFixture) catalog() *tools.Catalog {
	return tools.NewCatalog(fx.entities, nil, fx.assembler, fx.querier)
}

// connectCatalogServer connects a client whose credential carries persona.
func connectCatalogServer(t *testing.T, srv *mcp.Server, persona string) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	srv.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			// Every request type has an Extra field, but the interface has no setter.
			reflect.ValueOf(req).Elem().FieldByName("Extra").Set(reflect.ValueOf(&mcp.RequestExtra{
				TokenInfo: &sdkauth.TokenInfo{UserID: "caller-1", Extra: map[string]any{libauth.TokenInfoPersonaKey: persona}},
			}))
			return next(ctx, method, req)
		}
	})
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	_, err := srv.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func listCatalogTools(t *testing.T, cs *mcp.ClientSession) []*mcp.Tool {
	t.Helper()
	var out []*mcp.Tool
	for tool, err := range cs.Tools(context.Background(), nil) {
		require.NoError(t, err)
		out = append(out, tool)
	}
	return out
}

func catalogToolNames(all []*mcp.Tool) []string {
	var names []string
	for _, tool := range all {
		names = append(names, tool.Name)
	}
	return names
}

func takesCatalogSession(t *testing.T, tool *mcp.Tool) bool {
	t.Helper()
	raw, err := json.Marshal(tool.InputSchema)
	require.NoError(t, err)
	return strings.Contains(string(raw), `"krill_session_id"`)
}

// surfaceTools lists what each persona's bundle puts on a server of its own.
func (fx catalogFixture) surfaceTools(t *testing.T) map[string][]*mcp.Tool {
	t.Helper()
	out := map[string][]*mcp.Tool{}
	for persona, register := range map[string]func(*server.Registry){
		"spec": func(reg *server.Registry) { tools.RegisterAll(reg, fx.querier) },
		"design": func(reg *server.Registry) {
			tools.RegisterDesignSurface(reg, fx.entities, nil, fx.assembler, fx.querier)
		},
		"work": func(reg *server.Registry) { tools.RegisterWorkAll(reg, fx.entities, nil, fx.assembler, fx.querier) },
		"ops":  func(reg *server.Registry) { tools.RegisterOpsSurface(reg, fx.entities, nil, fx.assembler) },
	} {
		srv := server.New()
		register(server.NewRegistry(srv))
		out[persona] = listCatalogTools(t, connectCatalogServer(t, srv, "swarm_operator"))
	}
	return out
}

func catalogFilter(t *testing.T, personas []string, readOnly bool) mcpurl.Filter {
	t.Helper()
	var parts []string
	if len(personas) > 0 {
		parts = append(parts, "personas="+strings.Join(personas, ","))
	}
	if readOnly {
		parts = append(parts, "mode=readonly")
	}
	f, err := mcpurl.ParseFilter(strings.Join(parts, "&"))
	require.NoError(t, err)
	return f
}

func TestCatalog_EveryFilterServesExactlyItsSet(t *testing.T) {
	fx := newCatalogFixture()
	catalog := fx.catalog()
	surfaces := fx.surfaceTools(t)

	everyTool := map[string]bool{"get_scope": true, "list_products": true, "init_session": true}
	for _, all := range surfaces {
		for _, tool := range all {
			everyTool[tool.Name] = true
		}
	}

	for bits := 0; bits < 1<<len(catalogPersonas); bits++ {
		var named []string
		for i, persona := range catalogPersonas {
			if bits&(1<<i) != 0 {
				named = append(named, persona)
			}
		}
		for _, readOnly := range []bool{false, true} {
			f := catalogFilter(t, named, readOnly)
			t.Run("?"+f.Query(), func(t *testing.T) {
				included := named
				if len(included) == 0 {
					included = catalogPersonas
				}
				want := map[string]bool{"get_scope": true, "list_products": true}
				needsSession := false
				for _, persona := range included {
					if readOnly {
						for _, name := range catalogReadOnlyTools[persona] {
							want[name] = true
						}
						continue
					}
					for _, tool := range surfaces[persona] {
						want[tool.Name] = true
						needsSession = needsSession || takesCatalogSession(t, tool)
					}
				}
				if needsSession {
					want["init_session"] = true
				}

				cs := connectCatalogServer(t, catalog.Server(f), "swarm_operator")
				listed := listCatalogTools(t, cs)
				got := catalogToolNames(listed)

				var wantNames []string
				for name := range want {
					wantNames = append(wantNames, name)
				}
				// ElementsMatch counts, so a tool listed twice fails too.
				assert.ElementsMatch(t, wantNames, got)

				if readOnly {
					assert.NotContains(t, got, "init_session")
					assert.NotContains(t, got, "get_backlog")
					for _, tool := range listed {
						assert.False(t, takesCatalogSession(t, tool), "%s takes a session", tool.Name)
					}
				}

				for name := range everyTool {
					if want[name] {
						continue
					}
					_, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{}})
					assert.ErrorContains(t, err, "unknown tool", "%s is not in this set", name)
				}
			})
		}
	}
}

// personaTools is the exact tool set each persona filter adds to get_scope and
// list_products. Spelled out rather than derived, so moving a registration
// between bundles cannot change what a client sees unnoticed.
var personaTools = map[string][]string{
	"spec": {
		"get_feature_set_slice", "get_feature_slice", "get_requirement_slice", "get_product_slice",
	},
	"design": {
		"init_session", "get_scope",
		"create_product", "create_feature_set", "create_load_bearing_decision", "create_persona",
		"create_non_goal", "create_feature", "create_requirement",
		"amend_product", "amend_feature_set", "amend_feature", "amend_requirement", "amend_persona",
		"amend_non_goal", "amend_load_bearing_decision", "amend_milestone", "amend_milepebble",
		"amend_deferral", "reparent_feature", "amend_note",
		"void_entity", "list_void_events",
		"withdraw_delivers", "withdraw_must_not_foreclose",
		"resolve_non_goal", "list_non_goal_promotions",
		"list_products", "set_product_current_state", "get_product_current_state",
		"list_personas", "list_non_goals",
		"open_design_session", "append_revision_event", "propose_entities", "get_design_session",
		"get_design_session_slice", "list_open_questions", "list_product_design_sessions",
		"create_milestone", "set_fr_budget", "set_milestone_notes", "add_delivers",
		"add_must_not_foreclose", "add_deferral", "add_ships_alongside", "get_milestone",
		"create_milepebble", "add_milepebble_scope", "add_discovered_scope", "list_milepebbles",
		"list_product_delivery",
		"set_milestone_status", "get_milestone_status", "get_milestone_status_history",
		"mark_delivered_item_shipped", "get_delivery_breakdown",
		"move_delivery_scope", "get_backlog",
		"abandon_milestone",
		"add_lb_protects", "withdraw_lb_protects", "list_protecting_decisions",
		"get_task", "list_tasks", "abandon_task",
		"list_entity_notes",
	},
	"work": {
		"init_session", "get_scope", "list_products", "get_milestone", "list_milepebbles",
		"list_product_delivery", "get_milestone_status", "get_milestone_status_history",
		"create_task", "declare_task_dependencies", "get_task", "list_tasks", "list_product_tasks",
		"get_product_task_progress", "count_product_tasks", "claim_task", "heartbeat_task",
		"complete_task", "abandon_task", "record_note", "transition_note_lifecycle",
	},
	"ops": {
		"list_claimed_tasks", "list_cancelled_tasks", "list_open_notes", "list_escalated_tasks",
		"count_claimed_tasks", "count_cancelled_tasks", "count_escalated_tasks", "count_open_notes",
		"console_overview_counts",
		"cancel_task", "release_task", "escalate_task", "requeue_task",
	},
}

func TestCatalog_PersonaSetsArePinned(t *testing.T) {
	catalog := newCatalogFixture().catalog()
	for persona, own := range personaTools {
		want := map[string]bool{"get_scope": true, "list_products": true}
		if persona != "spec" {
			want["init_session"] = true
		}
		for _, name := range own {
			want[name] = true
		}
		got := catalogToolNames(listCatalogTools(t, connectCatalogServer(t, catalog.Server(catalogFilter(t, []string{persona}, false)), "swarm_operator")))
		assert.ElementsMatch(t, slices.Collect(maps.Keys(want)), got, persona)
	}
}

func TestCatalog_SessionToolFollowsTheSet(t *testing.T) {
	catalog := newCatalogFixture().catalog()
	for persona, want := range map[string]bool{"spec": false, "design": true, "work": true, "ops": true} {
		got := catalogToolNames(listCatalogTools(t, connectCatalogServer(t, catalog.Server(catalogFilter(t, []string{persona}, false)), "swarm_operator")))
		assert.Equal(t, want, slices.Contains(got, "init_session"), persona)
	}
}

func TestCatalog_OperatorTaskActionsAreOnlyInOps(t *testing.T) {
	catalog := newCatalogFixture().catalog()
	for _, persona := range catalogPersonas {
		got := catalogToolNames(listCatalogTools(t, connectCatalogServer(t, catalog.Server(catalogFilter(t, []string{persona}, false)), "swarm_operator")))
		for _, action := range operatorTaskActions {
			assert.Equal(t, persona == "ops", slices.Contains(got, action), "%s in %s", action, persona)
		}
	}
}

// A tool means the same thing wherever it is offered. This also catches two
// different tools sharing a name, which a by-name union would hide.
func TestCatalog_ToolsAreIdenticalInEverySet(t *testing.T) {
	fx := newCatalogFixture()
	unfiltered := map[string]*mcp.Tool{}
	for _, tool := range listCatalogTools(t, connectCatalogServer(t, fx.catalog().Server(mcpurl.Filter{}), "swarm_operator")) {
		unfiltered[tool.Name] = tool
	}
	for persona, all := range fx.surfaceTools(t) {
		for _, tool := range all {
			assert.Equal(t, tool, unfiltered[tool.Name], "%s in %s", tool.Name, persona)
		}
	}
}

func TestCatalog_ServerIsCachedPerFilter(t *testing.T) {
	catalog := newCatalogFixture().catalog()
	a := catalog.Server(catalogFilter(t, []string{"work", "spec"}, false))
	assert.Same(t, a, catalog.Server(catalogFilter(t, []string{"spec", "work", "spec"}, false)))
	assert.NotSame(t, a, catalog.Server(catalogFilter(t, []string{"spec", "work"}, true)))
	assert.NotSame(t, catalog.Server(mcpurl.Filter{}), catalog.Server(catalogFilter(t, catalogPersonas, false)))
}

func TestCatalog_KeepsPersonaChecks(t *testing.T) {
	const scope = "00000000-0000-0000-0000-000000000001"
	cs := connectCatalogServer(t, newCatalogFixture().catalog().Server(mcpurl.Filter{}), "reader")
	call := func(name string, args map[string]any) string {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		require.NoError(t, err)
		require.True(t, res.IsError)
		raw, err := json.Marshal(res.Content)
		require.NoError(t, err)
		return string(raw)
	}
	assert.Contains(t, call("init_session", nil), "forbidden", "a reader may not write")
	assert.Contains(t, call("count_claimed_tasks", map[string]any{"scope_id": scope}), "forbidden", "a reader may not use the ops console")
	assert.NotContains(t, call("list_products", map[string]any{"scope_id": "not-a-uuid"}), "forbidden", "a reader may read")
}

// Every Register function in this package must be reachable from a persona
// bundle. A tool added without choosing a set would otherwise be offered
// nowhere, not even at the unfiltered endpoint.
func TestEveryToolIsInAPersonaSet(t *testing.T) {
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)

	calls := map[string][]string{} // function -> package functions it mentions
	registers := map[string]bool{} // functions calling server.Register*
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file, nil, 0)
		require.NoError(t, err)
		for _, decl := range parsed.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			name := fn.Name.Name
			ast.Inspect(fn, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.SelectorExpr:
					pkg, _ := n.X.(*ast.Ident)
					if pkg != nil && pkg.Name == "server" && strings.HasPrefix(n.Sel.Name, "Register") {
						registers[name] = true
					}
					if pkg != nil && pkg.Name == "mcp" {
						assert.NotEqual(t, "AddTool", n.Sel.Name, "%s: register tools through ../server", name)
					}
				case *ast.Ident:
					calls[name] = append(calls[name], n.Name)
				}
				return true
			})
		}
	}
	require.Greater(t, len(registers), 50, "the scan found too few tools; is the package source in the test's data?")

	reachable := map[string]bool{}
	var visit func(string)
	visit = func(name string) {
		if reachable[name] {
			return
		}
		reachable[name] = true
		for _, callee := range calls[name] {
			if _, isFunc := calls[callee]; isFunc {
				visit(callee)
			}
		}
	}
	for _, bundle := range []string{"RegisterAll", "RegisterDesignSurface", "RegisterWorkAll", "RegisterOpsSurface"} {
		visit(bundle)
	}
	for name := range registers {
		assert.True(t, reachable[name], "%s registers a tool that is in no persona set", name)
	}
}
