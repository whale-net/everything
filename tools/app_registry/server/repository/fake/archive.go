package fake

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// MarkArtifactArchived mirrors postgres's artifactRepo.MarkArtifactArchived.
func (r *Registry) MarkArtifactArchived(ctx context.Context, artifactID string, archivedAt time.Time) (*repository.Artifact, error) {
	a, ok := r.state.Artifacts[artifactID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	switch a.State {
	case repository.ArtifactStatePublished:
	case repository.ArtifactStateArchived:
		return nil, fmt.Errorf("%w: artifact %s", repository.ErrArtifactArchived, artifactID)
	default:
		return nil, fmt.Errorf("%w: artifact %s is %q, not \"published\" -- MarkArtifactArchived cannot start from here",
			repository.ErrFailedPrecondition, artifactID, a.State)
	}
	if _, preserved := r.state.ArtifactPreservations[artifactID]; preserved {
		return nil, fmt.Errorf("%w: artifact %s", repository.ErrArtifactPreserved, artifactID)
	}
	if archivedAt.IsZero() {
		archivedAt = timeNow()
	}
	t := archivedAt
	a.State = repository.ArtifactStateArchived
	a.ArchivedAt = &t
	a.ArchiveFailReason = ""
	a.StateChangedAt = t
	a = r.livePromotability(a)
	r.state.Artifacts[artifactID] = a
	out := a
	return &out, nil
}

// RecordArtifactArchiveFailure mirrors postgres's
// artifactRepo.RecordArtifactArchiveFailure.
func (r *Registry) RecordArtifactArchiveFailure(ctx context.Context, artifactID, reason string) error {
	a, ok := r.state.Artifacts[artifactID]
	if !ok {
		return repository.ErrNotFound
	}
	a.ArchiveFailReason = reason
	r.state.Artifacts[artifactID] = a
	return nil
}

// archiveFake implements repository.ArchiveRepository against the fake's
// in-memory state.
type archiveFake struct{ r *Registry }

func validFakeArchivePlanTrigger(t repository.ArchivePlanTrigger) bool {
	switch t {
	case repository.ArchivePlanTriggerSchedule, repository.ArchivePlanTriggerManual:
		return true
	}
	return false
}

func validFakeArchivePlanStatus(s repository.ArchivePlanStatus) bool {
	switch s {
	case repository.ArchivePlanStatusAccumulated, repository.ArchivePlanStatusApproved,
		repository.ArchivePlanStatusExecuting, repository.ArchivePlanStatusCompleted,
		repository.ArchivePlanStatusFailed:
		return true
	}
	return false
}

func validFakeStorageBackend(b repository.StorageBackend) bool {
	switch b {
	case repository.StorageBackendGHCR, repository.StorageBackendChartMuseum, repository.StorageBackendS3:
		return true
	}
	return false
}

func validFakeArchiveRunStatus(s repository.ArchiveRunStatus) bool {
	switch s {
	case repository.ArchiveRunStatusRunning, repository.ArchiveRunStatusSucceeded,
		repository.ArchiveRunStatusPartialFailure, repository.ArchiveRunStatusFailed:
		return true
	}
	return false
}

func validFakeArchiveRunItemStatus(s repository.ArchiveRunItemStatus) bool {
	switch s {
	case repository.ArchiveRunItemStatusPending, repository.ArchiveRunItemStatusSucceeded,
		repository.ArchiveRunItemStatusFailed, repository.ArchiveRunItemStatusSkipped:
		return true
	}
	return false
}

func validFakeArchiveCandidateKind(k repository.ArtifactKind) bool {
	switch k {
	case repository.ArtifactKindImage, repository.ArtifactKindChart,
		repository.ArtifactKindBinary, repository.ArtifactKindFirmware:
		return true
	}
	return false
}

func (f archiveFake) PreserveArtifacts(ctx context.Context, artifactIDs []string, actor, reason string) ([]repository.ArtifactPreservation, error) {
	if len(artifactIDs) == 0 {
		return nil, fmt.Errorf("%w: artifact_ids must not be empty", repository.ErrInvalidArgument)
	}
	seen := make(map[string]bool, len(artifactIDs))
	ids := make([]string, 0, len(artifactIDs))
	for _, id := range artifactIDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	for _, id := range ids {
		if _, ok := f.r.state.Artifacts[id]; !ok {
			return nil, fmt.Errorf("%w: artifact %s", repository.ErrNotFound, id)
		}
	}
	now := timeNow()
	out := make([]repository.ArtifactPreservation, 0, len(ids))
	for _, id := range ids {
		p := repository.ArtifactPreservation{
			ArtifactID:  id,
			PreservedAt: now,
			PreservedBy: actor,
			Reason:      reason,
		}
		f.r.state.ArtifactPreservations[id] = p
		e := repository.ArtifactPreservationEvent{
			PreservationEventID: uuid.NewString(),
			ArtifactID:          id,
			Action:              repository.PreservationActionPreserve,
			Actor:               actor,
			Reason:              reason,
			OccurredAt:          now,
		}
		f.r.state.ArtifactPreservationEvents[e.PreservationEventID] = e
		out = append(out, p)
	}
	return out, nil
}

func (f archiveFake) UnpreserveArtifact(ctx context.Context, artifactID, actor, reason string) error {
	if _, ok := f.r.state.Artifacts[artifactID]; !ok {
		return fmt.Errorf("%w: artifact %s", repository.ErrNotFound, artifactID)
	}
	if _, preserved := f.r.state.ArtifactPreservations[artifactID]; !preserved {
		return nil
	}
	delete(f.r.state.ArtifactPreservations, artifactID)
	e := repository.ArtifactPreservationEvent{
		PreservationEventID: uuid.NewString(),
		ArtifactID:          artifactID,
		Action:              repository.PreservationActionUnpreserve,
		Actor:               actor,
		Reason:              reason,
		OccurredAt:          timeNow(),
	}
	f.r.state.ArtifactPreservationEvents[e.PreservationEventID] = e
	return nil
}

func (f archiveFake) IsArtifactPreserved(ctx context.Context, artifactID string) (bool, error) {
	if _, ok := f.r.state.Artifacts[artifactID]; !ok {
		return false, fmt.Errorf("%w: artifact %s", repository.ErrNotFound, artifactID)
	}
	_, preserved := f.r.state.ArtifactPreservations[artifactID]
	return preserved, nil
}

func (f archiveFake) ListArtifactPreservations(ctx context.Context, artifactIDs []string) ([]repository.ArtifactPreservation, error) {
	allowed := map[string]bool{}
	for _, id := range artifactIDs {
		allowed[id] = true
	}
	var out []repository.ArtifactPreservation
	for _, p := range f.r.state.ArtifactPreservations {
		if len(artifactIDs) > 0 && !allowed[p.ArtifactID] {
			continue
		}
		out = append(out, p)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].PreservedAt.Equal(out[j].PreservedAt) {
			return out[i].PreservedAt.After(out[j].PreservedAt)
		}
		return out[i].ArtifactID > out[j].ArtifactID
	})
	return out, nil
}

func (f archiveFake) ListPreservationEvents(ctx context.Context, artifactID string) ([]repository.ArtifactPreservationEvent, error) {
	var out []repository.ArtifactPreservationEvent
	for _, e := range f.r.state.ArtifactPreservationEvents {
		if e.ArtifactID == artifactID {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].OccurredAt.Equal(out[j].OccurredAt) {
			return out[i].OccurredAt.Before(out[j].OccurredAt)
		}
		return out[i].PreservationEventID < out[j].PreservationEventID
	})
	return out, nil
}

func (f archiveFake) CreateArchivePlan(ctx context.Context, plan repository.ArchivePlan, candidates []repository.ArchiveCandidate) (*repository.ArchivePlan, []repository.ArchiveCandidate, error) {
	if plan.TriggerKind == "" {
		plan.TriggerKind = repository.ArchivePlanTriggerSchedule
	}
	if plan.Status == "" {
		plan.Status = repository.ArchivePlanStatusAccumulated
	}
	if !validFakeArchivePlanTrigger(plan.TriggerKind) {
		return nil, nil, fmt.Errorf("%w: unknown archive plan trigger %q", repository.ErrInvalidArgument, plan.TriggerKind)
	}
	if !validFakeArchivePlanStatus(plan.Status) {
		return nil, nil, fmt.Errorf("%w: unknown archive plan status %q", repository.ErrInvalidArgument, plan.Status)
	}
	seenArtifacts := make(map[string]bool, len(candidates))
	for _, c := range candidates {
		if c.ArtifactID == "" {
			return nil, nil, fmt.Errorf("%w: archive candidate artifact_id is required", repository.ErrInvalidArgument)
		}
		if seenArtifacts[c.ArtifactID] {
			return nil, nil, fmt.Errorf("%w: duplicate archive candidate artifact %s", repository.ErrAlreadyExists, c.ArtifactID)
		}
		seenArtifacts[c.ArtifactID] = true
		if _, ok := f.r.state.Artifacts[c.ArtifactID]; !ok {
			return nil, nil, fmt.Errorf("%w: archive candidate references unknown artifact %s", repository.ErrFailedPrecondition, c.ArtifactID)
		}
		if !validFakeArchiveCandidateKind(c.Kind) {
			return nil, nil, fmt.Errorf("%w: unknown archive candidate kind %q", repository.ErrInvalidArgument, c.Kind)
		}
		if !validFakeStorageBackend(c.StorageBackend) {
			return nil, nil, fmt.Errorf("%w: unknown storage backend %q", repository.ErrInvalidArgument, c.StorageBackend)
		}
	}

	if plan.CreatedAt.IsZero() {
		plan.CreatedAt = timeNow()
	}
	plan.ArchivePlanID = uuid.NewString()
	f.r.state.ArchivePlans[plan.ArchivePlanID] = plan

	out := make([]repository.ArchiveCandidate, 0, len(candidates))
	for _, c := range candidates {
		c.ArchivePlanID = plan.ArchivePlanID
		c.ArchiveCandidateID = uuid.NewString()
		f.r.state.ArchiveCandidates[c.ArchiveCandidateID] = c
		out = append(out, c)
	}
	created := plan
	return &created, out, nil
}

func (f archiveFake) GetArchivePlan(ctx context.Context, planID string) (*repository.ArchivePlan, []repository.ArchiveCandidate, error) {
	plan, ok := f.r.state.ArchivePlans[planID]
	if !ok {
		return nil, nil, repository.ErrNotFound
	}
	var candidates []repository.ArchiveCandidate
	for _, c := range f.r.state.ArchiveCandidates {
		if c.ArchivePlanID == planID {
			candidates = append(candidates, c)
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].ArchiveCandidateID < candidates[j].ArchiveCandidateID
	})
	out := plan
	return &out, candidates, nil
}

const defaultFakeArchivePlanPageSize = 50

func (f archiveFake) ListArchivePlans(ctx context.Context, pageSize int32, pageToken string) ([]repository.ArchivePlan, string, error) {
	if pageSize <= 0 {
		pageSize = defaultFakeArchivePlanPageSize
	}
	var all []repository.ArchivePlan
	for _, p := range f.r.state.ArchivePlans {
		all = append(all, p)
	}
	sort.Slice(all, func(i, j int) bool {
		if !all[i].CreatedAt.Equal(all[j].CreatedAt) {
			return all[i].CreatedAt.After(all[j].CreatedAt)
		}
		return all[i].ArchivePlanID > all[j].ArchivePlanID
	})
	if pageToken != "" {
		cursorTS, cursorID, err := decodeFakeCursor(pageToken)
		if err != nil {
			return nil, "", err
		}
		var resumed []repository.ArchivePlan
		for _, p := range all {
			if p.CreatedAt.Before(cursorTS) || (p.CreatedAt.Equal(cursorTS) && p.ArchivePlanID < cursorID) {
				resumed = append(resumed, p)
			}
		}
		all = resumed
	}
	var nextPageToken string
	if int32(len(all)) > pageSize {
		last := all[pageSize-1]
		nextPageToken = encodeFakeCursor(last.CreatedAt, last.ArchivePlanID)
		all = all[:pageSize]
	}
	return all, nextPageToken, nil
}

func (f archiveFake) CreateArchiveRun(ctx context.Context, run repository.ArchiveRun, items []repository.ArchiveRunItem) (*repository.ArchiveRun, []repository.ArchiveRunItem, error) {
	if run.Status == "" {
		run.Status = repository.ArchiveRunStatusRunning
	}
	if !validFakeArchiveRunStatus(run.Status) {
		return nil, nil, fmt.Errorf("%w: unknown archive run status %q", repository.ErrInvalidArgument, run.Status)
	}
	if run.ArchivePlanID != "" {
		if _, ok := f.r.state.ArchivePlans[run.ArchivePlanID]; !ok {
			return nil, nil, fmt.Errorf("%w: archive run references unknown archive plan %s", repository.ErrFailedPrecondition, run.ArchivePlanID)
		}
	}
	items = append([]repository.ArchiveRunItem(nil), items...)
	seenArtifacts := make(map[string]bool, len(items))
	for i := range items {
		it := &items[i]
		if it.ArtifactID == "" {
			return nil, nil, fmt.Errorf("%w: archive run item artifact_id is required", repository.ErrInvalidArgument)
		}
		if seenArtifacts[it.ArtifactID] {
			return nil, nil, fmt.Errorf("%w: duplicate archive run item artifact %s", repository.ErrAlreadyExists, it.ArtifactID)
		}
		seenArtifacts[it.ArtifactID] = true
		if _, ok := f.r.state.Artifacts[it.ArtifactID]; !ok {
			return nil, nil, fmt.Errorf("%w: archive run item references unknown artifact %s", repository.ErrFailedPrecondition, it.ArtifactID)
		}
		if it.ArchiveCandidateID != "" {
			if _, ok := f.r.state.ArchiveCandidates[it.ArchiveCandidateID]; !ok {
				return nil, nil, fmt.Errorf("%w: archive run item references unknown candidate %s", repository.ErrFailedPrecondition, it.ArchiveCandidateID)
			}
		}
		if !validFakeStorageBackend(it.StorageBackend) {
			return nil, nil, fmt.Errorf("%w: unknown storage backend %q", repository.ErrInvalidArgument, it.StorageBackend)
		}
		if it.Status == "" {
			it.Status = repository.ArchiveRunItemStatusPending
		}
		if !validFakeArchiveRunItemStatus(it.Status) {
			return nil, nil, fmt.Errorf("%w: unknown archive run item status %q", repository.ErrInvalidArgument, it.Status)
		}
	}

	if run.StartedAt.IsZero() {
		run.StartedAt = timeNow()
	}
	run.ArchiveRunID = uuid.NewString()
	f.r.state.ArchiveRuns[run.ArchiveRunID] = run
	out := make([]repository.ArchiveRunItem, 0, len(items))
	for _, it := range items {
		it.ArchiveRunID = run.ArchiveRunID
		it.ArchiveRunItemID = uuid.NewString()
		f.r.state.ArchiveRunItems[it.ArchiveRunItemID] = it
		out = append(out, it)
	}
	created := run
	return &created, out, nil
}

func (f archiveFake) RecordArchiveRunItemOutcome(ctx context.Context, itemID string, status repository.ArchiveRunItemStatus, failureReason string, completedAt time.Time) (*repository.ArchiveRunItem, error) {
	if !validFakeArchiveRunItemStatus(status) {
		return nil, fmt.Errorf("%w: unknown archive run item status %q", repository.ErrInvalidArgument, status)
	}
	it, ok := f.r.state.ArchiveRunItems[itemID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	if completedAt.IsZero() {
		completedAt = timeNow()
	}
	it.Status = status
	if status == repository.ArchiveRunItemStatusFailed {
		it.FailureReason = failureReason
	} else {
		it.FailureReason = ""
	}
	c := completedAt
	it.CompletedAt = &c
	f.r.state.ArchiveRunItems[itemID] = it
	out := it
	return &out, nil
}

func (f archiveFake) CompleteArchiveRun(ctx context.Context, runID string, status repository.ArchiveRunStatus, completedAt time.Time) (*repository.ArchiveRun, error) {
	if !validFakeArchiveRunStatus(status) {
		return nil, fmt.Errorf("%w: unknown archive run status %q", repository.ErrInvalidArgument, status)
	}
	run, ok := f.r.state.ArchiveRuns[runID]
	if !ok {
		return nil, repository.ErrNotFound
	}
	if completedAt.IsZero() {
		completedAt = timeNow()
	}
	var succeeded, failed, skipped int32
	for _, it := range f.r.state.ArchiveRunItems {
		if it.ArchiveRunID != runID {
			continue
		}
		switch it.Status {
		case repository.ArchiveRunItemStatusSucceeded:
			succeeded++
		case repository.ArchiveRunItemStatusFailed:
			failed++
		case repository.ArchiveRunItemStatusSkipped:
			skipped++
		}
	}
	run.Status = status
	c := completedAt
	run.CompletedAt = &c
	run.SucceededCount = succeeded
	run.FailedCount = failed
	run.SkippedCount = skipped
	f.r.state.ArchiveRuns[runID] = run
	out := run
	return &out, nil
}

func (f archiveFake) GetArchiveRun(ctx context.Context, runID string) (*repository.ArchiveRun, []repository.ArchiveRunItem, error) {
	run, ok := f.r.state.ArchiveRuns[runID]
	if !ok {
		return nil, nil, repository.ErrNotFound
	}
	var items []repository.ArchiveRunItem
	for _, it := range f.r.state.ArchiveRunItems {
		if it.ArchiveRunID == runID {
			items = append(items, it)
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].ArchiveRunItemID < items[j].ArchiveRunItemID
	})
	out := run
	return &out, items, nil
}

func (f archiveFake) ListArchiveRuns(ctx context.Context, planID string) ([]repository.ArchiveRun, error) {
	var out []repository.ArchiveRun
	for _, run := range f.r.state.ArchiveRuns {
		if planID != "" && run.ArchivePlanID != planID {
			continue
		}
		out = append(out, run)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.After(out[j].StartedAt)
		}
		return out[i].ArchiveRunID > out[j].ArchiveRunID
	})
	return out, nil
}
