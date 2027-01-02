// This file (issue #2869, FR4, NFR6) is M5's console query MCP surface:
// the home for every console read tool this milestone adds, registered on
// the operator surface (RegisterOpsSurface) via server.RegisterOpsRead --
// PersonaSwarmOperator only.
// This task ships list_claimed_tasks (FR4), mirroring
// krill/api/handlers/console.go's HTTP surface for the same capability
// 1:1 (LB7) by reusing its exported wire types rather than an MCP-local
// mirror. list_open_notes (issue #2874, FR12) is the sibling read tool
// over store.TaskStore.ListOpenNotes, mirroring
// krill/api/handlers/console.go's ListOpenNotesHandler the same way.
// list_cancelled_tasks (issue #2873, FR10) and list_escalated_tasks (issue
// #2875, FR5) are the same shape again, over ListCancelledTasks/
// ListEscalatedTasks respectively -- list_escalated_tasks is this
// milestone's headline query, "what is stuck and why" in one call.
package tools

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/whale-net/everything/krill/api/handlers"
	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/store"
)

// parseConsoleFilter turns the two optional narrowing arguments every
// console queue read shares into the store's ConsoleFilter. An empty
// string means "not narrowed", so the read stays exactly as wide as it
// was before the filters existed.
func parseConsoleFilter(productID, milestoneID string) (store.ConsoleFilter, error) {
	var filter store.ConsoleFilter
	if productID != "" {
		id, err := uuid.Parse(productID)
		if err != nil {
			return store.ConsoleFilter{}, fmt.Errorf("product_id: invalid or missing UUID")
		}
		filter.ProductID = &id
	}
	if milestoneID != "" {
		id, err := uuid.Parse(milestoneID)
		if err != nil {
			return store.ConsoleFilter{}, fmt.Errorf("milestone_id: invalid or missing UUID")
		}
		filter.MilestoneID = &id
	}
	return filter, nil
}

// listClaimedTasksInput is list_claimed_tasks' argument schema (FR4).
// ScopeID is explicit input, not session-derived -- this is a read tool
// (NFR6's gate is write-only), mirroring GET /console/claimed's own
// required scope_id query parameter, since this query has no single
// entity to resolve scope from.
type listClaimedTasksInput struct {
	ScopeID     string `json:"scope_id" jsonschema:"The scope to query, as a UUID string (NFR1)."`
	ProductID   string `json:"product_id,omitempty" jsonschema:"Optional product to narrow to; absent returns every product's rows in the scope."`
	MilestoneID string `json:"milestone_id,omitempty" jsonschema:"Optional milestone or milepebble to narrow to; a milestone includes its milepebbles' rows."`
	PageSize    int    `json:"page_size,omitempty" jsonschema:"Optional page size, up to the server-enforced maximum (NFR6); absent or zero applies the default."`
	PageToken   string `json:"page_token,omitempty" jsonschema:"Optional continuation token from a prior page's next_token (NFR6)."`
}

// listClaimedTasksOutput mirrors krill/api/handlers/console.go's HTTP
// response for the same query 1:1 (LB7), reusing its exported
// handlers.ClaimedTaskWire rather than a bespoke MCP-local shape.
type listClaimedTasksOutput struct {
	Tasks     []handlers.ClaimedTaskWire `json:"tasks"`
	NextToken string                     `json:"next_token,omitempty"`
}

// RegisterListClaimedTasks registers list_claimed_tasks (FR4): every
// currently-claimed task in a scope -- claimant, claimed-since, current
// lane, lease expiry, attempt count, title, and delivery reference -- via
// store.TaskStore.ListClaimedTasks, mirroring
// krill/api/handlers/console.go's ListClaimedTasksHandler for the same
// capability. Registered via server.RegisterOpsRead -- PersonaSwarmOperator
// only.
func RegisterListClaimedTasks(reg *server.Registry, tasks store.TaskStore) {
	server.RegisterOpsRead(reg, &mcp.Tool{
		Name:        "list_claimed_tasks",
		Description: "Return every currently-claimed task in a scope: claimant, claimed-since, current lane, lease expiry, attempt count, title, and delivery reference (FR4). Bounded and continuable (NFR6).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listClaimedTasksInput) (*mcp.CallToolResult, listClaimedTasksOutput, error) {
		var zero listClaimedTasksOutput

		scopeID, err := uuid.Parse(in.ScopeID)
		if err != nil {
			return nil, zero, fmt.Errorf("scope_id: invalid or missing UUID")
		}

		filter, err := parseConsoleFilter(in.ProductID, in.MilestoneID)
		if err != nil {
			return nil, zero, err
		}

		page, err := tasks.ListClaimedTasks(ctx, store.ListClaimedTasksParams{
			ScopeID:       scopeID,
			ConsoleFilter: filter,
			Page: store.PageParams{
				PageSize:          in.PageSize,
				ContinuationToken: in.PageToken,
			},
		})
		if err != nil {
			return nil, zero, err
		}

		out := listClaimedTasksOutput{
			Tasks:     make([]handlers.ClaimedTaskWire, len(page.Items)),
			NextToken: page.NextToken,
		}
		for i, row := range page.Items {
			out.Tasks[i] = handlers.ToClaimedTaskWire(row)
		}
		return nil, out, nil
	})
}

// listCancelledTasksInput is list_cancelled_tasks' argument schema (FR10,
// issue #2873) -- mirrors listClaimedTasksInput's own shape: ScopeID is
// explicit input, not session-derived, since this is a read tool (NFR6's
// gate is write-only).
type listCancelledTasksInput struct {
	ScopeID     string `json:"scope_id" jsonschema:"The scope to query, as a UUID string (NFR1)."`
	ProductID   string `json:"product_id,omitempty" jsonschema:"Optional product to narrow to; absent returns every product's rows in the scope."`
	MilestoneID string `json:"milestone_id,omitempty" jsonschema:"Optional milestone or milepebble to narrow to; a milestone includes its milepebbles' rows."`
	PageSize    int    `json:"page_size,omitempty" jsonschema:"Optional page size, up to the server-enforced maximum (NFR6); absent or zero applies the default."`
	PageToken   string `json:"page_token,omitempty" jsonschema:"Optional continuation token from a prior page's next_token (NFR6)."`
}

// listCancelledTasksOutput mirrors krill/api/handlers/console.go's HTTP
// response for the same query 1:1 (LB7), reusing its exported
// handlers.CancelledTaskWire rather than a bespoke MCP-local shape.
type listCancelledTasksOutput struct {
	Tasks     []handlers.CancelledTaskWire `json:"tasks"`
	NextToken string                       `json:"next_token,omitempty"`
}

// RegisterListCancelledTasks registers list_cancelled_tasks (FR10, issue
// #2873): every cancelled task in a scope -- title, delivery reference,
// and the cancellation's own acting/on-behalf-of subjects and timestamp --
// via store.TaskStore.ListCancelledTasks, mirroring
// krill/api/handlers/console.go's ListCancelledTasksHandler for the same
// capability. Registered via server.RegisterOpsRead -- PersonaSwarmOperator
// only.
func RegisterListCancelledTasks(reg *server.Registry, tasks store.TaskStore) {
	server.RegisterOpsRead(reg, &mcp.Tool{
		Name:        "list_cancelled_tasks",
		Description: "Return every cancelled (dead-lettered) task in a scope: title, delivery reference, and who cancelled it (FR10). Bounded and continuable (NFR6).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listCancelledTasksInput) (*mcp.CallToolResult, listCancelledTasksOutput, error) {
		var zero listCancelledTasksOutput

		scopeID, err := uuid.Parse(in.ScopeID)
		if err != nil {
			return nil, zero, fmt.Errorf("scope_id: invalid or missing UUID")
		}

		filter, err := parseConsoleFilter(in.ProductID, in.MilestoneID)
		if err != nil {
			return nil, zero, err
		}

		page, err := tasks.ListCancelledTasks(ctx, store.ListCancelledTasksParams{
			ScopeID:       scopeID,
			ConsoleFilter: filter,
			Page: store.PageParams{
				PageSize:          in.PageSize,
				ContinuationToken: in.PageToken,
			},
		})
		if err != nil {
			return nil, zero, err
		}

		out := listCancelledTasksOutput{
			Tasks:     make([]handlers.CancelledTaskWire, len(page.Items)),
			NextToken: page.NextToken,
		}
		for i, row := range page.Items {
			out.Tasks[i] = handlers.ToCancelledTaskWire(row)
		}
		return nil, out, nil
	})
}

// listOpenNotesInput is list_open_notes' argument schema (FR12). ScopeID is
// explicit input, not session-derived -- mirrors listClaimedTasksInput's own
// posture for the same reason (see its own doc comment).
type listOpenNotesInput struct {
	ScopeID     string `json:"scope_id" jsonschema:"The scope to query, as a UUID string (NFR1)."`
	ProductID   string `json:"product_id,omitempty" jsonschema:"Optional product to narrow to; a note on a spec entity counts when that entity belongs to the product."`
	MilestoneID string `json:"milestone_id,omitempty" jsonschema:"Optional milestone or milepebble to narrow to; a note on a spec entity has none and is excluded."`
	Kind        string `json:"kind,omitempty" jsonschema:"Optional note kind to narrow to, e.g. scope-note or deploy; absent returns every kind. An unrecognised kind is rejected."`
	PageSize    int    `json:"page_size,omitempty" jsonschema:"Optional page size, up to the server-enforced maximum (NFR6); absent or zero applies the default."`
	PageToken   string `json:"page_token,omitempty" jsonschema:"Optional continuation token from a prior page's next_token (NFR6)."`
}

// listOpenNotesOutput mirrors krill/api/handlers/console.go's HTTP response
// for the same query 1:1 (LB7), reusing its exported handlers.OpenNoteWire
// rather than a bespoke MCP-local shape.
type listOpenNotesOutput struct {
	Notes     []handlers.OpenNoteWire `json:"notes"`
	NextToken string                  `json:"next_token,omitempty"`
}

// RegisterListOpenNotes registers list_open_notes (FR12): every note still
// at NoteLifecycleStatusNoted in a scope, across both target shapes a note
// can name, via store.TaskStore.ListOpenNotes, mirroring
// krill/api/handlers/console.go's ListOpenNotesHandler for the same
// capability. Registered via server.RegisterOpsRead -- PersonaSwarmOperator
// only.
func RegisterListOpenNotes(reg *server.Registry, tasks store.TaskStore) {
	server.RegisterOpsRead(reg, &mcp.Tool{
		Name:        "list_open_notes",
		Description: "Return every note still at 'noted' in a scope -- body, kind, and the identifying context of whichever task or spec-axis entity it targets (FR12). Bounded and continuable (NFR6).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listOpenNotesInput) (*mcp.CallToolResult, listOpenNotesOutput, error) {
		var zero listOpenNotesOutput

		scopeID, err := uuid.Parse(in.ScopeID)
		if err != nil {
			return nil, zero, fmt.Errorf("scope_id: invalid or missing UUID")
		}

		filter, err := parseConsoleFilter(in.ProductID, in.MilestoneID)
		if err != nil {
			return nil, zero, err
		}

		page, err := tasks.ListOpenNotes(ctx, store.ListOpenNotesParams{
			ScopeID:       scopeID,
			ConsoleFilter: filter,
			Kind:          store.NoteKind(in.Kind),
			Page: store.PageParams{
				PageSize:          in.PageSize,
				ContinuationToken: in.PageToken,
			},
		})
		if err != nil {
			return nil, zero, err
		}

		out := listOpenNotesOutput{
			Notes:     make([]handlers.OpenNoteWire, len(page.Items)),
			NextToken: page.NextToken,
		}
		for i, row := range page.Items {
			out.Notes[i] = handlers.ToOpenNoteWire(row)
		}
		return nil, out, nil
	})
}

// listEscalatedTasksInput is list_escalated_tasks' argument schema (FR5,
// issue #2875) -- mirrors listClaimedTasksInput's own shape: ScopeID is
// explicit input, not session-derived, since this is a read tool (NFR6's
// gate is write-only).
type listEscalatedTasksInput struct {
	ScopeID     string `json:"scope_id" jsonschema:"The scope to query, as a UUID string (NFR1)."`
	ProductID   string `json:"product_id,omitempty" jsonschema:"Optional product to narrow to; absent returns every product's rows in the scope."`
	MilestoneID string `json:"milestone_id,omitempty" jsonschema:"Optional milestone or milepebble to narrow to; a milestone includes its milepebbles' rows."`
	Reason      string `json:"reason,omitempty" jsonschema:"Optional escalation reason to narrow to: thrash-cap, attempt-cap or manual; absent returns every reason."`
	PageSize    int    `json:"page_size,omitempty" jsonschema:"Optional page size, up to the server-enforced maximum (NFR6); absent or zero applies the default."`
	PageToken   string `json:"page_token,omitempty" jsonschema:"Optional continuation token from a prior page's next_token (NFR6)."`
}

// listEscalatedTasksOutput mirrors krill/api/handlers/console.go's HTTP
// response for the same query 1:1 (LB7), reusing its exported
// handlers.EscalatedTaskWire rather than a bespoke MCP-local shape.
type listEscalatedTasksOutput struct {
	Tasks     []handlers.EscalatedTaskWire `json:"tasks"`
	NextToken string                       `json:"next_token,omitempty"`
}

// RegisterListEscalatedTasks registers list_escalated_tasks (FR5, issue
// #2875): every task with an active escalation in a scope -- its reason,
// the triggering counter/cap where automatic, lane, timestamp, acting
// subject, and summary history only (attempt count, failing-verdict
// count, most recent verdict, note count -- never the full attempt/
// verdict/note history inline, FR5/NFR6/#2851 Assumption 11) -- via
// store.TaskStore.ListEscalatedTasks, mirroring
// krill/api/handlers/console.go's ListEscalatedTasksHandler for the same
// capability. Registered via server.RegisterOpsRead -- PersonaSwarmOperator
// only.
func RegisterListEscalatedTasks(reg *server.Registry, tasks store.TaskStore) {
	server.RegisterOpsRead(reg, &mcp.Tool{
		Name:        "list_escalated_tasks",
		Description: "Return every task with an active escalation in a scope: reason (thrash-cap, attempt-cap, manual), triggering counter/cap where automatic, lane, timestamp, acting subject, title, delivery reference, and summary history only -- never the full attempt/verdict/note history inline (FR5). Bounded and continuable (NFR6).",
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in listEscalatedTasksInput) (*mcp.CallToolResult, listEscalatedTasksOutput, error) {
		var zero listEscalatedTasksOutput

		scopeID, err := uuid.Parse(in.ScopeID)
		if err != nil {
			return nil, zero, fmt.Errorf("scope_id: invalid or missing UUID")
		}

		filter, err := parseConsoleFilter(in.ProductID, in.MilestoneID)
		if err != nil {
			return nil, zero, err
		}

		var reason *store.EscalationReason
		if in.Reason != "" {
			parsed := store.EscalationReason(in.Reason)
			reason = &parsed
		}

		page, err := tasks.ListEscalatedTasks(ctx, store.ListEscalatedTasksParams{
			ScopeID:       scopeID,
			ConsoleFilter: filter,
			Reason:        reason,
			Page: store.PageParams{
				PageSize:          in.PageSize,
				ContinuationToken: in.PageToken,
			},
		})
		if err != nil {
			return nil, zero, err
		}

		out := listEscalatedTasksOutput{
			Tasks:     make([]handlers.EscalatedTaskWire, len(page.Items)),
			NextToken: page.NextToken,
		}
		for i, row := range page.Items {
			out.Tasks[i] = handlers.ToEscalatedTaskWire(row)
		}
		return nil, out, nil
	})
}
