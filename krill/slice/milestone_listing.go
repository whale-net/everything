// This file (issue #2689, FR11, C28) is krill's product-wide delivery
// listing query: every milestone and milepebble under a Product, its
// current status (#2685's derived, batched MilestoneStatusEventStore.
// CurrentStatuses), and its delivery-axis relations (#2683's Delivers/
// Must-not-foreclose, #2684's milepebbles, #2686's shipped/unshipped
// breakdown) -- one call answering "what is planned versus what is merely
// spec'd" for a whole product, the read the `Agent` persona (root plan
// issue #2681 -- Personas) actually calls.
//
// A projection over //krill/slice's existing typed Document (LB7), not a
// second, hand-rolled entity shape: MilestoneListingEntry.Delivers/
// MustNotForeclose/MilepebbleListingEntry.Delivers are all Document
// values, assembled the same GetEntitySetSlice way GetDeliveryBreakdown
// (query.go, issue #2686) already does. Only the milestone/milepebble
// container fields themselves (id, name, outcome, FR budget, status,
// deferrals) are new -- store.MilestoneRef/store.MilestoneDeferral have
// no Document-shaped equivalent, since a milestone_ref row is not one of
// the four M1 spec-entity kinds Document's fields cover.
package slice

import (
	"context"
	"fmt"
	"sort"

	"github.com/google/uuid"

	"github.com/whale-net/everything/krill/store"
)

// MilepebbleListingEntry is one milepebble's row in a
// MilestoneListingEntry.Milepebbles list (issue #2684's kind='milepebble'
// milestone_ref rows). A milepebble carries no Must-not-foreclose
// associations or deferrals of its own (FR3) -- only a Delivers subset of
// its parent milestone's own Delivers set, so unlike
// MilestoneListingEntry this type has no MustNotForeclose or Deferrals
// field.
type MilepebbleListingEntry struct {
	ID       uuid.UUID             `json:"id"`
	Name     string                `json:"name"`
	Outcome  *string               `json:"outcome"`
	Status   store.MilestoneStatus `json:"status"`
	Delivers Document              `json:"delivers"`

	// ShippedCount/UnshippedCount mirror MilestoneListingEntry's own
	// fields -- see that field's doc comment. Both nil unless Status is
	// store.MilestoneStatusPartiallyComplete.
	ShippedCount   *int `json:"shipped_count,omitempty"`
	UnshippedCount *int `json:"unshipped_count,omitempty"`
}

// MilestoneListingEntry is one milestone's row in a DeliveryListing
// (issue #2689, FR11). Delivers/MustNotForeclose reuse this package's
// existing typed entities (LB7) via GetEntitySetSlice, never a bare id
// list. Milepebbles is this milestone's own children, in Position order
// (issue #2682) -- present even when this milestone itself did not match
// the caller's status filter, so long as at least one milepebble did; see
// ListProductDelivery's own doc comment for that rule.
type MilestoneListingEntry struct {
	ID       uuid.UUID             `json:"id"`
	Name     string                `json:"name"`
	Outcome  *string               `json:"outcome"`
	FRBudget *int                  `json:"fr_budget"`
	Status   store.MilestoneStatus `json:"status"`
	Delivers Document              `json:"delivers"`

	// Position is the milestone's own ordering among its siblings (issue
	// #2682's creation order). The slice above is already SORTED by it
	// ascending, so a consumer that reorders (the Milestones table lists
	// highest position first) needs the value itself -- the slice's order
	// alone cannot be reversed without losing the tiebreak.
	Position int `json:"position"`

	MustNotForeclose Document      `json:"must_not_foreclose"`
	Deferrals        []DeferralDTO `json:"deferrals"`

	// ShippedCount/UnshippedCount are populated only when Status is
	// store.MilestoneStatusPartiallyComplete -- issue #2686's per-item
	// shipped/unshipped breakdown, inlined here so FR11's listing answers
	// FR10's question for these rows without a second
	// GET /milestones/{id}/delivery round trip. Nil for every other
	// status, never a pair of zero-value ints (a nil pair means "not
	// applicable", not "zero shipped, zero unshipped").
	ShippedCount   *int `json:"shipped_count,omitempty"`
	UnshippedCount *int `json:"unshipped_count,omitempty"`

	Milepebbles []MilepebbleListingEntry `json:"milepebbles"`
}

// DeliveryListing is ListProductDelivery's result (FR11): every milestone
// under a product, in Position order (issue #2682), matching the
// caller's status filter -- see ListProductDelivery's own doc comment for
// exactly what "matching" means once milepebbles are involved.
type DeliveryListing struct {
	Milestones []MilestoneListingEntry `json:"milestones"`
}

// ListProductDelivery is FR11 (issue #2689, C28): every milestone and
// milepebble under productID, filtered to statuses -- an empty statuses
// means "all", never "none".
//
// kind='backlog' rows (issue #2687, not yet landed as of this method)
// never appear here: only MilestoneKindMilestone rows are ever a
// top-level DeliveryListing.Milestones entry, mirroring
// store.MilestoneStore.ListRefsByProduct's own kind filter -- a future
// backlog kind is excluded by that same filter, not a separate check this
// method would need to add later.
//
// The status filter applies to milestones and milepebbles independently:
// a milestone that does not itself match but has a matching milepebble is
// still returned, carrying only its matching milepebbles -- dropping the
// parent instead would leave a matching milepebble with no visible
// container, which makes the response unreadable. A filter that includes
// store.MilestoneStatusNotStarted must still surface a container with
// zero MilestoneStatusEvent rows (store.MilestoneStatusEventStore.
// CurrentStatuses' own derivation, milestone_status.go) -- this method
// never issues a naive `WHERE status = ...` query, which a zero-row
// container would silently fail to match.
//
// Status derivation is batched: every milestone and milepebble id under
// productID is resolved through one CurrentStatuses call, never one
// CurrentStatus call per id -- listing N containers must not cost N+1
// status queries. Every other read here is batched the same way and runs
// in one read-only transaction, so a call's query count and connection
// acquisitions are constant regardless of how many containers exist.
func (q *Querier) ListProductDelivery(ctx context.Context, scopeID, productID uuid.UUID, statuses []store.MilestoneStatus) (DeliveryListing, error) {
	var listing DeliveryListing
	err := q.store.InReadOnlyTx(ctx, func(st *store.Store) error {
		var err error
		listing, err = (&Querier{store: st}).listProductDelivery(ctx, scopeID, productID, statuses)
		return err
	})
	if err != nil {
		return DeliveryListing{}, err
	}
	return listing, nil
}

func (q *Querier) listProductDelivery(ctx context.Context, scopeID, productID uuid.UUID, statuses []store.MilestoneStatus) (DeliveryListing, error) {
	milestoneRefs, err := q.store.Milestones().ListRefsByProduct(ctx, scopeID, productID)
	if err != nil {
		return DeliveryListing{}, fmt.Errorf("list milestone_ref by product: %w", err)
	}

	// ListRefsByProduct orders by Name (lexicographic, for the renderer's
	// own use -- see that method's doc comment); this listing needs
	// Position order instead, so re-sort here in Go rather than touching
	// that method's SQL ORDER BY.
	sort.SliceStable(milestoneRefs, func(i, j int) bool {
		return milestoneRefs[i].Position < milestoneRefs[j].Position
	})

	milestoneIDs := make([]uuid.UUID, 0, len(milestoneRefs))
	for _, m := range milestoneRefs {
		milestoneIDs = append(milestoneIDs, m.ID)
	}
	milepebblesByMilestone, err := q.store.MilestoneAuthoring().ListMilepebblesByMilestones(ctx, milestoneIDs)
	if err != nil {
		return DeliveryListing{}, fmt.Errorf("list milepebbles by milestones: %w", err)
	}

	statusIDs := make([]uuid.UUID, 0, len(milestoneRefs)*2)
	statusIDs = append(statusIDs, milestoneIDs...)
	for _, m := range milestoneRefs {
		for _, mp := range milepebblesByMilestone[m.ID] {
			statusIDs = append(statusIDs, mp.ID)
		}
	}

	// One batched call for every milestone and milepebble id under
	// productID (see this method's own doc comment) -- never one
	// CurrentStatus call per container.
	statusByID, err := q.store.MilestoneStatus().CurrentStatuses(ctx, statusIDs)
	if err != nil {
		return DeliveryListing{}, fmt.Errorf("current statuses: %w", err)
	}

	matchesFilter := statusMatcher(statuses)

	type selectedMilepebbles struct {
		refs   []store.MilestoneRef
		status map[uuid.UUID]store.MilestoneStatus
	}
	selectedByMilestone := make(map[uuid.UUID]selectedMilepebbles, len(milestoneRefs))
	includedMilestoneIDs := make([]uuid.UUID, 0, len(milestoneRefs))
	includedContainerIDs := make([]uuid.UUID, 0, len(statusIDs))
	for _, m := range milestoneRefs {
		var sel []store.MilestoneRef
		selStatus := make(map[uuid.UUID]store.MilestoneStatus)
		for _, mp := range milepebblesByMilestone[m.ID] {
			mpStatus := statusByID[mp.ID]
			if !matchesFilter(mpStatus) {
				continue
			}
			sel = append(sel, mp)
			selStatus[mp.ID] = mpStatus
		}
		// A milestone is returned if it itself matches the filter, or if
		// at least one of its milepebbles does -- see this method's doc
		// comment for why dropping the parent in that second case would
		// make the response unreadable.
		if !matchesFilter(statusByID[m.ID]) && len(sel) == 0 {
			continue
		}
		selectedByMilestone[m.ID] = selectedMilepebbles{refs: sel, status: selStatus}
		includedMilestoneIDs = append(includedMilestoneIDs, m.ID)
		includedContainerIDs = append(includedContainerIDs, m.ID)
		for _, mp := range sel {
			includedContainerIDs = append(includedContainerIDs, mp.ID)
		}
	}

	if len(includedMilestoneIDs) == 0 {
		return DeliveryListing{}, nil
	}

	associationsByContainer, err := q.store.Milestones().ListAssociationsByMilestones(ctx, includedContainerIDs)
	if err != nil {
		return DeliveryListing{}, fmt.Errorf("list associations by milestones: %w", err)
	}

	deferralsByMilestone, err := q.store.MilestoneAuthoring().ListDeferralsByMilestones(ctx, includedMilestoneIDs)
	if err != nil {
		return DeliveryListing{}, fmt.Errorf("list deferrals by milestones: %w", err)
	}

	partialContainerIDs := make([]uuid.UUID, 0)
	for _, id := range includedContainerIDs {
		if statusByID[id] == store.MilestoneStatusPartiallyComplete {
			partialContainerIDs = append(partialContainerIDs, id)
		}
	}
	shippedByContainer, err := q.store.DeliveryShipments().ShippedEntityIDsByMilestones(ctx, partialContainerIDs)
	if err != nil {
		return DeliveryListing{}, fmt.Errorf("shipped entity ids by milestones: %w", err)
	}

	deliversIDsByContainer := make(map[uuid.UUID][]uuid.UUID, len(includedContainerIDs))
	mustNotForecloseIDsByMilestone := make(map[uuid.UUID][]uuid.UUID, len(includedMilestoneIDs))
	allEntityIDs := make([]uuid.UUID, 0)
	seenEntityID := make(map[uuid.UUID]struct{}, len(includedContainerIDs))
	addEntityIDs := func(ids []uuid.UUID) {
		for _, id := range ids {
			if _, ok := seenEntityID[id]; ok {
				continue
			}
			seenEntityID[id] = struct{}{}
			allEntityIDs = append(allEntityIDs, id)
		}
	}
	for _, id := range includedContainerIDs {
		deliversIDs, mustNotForecloseIDs := milestoneRelationSets(associationsByContainer[id])
		deliversIDsByContainer[id] = deliversIDs
		addEntityIDs(deliversIDs)
		if _, isMilestone := selectedByMilestone[id]; isMilestone {
			mustNotForecloseIDsByMilestone[id] = mustNotForecloseIDs
			addEntityIDs(mustNotForecloseIDs)
		}
	}

	entityDoc, err := q.GetEntitySetSlice(ctx, allEntityIDs)
	if err != nil {
		return DeliveryListing{}, fmt.Errorf("entity set slice for delivery listing: %w", err)
	}

	entries := make([]MilestoneListingEntry, 0, len(includedMilestoneIDs))
	for _, m := range milestoneRefs {
		sel, included := selectedByMilestone[m.ID]
		if !included {
			continue
		}
		milestoneStatus := statusByID[m.ID]

		delivers := documentSubset(entityDoc, deliversIDsByContainer[m.ID])
		mustNotForeclose := documentSubset(entityDoc, mustNotForecloseIDsByMilestone[m.ID])

		entry := MilestoneListingEntry{
			ID:               m.ID,
			Name:             m.Name,
			Outcome:          m.Outcome,
			FRBudget:         m.FRBudget,
			Status:           milestoneStatus,
			Position:         m.Position,
			Delivers:         delivers,
			MustNotForeclose: mustNotForeclose,
			Deferrals:        NewDeferralDTOs(deferralsByMilestone[m.ID]),
		}
		if milestoneStatus == store.MilestoneStatusPartiallyComplete {
			counts := breakdownCounts(deliversIDsByContainer[m.ID], shippedByContainer[m.ID])
			entry.ShippedCount = &counts.shipped
			entry.UnshippedCount = &counts.unshipped
		}

		for _, mp := range sel.refs {
			mpStatus := sel.status[mp.ID]
			mpEntry := MilepebbleListingEntry{
				ID:       mp.ID,
				Name:     mp.Name,
				Outcome:  mp.Outcome,
				Status:   mpStatus,
				Delivers: documentSubset(entityDoc, deliversIDsByContainer[mp.ID]),
			}
			if mpStatus == store.MilestoneStatusPartiallyComplete {
				counts := breakdownCounts(deliversIDsByContainer[mp.ID], shippedByContainer[mp.ID])
				mpEntry.ShippedCount = &counts.shipped
				mpEntry.UnshippedCount = &counts.unshipped
			}
			entry.Milepebbles = append(entry.Milepebbles, mpEntry)
		}
		entries = append(entries, entry)
	}

	return DeliveryListing{Milestones: entries}, nil
}

// statusMatcher returns a predicate reporting whether a given
// store.MilestoneStatus satisfies statuses -- an empty statuses means
// "all" (the predicate always reports true), never "none".
func statusMatcher(statuses []store.MilestoneStatus) func(store.MilestoneStatus) bool {
	if len(statuses) == 0 {
		return func(store.MilestoneStatus) bool { return true }
	}
	set := make(map[store.MilestoneStatus]struct{}, len(statuses))
	for _, s := range statuses {
		set[s] = struct{}{}
	}
	return func(s store.MilestoneStatus) bool {
		_, ok := set[s]
		return ok
	}
}

// milestoneRelationSets splits containerID's own `entity_milestone`
// associations (store.MilestoneStore.ListAssociationsByMilestone) into
// Delivers and Must-not-foreclose entity id lists -- the same split
// store.MilestoneAuthoringStore.GetMilestone already performs, reused
// here so both call sites agree on which relation wins a row with an
// unexpected value (default: Delivers).
func milestoneRelationSets(associations []store.EntityMilestone) (delivers, mustNotForeclose []uuid.UUID) {
	for _, a := range associations {
		switch a.Relation {
		case store.MilestoneRelationMustNotForeclose:
			mustNotForeclose = append(mustNotForeclose, a.EntityID)
		default:
			delivers = append(delivers, a.EntityID)
		}
	}
	return delivers, mustNotForeclose
}

type breakdownCount struct {
	shipped   int
	unshipped int
}

// breakdownCounts partitions deliveredIDs by shipped, matching
// DeliveryShipmentStore.DeliveryBreakdown's split.
func breakdownCounts(deliveredIDs []uuid.UUID, shipped map[uuid.UUID]bool) breakdownCount {
	var c breakdownCount
	for _, id := range deliveredIDs {
		if shipped[id] {
			c.shipped++
		} else {
			c.unshipped++
		}
	}
	return c
}

// documentSubset narrows doc to the entities named by ids, preserving
// doc's own order. An empty ids returns an empty Document, matching
// GetEntitySetSlice's own empty-input contract.
func documentSubset(doc Document, ids []uuid.UUID) Document {
	if len(ids) == 0 {
		return Document{SchemaVersion: SchemaVersion}
	}
	set := make(map[uuid.UUID]struct{}, len(ids))
	for _, id := range ids {
		set[id] = struct{}{}
	}
	out := Document{SchemaVersion: doc.SchemaVersion}
	for _, e := range doc.FeatureSets {
		if _, ok := set[e.ID]; ok {
			out.FeatureSets = append(out.FeatureSets, e)
		}
	}
	for _, e := range doc.Features {
		if _, ok := set[e.ID]; ok {
			out.Features = append(out.Features, e)
		}
	}
	for _, e := range doc.Requirements {
		if _, ok := set[e.ID]; ok {
			out.Requirements = append(out.Requirements, e)
		}
	}
	for _, e := range doc.Decisions {
		if _, ok := set[e.ID]; ok {
			out.Decisions = append(out.Decisions, e)
		}
	}
	return out
}

// DeferralDTO is the wire shape of one milestone deferral on every read
// surface (get_milestone, list_product_delivery, and their HTTP twins).
// ID is the handle amend_deferral takes.
type DeferralDTO struct {
	ID          string `json:"id"`
	Body        string `json:"body"`
	Destination string `json:"destination"`

	// CapabilityID is the cited Feature id, omitted when the deferral cites none.
	CapabilityID string `json:"capability_id,omitempty"`

	// CapabilityCn is the cited capability's current Cn, resolved at read time.
	CapabilityCn string `json:"capability_cn,omitempty"`
}

// NewDeferralDTOs converts store rows to DeferralDTOs, never nil so the
// JSON field is always an array.
func NewDeferralDTOs(deferrals []store.MilestoneDeferral) []DeferralDTO {
	out := make([]DeferralDTO, len(deferrals))
	for i, d := range deferrals {
		out[i] = DeferralDTO{ID: d.ID.String(), Body: d.Body, Destination: d.Destination}
		if d.CapabilityID != nil {
			out[i].CapabilityID = d.CapabilityID.String()
		}
		if d.CapabilityDisplayNumber != nil {
			out[i].CapabilityCn = fmt.Sprintf("C%d", *d.CapabilityDisplayNumber)
		}
	}
	return out
}

// DeliveryView selects list_product_delivery's response shape.
type DeliveryView string

const (
	// DeliveryViewFull is the default: the whole DeliveryListing.
	DeliveryViewFull DeliveryView = ""
	// DeliveryViewSummary returns a DeliverySummary: ids, names and statuses only.
	DeliveryViewSummary DeliveryView = "summary"
)

// MilepebbleSummaryEntry is one milepebble in a MilestoneSummaryEntry.
type MilepebbleSummaryEntry struct {
	ID     uuid.UUID             `json:"id"`
	Status store.MilestoneStatus `json:"status"`
}

// MilestoneSummaryEntry is one milestone in a DeliverySummary.
type MilestoneSummaryEntry struct {
	ID          uuid.UUID                `json:"id"`
	Name        string                   `json:"name"`
	Status      store.MilestoneStatus    `json:"status"`
	Milepebbles []MilepebbleSummaryEntry `json:"milepebbles"`
}

// DeliverySummary is the compact view=summary projection of a DeliveryListing.
type DeliverySummary struct {
	Milestones []MilestoneSummaryEntry `json:"milestones"`
}

// Summary projects l to its compact DeliverySummary.
func (l DeliveryListing) Summary() DeliverySummary {
	out := DeliverySummary{Milestones: make([]MilestoneSummaryEntry, len(l.Milestones))}
	for i, m := range l.Milestones {
		e := MilestoneSummaryEntry{ID: m.ID, Name: m.Name, Status: m.Status,
			Milepebbles: make([]MilepebbleSummaryEntry, len(m.Milepebbles))}
		for j, mp := range m.Milepebbles {
			e.Milepebbles[j] = MilepebbleSummaryEntry{ID: mp.ID, Status: mp.Status}
		}
		out.Milestones[i] = e
	}
	return out
}
