-- Artifact archive lifecycle, release preservation, and archive candidate
-- plan/run storage (M13a, FR-4, FR-5, FR-11, FR-12).
--
-- Archived is an artifact lifecycle state, distinct from app/chart triage
-- (architecture/15-triage-missing-archived.md): the metadata row stays in
-- `artifact` with its immutable digest and build identity intact (LB5), and
-- its backing blob is deleted from the authoritative store. An archived
-- version remains in artifact_version_idx (owner_id, kind, version), so it
-- can never be reused.

-- ============================================================================
-- 1. Widen artifact state to include 'archived', add archive metadata
-- ============================================================================

ALTER TABLE artifact DROP CONSTRAINT artifact_state_check;
ALTER TABLE artifact ADD CONSTRAINT artifact_state_check
    CHECK (state IN ('allocated', 'publishing', 'published', 'failed', 'archived'));

-- archived_at records when the backing object deletion succeeded (or was
-- confirmed already absent). archive_fail_reason records the last archive
-- attempt's failure while the row stayed unarchived (FR-11).
ALTER TABLE artifact ADD COLUMN archived_at TIMESTAMPTZ;
ALTER TABLE artifact ADD COLUMN archive_fail_reason TEXT NOT NULL DEFAULT '';

ALTER TABLE artifact DROP CONSTRAINT artifact_state_shape;
ALTER TABLE artifact ADD CONSTRAINT artifact_state_shape CHECK (
    (state = 'allocated'  AND digest IS NULL     AND build_id IS NULL) OR
    (state = 'publishing' AND digest IS NULL     AND build_id IS NOT NULL) OR
    (state = 'published'  AND digest IS NOT NULL AND build_id IS NOT NULL) OR
    (state = 'archived'   AND digest IS NOT NULL AND build_id IS NOT NULL AND archived_at IS NOT NULL) OR
    (state = 'failed'     AND digest IS NULL)
);

-- ============================================================================
-- 2. Release preservation: current marker + append-only audit trail (FR-12)
-- ============================================================================

CREATE TABLE artifact_preservation (
    artifact_id  UUID PRIMARY KEY REFERENCES artifact (artifact_id) ON DELETE CASCADE,
    preserved_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    preserved_by TEXT NOT NULL DEFAULT '',
    reason       TEXT NOT NULL DEFAULT ''
);

CREATE TABLE artifact_preservation_event (
    preservation_event_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    artifact_id           UUID NOT NULL REFERENCES artifact (artifact_id) ON DELETE CASCADE,
    action                TEXT NOT NULL CHECK (action IN ('preserve', 'unpreserve')),
    actor                 TEXT NOT NULL DEFAULT '',
    reason                TEXT NOT NULL DEFAULT '',
    occurred_at           TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX artifact_preservation_event_artifact_idx
    ON artifact_preservation_event (artifact_id, occurred_at DESC);

-- ============================================================================
-- 3. Persisted archive candidate accumulation plans (FR-4)
-- ============================================================================

CREATE TABLE archive_plan (
    archive_plan_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    trigger_kind    TEXT NOT NULL DEFAULT 'schedule'
        CHECK (trigger_kind IN ('schedule', 'manual')),
    triggered_by    TEXT NOT NULL DEFAULT '',
    status          TEXT NOT NULL DEFAULT 'accumulated'
        CHECK (status IN ('accumulated', 'approved', 'executing', 'completed', 'failed')),
    protected_count INTEGER NOT NULL DEFAULT 0,
    excluded_count  INTEGER NOT NULL DEFAULT 0,
    preserved_count INTEGER NOT NULL DEFAULT 0,
    candidate_count INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE archive_candidate (
    archive_candidate_id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    archive_plan_id      UUID NOT NULL REFERENCES archive_plan (archive_plan_id) ON DELETE CASCADE,
    artifact_id          UUID NOT NULL REFERENCES artifact (artifact_id),
    owner_id             UUID NOT NULL,
    owner_full_name      TEXT NOT NULL DEFAULT '',
    kind                 TEXT NOT NULL CHECK (kind IN ('image', 'chart', 'binary', 'firmware')),
    version              TEXT NOT NULL,
    storage_backend      TEXT NOT NULL CHECK (storage_backend IN ('ghcr', 'chartmuseum', 's3')),
    target_reference     TEXT NOT NULL DEFAULT '',
    reason               TEXT NOT NULL DEFAULT '',
    preserved            BOOLEAN NOT NULL DEFAULT false,
    UNIQUE (archive_plan_id, artifact_id)
);

CREATE INDEX archive_candidate_plan_idx ON archive_candidate (archive_plan_id);
CREATE INDEX archive_candidate_artifact_idx ON archive_candidate (artifact_id);

-- ============================================================================
-- 4. Per-run and per-item archive execution outcomes (FR-11)
-- ============================================================================

CREATE TABLE archive_run (
    archive_run_id  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    archive_plan_id UUID REFERENCES archive_plan (archive_plan_id) ON DELETE SET NULL,
    started_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at    TIMESTAMPTZ,
    status          TEXT NOT NULL DEFAULT 'running'
        CHECK (status IN ('running', 'succeeded', 'partial_failure', 'failed')),
    succeeded_count INTEGER NOT NULL DEFAULT 0,
    failed_count    INTEGER NOT NULL DEFAULT 0,
    skipped_count   INTEGER NOT NULL DEFAULT 0
);

CREATE TABLE archive_run_item (
    archive_run_item_id  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    archive_run_id       UUID NOT NULL REFERENCES archive_run (archive_run_id) ON DELETE CASCADE,
    archive_candidate_id UUID REFERENCES archive_candidate (archive_candidate_id) ON DELETE SET NULL,
    artifact_id          UUID NOT NULL REFERENCES artifact (artifact_id),
    storage_backend      TEXT NOT NULL CHECK (storage_backend IN ('ghcr', 'chartmuseum', 's3')),
    target_reference     TEXT NOT NULL DEFAULT '',
    status               TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'succeeded', 'failed', 'skipped')),
    failure_reason       TEXT NOT NULL DEFAULT '',
    completed_at         TIMESTAMPTZ,
    UNIQUE (archive_run_id, artifact_id)
);

CREATE INDEX archive_run_plan_idx ON archive_run (archive_plan_id);
CREATE INDEX archive_run_item_run_idx ON archive_run_item (archive_run_id);
