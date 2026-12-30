package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// MarkArtifactArchived implements repository.ArtifactRepository.MarkArtifactArchived
// -- the published -> archived lifecycle transition (migration 037). Digest
// and build identity stay untouched; archived_at and state_changed_at both
// record archivedAt.
func (r *artifactRepo) MarkArtifactArchived(ctx context.Context, artifactID string, archivedAt time.Time) (*repository.Artifact, error) {
	existing, err := r.GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: artifactID})
	if err != nil {
		return nil, err
	}
	switch existing.State {
	case repository.ArtifactStatePublished:
	case repository.ArtifactStateArchived:
		return nil, fmt.Errorf("%w: artifact %s", repository.ErrArtifactArchived, artifactID)
	default:
		return nil, fmt.Errorf("%w: artifact %s is %q, not \"published\" -- MarkArtifactArchived cannot start from here",
			repository.ErrFailedPrecondition, artifactID, existing.State)
	}

	var preserved bool
	if err := r.ex.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM artifact_preservation WHERE artifact_id = $1)`,
		artifactID).Scan(&preserved); err != nil {
		return nil, fmt.Errorf("mark artifact %s archived: check preservation: %w", artifactID, err)
	}
	if preserved {
		return nil, fmt.Errorf("%w: artifact %s", repository.ErrArtifactPreserved, artifactID)
	}

	if archivedAt.IsZero() {
		archivedAt = time.Now().UTC()
	}
	tag, err := r.ex.Exec(ctx, `
		UPDATE artifact
		   SET state = 'archived', archived_at = $2, archive_fail_reason = '', state_changed_at = $2
		 WHERE artifact_id = $1`,
		artifactID, archivedAt)
	if err != nil {
		return nil, fmt.Errorf("mark artifact %s archived: %w", artifactID, err)
	}
	if tag.RowsAffected() == 0 {
		return nil, repository.ErrNotFound
	}
	return r.GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: artifactID})
}

// RecordArtifactArchiveFailure implements
// repository.ArtifactRepository.RecordArtifactArchiveFailure -- stores the
// last archive attempt's failure without changing the lifecycle state.
func (r *artifactRepo) RecordArtifactArchiveFailure(ctx context.Context, artifactID, reason string) error {
	tag, err := r.ex.Exec(ctx, `
		UPDATE artifact SET archive_fail_reason = $2 WHERE artifact_id = $1`,
		artifactID, reason)
	if err != nil {
		return fmt.Errorf("record archive failure for artifact %s: %w", artifactID, err)
	}
	if tag.RowsAffected() == 0 {
		return repository.ErrNotFound
	}
	return nil
}

// archiveRepo implements repository.ArchiveRepository against migration
// 037's preservation, archive_plan/candidate, and archive_run/item tables.
type archiveRepo struct{ ex dbtx }

const artifactPreservationColumns = `artifact_id, preserved_at, preserved_by, reason`

const artifactPreservationEventColumns = `preservation_event_id, artifact_id, action, actor, reason, occurred_at`

const archivePlanColumns = `archive_plan_id, created_at, trigger_kind, triggered_by, status, protected_count, excluded_count, preserved_count, candidate_count`

const archiveCandidateColumns = `archive_candidate_id, archive_plan_id, artifact_id, owner_id, owner_full_name, kind, version, storage_backend, target_reference, reason, preserved`

const archiveRunColumns = `archive_run_id, archive_plan_id, started_at, completed_at, status, succeeded_count, failed_count, skipped_count`

const archiveRunItemColumns = `archive_run_item_id, archive_run_id, archive_candidate_id, artifact_id, storage_backend, target_reference, status, failure_reason, completed_at`

func scanArtifactPreservation(row pgx.Row) (repository.ArtifactPreservation, error) {
	var p repository.ArtifactPreservation
	if err := row.Scan(&p.ArtifactID, &p.PreservedAt, &p.PreservedBy, &p.Reason); err != nil {
		return repository.ArtifactPreservation{}, err
	}
	return p, nil
}

func scanArtifactPreservationEvent(row pgx.Row) (repository.ArtifactPreservationEvent, error) {
	var e repository.ArtifactPreservationEvent
	var action string
	if err := row.Scan(&e.PreservationEventID, &e.ArtifactID, &action, &e.Actor, &e.Reason, &e.OccurredAt); err != nil {
		return repository.ArtifactPreservationEvent{}, err
	}
	e.Action = repository.PreservationAction(action)
	return e, nil
}

func scanArchivePlan(row pgx.Row) (repository.ArchivePlan, error) {
	var p repository.ArchivePlan
	var trigger, status string
	if err := row.Scan(
		&p.ArchivePlanID, &p.CreatedAt, &trigger, &p.TriggeredBy, &status,
		&p.ProtectedCount, &p.ExcludedCount, &p.PreservedCount, &p.CandidateCount,
	); err != nil {
		return repository.ArchivePlan{}, err
	}
	p.TriggerKind = repository.ArchivePlanTrigger(trigger)
	p.Status = repository.ArchivePlanStatus(status)
	return p, nil
}

func scanArchiveCandidate(row pgx.Row) (repository.ArchiveCandidate, error) {
	var c repository.ArchiveCandidate
	var kind, backend string
	if err := row.Scan(
		&c.ArchiveCandidateID, &c.ArchivePlanID, &c.ArtifactID, &c.OwnerID, &c.OwnerFullName,
		&kind, &c.Version, &backend, &c.TargetReference, &c.Reason, &c.Preserved,
	); err != nil {
		return repository.ArchiveCandidate{}, err
	}
	c.Kind = repository.ArtifactKind(kind)
	c.StorageBackend = repository.StorageBackend(backend)
	return c, nil
}

func scanArchiveRun(row pgx.Row) (repository.ArchiveRun, error) {
	var rr repository.ArchiveRun
	var planID *string
	var completedAt *time.Time
	var status string
	if err := row.Scan(
		&rr.ArchiveRunID, &planID, &rr.StartedAt, &completedAt, &status,
		&rr.SucceededCount, &rr.FailedCount, &rr.SkippedCount,
	); err != nil {
		return repository.ArchiveRun{}, err
	}
	if planID != nil {
		rr.ArchivePlanID = *planID
	}
	rr.CompletedAt = completedAt
	rr.Status = repository.ArchiveRunStatus(status)
	return rr, nil
}

func scanArchiveRunItem(row pgx.Row) (repository.ArchiveRunItem, error) {
	var it repository.ArchiveRunItem
	var candidateID *string
	var backend, status string
	var completedAt *time.Time
	if err := row.Scan(
		&it.ArchiveRunItemID, &it.ArchiveRunID, &candidateID, &it.ArtifactID,
		&backend, &it.TargetReference, &status, &it.FailureReason, &completedAt,
	); err != nil {
		return repository.ArchiveRunItem{}, err
	}
	if candidateID != nil {
		it.ArchiveCandidateID = *candidateID
	}
	it.StorageBackend = repository.StorageBackend(backend)
	it.Status = repository.ArchiveRunItemStatus(status)
	it.CompletedAt = completedAt
	return it, nil
}

func validArchivePlanTrigger(t repository.ArchivePlanTrigger) bool {
	switch t {
	case repository.ArchivePlanTriggerSchedule, repository.ArchivePlanTriggerManual:
		return true
	}
	return false
}

func validArchivePlanStatus(s repository.ArchivePlanStatus) bool {
	switch s {
	case repository.ArchivePlanStatusAccumulated, repository.ArchivePlanStatusApproved,
		repository.ArchivePlanStatusExecuting, repository.ArchivePlanStatusCompleted,
		repository.ArchivePlanStatusFailed:
		return true
	}
	return false
}

func validStorageBackend(b repository.StorageBackend) bool {
	switch b {
	case repository.StorageBackendGHCR, repository.StorageBackendChartMuseum, repository.StorageBackendS3:
		return true
	}
	return false
}

func validArchiveRunStatus(s repository.ArchiveRunStatus) bool {
	switch s {
	case repository.ArchiveRunStatusRunning, repository.ArchiveRunStatusSucceeded,
		repository.ArchiveRunStatusPartialFailure, repository.ArchiveRunStatusFailed:
		return true
	}
	return false
}

func validArchiveRunItemStatus(s repository.ArchiveRunItemStatus) bool {
	switch s {
	case repository.ArchiveRunItemStatusPending, repository.ArchiveRunItemStatusSucceeded,
		repository.ArchiveRunItemStatusFailed, repository.ArchiveRunItemStatusSkipped:
		return true
	}
	return false
}

func validArchiveCandidateKind(k repository.ArtifactKind) bool {
	switch k {
	case repository.ArtifactKindImage, repository.ArtifactKindChart,
		repository.ArtifactKindBinary, repository.ArtifactKindFirmware:
		return true
	}
	return false
}

func (r *archiveRepo) artifactExists(ctx context.Context, artifactID string) (bool, error) {
	var exists bool
	if err := r.ex.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM artifact WHERE artifact_id = $1)`, artifactID).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

func (r *archiveRepo) PreserveArtifacts(ctx context.Context, artifactIDs []string, actor, reason string) ([]repository.ArtifactPreservation, error) {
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
		exists, err := r.artifactExists(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("preserve artifacts: check artifact %s: %w", id, err)
		}
		if !exists {
			return nil, fmt.Errorf("%w: artifact %s", repository.ErrNotFound, id)
		}
	}

	now := time.Now().UTC()
	out := make([]repository.ArtifactPreservation, 0, len(ids))
	for _, id := range ids {
		row := r.ex.QueryRow(ctx, `
			INSERT INTO artifact_preservation (artifact_id, preserved_at, preserved_by, reason)
			VALUES ($1, $2, $3, $4)
			ON CONFLICT (artifact_id) DO UPDATE
			   SET preserved_at = EXCLUDED.preserved_at,
			       preserved_by = EXCLUDED.preserved_by,
			       reason = EXCLUDED.reason
			RETURNING `+artifactPreservationColumns,
			id, now, actor, reason)
		p, err := scanArtifactPreservation(row)
		if err != nil {
			return nil, fmt.Errorf("preserve artifact %s: %w", id, err)
		}
		if _, err := r.ex.Exec(ctx, `
			INSERT INTO artifact_preservation_event
				(preservation_event_id, artifact_id, action, actor, reason, occurred_at)
			VALUES ($1, $2, 'preserve', $3, $4, $5)`,
			uuid.NewString(), id, actor, reason, now); err != nil {
			return nil, fmt.Errorf("record preserve event for artifact %s: %w", id, err)
		}
		out = append(out, p)
	}
	return out, nil
}

func (r *archiveRepo) UnpreserveArtifact(ctx context.Context, artifactID, actor, reason string) error {
	exists, err := r.artifactExists(ctx, artifactID)
	if err != nil {
		return fmt.Errorf("unpreserve artifact %s: check artifact: %w", artifactID, err)
	}
	if !exists {
		return fmt.Errorf("%w: artifact %s", repository.ErrNotFound, artifactID)
	}
	tag, err := r.ex.Exec(ctx, `DELETE FROM artifact_preservation WHERE artifact_id = $1`, artifactID)
	if err != nil {
		return fmt.Errorf("unpreserve artifact %s: %w", artifactID, err)
	}
	if tag.RowsAffected() == 0 {
		return nil
	}
	if _, err := r.ex.Exec(ctx, `
		INSERT INTO artifact_preservation_event
			(preservation_event_id, artifact_id, action, actor, reason, occurred_at)
		VALUES ($1, $2, 'unpreserve', $3, $4, $5)`,
		uuid.NewString(), artifactID, actor, reason, time.Now().UTC()); err != nil {
		return fmt.Errorf("record unpreserve event for artifact %s: %w", artifactID, err)
	}
	return nil
}

func (r *archiveRepo) IsArtifactPreserved(ctx context.Context, artifactID string) (bool, error) {
	exists, err := r.artifactExists(ctx, artifactID)
	if err != nil {
		return false, err
	}
	if !exists {
		return false, fmt.Errorf("%w: artifact %s", repository.ErrNotFound, artifactID)
	}
	var preserved bool
	if err := r.ex.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM artifact_preservation WHERE artifact_id = $1)`,
		artifactID).Scan(&preserved); err != nil {
		return false, err
	}
	return preserved, nil
}

func (r *archiveRepo) ListArtifactPreservations(ctx context.Context, artifactIDs []string) ([]repository.ArtifactPreservation, error) {
	query := `SELECT ` + artifactPreservationColumns + ` FROM artifact_preservation`
	var args []any
	if len(artifactIDs) > 0 {
		seen := make(map[string]bool, len(artifactIDs))
		placeholders := make([]string, 0, len(artifactIDs))
		for _, id := range artifactIDs {
			if seen[id] {
				continue
			}
			seen[id] = true
			args = append(args, id)
			placeholders = append(placeholders, fmt.Sprintf("$%d", len(args)))
		}
		query += ` WHERE artifact_id IN (` + strings.Join(placeholders, ", ") + `)`
	}
	query += ` ORDER BY preserved_at DESC, artifact_id DESC`

	rows, err := r.ex.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []repository.ArtifactPreservation
	for rows.Next() {
		p, err := scanArtifactPreservation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (r *archiveRepo) ListPreservationEvents(ctx context.Context, artifactID string) ([]repository.ArtifactPreservationEvent, error) {
	rows, err := r.ex.Query(ctx, `
		SELECT `+artifactPreservationEventColumns+`
		FROM artifact_preservation_event
		WHERE artifact_id = $1
		ORDER BY occurred_at ASC, preservation_event_id ASC`, artifactID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []repository.ArtifactPreservationEvent
	for rows.Next() {
		e, err := scanArtifactPreservationEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r *archiveRepo) CreateArchivePlan(ctx context.Context, plan repository.ArchivePlan, candidates []repository.ArchiveCandidate) (*repository.ArchivePlan, []repository.ArchiveCandidate, error) {
	if plan.TriggerKind == "" {
		plan.TriggerKind = repository.ArchivePlanTriggerSchedule
	}
	if plan.Status == "" {
		plan.Status = repository.ArchivePlanStatusAccumulated
	}
	if !validArchivePlanTrigger(plan.TriggerKind) {
		return nil, nil, fmt.Errorf("%w: unknown archive plan trigger %q", repository.ErrInvalidArgument, plan.TriggerKind)
	}
	if !validArchivePlanStatus(plan.Status) {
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
		if !validArchiveCandidateKind(c.Kind) {
			return nil, nil, fmt.Errorf("%w: unknown archive candidate kind %q", repository.ErrInvalidArgument, c.Kind)
		}
		if !validStorageBackend(c.StorageBackend) {
			return nil, nil, fmt.Errorf("%w: unknown storage backend %q", repository.ErrInvalidArgument, c.StorageBackend)
		}
	}

	if plan.CreatedAt.IsZero() {
		plan.CreatedAt = time.Now().UTC()
	}
	planID := uuid.NewString()
	row := r.ex.QueryRow(ctx, `
		INSERT INTO archive_plan
			(archive_plan_id, created_at, trigger_kind, triggered_by, status,
			 protected_count, excluded_count, preserved_count, candidate_count)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		RETURNING `+archivePlanColumns,
		planID, plan.CreatedAt, string(plan.TriggerKind), plan.TriggeredBy, string(plan.Status),
		plan.ProtectedCount, plan.ExcludedCount, plan.PreservedCount, plan.CandidateCount)
	created, err := scanArchivePlan(row)
	if err != nil {
		return nil, nil, fmt.Errorf("create archive plan: %w", err)
	}

	createdCandidates := make([]repository.ArchiveCandidate, 0, len(candidates))
	for _, c := range candidates {
		candidateID := uuid.NewString()
		row := r.ex.QueryRow(ctx, `
			INSERT INTO archive_candidate
				(archive_candidate_id, archive_plan_id, artifact_id, owner_id, owner_full_name,
				 kind, version, storage_backend, target_reference, reason, preserved)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
			RETURNING `+archiveCandidateColumns,
			candidateID, planID, c.ArtifactID, c.OwnerID, c.OwnerFullName,
			string(c.Kind), c.Version, string(c.StorageBackend), c.TargetReference, c.Reason, c.Preserved)
		out, err := scanArchiveCandidate(row)
		if err != nil {
			msg := fmt.Sprintf("archive candidate for artifact %s references an unknown artifact", c.ArtifactID)
			if de, ok := translatePgError(err, msg); ok {
				return nil, nil, de
			}
			return nil, nil, fmt.Errorf("create archive candidate for artifact %s: %w", c.ArtifactID, err)
		}
		createdCandidates = append(createdCandidates, out)
	}
	return &created, createdCandidates, nil
}

func (r *archiveRepo) GetArchivePlan(ctx context.Context, planID string) (*repository.ArchivePlan, []repository.ArchiveCandidate, error) {
	row := r.ex.QueryRow(ctx, `SELECT `+archivePlanColumns+` FROM archive_plan WHERE archive_plan_id = $1`, planID)
	plan, err := scanArchivePlan(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, repository.ErrNotFound
		}
		return nil, nil, err
	}
	rows, err := r.ex.Query(ctx, `
		SELECT `+archiveCandidateColumns+`
		FROM archive_candidate
		WHERE archive_plan_id = $1
		ORDER BY archive_candidate_id ASC`, planID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []repository.ArchiveCandidate
	for rows.Next() {
		c, err := scanArchiveCandidate(rows)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return &plan, out, nil
}

// defaultArchivePlanPageSize matches the other keyset-paginated list methods
// in this package.
const defaultArchivePlanPageSize = 50

func (r *archiveRepo) ListArchivePlans(ctx context.Context, pageSize int32, pageToken string) ([]repository.ArchivePlan, string, error) {
	if pageSize <= 0 {
		pageSize = defaultArchivePlanPageSize
	}
	query := `SELECT ` + archivePlanColumns + ` FROM archive_plan WHERE 1=1`
	var args []any
	if pageToken != "" {
		cursorTS, cursorID, err := decodeKeysetCursor(pageToken)
		if err != nil {
			return nil, "", fmt.Errorf("list archive plans: %w", err)
		}
		args = append(args, cursorTS, cursorID)
		query += fmt.Sprintf(" AND (created_at, archive_plan_id) < ($%d::timestamptz, $%d::uuid)", len(args)-1, len(args))
	}
	args = append(args, pageSize+1)
	query += fmt.Sprintf(" ORDER BY created_at DESC, archive_plan_id DESC LIMIT $%d", len(args))

	rows, err := r.ex.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	var out []repository.ArchivePlan
	for rows.Next() {
		p, err := scanArchivePlan(rows)
		if err != nil {
			return nil, "", err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}
	var nextPageToken string
	if int32(len(out)) > pageSize {
		last := out[pageSize-1]
		nextPageToken = encodeKeysetCursor(last.CreatedAt, last.ArchivePlanID)
		out = out[:pageSize]
	}
	return out, nextPageToken, nil
}

func (r *archiveRepo) CreateArchiveRun(ctx context.Context, run repository.ArchiveRun, items []repository.ArchiveRunItem) (*repository.ArchiveRun, []repository.ArchiveRunItem, error) {
	if run.Status == "" {
		run.Status = repository.ArchiveRunStatusRunning
	}
	if !validArchiveRunStatus(run.Status) {
		return nil, nil, fmt.Errorf("%w: unknown archive run status %q", repository.ErrInvalidArgument, run.Status)
	}
	if run.StartedAt.IsZero() {
		run.StartedAt = time.Now().UTC()
	}

	seenArtifacts := make(map[string]bool, len(items))
	for _, it := range items {
		if it.ArtifactID == "" {
			return nil, nil, fmt.Errorf("%w: archive run item artifact_id is required", repository.ErrInvalidArgument)
		}
		if seenArtifacts[it.ArtifactID] {
			return nil, nil, fmt.Errorf("%w: duplicate archive run item artifact %s", repository.ErrAlreadyExists, it.ArtifactID)
		}
		seenArtifacts[it.ArtifactID] = true
		if !validStorageBackend(it.StorageBackend) {
			return nil, nil, fmt.Errorf("%w: unknown storage backend %q", repository.ErrInvalidArgument, it.StorageBackend)
		}
		if it.Status == "" {
			it.Status = repository.ArchiveRunItemStatusPending
		}
		if !validArchiveRunItemStatus(it.Status) {
			return nil, nil, fmt.Errorf("%w: unknown archive run item status %q", repository.ErrInvalidArgument, it.Status)
		}
	}

	runID := uuid.NewString()
	var planID any
	if run.ArchivePlanID != "" {
		planID = run.ArchivePlanID
	}
	var completedAt any
	if run.CompletedAt != nil {
		completedAt = *run.CompletedAt
	}
	row := r.ex.QueryRow(ctx, `
		INSERT INTO archive_run
			(archive_run_id, archive_plan_id, started_at, completed_at, status,
			 succeeded_count, failed_count, skipped_count)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING `+archiveRunColumns,
		runID, planID, run.StartedAt, completedAt, string(run.Status),
		run.SucceededCount, run.FailedCount, run.SkippedCount)
	created, err := scanArchiveRun(row)
	if err != nil {
		msg := fmt.Sprintf("archive run references unknown archive plan %s", run.ArchivePlanID)
		if de, ok := translatePgError(err, msg); ok {
			return nil, nil, de
		}
		return nil, nil, fmt.Errorf("create archive run: %w", err)
	}

	createdItems := make([]repository.ArchiveRunItem, 0, len(items))
	for _, it := range items {
		itemID := uuid.NewString()
		var candidateID any
		if it.ArchiveCandidateID != "" {
			candidateID = it.ArchiveCandidateID
		}
		var itemCompletedAt any
		if it.CompletedAt != nil {
			itemCompletedAt = *it.CompletedAt
		}
		status := it.Status
		if status == "" {
			status = repository.ArchiveRunItemStatusPending
		}
		row := r.ex.QueryRow(ctx, `
			INSERT INTO archive_run_item
				(archive_run_item_id, archive_run_id, archive_candidate_id, artifact_id,
				 storage_backend, target_reference, status, failure_reason, completed_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
			RETURNING `+archiveRunItemColumns,
			itemID, runID, candidateID, it.ArtifactID,
			string(it.StorageBackend), it.TargetReference, string(status), it.FailureReason, itemCompletedAt)
		out, err := scanArchiveRunItem(row)
		if err != nil {
			msg := fmt.Sprintf("archive run item references unknown artifact %s", it.ArtifactID)
			if de, ok := translatePgError(err, msg); ok {
				return nil, nil, de
			}
			return nil, nil, fmt.Errorf("create archive run item for artifact %s: %w", it.ArtifactID, err)
		}
		createdItems = append(createdItems, out)
	}
	return &created, createdItems, nil
}

func (r *archiveRepo) RecordArchiveRunItemOutcome(ctx context.Context, itemID string, status repository.ArchiveRunItemStatus, failureReason string, completedAt time.Time) (*repository.ArchiveRunItem, error) {
	if !validArchiveRunItemStatus(status) {
		return nil, fmt.Errorf("%w: unknown archive run item status %q", repository.ErrInvalidArgument, status)
	}
	if completedAt.IsZero() {
		completedAt = time.Now().UTC()
	}
	reason := ""
	if status == repository.ArchiveRunItemStatusFailed {
		reason = failureReason
	}
	tag, err := r.ex.Exec(ctx, `
		UPDATE archive_run_item
		   SET status = $2, failure_reason = $3, completed_at = $4
		 WHERE archive_run_item_id = $1`,
		itemID, string(status), reason, completedAt)
	if err != nil {
		return nil, fmt.Errorf("record archive run item outcome %s: %w", itemID, err)
	}
	if tag.RowsAffected() == 0 {
		return nil, repository.ErrNotFound
	}
	row := r.ex.QueryRow(ctx, `SELECT `+archiveRunItemColumns+` FROM archive_run_item WHERE archive_run_item_id = $1`, itemID)
	item, err := scanArchiveRunItem(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repository.ErrNotFound
		}
		return nil, err
	}
	return &item, nil
}

func (r *archiveRepo) CompleteArchiveRun(ctx context.Context, runID string, status repository.ArchiveRunStatus, completedAt time.Time) (*repository.ArchiveRun, error) {
	if !validArchiveRunStatus(status) {
		return nil, fmt.Errorf("%w: unknown archive run status %q", repository.ErrInvalidArgument, status)
	}
	if completedAt.IsZero() {
		completedAt = time.Now().UTC()
	}
	row := r.ex.QueryRow(ctx, `
		UPDATE archive_run AS ar
		   SET status = $2,
		       completed_at = $3,
		       succeeded_count = (SELECT COUNT(*)::int FROM archive_run_item i WHERE i.archive_run_id = ar.archive_run_id AND i.status = 'succeeded'),
		       failed_count = (SELECT COUNT(*)::int FROM archive_run_item i WHERE i.archive_run_id = ar.archive_run_id AND i.status = 'failed'),
		       skipped_count = (SELECT COUNT(*)::int FROM archive_run_item i WHERE i.archive_run_id = ar.archive_run_id AND i.status = 'skipped')
		 WHERE ar.archive_run_id = $1
		RETURNING `+archiveRunColumns,
		runID, string(status), completedAt)
	run, err := scanArchiveRun(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repository.ErrNotFound
		}
		return nil, fmt.Errorf("complete archive run %s: %w", runID, err)
	}
	return &run, nil
}

func (r *archiveRepo) GetArchiveRun(ctx context.Context, runID string) (*repository.ArchiveRun, []repository.ArchiveRunItem, error) {
	row := r.ex.QueryRow(ctx, `SELECT `+archiveRunColumns+` FROM archive_run WHERE archive_run_id = $1`, runID)
	run, err := scanArchiveRun(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, repository.ErrNotFound
		}
		return nil, nil, err
	}
	rows, err := r.ex.Query(ctx, `
		SELECT `+archiveRunItemColumns+`
		FROM archive_run_item
		WHERE archive_run_id = $1
		ORDER BY archive_run_item_id ASC`, runID)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []repository.ArchiveRunItem
	for rows.Next() {
		it, err := scanArchiveRunItem(rows)
		if err != nil {
			return nil, nil, err
		}
		out = append(out, it)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return &run, out, nil
}

func (r *archiveRepo) ListArchiveRuns(ctx context.Context, planID string) ([]repository.ArchiveRun, error) {
	query := `SELECT ` + archiveRunColumns + ` FROM archive_run`
	var args []any
	if planID != "" {
		args = append(args, planID)
		query += fmt.Sprintf(" WHERE archive_plan_id = $%d", len(args))
	}
	query += ` ORDER BY started_at DESC, archive_run_id DESC`

	rows, err := r.ex.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []repository.ArchiveRun
	for rows.Next() {
		run, err := scanArchiveRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}
