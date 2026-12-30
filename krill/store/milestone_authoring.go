// This file (issue #2683, FR1/FR2, C13) is MilestoneAuthoringStore --
// the milestone authoring surface migration 010 adds on top of the bare
// `milestone_ref`/`entity_milestone` rows MilestoneStore (milestone.go)
// already covers: an outcome sentence, an FR budget, the Delivers/Must-
// not-foreclose delivery-axis lists (LB6, both `entity_milestone` rows
// discriminated by Relation), and a deliberately-deferred list
// (`milestone_deferral`). Kept as a sibling accessor
// ((*Store).MilestoneAuthoring()) rather than folded into MilestoneStore
// so the importer's pre-existing GetOrCreateRef/AddAssociation path
// (FR16) stays exactly as it is -- this file is additive.
package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// MilestoneAuthoringStore covers the authoring fields on `milestone_ref`
// plus `milestone_deferral` (migration 010, issue #2683). Every method
// here follows the same LB2 parentage / LB4 subject-pair conventions as
// every other Create in this package -- see feature.go and pointer.go for
// the two precedents this file's Implementation phase will follow.
type MilestoneAuthoringStore interface {
	// CreateMilestone inserts a new `milestone_ref` row under productID
	// with kind='milestone', assigning position via nextSiblingPosition
	// (FR7) and recording the LB4 subject pair. frBudget may be nil (FR2
	// does not require a budget at creation time). Returns ErrNotFound if
	// productID has no current `product` row in scopeID (LB2 parentage).
	CreateMilestone(ctx context.Context, scopeID, productID uuid.UUID, name, outcome string, frBudget *int, acting, onBehalfOf Subject) (MilestoneRef, error)

	// SetOutcome revises milestoneID's outcome sentence (FR1's revise
	// path).
	SetOutcome(ctx context.Context, milestoneID uuid.UUID, outcome string, acting, onBehalfOf Subject) error

	// SetFRBudget revises milestoneID's FR budget (FR2's revise path) --
	// the current value after two calls is always the latest.
	SetFRBudget(ctx context.Context, milestoneID uuid.UUID, budget int, acting, onBehalfOf Subject) error

	// SetMilestoneNotes replaces milestoneID's markdown design notes with
	// notes, verbatim (no escaping or truncation). An empty string clears
	// them back to unset. ErrNotFound if there is no current row.
	SetMilestoneNotes(ctx context.Context, milestoneID uuid.UUID, notes string, acting, onBehalfOf Subject) error

	// AddDelivers records that entityID (a Feature.ID or
	// LoadBearingDecision.ID) is delivered by milestoneID -- an
	// `entity_milestone` row with Relation=MilestoneRelationDelivers.
	// Idempotent: re-adding the same (entityID, milestoneID) pair is a
	// no-op, mirroring MilestoneStore.AddAssociation. Equivalent to
	// AddDeliversMany over a one-element batch; prefer AddDeliversMany
	// whenever the caller already holds the whole list.
	AddDelivers(ctx context.Context, scopeID, milestoneID, entityID uuid.UUID, acting, onBehalfOf Subject) error

	// AddDeliversMany is AddDelivers over a batch: one invocation
	// associates milestoneID's Delivers with every entity in entityIDs,
	// all-or-nothing. The batch is not scoped to a single FeatureSet --
	// a milestone whose scope spans several FeatureSets is delivered in
	// one call, because the delivery axis hangs off the entity, never off
	// the FeatureSet that happens to parent it.
	//
	// Rejects, writing nothing, with ErrEntityDeliveredByCompetingMilestone
	// if any entityID is already delivered by a different `kind='milestone'`
	// row of the same product. Re-cutting first
	// (RecutStore.MoveScope -- the `move_delivery_scope` verb) is the only
	// way to hand an already-delivered entity to a competing milestone, and
	// only while it has not shipped there; a shipped one has no re-cut path.
	// Re-adding an entity milestoneID already delivers is not a
	// conflict: that stays an idempotent no-op.
	AddDeliversMany(ctx context.Context, scopeID, milestoneID uuid.UUID, entityIDs []uuid.UUID, acting, onBehalfOf Subject) error

	// AddMustNotForeclose records that milestoneID must not foreclose
	// entityID (to date, always a LoadBearingDecision.ID) -- an
	// `entity_milestone` row with Relation=MilestoneRelationMustNotForeclose.
	// Idempotent, same as AddDelivers.
	AddMustNotForeclose(ctx context.Context, scopeID, milestoneID, entityID uuid.UUID, acting, onBehalfOf Subject) error

	// AddDeferral records one deliberately-deferred item under
	// milestoneID. destination must be non-empty (FR1: every deferred
	// entry cites where it went).
	AddDeferral(ctx context.Context, scopeID, milestoneID uuid.UUID, body, destination string, capabilityID *uuid.UUID, acting, onBehalfOf Subject) (MilestoneDeferral, error)

	// ListDeferrals returns every MilestoneDeferral row for milestoneID,
	// ordered by Position.
	ListDeferrals(ctx context.Context, milestoneID uuid.UUID) ([]MilestoneDeferral, error)

	// ListDeferralsByMilestones is ListDeferrals over a batch: one query
	// for every id in milestoneIDs, grouped by milestone id, each group
	// in Position order. An id with no deferrals is absent from the map.
	ListDeferralsByMilestones(ctx context.Context, milestoneIDs []uuid.UUID) (map[uuid.UUID][]MilestoneDeferral, error)

	// AddShipsAlongside records one item of non-capability work that ships
	// with milestoneID (migration 032). Append-only.
	AddShipsAlongside(ctx context.Context, scopeID, milestoneID uuid.UUID, body string, acting, onBehalfOf Subject) (MilestoneShipsAlongside, error)

	// ListShipsAlongside returns milestoneID's Ships alongside rows,
	// ordered by Position.
	ListShipsAlongside(ctx context.Context, milestoneID uuid.UUID) ([]MilestoneShipsAlongside, error)

	// GetMilestone returns id's MilestoneRef (authoring fields included)
	// plus its Delivers/Must-not-foreclose association lists and its
	// deferrals, or ErrNotFound.
	GetMilestone(ctx context.Context, id uuid.UUID) (MilestoneRef, []EntityMilestone, []EntityMilestone, []MilestoneDeferral, error)

	// CreateMilepebble inserts a new `milestone_ref` row under
	// parentMilestoneID with kind='milepebble' (migration 011, issue
	// #2684, FR3), assigning position via nextSiblingPosition among
	// siblings sharing the same parent (not the same product -- two
	// milepebbles under different parents may share a position) and
	// recording the LB4 subject pair. Returns ErrNotFound if
	// parentMilestoneID has no `milestone_ref` row in scopeID, or if that
	// row is itself a milepebble (a milepebble's parent must be a
	// milestone, never another milepebble -- FR3's "exactly one
	// milestone"). frBudget may be nil; the FR budget is enforced per
	// milepebble, so a milestone may exceed it once cut into milepebbles.
	CreateMilepebble(ctx context.Context, scopeID, parentMilestoneID uuid.UUID, name, outcome string, frBudget *int, acting, onBehalfOf Subject) (MilestoneRef, error)

	// AddMilepebbleDelivers records that entityID is delivered by
	// milepebbleID -- an `entity_milestone` row with
	// Relation=MilestoneRelationDelivers against the milepebble. Rejects
	// (with a named, loud error, never a silent skip) an entityID that is
	// not already a Delivers association of milepebbleID's parent
	// milestone -- FR3's "a milepebble's delivered scope is a subset of
	// that milestone's own delivered features/FRs".
	AddMilepebbleDelivers(ctx context.Context, scopeID, milepebbleID, entityID uuid.UUID, acting, onBehalfOf Subject) error

	// ListMilepebblesByMilestone returns every milepebble cut from
	// milestoneID, in Position order (FR7).
	ListMilepebblesByMilestone(ctx context.Context, milestoneID uuid.UUID) ([]MilestoneRef, error)

	// ListMilepebblesByMilestones is ListMilepebblesByMilestone over a
	// batch: one query for every id in milestoneIDs, grouped by parent
	// milestone id, each group in Position order. An id with no
	// milepebbles is absent from the map.
	ListMilepebblesByMilestones(ctx context.Context, milestoneIDs []uuid.UUID) (map[uuid.UUID][]MilestoneRef, error)

	// AddDiscoveredScope is FR4's mid-milestone path: creates a real
	// Feature or Requirement row (via FeatureStore.Create/
	// RequirementStore.Create, respecting that entity's own real parent in
	// the spec chain -- input's FeatureSetID or FeatureID selects which),
	// then associates the new row to milepebbleID and, in the same
	// transaction, to milepebbleID's parent milestone's Delivers set --
	// so the FR3 subset invariant AddMilepebbleDelivers enforces still
	// holds immediately afterward. The parent milestone's own authoring
	// rows (outcome, fr_budget, deferrals) are never touched by this
	// method.
	AddDiscoveredScope(ctx context.Context, scopeID, milepebbleID uuid.UUID, input DiscoveredScopeInput, acting, onBehalfOf Subject) (DiscoveredScopeResult, error)
}

// DiscoveredScopeEntityKind discriminates which spec entity table
// AddDiscoveredScope wrote to (FR4) -- DiscoveredScopeResult's own
// discriminator, mirroring EntityDeltaChange's shape in spirit but for a
// different table pair.
type DiscoveredScopeEntityKind string

const (
	DiscoveredScopeEntityKindFeature     DiscoveredScopeEntityKind = "feature"
	DiscoveredScopeEntityKindRequirement DiscoveredScopeEntityKind = "requirement"
)

// DiscoveredScopeInput is AddDiscoveredScope's input (FR4). Exactly one of
// FeatureSetID (creating a Feature) or FeatureID (creating a Requirement)
// must be set -- mirroring FeatureStore.Create's and
// RequirementStore.Create's own parent shapes; AddDiscoveredScope invents
// no new entity kind of its own. RequirementKind/Body apply only when
// FeatureID is set; Description applies only when FeatureSetID is set.
type DiscoveredScopeInput struct {
	FeatureSetID    *uuid.UUID
	FeatureID       *uuid.UUID
	RequirementKind RequirementKind
	Name            string
	Description     *string
	Body            *string
}

// DiscoveredScopeResult is AddDiscoveredScope's result -- the newly
// created entity's immutable id and which table it landed in.
type DiscoveredScopeResult struct {
	EntityID uuid.UUID
	Kind     DiscoveredScopeEntityKind
}

// milestoneAuthoringStore is the pgx-backed MilestoneAuthoringStore
// implementation.
type milestoneAuthoringStore struct{ pool database }

var _ MilestoneAuthoringStore = milestoneAuthoringStore{}

const milestoneDeferralColumns = `revision_id, id, scope_id, milestone_id, body, destination, position, ` +
	`created_by_acting_iss, created_by_acting_sub, created_by_acting_kind, ` +
	`created_by_on_behalf_of_iss, created_by_on_behalf_of_sub, created_by_on_behalf_of_kind, created_at, ` +
	`valid_from, valid_to, capability_id`

func scanMilestoneDeferral(row pgx.Row) (MilestoneDeferral, error) {
	var d MilestoneDeferral
	var actingKind, onBehalfOfKind string
	err := row.Scan(
		&d.RevisionID, &d.ID, &d.ScopeID, &d.MilestoneID, &d.Body, &d.Destination, &d.Position,
		&d.CreatedByActing.Iss, &d.CreatedByActing.Sub, &actingKind,
		&d.CreatedByOnBehalfOf.Iss, &d.CreatedByOnBehalfOf.Sub, &onBehalfOfKind,
		&d.CreatedAt, &d.ValidFrom, &d.ValidTo, &d.CapabilityID,
	)
	if err != nil {
		return MilestoneDeferral{}, err
	}
	d.CreatedByActing.Kind = SubjectKind(actingKind)
	d.CreatedByOnBehalfOf.Kind = SubjectKind(onBehalfOfKind)
	return d, nil
}

func (s milestoneAuthoringStore) CreateMilestone(ctx context.Context, scopeID, productID uuid.UUID, name, outcome string, frBudget *int, acting, onBehalfOf Subject) (MilestoneRef, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MilestoneRef{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	exists, err := currentRowExists(ctx, tx, "product", productID, scopeID)
	if err != nil {
		return MilestoneRef{}, err
	}
	if !exists {
		return MilestoneRef{}, errParentNotFound("product", productID)
	}

	position, err := nextSiblingPosition(ctx, tx, "milestone_ref", "product_id", productID, scopeID)
	if err != nil {
		return MilestoneRef{}, err
	}

	ref, err := scanMilestoneRef(tx.QueryRow(ctx, `
		INSERT INTO milestone_ref (
			scope_id, product_id, name, kind, outcome, fr_budget, position,
			created_by_acting_iss, created_by_acting_sub, created_by_acting_kind,
			created_by_on_behalf_of_iss, created_by_on_behalf_of_sub, created_by_on_behalf_of_kind
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING `+milestoneRefColumns,
		scopeID, productID, name, string(MilestoneKindMilestone), outcome, frBudget, position,
		acting.Iss, acting.Sub, string(acting.Kind),
		onBehalfOf.Iss, onBehalfOf.Sub, string(onBehalfOf.Kind)))
	if err != nil {
		return MilestoneRef{}, fmt.Errorf("insert milestone_ref: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return MilestoneRef{}, fmt.Errorf("commit: %w", err)
	}
	return ref, nil
}

func (s milestoneAuthoringStore) SetOutcome(ctx context.Context, milestoneID uuid.UUID, outcome string, acting, onBehalfOf Subject) error {
	// milestone_ref's LB4 subject-pair columns record only the original
	// Create (see models.go's MilestoneRef doc comment and this
	// migration's ARCHITECTURE.md note) -- there is no per-revise audit
	// column to write acting/onBehalfOf into here. Both are still accepted
	// (mirroring every other revise-shaped method in this package) so a
	// caller cannot construct a revise with no attributable subject, even
	// though this table does not yet persist it per-revision.
	// Scoped to the current revision: a superseded row's outcome is
	// history, never a revise target. The audited supersession of a
	// milestone's authoring content is AmendMilestone (amend.go), which
	// closes this row and opens a successor.
	tag, err := s.pool.Exec(ctx, `UPDATE milestone_ref SET outcome = $1 WHERE id = $2 AND valid_to IS NULL`, outcome, milestoneID)
	if err != nil {
		return fmt.Errorf("update milestone_ref outcome: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: milestone id %s", ErrNotFound, milestoneID)
	}
	return nil
}

func (s milestoneAuthoringStore) SetMilestoneNotes(ctx context.Context, milestoneID uuid.UUID, notes string, acting, onBehalfOf Subject) error {
	var val *string
	if notes != "" {
		val = &notes
	}
	tag, err := s.pool.Exec(ctx, `UPDATE milestone_ref SET notes = $1 WHERE id = $2 AND valid_to IS NULL`, val, milestoneID)
	if err != nil {
		return fmt.Errorf("update milestone_ref notes: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: milestone id %s", ErrNotFound, milestoneID)
	}
	return nil
}

func (s milestoneAuthoringStore) SetFRBudget(ctx context.Context, milestoneID uuid.UUID, budget int, acting, onBehalfOf Subject) error {
	tag, err := s.pool.Exec(ctx, `UPDATE milestone_ref SET fr_budget = $1 WHERE id = $2 AND valid_to IS NULL`, budget, milestoneID)
	if err != nil {
		return fmt.Errorf("update milestone_ref fr_budget: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: milestone id %s", ErrNotFound, milestoneID)
	}
	return nil
}

// addRelation is the shared body of AddDelivers/AddMustNotForeclose --
// both write an `entity_milestone` row for (entityID, milestoneID),
// differing only in relation (LB6's discriminator). acting/onBehalfOf are
// accepted for signature symmetry with every other write in this file --
// entity_milestone (migration 004) carries no subject-pair columns of its
// own, same as the pre-existing importer-facing AddAssociation
// (milestone.go).
func (s milestoneAuthoringStore) addRelation(ctx context.Context, scopeID, milestoneID, entityID uuid.UUID, relation MilestoneRelation, acting, onBehalfOf Subject) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	exists, err := currentRowExists(ctx, tx, "milestone_ref", milestoneID, scopeID)
	if err != nil {
		return err
	}
	if !exists {
		return errParentNotFound("milestone_ref", milestoneID)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO entity_milestone (scope_id, entity_id, milestone_id, relation)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (entity_id, milestone_id, relation) WHERE withdrawn_at IS NULL DO NOTHING
	`, scopeID, entityID, milestoneID, string(relation)); err != nil {
		return fmt.Errorf("insert entity_milestone: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func (s milestoneAuthoringStore) AddDelivers(ctx context.Context, scopeID, milestoneID, entityID uuid.UUID, acting, onBehalfOf Subject) error {
	return s.AddDeliversMany(ctx, scopeID, milestoneID, []uuid.UUID{entityID}, acting, onBehalfOf)
}

func (s milestoneAuthoringStore) AddDeliversMany(ctx context.Context, scopeID, milestoneID uuid.UUID, entityIDs []uuid.UUID, acting, onBehalfOf Subject) error {
	if len(entityIDs) == 0 {
		return fmt.Errorf("entity_ids: at least one entity id is required")
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	if err := addDeliversTx(ctx, tx, scopeID, milestoneID, entityIDs); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

// addDeliversTx is AddDeliversMany's transaction-scoped core: every
// entityID is validated before any row is written, so a batch that trips
// any rule writes nothing at all rather than half of its scope.
func addDeliversTx(ctx context.Context, tx pgx.Tx, scopeID, milestoneID uuid.UUID, entityIDs []uuid.UUID) error {
	targetKind, productID, err := deliversTarget(ctx, tx, scopeID, milestoneID)
	if err != nil {
		return err
	}

	// A milepebble only ever narrows its parent milestone's own claim
	// (FR3's subset invariant, enforced by AddMilepebbleDelivers), and the
	// backlog bucket holds scope no milestone delivers at all, so neither
	// can compete for an entity already delivered by a milestone.
	if targetKind == MilestoneKindMilestone {
		for _, entityID := range entityIDs {
			if err := refuseCompetingMilestoneDelivers(ctx, tx, scopeID, productID, milestoneID, entityID); err != nil {
				return err
			}
		}
	}

	for _, entityID := range entityIDs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO entity_milestone (scope_id, entity_id, milestone_id, relation)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (entity_id, milestone_id, relation) WHERE withdrawn_at IS NULL DO NOTHING
		`, scopeID, entityID, milestoneID, string(MilestoneRelationDelivers)); err != nil {
			return fmt.Errorf("insert entity_milestone: %w", err)
		}
	}
	return nil
}

// refuseCompetingMilestoneDelivers rejects associating entityID as delivered
// by milestoneID when a DIFFERENT milestone in the same product already
// delivers it -- the single-delivery-parent rule (LB6) every Delivers write
// path owes, whether it was authored through add_delivers or imported from
// a brief. Re-asserting the same milestone's own association is not a
// conflict, so a repeat call stays idempotent; the way to hand the entity
// to another milestone is an explicit move_delivery_scope re-cut -- which
// ErrEntityShipped refuses for an entity already shipped by the competing
// milestone, the one case with no re-cut path at all.
func refuseCompetingMilestoneDelivers(ctx context.Context, tx pgx.Tx, scopeID, productID, milestoneID, entityID uuid.UUID) error {
	var competing uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT mr.id
		FROM entity_milestone_active em
		JOIN milestone_ref mr ON mr.id = em.milestone_id AND mr.valid_to IS NULL
		WHERE em.entity_id = $1 AND em.relation = $2
		  AND mr.kind = $3 AND mr.id <> $4
		  AND mr.scope_id = $5 AND mr.product_id = $6
		LIMIT 1
	`, entityID, string(MilestoneRelationDelivers), string(MilestoneKindMilestone),
		milestoneID, scopeID, productID).Scan(&competing)
	if err == nil {
		return fmt.Errorf("%w: entity %s is already delivered by milestone %s; move_delivery_scope it there first"+
			", which is refused if it has already shipped there",
			ErrEntityDeliveredByCompetingMilestone, entityID, competing)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("check competing delivery: %w", err)
	}
	return nil
}

// ErrEntityDeliveredByCompetingMilestone is AddDeliversMany's named, loud
// rejection: the entity already has a Delivers association with a
// different milestone of the same product. The delivery axis stays a
// single association (LB6) -- a FeatureSet named for a lane does not
// create a second parent that can rival the milestone for the same
// entity. Re-cutting with RecutStore.MoveScope is the only way to hand
// the entity to a competing milestone, and only while the entity has not
// already shipped in the competing milestone: MoveScope refuses that with
// ErrEntityShipped, so a shipped entity has no re-cut path at all.
var ErrEntityDeliveredByCompetingMilestone = errors.New("krill/store: entity is already delivered by another milestone of this product")

// deliversTarget resolves the association target's own Kind and Product
// in one read, or errParentNotFound when it is not in scope. The Kind
// decides which rules the write is held to, and the Product scopes the
// search for a competing delivery.
func deliversTarget(ctx context.Context, q txQuerier, scopeID, milestoneID uuid.UUID) (MilestoneKind, uuid.UUID, error) {
	var kind string
	var productID uuid.UUID
	err := q.QueryRow(ctx, `
		SELECT kind, product_id FROM milestone_ref WHERE id = $1 AND scope_id = $2 AND valid_to IS NULL
	`, milestoneID, scopeID).Scan(&kind, &productID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", uuid.UUID{}, errParentNotFound("milestone_ref", milestoneID)
	}
	if err != nil {
		return "", uuid.UUID{}, fmt.Errorf("get milestone_ref: %w", err)
	}
	return MilestoneKind(kind), productID, nil
}

func (s milestoneAuthoringStore) AddMustNotForeclose(ctx context.Context, scopeID, milestoneID, entityID uuid.UUID, acting, onBehalfOf Subject) error {
	return s.addRelation(ctx, scopeID, milestoneID, entityID, MilestoneRelationMustNotForeclose, acting, onBehalfOf)
}

func (s milestoneAuthoringStore) AddDeferral(ctx context.Context, scopeID, milestoneID uuid.UUID, body, destination string, capabilityID *uuid.UUID, acting, onBehalfOf Subject) (MilestoneDeferral, error) {
	if destination == "" {
		return MilestoneDeferral{}, fmt.Errorf("destination: required -- every deferred entry must cite where it went (FR1)")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MilestoneDeferral{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	exists, err := currentRowExists(ctx, tx, "milestone_ref", milestoneID, scopeID)
	if err != nil {
		return MilestoneDeferral{}, err
	}
	if !exists {
		return MilestoneDeferral{}, errParentNotFound("milestone_ref", milestoneID)
	}

	if capabilityID != nil {
		ok, err := currentRowExists(ctx, tx, "feature", *capabilityID, scopeID)
		if err != nil {
			return MilestoneDeferral{}, err
		}
		if !ok {
			return MilestoneDeferral{}, errParentNotFound("feature", *capabilityID)
		}
	}

	position, err := nextSiblingPosition(ctx, tx, "milestone_deferral", "milestone_id", milestoneID, scopeID)
	if err != nil {
		return MilestoneDeferral{}, err
	}

	deferral, err := scanMilestoneDeferral(tx.QueryRow(ctx, `
		INSERT INTO milestone_deferral (
			scope_id, milestone_id, body, destination, position,
			created_by_acting_iss, created_by_acting_sub, created_by_acting_kind,
			created_by_on_behalf_of_iss, created_by_on_behalf_of_sub, created_by_on_behalf_of_kind,
			capability_id
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		RETURNING `+milestoneDeferralColumns,
		scopeID, milestoneID, body, destination, position,
		acting.Iss, acting.Sub, string(acting.Kind),
		onBehalfOf.Iss, onBehalfOf.Sub, string(onBehalfOf.Kind), capabilityID))
	if err != nil {
		return MilestoneDeferral{}, fmt.Errorf("insert milestone_deferral: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return MilestoneDeferral{}, fmt.Errorf("commit: %w", err)
	}
	return deferral, nil
}

func (s milestoneAuthoringStore) ListDeferrals(ctx context.Context, milestoneID uuid.UUID) ([]MilestoneDeferral, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+milestoneDeferralColumns+`
		FROM milestone_deferral
		WHERE milestone_id = $1 AND valid_to IS NULL
		ORDER BY position
	`, milestoneID)
	if err != nil {
		return nil, fmt.Errorf("list milestone_deferral: %w", err)
	}
	defer rows.Close()

	var deferrals []MilestoneDeferral
	for rows.Next() {
		d, err := scanMilestoneDeferral(rows)
		if err != nil {
			return nil, fmt.Errorf("scan milestone_deferral: %w", err)
		}
		deferrals = append(deferrals, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return deferrals, s.resolveCapabilityNumbers(ctx, deferrals)
}

func (s milestoneAuthoringStore) ListDeferralsByMilestones(ctx context.Context, milestoneIDs []uuid.UUID) (map[uuid.UUID][]MilestoneDeferral, error) {
	grouped := make(map[uuid.UUID][]MilestoneDeferral)
	if len(milestoneIDs) == 0 {
		return grouped, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+milestoneDeferralColumns+`
		FROM milestone_deferral
		WHERE milestone_id = ANY($1) AND valid_to IS NULL
		ORDER BY milestone_id, position
	`, milestoneIDs)
	if err != nil {
		return nil, fmt.Errorf("list milestone_deferral by milestones: %w", err)
	}
	defer rows.Close()

	var all []MilestoneDeferral
	for rows.Next() {
		d, err := scanMilestoneDeferral(rows)
		if err != nil {
			return nil, fmt.Errorf("scan milestone_deferral: %w", err)
		}
		all = append(all, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	if err := s.resolveCapabilityNumbers(ctx, all); err != nil {
		return nil, err
	}
	for _, d := range all {
		grouped[d.MilestoneID] = append(grouped[d.MilestoneID], d)
	}
	return grouped, nil
}

// resolveCapabilityNumbers fills each cited deferral's current Cn; the
// number is never stored, so a renumbered capability reads fresh. One
// batched lookup for every cited feature, never one query per deferral.
func (s milestoneAuthoringStore) resolveCapabilityNumbers(ctx context.Context, deferrals []MilestoneDeferral) error {
	ids := make([]uuid.UUID, 0, len(deferrals))
	seen := make(map[uuid.UUID]struct{}, len(deferrals))
	for i := range deferrals {
		if deferrals[i].CapabilityID == nil {
			continue
		}
		id := *deferrals[i].CapabilityID
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil
	}

	rows, err := s.pool.Query(ctx, `SELECT id, display_number FROM feature WHERE id = ANY($1) AND valid_to IS NULL`, ids)
	if err != nil {
		return fmt.Errorf("resolve capability numbers: %w", err)
	}
	defer rows.Close()

	numbers := make(map[uuid.UUID]*int, len(ids))
	for rows.Next() {
		var id uuid.UUID
		var n *int
		if err := rows.Scan(&id, &n); err != nil {
			return fmt.Errorf("scan capability number: %w", err)
		}
		numbers[id] = n
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("resolve capability numbers: %w", err)
	}

	for i := range deferrals {
		if deferrals[i].CapabilityID != nil {
			deferrals[i].CapabilityDisplayNumber = numbers[*deferrals[i].CapabilityID]
		}
	}
	return nil
}

func (s milestoneAuthoringStore) GetMilestone(ctx context.Context, id uuid.UUID) (MilestoneRef, []EntityMilestone, []EntityMilestone, []MilestoneDeferral, error) {
	ref, err := scanMilestoneRef(s.pool.QueryRow(ctx, `
		SELECT `+milestoneRefColumns+`
		FROM milestone_ref
		WHERE id = $1 AND valid_to IS NULL
	`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return MilestoneRef{}, nil, nil, nil, fmt.Errorf("%w: milestone id %s", ErrNotFound, id)
	}
	if err != nil {
		return MilestoneRef{}, nil, nil, nil, fmt.Errorf("get milestone_ref: %w", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id, scope_id, entity_id, milestone_id, relation, created_at
		FROM entity_milestone_active
		WHERE milestone_id = $1
		ORDER BY created_at
	`, id)
	if err != nil {
		return MilestoneRef{}, nil, nil, nil, fmt.Errorf("list entity_milestone: %w", err)
	}
	defer rows.Close()

	var delivers, mustNotForeclose []EntityMilestone
	for rows.Next() {
		var m EntityMilestone
		var relation string
		if err := rows.Scan(&m.ID, &m.ScopeID, &m.EntityID, &m.MilestoneID, &relation, &m.CreatedAt); err != nil {
			return MilestoneRef{}, nil, nil, nil, fmt.Errorf("scan entity_milestone: %w", err)
		}
		m.Relation = MilestoneRelation(relation)
		switch m.Relation {
		case MilestoneRelationMustNotForeclose:
			mustNotForeclose = append(mustNotForeclose, m)
		default:
			delivers = append(delivers, m)
		}
	}
	if err := rows.Err(); err != nil {
		return MilestoneRef{}, nil, nil, nil, fmt.Errorf("list entity_milestone: %w", err)
	}

	deferrals, err := s.ListDeferrals(ctx, id)
	if err != nil {
		return MilestoneRef{}, nil, nil, nil, err
	}

	return ref, delivers, mustNotForeclose, deferrals, nil
}

// ErrMilepebbleDeliversNotSubset is AddMilepebbleDelivers' named, loud
// rejection (FR3: "a milepebble's delivered scope is a subset of that
// milestone's own delivered features/FRs") -- returned instead of a
// silent skip whenever the caller names an entity that is not already a
// Relation=MilestoneRelationDelivers association of the milepebble's
// parent milestone.
var ErrMilepebbleDeliversNotSubset = errors.New("krill/store: entity is not in the parent milestone's delivers set")

// errNotAMilepebble/errNotAMilestone report a milestone_ref row of the
// wrong Kind for the operation attempted -- CreateMilepebble's parent must
// be MilestoneKindMilestone (never another milepebble, FR3's "exactly one
// milestone"), while AddMilepebbleDelivers/AddDiscoveredScope's target
// must be MilestoneKindMilepebble.
func errNotAMilepebble(id uuid.UUID) error {
	return fmt.Errorf("%w: milestone_ref id %s is not a milepebble", ErrNotFound, id)
}

func errNotAMilestone(id uuid.UUID) error {
	return fmt.Errorf("%w: milestone_ref id %s is not a milestone (a milepebble's parent must be a milestone, never another milepebble)", ErrNotFound, id)
}

func (s milestoneAuthoringStore) CreateMilepebble(ctx context.Context, scopeID, parentMilestoneID uuid.UUID, name, outcome string, frBudget *int, acting, onBehalfOf Subject) (MilestoneRef, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MilestoneRef{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	var parentKind string
	var productID uuid.UUID
	err = tx.QueryRow(ctx, `
		SELECT kind, product_id FROM milestone_ref WHERE id = $1 AND scope_id = $2 AND valid_to IS NULL
	`, parentMilestoneID, scopeID).Scan(&parentKind, &productID)
	if errors.Is(err, pgx.ErrNoRows) {
		return MilestoneRef{}, errParentNotFound("milestone_ref", parentMilestoneID)
	}
	if err != nil {
		return MilestoneRef{}, fmt.Errorf("get parent milestone_ref: %w", err)
	}
	if MilestoneKind(parentKind) != MilestoneKindMilestone {
		return MilestoneRef{}, errNotAMilestone(parentMilestoneID)
	}

	// Siblings are scoped by parent_milestone_id, not product_id -- two
	// milepebbles cut from different parent milestones under the same
	// product must not compete for the same position (see this method's
	// doc comment on MilestoneAuthoringStore).
	position, err := nextSiblingPosition(ctx, tx, "milestone_ref", "parent_milestone_id", parentMilestoneID, scopeID)
	if err != nil {
		return MilestoneRef{}, err
	}

	ref, err := scanMilestoneRef(tx.QueryRow(ctx, `
		INSERT INTO milestone_ref (
			scope_id, product_id, name, kind, outcome, fr_budget, position, parent_milestone_id,
			created_by_acting_iss, created_by_acting_sub, created_by_acting_kind,
			created_by_on_behalf_of_iss, created_by_on_behalf_of_sub, created_by_on_behalf_of_kind
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING `+milestoneRefColumns,
		scopeID, productID, name, string(MilestoneKindMilepebble), outcome, frBudget, position, parentMilestoneID,
		acting.Iss, acting.Sub, string(acting.Kind),
		onBehalfOf.Iss, onBehalfOf.Sub, string(onBehalfOf.Kind)))
	if err != nil {
		return MilestoneRef{}, fmt.Errorf("insert milestone_ref: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return MilestoneRef{}, fmt.Errorf("commit: %w", err)
	}
	return ref, nil
}

// getMilepebbleParent looks up milepebbleID's Kind and ParentMilestoneID
// inside q, returning errNotAMilepebble if the row is missing or is not
// itself a milepebble -- the shared parentage check AddMilepebbleDelivers
// and AddDiscoveredScope both need before touching entity_milestone.
func getMilepebbleParent(ctx context.Context, q txQuerier, scopeID, milepebbleID uuid.UUID) (uuid.UUID, error) {
	var kind string
	var parentMilestoneID uuid.NullUUID
	err := q.QueryRow(ctx, `
		SELECT kind, parent_milestone_id FROM milestone_ref WHERE id = $1 AND scope_id = $2 AND valid_to IS NULL
	`, milepebbleID, scopeID).Scan(&kind, &parentMilestoneID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.UUID{}, errParentNotFound("milestone_ref", milepebbleID)
	}
	if err != nil {
		return uuid.UUID{}, fmt.Errorf("get milepebble milestone_ref: %w", err)
	}
	if MilestoneKind(kind) != MilestoneKindMilepebble || !parentMilestoneID.Valid {
		return uuid.UUID{}, errNotAMilepebble(milepebbleID)
	}
	return parentMilestoneID.UUID, nil
}

func (s milestoneAuthoringStore) AddMilepebbleDelivers(ctx context.Context, scopeID, milepebbleID, entityID uuid.UUID, acting, onBehalfOf Subject) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	parentMilestoneID, err := getMilepebbleParent(ctx, tx, scopeID, milepebbleID)
	if err != nil {
		return err
	}

	var inParentDelivers bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM entity_milestone_active
			WHERE entity_id = $1 AND milestone_id = $2 AND relation = $3
		)
	`, entityID, parentMilestoneID, string(MilestoneRelationDelivers)).Scan(&inParentDelivers); err != nil {
		return fmt.Errorf("check parent milestone delivers: %w", err)
	}
	if !inParentDelivers {
		return fmt.Errorf("%w: entity %s, milepebble %s, parent milestone %s", ErrMilepebbleDeliversNotSubset, entityID, milepebbleID, parentMilestoneID)
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO entity_milestone (scope_id, entity_id, milestone_id, relation)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (entity_id, milestone_id, relation) WHERE withdrawn_at IS NULL DO NOTHING
	`, scopeID, entityID, milepebbleID, string(MilestoneRelationDelivers)); err != nil {
		return fmt.Errorf("insert entity_milestone: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func (s milestoneAuthoringStore) ListMilepebblesByMilestone(ctx context.Context, milestoneID uuid.UUID) ([]MilestoneRef, error) {
	return listMilepebblesByMilestone(ctx, s.pool, milestoneID)
}

func (s milestoneAuthoringStore) ListMilepebblesByMilestones(ctx context.Context, milestoneIDs []uuid.UUID) (map[uuid.UUID][]MilestoneRef, error) {
	grouped := make(map[uuid.UUID][]MilestoneRef)
	if len(milestoneIDs) == 0 {
		return grouped, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+milestoneRefColumns+`
		FROM milestone_ref
		WHERE parent_milestone_id = ANY($1) AND valid_to IS NULL
		ORDER BY parent_milestone_id, position
	`, milestoneIDs)
	if err != nil {
		return nil, fmt.Errorf("list milepebbles by milestones: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		ref, err := scanMilestoneRef(rows)
		if err != nil {
			return nil, fmt.Errorf("scan milepebble: %w", err)
		}
		if ref.ParentMilestoneID == nil {
			continue
		}
		grouped[*ref.ParentMilestoneID] = append(grouped[*ref.ParentMilestoneID], ref)
	}
	return grouped, rows.Err()
}

// milestoneRefQueryer is the one method listMilepebblesByMilestone needs
// -- satisfied by both *pgxpool.Pool (ListMilepebblesByMilestone's own
// pool-backed read) and pgx.Tx (Abandon's cascade step, abandon.go, issue
// #2688, which lists a milestone's live milepebbles inside its own
// transaction rather than through a second, standalone read).
type milestoneRefQueryer interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func listMilepebblesByMilestone(ctx context.Context, q milestoneRefQueryer, milestoneID uuid.UUID) ([]MilestoneRef, error) {
	rows, err := q.Query(ctx, `
		SELECT `+milestoneRefColumns+`
		FROM milestone_ref
		WHERE parent_milestone_id = $1 AND valid_to IS NULL
		ORDER BY position
	`, milestoneID)
	if err != nil {
		return nil, fmt.Errorf("list milepebbles by milestone: %w", err)
	}
	defer rows.Close()

	var refs []MilestoneRef
	for rows.Next() {
		ref, err := scanMilestoneRef(rows)
		if err != nil {
			return nil, fmt.Errorf("scan milestone_ref: %w", err)
		}
		refs = append(refs, ref)
	}
	return refs, rows.Err()
}

// addDiscoveredScopeAssociation writes one entity_milestone Delivers row
// inside tx -- AddDiscoveredScope calls this twice (milepebble, then
// parent milestone) so the FR3 subset invariant AddMilepebbleDelivers
// enforces holds again the instant the transaction commits.
func addDiscoveredScopeAssociation(ctx context.Context, tx pgx.Tx, scopeID, entityID, milestoneID uuid.UUID) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO entity_milestone (scope_id, entity_id, milestone_id, relation)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (entity_id, milestone_id, relation) WHERE withdrawn_at IS NULL DO NOTHING
	`, scopeID, entityID, milestoneID, string(MilestoneRelationDelivers))
	if err != nil {
		return fmt.Errorf("insert entity_milestone: %w", err)
	}
	return nil
}

// acting/onBehalfOf are accepted for NFR4/LB4 signature symmetry with
// every other write in this package, but -- like addRelation above --
// are not persisted: neither `feature`/`requirement` (migration 002) nor
// `entity_milestone` (migration 004) carries a subject-pair column, and
// FR3/LB6 forbid adding one (a milepebble is never a new entity kind or a
// new association mechanism).
func (s milestoneAuthoringStore) AddDiscoveredScope(ctx context.Context, scopeID, milepebbleID uuid.UUID, input DiscoveredScopeInput, acting, onBehalfOf Subject) (DiscoveredScopeResult, error) {
	if (input.FeatureSetID == nil) == (input.FeatureID == nil) {
		return DiscoveredScopeResult{}, fmt.Errorf("discovered scope: exactly one of feature_set_id or feature_id must be set")
	}
	if input.Name == "" {
		return DiscoveredScopeResult{}, fmt.Errorf("name: required")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return DiscoveredScopeResult{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	parentMilestoneID, err := getMilepebbleParent(ctx, tx, scopeID, milepebbleID)
	if err != nil {
		return DiscoveredScopeResult{}, err
	}

	var result DiscoveredScopeResult
	if input.FeatureSetID != nil {
		feature, err := createFeatureTx(ctx, tx, scopeID, *input.FeatureSetID, input.Name, input.Description, nil)
		if err != nil {
			return DiscoveredScopeResult{}, err
		}
		result = DiscoveredScopeResult{EntityID: feature.ID, Kind: DiscoveredScopeEntityKindFeature}
	} else {
		if input.RequirementKind != RequirementKindFR && input.RequirementKind != RequirementKindNFR {
			return DiscoveredScopeResult{}, fmt.Errorf("requirement_kind: must be FR or NFR")
		}
		requirement, err := createRequirementTx(ctx, tx, scopeID, *input.FeatureID, input.RequirementKind, input.Name, input.Body)
		if err != nil {
			return DiscoveredScopeResult{}, err
		}
		result = DiscoveredScopeResult{EntityID: requirement.ID, Kind: DiscoveredScopeEntityKindRequirement}
	}

	// Both associations land in the same transaction as the entity Create
	// above -- the parent milestone's own authoring rows (outcome,
	// fr_budget, milestone_deferral) are never touched by any statement
	// here, so this method cannot regress them even by accident.
	if err := addDiscoveredScopeAssociation(ctx, tx, scopeID, result.EntityID, milepebbleID); err != nil {
		return DiscoveredScopeResult{}, err
	}
	if err := addDiscoveredScopeAssociation(ctx, tx, scopeID, result.EntityID, parentMilestoneID); err != nil {
		return DiscoveredScopeResult{}, err
	}

	if err := tx.Commit(ctx); err != nil {
		return DiscoveredScopeResult{}, fmt.Errorf("commit: %w", err)
	}
	return result, nil
}

const milestoneShipsAlongsideColumns = `id, scope_id, milestone_id, body, position, ` +
	`created_by_acting_iss, created_by_acting_sub, created_by_acting_kind, ` +
	`created_by_on_behalf_of_iss, created_by_on_behalf_of_sub, created_by_on_behalf_of_kind, created_at`

func scanMilestoneShipsAlongside(row pgx.Row) (MilestoneShipsAlongside, error) {
	var d MilestoneShipsAlongside
	var actingKind, onBehalfOfKind string
	err := row.Scan(
		&d.ID, &d.ScopeID, &d.MilestoneID, &d.Body, &d.Position,
		&d.CreatedByActing.Iss, &d.CreatedByActing.Sub, &actingKind,
		&d.CreatedByOnBehalfOf.Iss, &d.CreatedByOnBehalfOf.Sub, &onBehalfOfKind,
		&d.CreatedAt,
	)
	if err != nil {
		return MilestoneShipsAlongside{}, err
	}
	d.CreatedByActing.Kind = SubjectKind(actingKind)
	d.CreatedByOnBehalfOf.Kind = SubjectKind(onBehalfOfKind)
	return d, nil
}

func (s milestoneAuthoringStore) AddShipsAlongside(ctx context.Context, scopeID, milestoneID uuid.UUID, body string, acting, onBehalfOf Subject) (MilestoneShipsAlongside, error) {
	if body == "" {
		return MilestoneShipsAlongside{}, fmt.Errorf("body: required")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return MilestoneShipsAlongside{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	exists, err := currentRowExists(ctx, tx, "milestone_ref", milestoneID, scopeID)
	if err != nil {
		return MilestoneShipsAlongside{}, err
	}
	if !exists {
		return MilestoneShipsAlongside{}, errParentNotFound("milestone_ref", milestoneID)
	}

	position, err := nextSiblingPosition(ctx, tx, "milestone_ships_alongside", "milestone_id", milestoneID, scopeID)
	if err != nil {
		return MilestoneShipsAlongside{}, err
	}

	row, err := scanMilestoneShipsAlongside(tx.QueryRow(ctx, `
		INSERT INTO milestone_ships_alongside (
			scope_id, milestone_id, body, position,
			created_by_acting_iss, created_by_acting_sub, created_by_acting_kind,
			created_by_on_behalf_of_iss, created_by_on_behalf_of_sub, created_by_on_behalf_of_kind
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING `+milestoneShipsAlongsideColumns,
		scopeID, milestoneID, body, position,
		acting.Iss, acting.Sub, string(acting.Kind),
		onBehalfOf.Iss, onBehalfOf.Sub, string(onBehalfOf.Kind)))
	if err != nil {
		return MilestoneShipsAlongside{}, fmt.Errorf("insert milestone_ships_alongside: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return MilestoneShipsAlongside{}, fmt.Errorf("commit: %w", err)
	}
	return row, nil
}

func (s milestoneAuthoringStore) ListShipsAlongside(ctx context.Context, milestoneID uuid.UUID) ([]MilestoneShipsAlongside, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+milestoneShipsAlongsideColumns+`
		FROM milestone_ships_alongside
		WHERE milestone_id = $1 AND valid_to IS NULL
		ORDER BY position
	`, milestoneID)
	if err != nil {
		return nil, fmt.Errorf("list milestone_ships_alongside: %w", err)
	}
	defer rows.Close()

	var out []MilestoneShipsAlongside
	for rows.Next() {
		d, err := scanMilestoneShipsAlongside(rows)
		if err != nil {
			return nil, fmt.Errorf("scan milestone_ships_alongside: %w", err)
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
