package main

import (
	"context"
	"reflect"
	"testing"

	sdkauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
	"github.com/whale-net/everything/libs/go/auth"
)

// originalMountTools is the exact tool set clients of each original mount
// rely on. Spelled out rather than derived, so moving a registration between
// bundles cannot change a mount unnoticed.
var originalMountTools = map[string][]string{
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

// asMountOperator stands in for the bearer check the HTTP transport performs.
func asMountOperator(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		// Every request type has an Extra field, but the interface has no setter.
		reflect.ValueOf(req).Elem().FieldByName("Extra").Set(reflect.ValueOf(&mcp.RequestExtra{
			TokenInfo: &sdkauth.TokenInfo{UserID: "operator-1", Extra: map[string]any{auth.TokenInfoPersonaKey: "swarm_operator"}},
		}))
		return next(ctx, method, req)
	}
}

func listMountTools(t *testing.T, srv *mcp.Server) []*mcp.Tool {
	t.Helper()
	ctx := context.Background()
	srv.AddReceivingMiddleware(asMountOperator)
	serverTransport, clientTransport := mcp.NewInMemoryTransports()
	_, err := srv.Connect(ctx, serverTransport, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.0.1"}, nil).Connect(ctx, clientTransport, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })

	var out []*mcp.Tool
	for tool, err := range cs.Tools(ctx, nil) {
		require.NoError(t, err)
		out = append(out, tool)
	}
	return out
}

func TestOriginalMounts_ServeExactlyTheirPinnedTools(t *testing.T) {
	entities := store.New(nil)
	querier := slice.NewQuerier(entities)
	m := newMounts(entities, nil, querier, work.NewAssembler(entities.Tasks(), querier))

	for name, srv := range map[string]*mcp.Server{"spec": m.spec, "design": m.design, "work": m.work, "ops": m.ops} {
		t.Run(name, func(t *testing.T) {
			var got []string
			for _, tool := range listMountTools(t, srv) {
				got = append(got, tool.Name)
			}
			assert.ElementsMatch(t, originalMountTools[name], got)
		})
	}
}
