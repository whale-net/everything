package viewdata

import pb "github.com/whale-net/everything/tools/app_registry/protos"

// ArchiveQueueFilter is the admin archive queue's current filter state.
// IncludePreserved defaults to false (FR-13).
type ArchiveQueueFilter struct {
	Search           string
	IncludePreserved bool
	PlanID           string
}

// ArchiveQueueRow is one accumulated archive candidate with its plan context.
type ArchiveQueueRow struct {
	Candidate *pb.ArchiveCandidate
	Plan      *pb.ArchivePlan
}

// ArchiveQueueData is everything the admin archive queue screen renders.
type ArchiveQueueData struct {
	Filter ArchiveQueueFilter
	Rows   []ArchiveQueueRow
	// Plans lists accumulated plans available to the plan filter dropdown.
	Plans []*pb.ArchivePlan

	// CanManage is true when the caller holds app-registry-admin (LB4).
	CanManage bool
	// SelectedIDs echoes the currently selected candidate ids across renders.
	SelectedIDs []string

	// RunLockoutActive is fed from live Temporal run status (FR-15).
	RunLockoutActive    bool
	RunLockoutStatus    string
	RunLockoutStartedAt string

	// UnpreserveCandidateID identifies the candidate targeted by the
	// danger-zone unpreserve confirmation.
	UnpreserveCandidateID string
	UnpreserveArtifactID  string
	UnpreserveReason      string
	UnpreserveConfirmOpen bool

	ErrMsg string
}
