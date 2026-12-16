package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// releaseRunRepo implements repository.ReleaseRunRepository against
// `release_run`/`release_run_target` (migration 016, NFR4, issue #887). See
// that migration's doc comment and repository.ReleaseRunRepository's doc
// comment for the shape: NOT SCD2 -- release_run is written once,
// release_run_target is mutated in place per transition (matching
// artifactRepo's mutation style, not promotionRepo's SCD2 open/close
// style).
type releaseRunRepo struct{ ex dbtx }

const releaseRunColumns = `release_run_id, triggered_by, requested_scope, digest_input, resolved_plan, temporal_workflow_id, temporal_run_id, build_ref_run_id, build_ref_run_url, created_at, dev, idempotency_key`

// releaseRunColumnsPrefixed is releaseRunColumns qualified with the `rr`
// alias ListReleaseRunsByTarget's join uses -- release_run_id exists on both
// joined tables, so an unqualified SELECT list would be ambiguous there.
const releaseRunColumnsPrefixed = `rr.release_run_id, rr.triggered_by, rr.requested_scope, rr.digest_input, rr.resolved_plan, rr.temporal_workflow_id, rr.temporal_run_id, rr.build_ref_run_id, rr.build_ref_run_url, rr.created_at, rr.dev, rr.idempotency_key`

const releaseRunTargetColumns = `release_run_target_id, release_run_id, owner_full_name, kind, state, state_changed_at, build_id, error_detail`

func scanReleaseRun(row pgx.Row) (repository.ReleaseRun, error) {
	var rr repository.ReleaseRun
	// digest_input is nullable (NULL means "build fresh", see migration
	// 016's doc comment) -- scan into a *[]byte so a NULL row leaves
	// rr.DigestInput nil rather than an empty non-nil slice. resolved_plan
	// is nullable the same way as of migration 018 (issue #906): NULL
	// means "not resolved yet" -- see ReleaseRun.ResolvedPlan's doc
	// comment.
	var digestInput, resolvedPlan *[]byte
	var idempotencyKey *string
	if err := row.Scan(
		&rr.ReleaseRunID, &rr.TriggeredBy, &rr.RequestedScope, &digestInput, &resolvedPlan,
		&rr.TemporalWorkflowID, &rr.TemporalRunID, &rr.BuildRefRunID, &rr.BuildRefRunURL, &rr.CreatedAt, &rr.Dev,
		&idempotencyKey,
	); err != nil {
		return repository.ReleaseRun{}, err
	}
	if idempotencyKey != nil {
		rr.IdempotencyKey = *idempotencyKey
	}
	if digestInput != nil {
		rr.DigestInput = *digestInput
	}
	if resolvedPlan != nil {
		rr.ResolvedPlan = *resolvedPlan
	}
	return rr, nil
}

func scanReleaseRunTarget(row pgx.Row) (repository.ReleaseRunTarget, error) {
	var t repository.ReleaseRunTarget
	var kind, state string
	var buildID *string
	if err := row.Scan(
		&t.ReleaseRunTargetID, &t.ReleaseRunID, &t.OwnerFullName, &kind, &state, &t.StateChangedAt, &buildID, &t.ErrorDetail,
	); err != nil {
		return repository.ReleaseRunTarget{}, err
	}
	t.Kind = repository.ArtifactKind(kind)
	t.State = repository.ReleaseRunTargetState(state)
	if buildID != nil {
		t.BuildID = *buildID
	}
	return t, nil
}

// legalReleaseRunTargetTransitions is the transition table
// ReleaseRunTargetState's doc comment (repository/models.go) describes:
// queued -> building -> built -> pushed -> publishing -> recording ->
// succeeded, with a transition to failed legal from any non-terminal state.
// succeeded/failed have no entry, i.e. no legal transition out of either --
// both terminal. Building -> publishing is ALSO a direct legal edge (built/
// pushed are skippable): chart targets never report built/pushed at all
// (worker/release/record.go's per-kind releaseRunTargetStateOrder omits
// them for chart), and an image target whose build never called
// ReportTargetProgress (an older release_helper_go, or a report that never
// arrived) still needs to walk straight from building to publishing when
// FinalizePublish requests it.
var legalReleaseRunTargetTransitions = map[repository.ReleaseRunTargetState]map[repository.ReleaseRunTargetState]bool{
	repository.ReleaseRunTargetStateQueued: {
		repository.ReleaseRunTargetStateBuilding: true,
		repository.ReleaseRunTargetStateFailed:   true,
	},
	repository.ReleaseRunTargetStateBuilding: {
		repository.ReleaseRunTargetStateAwaitingApproval: true,
		repository.ReleaseRunTargetStateBuilt:            true,
		repository.ReleaseRunTargetStatePublishing:       true,
		repository.ReleaseRunTargetStateFailed:           true,
	},
	repository.ReleaseRunTargetStateAwaitingApproval: {
		repository.ReleaseRunTargetStateBuilding: true,
		repository.ReleaseRunTargetStateFailed:   true,
	},
	repository.ReleaseRunTargetStateBuilt: {
		repository.ReleaseRunTargetStatePushed: true,
		repository.ReleaseRunTargetStateFailed: true,
	},
	repository.ReleaseRunTargetStatePushed: {
		repository.ReleaseRunTargetStatePublishing: true,
		repository.ReleaseRunTargetStateFailed:     true,
	},
	repository.ReleaseRunTargetStatePublishing: {
		repository.ReleaseRunTargetStateRecording: true,
		repository.ReleaseRunTargetStateFailed:    true,
	},
	repository.ReleaseRunTargetStateRecording: {
		repository.ReleaseRunTargetStateSucceeded: true,
		repository.ReleaseRunTargetStateFailed:    true,
	},
}

// rejectUsedIdempotencyKey returns ErrIdempotencyKeyExists when a non-empty
// key is already held by a committed release_run.
func (r *releaseRunRepo) rejectUsedIdempotencyKey(ctx context.Context, key string) error {
	if key == "" {
		return nil
	}
	var used bool
	if err := r.ex.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM release_run WHERE idempotency_key = $1)`,
		key).Scan(&used); err != nil {
		return fmt.Errorf("create release run: check idempotency key: %w", err)
	}
	if used {
		return repository.ErrIdempotencyKeyExists
	}
	return nil
}

// CreateReleaseRun implements repository.ReleaseRunRepository.CreateReleaseRun
// -- one INSERT into release_run plus one INSERT per target into
// release_run_target, all starting 'queued'. Callers MUST invoke this inside
// Registry.WithTx (see that method's doc comment) so a failure partway
// through target inserts rolls the whole batch back rather than leaving a
// release_run row with a partial target set.
func (r *releaseRunRepo) CreateReleaseRun(ctx context.Context, run repository.ReleaseRun, targets []repository.ReleaseRunTarget) (*repository.ReleaseRun, []repository.ReleaseRunTarget, error) {
	if len(targets) == 0 {
		return nil, nil, fmt.Errorf("%w: release run must cover at least one target", repository.ErrInvalidArgument)
	}

	// A key already used wins over the in-progress rule, so a retry of a
	// still-running keyed trigger replays instead of conflicting.
	if err := r.rejectUsedIdempotencyKey(ctx, run.IdempotencyKey); err != nil {
		return nil, nil, err
	}

	// Non-terminal-scoped duplicate check (issue #889, FR11, migration
	// 017) -- see this method's doc comment (repository.go) for why this
	// replaces a blanket UNIQUE constraint on temporal_workflow_id: a prior
	// release_run under the same workflow id is only a conflict while at
	// least one of its targets hasn't reached succeeded/failed yet.
	var inProgress bool
	if err := r.ex.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM release_run rr
			JOIN release_run_target rrt ON rrt.release_run_id = rr.release_run_id
			WHERE rr.temporal_workflow_id = $1 AND rrt.state NOT IN ('succeeded', 'failed')
		)`, run.TemporalWorkflowID).Scan(&inProgress); err != nil {
		return nil, nil, fmt.Errorf("create release run for workflow %s: check in-progress: %w", run.TemporalWorkflowID, err)
	}
	if inProgress {
		// A same-key run committed between the key check and this one is
		// the conflicting run: report the key so the caller replays it.
		if err := r.rejectUsedIdempotencyKey(ctx, run.IdempotencyKey); err != nil {
			return nil, nil, err
		}
		return nil, nil, fmt.Errorf("%w: release run for workflow %s already in progress", repository.ErrAlreadyExists, run.TemporalWorkflowID)
	}

	var digestInput any
	if run.DigestInput != nil {
		digestInput = string(run.DigestInput)
	}
	// resolved_plan is nil-guarded into SQL NULL exactly like digestInput
	// above (issue #906, validation finding #903): TriggerRelease
	// deliberately does not populate run.ResolvedPlan itself (see
	// ReleaseRun.ResolvedPlan's doc comment -- it is stamped later by
	// SetResolvedPlan, once ReleaseWorkflow's ResolvePlan step actually
	// resolves a plan). Without this guard, a Go nil []byte would insert
	// as string(nil) == "", which migration 018's now-nullable
	// resolved_plan column would happily accept as an empty string --
	// still not valid JSON, and NULL is the correct "not yet known" value
	// here anyway (matching digest_input's own convention). This is
	// defense in depth: even if some future caller populates
	// run.ResolvedPlan with an empty-but-non-nil []byte, it is treated the
	// same as nil rather than reaching Postgres as invalid JSON.
	var resolvedPlan any
	if len(run.ResolvedPlan) > 0 {
		resolvedPlan = string(run.ResolvedPlan)
	}

	var idempotencyKey any
	if run.IdempotencyKey != "" {
		idempotencyKey = run.IdempotencyKey
	}

	// ON CONFLICT covers a concurrent same-key insert that committed after
	// the check above: no row comes back and the caller replays that run.
	row := r.ex.QueryRow(ctx, `
		INSERT INTO release_run (triggered_by, requested_scope, digest_input, resolved_plan, temporal_workflow_id, dev, idempotency_key)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
		RETURNING `+releaseRunColumns,
		run.TriggeredBy, run.RequestedScope, digestInput, resolvedPlan, run.TemporalWorkflowID, run.Dev, idempotencyKey)
	created, err := scanReleaseRun(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, repository.ErrIdempotencyKeyExists
	}
	if err != nil {
		if de, ok := translatePgError(err, fmt.Sprintf("release run for workflow %s already exists", run.TemporalWorkflowID)); ok {
			return nil, nil, de
		}
		return nil, nil, fmt.Errorf("create release run for workflow %s: %w", run.TemporalWorkflowID, err)
	}

	outTargets := make([]repository.ReleaseRunTarget, 0, len(targets))
	for _, t := range targets {
		row := r.ex.QueryRow(ctx, `
			INSERT INTO release_run_target (release_run_id, owner_full_name, kind)
			VALUES ($1, $2, $3)
			RETURNING `+releaseRunTargetColumns,
			created.ReleaseRunID, t.OwnerFullName, string(t.Kind))
		out, err := scanReleaseRunTarget(row)
		if err != nil {
			if de, ok := translatePgError(err, fmt.Sprintf("release run target %s for run %s", t.OwnerFullName, created.ReleaseRunID)); ok {
				return nil, nil, de
			}
			return nil, nil, fmt.Errorf("create release run target %s for run %s: %w", t.OwnerFullName, created.ReleaseRunID, err)
		}
		outTargets = append(outTargets, out)
	}

	return &created, outTargets, nil
}

// SetResolvedPlan implements repository.ReleaseRunRepository.SetResolvedPlan
// (issue #906, validation finding #903): the single UPDATE that stamps
// release_run.resolved_plan once ReleaseWorkflow's ResolvePlan activity has
// actually resolved a plan -- see ReleaseRun.ResolvedPlan's doc comment for
// why CreateReleaseRun cannot populate this itself. Naturally idempotent
// under Temporal's at-least-once RecordResolvedPlan activity retry: writing
// the same resolvedPlan bytes twice is a no-op change.
func (r *releaseRunRepo) SetResolvedPlan(ctx context.Context, releaseRunID string, resolvedPlan []byte) error {
	if len(resolvedPlan) == 0 {
		return fmt.Errorf("%w: resolved plan must not be empty", repository.ErrInvalidArgument)
	}
	tag, err := r.ex.Exec(ctx, `UPDATE release_run SET resolved_plan = $1 WHERE release_run_id = $2`,
		string(resolvedPlan), releaseRunID)
	if err != nil {
		if de, ok := translatePgError(err, fmt.Sprintf("resolved plan for release run %s", releaseRunID)); ok {
			return de
		}
		return fmt.Errorf("set resolved plan for release run %s: %w", releaseRunID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: release run %s", repository.ErrNotFound, releaseRunID)
	}
	return nil
}

// SetBuildRef implements repository.ReleaseRunRepository.SetBuildRef
// (migration 023): the check-before-dispatch write that lets DispatchBuild
// (worker/release/activities.go) detect an already-dispatched GitHub
// Actions run on activity retry instead of calling `workflow_dispatch`
// again -- see that interface method's doc comment for why a second
// dispatch is unsafe under release-v2.yml's concurrency group, not just
// wasteful. Naturally idempotent: writing the same runID/runURL twice is a
// no-op change.
func (r *releaseRunRepo) SetBuildRef(ctx context.Context, releaseRunID string, runID, runURL string) error {
	if runID == "" {
		return fmt.Errorf("%w: build ref run id must not be empty", repository.ErrInvalidArgument)
	}
	tag, err := r.ex.Exec(ctx, `UPDATE release_run SET build_ref_run_id = $1, build_ref_run_url = $2 WHERE release_run_id = $3`,
		runID, runURL, releaseRunID)
	if err != nil {
		if de, ok := translatePgError(err, fmt.Sprintf("build ref for release run %s", releaseRunID)); ok {
			return de
		}
		return fmt.Errorf("set build ref for release run %s: %w", releaseRunID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: release run %s", repository.ErrNotFound, releaseRunID)
	}
	return nil
}

// UpdateTargetState implements
// repository.ReleaseRunRepository.UpdateTargetState -- transitions
// releaseRunTargetID to newState in place, validating the transition against
// legalReleaseRunTargetTransitions first. buildID/errorDetail, when
// non-empty, overwrite the existing column; when empty, the existing value
// is preserved (so a building -> publishing transition that doesn't pass
// buildID again doesn't null out the build_id 'building' already recorded).
func (r *releaseRunRepo) UpdateTargetState(ctx context.Context, releaseRunTargetID string, newState repository.ReleaseRunTargetState, buildID, errorDetail string) error {
	row := r.ex.QueryRow(ctx, `SELECT `+releaseRunTargetColumns+` FROM release_run_target WHERE release_run_target_id = $1`, releaseRunTargetID)
	existing, err := scanReleaseRunTarget(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: release run target %s", repository.ErrNotFound, releaseRunTargetID)
		}
		return err
	}

	if !legalReleaseRunTargetTransitions[existing.State][newState] {
		return fmt.Errorf("%w: release run target %s is %q, cannot transition to %q",
			repository.ErrFailedPrecondition, releaseRunTargetID, existing.State, newState)
	}

	effectiveBuildID := existing.BuildID
	if buildID != "" {
		effectiveBuildID = buildID
	}
	var buildIDArg any
	if effectiveBuildID != "" {
		buildIDArg = effectiveBuildID
	}

	tag, err := r.ex.Exec(ctx, `
		UPDATE release_run_target
		SET state = $1, state_changed_at = NOW(), build_id = $2, error_detail = $3
		WHERE release_run_target_id = $4`,
		string(newState), buildIDArg, errorDetail, releaseRunTargetID)
	if err != nil {
		if de, ok := translatePgError(err, fmt.Sprintf("release run target %s build reference %s", releaseRunTargetID, effectiveBuildID)); ok {
			return de
		}
		return fmt.Errorf("update release run target %s state: %w", releaseRunTargetID, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("%w: release run target %s", repository.ErrNotFound, releaseRunTargetID)
	}
	return nil
}

// GetReleaseRun implements repository.ReleaseRunRepository.GetReleaseRun --
// the release_run row plus every one of its release_run_target rows.
func (r *releaseRunRepo) GetReleaseRun(ctx context.Context, releaseRunID string) (*repository.ReleaseRun, []repository.ReleaseRunTarget, error) {
	row := r.ex.QueryRow(ctx, `SELECT `+releaseRunColumns+` FROM release_run WHERE release_run_id = $1`, releaseRunID)
	run, err := scanReleaseRun(row)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil, repository.ErrNotFound
		}
		return nil, nil, err
	}

	rows, err := r.ex.Query(ctx, `SELECT `+releaseRunTargetColumns+` FROM release_run_target WHERE release_run_id = $1 ORDER BY release_run_target_id`, releaseRunID)
	if err != nil {
		return nil, nil, fmt.Errorf("list targets for release run %s: %w", releaseRunID, err)
	}
	defer rows.Close()

	var targets []repository.ReleaseRunTarget
	for rows.Next() {
		t, err := scanReleaseRunTarget(rows)
		if err != nil {
			return nil, nil, err
		}
		targets = append(targets, t)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return &run, targets, nil
}

// GetReleaseRunByIdempotencyKey implements
// repository.ReleaseRunRepository.GetReleaseRunByIdempotencyKey.
func (r *releaseRunRepo) GetReleaseRunByIdempotencyKey(ctx context.Context, key string) (*repository.ReleaseRun, error) {
	if key == "" {
		return nil, fmt.Errorf("%w: idempotency key must not be empty", repository.ErrInvalidArgument)
	}
	run, err := scanReleaseRun(r.ex.QueryRow(ctx, `SELECT `+releaseRunColumns+` FROM release_run WHERE idempotency_key = $1`, key))
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, repository.ErrNotFound
		}
		return nil, fmt.Errorf("get release run by idempotency key: %w", err)
	}
	return &run, nil
}

// ListReleaseRunsByTarget implements
// repository.ReleaseRunRepository.ListReleaseRunsByTarget -- every
// release_run that covers ownerFullName in at least one of its
// release_run_target rows, most-recent-first. Backed by
// release_run_target_owner_state_idx (migration 016) for the owner_full_name
// filter; DISTINCT collapses the join back to one row per release_run since
// CreateReleaseRun never inserts more than one release_run_target row per
// owner within the same release_run.
func (r *releaseRunRepo) ListReleaseRunsByTarget(ctx context.Context, ownerFullName string) ([]repository.ReleaseRun, error) {
	rows, err := r.ex.Query(ctx, `
		SELECT DISTINCT `+releaseRunColumnsPrefixed+`
		FROM release_run rr
		JOIN release_run_target rrt ON rrt.release_run_id = rr.release_run_id
		WHERE rrt.owner_full_name = $1
		ORDER BY rr.created_at DESC, rr.release_run_id DESC`,
		ownerFullName)
	if err != nil {
		return nil, fmt.Errorf("list release runs for target %s: %w", ownerFullName, err)
	}
	defer rows.Close()

	var out []repository.ReleaseRun
	for rows.Next() {
		run, err := scanReleaseRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, rows.Err()
}

// defaultReleaseRunPageSize is what ListReleaseRuns falls back to when the
// caller passes pageSize <= 0. Matches defaultArtifactPageSize/
// defaultBuildPageSize/defaultReconcileRunPageSize (issue #603).
const defaultReleaseRunPageSize = 50

// ListReleaseRuns implements repository.ReleaseRunRepository.ListReleaseRuns
// -- the release-history admin page's query. Ordered by created_at DESC,
// tie-broken by release_run_id DESC: created_at is NOT NULL on every row
// (set once at CreateReleaseRun), which is what makes it safe as a
// keyset-pagination cursor column. DISTINCT collapses the owner-filter join
// back to one row per release_run, same as ListReleaseRunsByTarget.
func (r *releaseRunRepo) ListReleaseRuns(ctx context.Context, ownerFullName string, pageSize int32, pageToken string) ([]repository.ReleaseRun, string, error) {
	if pageSize <= 0 {
		pageSize = defaultReleaseRunPageSize
	}

	query := `SELECT DISTINCT ` + releaseRunColumnsPrefixed + ` FROM release_run rr`
	var args []any
	if ownerFullName != "" {
		query += ` JOIN release_run_target rrt ON rrt.release_run_id = rr.release_run_id`
	}
	query += ` WHERE 1=1`
	if ownerFullName != "" {
		args = append(args, ownerFullName)
		query += fmt.Sprintf(" AND rrt.owner_full_name = $%d", len(args))
	}
	if pageToken != "" {
		cursorTS, cursorID, err := decodeKeysetCursor(pageToken)
		if err != nil {
			return nil, "", fmt.Errorf("list release runs: %w", err)
		}
		args = append(args, cursorTS, cursorID)
		query += fmt.Sprintf(" AND (rr.created_at, rr.release_run_id) < ($%d::timestamptz, $%d::uuid)", len(args)-1, len(args))
	}
	// Fetch one extra row so we can tell whether there is a next page
	// without a separate COUNT(*) query (matches ListArtifacts).
	args = append(args, pageSize+1)
	query += fmt.Sprintf(" ORDER BY rr.created_at DESC, rr.release_run_id DESC LIMIT $%d", len(args))

	rows, err := r.ex.Query(ctx, query, args...)
	if err != nil {
		return nil, "", fmt.Errorf("list release runs: %w", err)
	}
	defer rows.Close()

	var out []repository.ReleaseRun
	for rows.Next() {
		run, err := scanReleaseRun(rows)
		if err != nil {
			return nil, "", err
		}
		out = append(out, run)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextPageToken string
	if int32(len(out)) > pageSize {
		last := out[pageSize-1]
		nextPageToken = encodeKeysetCursor(last.CreatedAt, last.ReleaseRunID)
		out = out[:pageSize]
	}
	return out, nextPageToken, nil
}
