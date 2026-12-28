package tools

import (
	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
)

// RegisterWorkAll registers the whole work surface against reg: the task
// lifecycle, plus the ungated reads that resolve the product and milestone a
// task belongs to. Design-session authoring and milestone or delivery writes
// stay out of it. It is the catalog's work persona.
func RegisterWorkAll(reg *server.Registry, entities *store.Store, sessions store.SessionStore, assembler *work.Assembler, querier *slice.Querier) {
	// Ungated discovery. A persona holding a task or milestone id cannot use
	// it without resolving the product it belongs to.
	RegisterInitSession(reg, sessions, entities.Scopes())
	RegisterGetScope(reg, entities.Scopes())
	RegisterListProducts(reg, entities.Products())
	RegisterGetMilestone(reg, entities.MilestoneAuthoring())
	RegisterListMilepebbles(reg, entities.MilestoneAuthoring())
	RegisterListProductDelivery(reg, entities.Products(), querier)
	RegisterGetMilestoneStatus(reg, entities.MilestoneStatus())
	RegisterGetMilestoneStatusHistory(reg, entities.MilestoneStatus())

	// The task-lifecycle axis proper.
	RegisterCreateTask(reg, sessions, entities.Tasks())
	RegisterDeclareTaskDependencies(reg, sessions, entities.Tasks())
	RegisterGetTaskPayload(reg, entities.Tasks(), assembler)
	RegisterListTasks(reg, entities.Tasks())
	RegisterListProductTasks(reg, entities.Tasks(), entities.Products())
	RegisterGetProductTaskProgress(reg, entities.Tasks(), entities.Products())
	RegisterCountProductTasks(reg, entities.Tasks(), entities.Products())
	RegisterClaimTask(reg, sessions, entities.Tasks(), assembler)
	RegisterHeartbeatTask(reg, sessions, entities.Tasks())
	RegisterCompleteTask(reg, sessions, entities.Tasks(), assembler)
	RegisterAbandonTask(reg, sessions, entities.Tasks(), assembler)
	RegisterRecordNote(reg, sessions, entities.Tasks())
	RegisterTransitionNoteLifecycle(reg, sessions, entities.Tasks())
}
