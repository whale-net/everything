package store

import "github.com/jackc/pgx/v5/pgxpool"

// Store is the pgx-backed repository over `product`, `feature_set`,
// `feature`, `requirement`, `load_bearing_decision`, `persona`, and
// `non_goal` (migration 002), `milestone_ref` and `entity_milestone`
// (migration 004, issue #2492), `scope` (migration 001, read-only here),
// `pointer_artifact` (migration 005, issue #2496), `design_session`
// and `revision_event` (migration 008, issue #2542),
// `import_completion` (migration 009, issue #2548), and the milestone
// authoring fields plus `milestone_deferral` (migration 010, issue
// #2683), `milestone_status_event` (migration 012, issue #2685),
// `delivery_shipment` (migration 013, issue #2686), and the work axis --
// `task`, `task_dependency`, `task_claim`, `task_lease_event`,
// `task_attempt`, `task_note` (migration 015, issue #2719).
// MediatedWrites()
// (mediated.go, issue #2546) is not a new table: it writes `feature`/
// `requirement`/`revision_event` rows this same Store already owns,
// through one shared transaction instead of per-entity accessor calls.
// Built over //libs/go/db's *pgxpool.Pool,
// mirroring audience_score_system/store.Store's shape: a thin holder whose
// accessors hand back per-entity Store implementations, kept as separate
// concrete types because e.g. ProductStore.GetCurrentByID and
// FeatureStore.GetCurrentByID share a method name but return different
// types.
type Store struct {
	pool database
}

// New returns a Store backed by pool (see //libs/go/db.NewPool).
func New(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool}
}

// Sessions returns the SessionStore implementation.
func (s *Store) Sessions() SessionStore { return sessionStore{pool: s.pool} }

// Products returns the ProductStore implementation.
func (s *Store) Products() ProductStore { return productStore{pool: s.pool} }

// FeatureSets returns the FeatureSetStore implementation.
func (s *Store) FeatureSets() FeatureSetStore { return featureSetStore{pool: s.pool} }

// Features returns the FeatureStore implementation.
func (s *Store) Features() FeatureStore { return featureStore{pool: s.pool} }

// Requirements returns the RequirementStore implementation.
func (s *Store) Requirements() RequirementStore { return requirementStore{pool: s.pool} }

// Decisions returns the LoadBearingDecisionStore implementation.
func (s *Store) Decisions() LoadBearingDecisionStore { return decisionStore{pool: s.pool} }

// Personas returns the PersonaStore implementation.
func (s *Store) Personas() PersonaStore { return personaStore{pool: s.pool} }

// NonGoals returns the NonGoalStore implementation.
func (s *Store) NonGoals() NonGoalStore { return nonGoalStore{pool: s.pool} }

// Slices returns the SliceStore implementation -- the cross-table reads
// krill/slice's query layer needs on top of the per-entity accessors
// above (see slice.go's doc comment).
func (s *Store) Slices() SliceStore { return sliceStore{pool: s.pool} }

// Milestones returns the MilestoneStore implementation.
func (s *Store) Milestones() MilestoneStore { return milestoneStore{pool: s.pool} }

// MilestoneAuthoring returns the MilestoneAuthoringStore implementation --
// the outcome/FR-budget/delivery-axis/deferral authoring surface
// (migration 010, issue #2683, FR1, FR2) that sits alongside
// MilestoneStore's bare importer-facing milestone_ref/entity_milestone
// accessor.
func (s *Store) MilestoneAuthoring() MilestoneAuthoringStore {
	return milestoneAuthoringStore{pool: s.pool}
}

// MilestoneStatus returns the MilestoneStatusEventStore implementation --
// the append-only status history register (migration 012, issue #2685,
// FR8, FR9, FR12) sitting alongside MilestoneAuthoringStore, covering
// both a milestone and a milepebble row (both `milestone_ref`).
func (s *Store) MilestoneStatus() MilestoneStatusEventStore {
	return milestoneStatusEventStore{pool: s.pool}
}

// DeliveryShipments returns the DeliveryShipmentStore implementation --
// the per-delivered-item shipment register (migration 013, issue #2686,
// FR10) sitting alongside MilestoneStatusEventStore, defining the
// "not-yet-shipped scope" the re-cut and abandon work on the same board
// both consume.
func (s *Store) DeliveryShipments() DeliveryShipmentStore {
	return deliveryShipmentStore{pool: s.pool}
}

// Recut returns the RecutStore implementation -- the backlog bucket plus
// the not-yet-shipped scope-move primitive (migration 014, issue #2687,
// FR5) sitting alongside DeliveryShipmentStore, whose DeliveryBreakdown it
// consumes to refuse moving anything already shipped (NFR3).
func (s *Store) Recut() RecutStore {
	return recutStore{pool: s.pool}
}

// Withdrawal returns the WithdrawalStore implementation -- withdrawing wrong
// entity_milestone delivery edges (migration 029).
func (s *Store) Withdrawal() WithdrawalStore {
	return withdrawalStore{pool: s.pool}
}

// Abandon returns the AbandonStore implementation -- the composed abandon
// verb (migration 012/013/014's tables, issue #2688, FR6) that appends an
// `abandoned` MilestoneStatusEvent and sweeps a container's not-yet-shipped
// DeliveryBreakdown scope into its product's backlog bucket, in one
// transaction.
func (s *Store) Abandon() AbandonStore { return abandonStore{pool: s.pool} }

// Amend returns the AmendStore implementation -- the SCD2 close-and-open
// write path (FR12, issue #2493) for Requirement and LoadBearingDecision.
func (s *Store) Amend() AmendStore { return amendStore{pool: s.pool} }

// Reparent returns the ReparentStore implementation -- the spec axis's
// move verb, which changes which FeatureSet a Feature sits under and
// nothing else, through the same close-and-open supersession Amend uses.
// It is a separate store precisely because AmendStore's contract is that
// none of its methods ever reparent.
func (s *Store) Reparent() ReparentStore { return reparentStore{pool: s.pool} }

// Void returns the VoidStore implementation -- the SCD2
// close-WITHOUT-successor tombstone write path (FR d38d726e, FR 2a3a8eef),
// sitting alongside Amend: where an amend closes a row and opens a
// successor under the same id, a void closes it and opens nothing, freeing
// the row's name while retiring its display number for good.
func (s *Store) Void() VoidStore { return voidStore{pool: s.pool} }

// Resolve returns the ResolveStore implementation -- settling a `deferred`
// Non-Goal (FR d0021a0f). It is the one verb that may change an entity's
// `kind`, which neither Amend (by contract, FR f0f6bc18) nor Void (no
// successor to re-kind) can express.
func (s *Store) Resolve() ResolveStore { return resolveStore{pool: s.pool} }

// History returns the HistoryStore implementation -- as-of reads and
// version lists (FR11, issue #2493) for Requirement and
// LoadBearingDecision.
func (s *Store) History() HistoryStore { return historyStore{pool: s.pool} }

// Scopes returns the ScopeStore implementation.
func (s *Store) Scopes() ScopeStore { return scopeStore{pool: s.pool} }

// PointerArtifacts returns the PointerArtifactStore implementation.
func (s *Store) PointerArtifacts() PointerArtifactStore { return pointerArtifactStore{pool: s.pool} }

// DesignSessions returns the DesignSessionStore implementation (migration
// 008, issue #2542).
func (s *Store) DesignSessions() DesignSessionStore { return designSessionStore{pool: s.pool} }

// RevisionEvents returns the RevisionEventStore implementation (migration
// 008, issue #2542).
func (s *Store) RevisionEvents() RevisionEventStore { return revisionEventStore{pool: s.pool} }

// ImportCompletions returns the ImportCompletionStore implementation --
// the one-time, one-way import-completion marker (migration 009, issue
// #2548, FR12, NFR3).
func (s *Store) ImportCompletions() ImportCompletionStore { return importCompletionStore{pool: s.pool} }

// MediatedWrites returns the MediatedWriteStore implementation -- the
// mediated-intake transactional entity+revision-event write path (issue
// #2546, FR9, FR10, NFR2).
func (s *Store) MediatedWrites() MediatedWriteStore { return mediatedWriteStore{pool: s.pool} }

// Tasks returns the TaskStore implementation -- the work-axis surface
// (migration 015, issue #2719, FR1) every later M4 task (dependency
// declaration, claim/lease/attempt, notes) widens rather than replaces --
// see task.go's package doc comment.
func (s *Store) Tasks() TaskStore { return taskStore{pool: s.pool} }
