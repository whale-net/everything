package tools

import (
	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
)

// RegisterOpsSurface registers the whole operator surface against reg: the
// console queries, their counts, and the operator task actions. Every tool in
// it admits only PersonaSwarmOperator. It backs both /mcp/ops and the
// catalog's ops persona.
func RegisterOpsSurface(reg *server.Registry, entities *store.Store, sessions store.SessionStore, assembler *work.Assembler) {
	tasks := entities.Tasks()

	RegisterListClaimedTasks(reg, tasks)
	RegisterListCancelledTasks(reg, tasks)
	RegisterListOpenNotes(reg, tasks)
	RegisterListEscalatedTasks(reg, tasks)

	// Each count takes the same scope_id as the list it sits beside, so a
	// figure and its list can never use different filters.
	RegisterCountClaimedTasks(reg, tasks)
	RegisterCountCancelledTasks(reg, tasks)
	RegisterCountEscalatedTasks(reg, tasks)
	RegisterCountOpenNotes(reg, tasks)
	RegisterConsoleOverviewCounts(reg, tasks)

	RegisterCancelTask(reg, sessions, tasks, assembler)
	RegisterReleaseTask(reg, sessions, tasks, assembler)
	RegisterEscalateTask(reg, sessions, tasks, assembler)
	RegisterRequeueTask(reg, sessions, tasks, assembler)
}
