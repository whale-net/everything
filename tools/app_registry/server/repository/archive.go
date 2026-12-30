package repository

import "time"

// ArtifactPreservation is the current preservation marker for an artifact.
// A row's presence exempts the artifact from archival (FR-12).
type ArtifactPreservation struct {
	ArtifactID  string
	PreservedAt time.Time
	PreservedBy string
	Reason      string
}

// PreservationAction mirrors artifact_preservation_event.action.
type PreservationAction string

const (
	PreservationActionPreserve   PreservationAction = "preserve"
	PreservationActionUnpreserve PreservationAction = "unpreserve"
)

// ArtifactPreservationEvent is one append-only audit entry for a preserve or
// danger-zone unpreserve action (FR-12).
type ArtifactPreservationEvent struct {
	PreservationEventID string
	ArtifactID          string
	Action              PreservationAction
	Actor               string
	Reason              string
	OccurredAt          time.Time
}

// ArchivePlanStatus mirrors archive_plan.status.
type ArchivePlanStatus string

const (
	ArchivePlanStatusAccumulated ArchivePlanStatus = "accumulated"
	ArchivePlanStatusApproved    ArchivePlanStatus = "approved"
	ArchivePlanStatusExecuting   ArchivePlanStatus = "executing"
	ArchivePlanStatusCompleted   ArchivePlanStatus = "completed"
	ArchivePlanStatusFailed      ArchivePlanStatus = "failed"
)

// ArchivePlanTrigger mirrors archive_plan.trigger_kind.
type ArchivePlanTrigger string

const (
	ArchivePlanTriggerSchedule ArchivePlanTrigger = "schedule"
	ArchivePlanTriggerManual   ArchivePlanTrigger = "manual"
)

// StorageBackend is the authoritative store a candidate's backing object
// lives in (FR-7).
type StorageBackend string

const (
	StorageBackendGHCR        StorageBackend = "ghcr"
	StorageBackendChartMuseum StorageBackend = "chartmuseum"
	StorageBackendS3          StorageBackend = "s3"
)

// ArchivePlan is one persisted retention-evaluation preview (FR-4).
type ArchivePlan struct {
	ArchivePlanID  string
	CreatedAt      time.Time
	TriggerKind    ArchivePlanTrigger
	TriggeredBy    string
	Status         ArchivePlanStatus
	ProtectedCount int32
	ExcludedCount  int32
	PreservedCount int32
	CandidateCount int32
}

// ArchiveCandidate is one candidate row on an ArchivePlan.
type ArchiveCandidate struct {
	ArchiveCandidateID string
	ArchivePlanID      string
	ArtifactID         string
	OwnerID            string
	OwnerFullName      string
	Kind               ArtifactKind
	Version            string
	StorageBackend     StorageBackend
	TargetReference    string
	Reason             string
	Preserved          bool
}

// ArchiveRunStatus mirrors archive_run.status.
type ArchiveRunStatus string

const (
	ArchiveRunStatusRunning        ArchiveRunStatus = "running"
	ArchiveRunStatusSucceeded      ArchiveRunStatus = "succeeded"
	ArchiveRunStatusPartialFailure ArchiveRunStatus = "partial_failure"
	ArchiveRunStatusFailed         ArchiveRunStatus = "failed"
)

// ArchiveRun is one approved deletion execution (FR-10, FR-11).
type ArchiveRun struct {
	ArchiveRunID   string
	ArchivePlanID  string
	StartedAt      time.Time
	CompletedAt    *time.Time
	Status         ArchiveRunStatus
	SucceededCount int32
	FailedCount    int32
	SkippedCount   int32
}

// ArchiveRunItemStatus mirrors archive_run_item.status.
type ArchiveRunItemStatus string

const (
	ArchiveRunItemStatusPending   ArchiveRunItemStatus = "pending"
	ArchiveRunItemStatusSucceeded ArchiveRunItemStatus = "succeeded"
	ArchiveRunItemStatusFailed    ArchiveRunItemStatus = "failed"
	ArchiveRunItemStatusSkipped   ArchiveRunItemStatus = "skipped"
)

// ArchiveRunItem is the per-resource outcome of one ArchiveRun (FR-11).
type ArchiveRunItem struct {
	ArchiveRunItemID   string
	ArchiveRunID       string
	ArchiveCandidateID string
	ArtifactID         string
	StorageBackend     StorageBackend
	TargetReference    string
	Status             ArchiveRunItemStatus
	FailureReason      string
	CompletedAt        *time.Time
}
