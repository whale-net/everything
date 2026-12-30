package tools

import (
	"github.com/whale-net/everything/krill/api/handlers"
	"github.com/whale-net/everything/krill/mcp/server"
	"github.com/whale-net/everything/krill/slice"
	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/work"
)

// RegisterDesignSurface registers the whole design surface against reg: spec
// entities and their notes, design sessions, milestones and delivery, plus
// reading, listing and abandoning tasks. It backs both /mcp/design and the
// catalog's design persona.
func RegisterDesignSurface(reg *server.Registry, entities *store.Store, sessions store.SessionStore, assembler *work.Assembler, querier *slice.Querier) {
	// Session and discovery: every write below needs a krill_session_id, and
	// every product-scoped tool needs an id only discovery can supply.
	RegisterInitSession(reg, sessions, entities.Scopes())
	RegisterGetScope(reg, entities.Scopes())
	RegisterListProducts(reg, entities.Products())

	// Spec entities: create, correct, void, resolve, and their reads.
	RegisterEntityCreateAll(reg, sessions, entities.Products(), entities.FeatureSets(), entities.Decisions(), entities.Personas(), entities.NonGoals(), entities.Features(), entities.Requirements())
	// Amend and reparent share a bundle because an amend refusal names
	// reparent_feature as the move verb.
	RegisterAmendAll(reg, sessions, entities.Amend(), entities.Reparent())
	RegisterAmendNote(reg, sessions, entities.Tasks())
	RegisterVoidAll(reg, sessions, entities.Void())
	RegisterResolveAll(reg, sessions, entities.Resolve())
	RegisterSetProductCurrentState(reg, sessions, entities.Amend())
	RegisterGetProductCurrentState(reg, entities.Products())
	RegisterListPersonas(reg, entities.Personas())
	RegisterListNonGoals(reg, entities.NonGoals())
	RegisterLBProtectsAll(reg, sessions, entities.LBProtects(), entities.Decisions())
	RegisterListEntityNotes(reg, handlers.NoteEntityScopes{
		Products:     entities.Products(),
		FeatureSets:  entities.FeatureSets(),
		Features:     entities.Features(),
		Requirements: entities.Requirements(),
		Decisions:    entities.Decisions(),
	}, entities.Tasks())

	RegisterDesignAll(reg, entities, sessions, querier)

	// Milestones and delivery.
	RegisterMilestoneAll(reg, sessions, entities.MilestoneAuthoring(), entities.Products(), querier)
	RegisterMilestoneStatusAll(reg, sessions, entities.MilestoneStatus())
	RegisterDeliveryShipmentAll(reg, sessions, entities.DeliveryShipments(), entities.MilestoneStatus(), querier)
	RegisterRecutAll(reg, sessions, entities.Recut(), querier)
	RegisterAbandonAll(reg, sessions, entities.Abandon())
	RegisterWithdrawAll(reg, sessions, entities.Withdrawal())

	// The task tools a design caller keeps for ad hoc inspection and cleanup;
	// the rest of the task lifecycle is only on the work surface.
	RegisterGetTaskPayload(reg, entities.Tasks(), assembler)
	RegisterListTasks(reg, entities.Tasks())
	RegisterAbandonTask(reg, sessions, entities.Tasks(), assembler)
}
