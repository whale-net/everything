# Artifact archive lifecycle

Published artifacts are archived after retention evaluation, human approval,
and a worker-only backing-object deletion. The lifecycle is deliberately
separate from app/chart triage and from orphaned-blob cleanup.

## Vocabulary and boundaries

- **Archived artifact** — a `published` artifact row moves to state
  `archived` (migration `037_artifact_archive_lifecycle`). Its metadata row
  keeps the immutable digest and build identity (LB5), `archived_at` records
  when deletion succeeded, and `archive_fail_reason` records the last failed
  attempt while the row remains `published`. Archived versions stay in
  `artifact_version_idx`, so an archived version is never reused, and
  operations requiring a live backing blob fail with `FailedPrecondition`
  (`archivedArtifactError`).
- **App/chart triage** — `SetAppStatus` moves an app/chart from `missing` to
  `archived` (see [`15-triage-missing-archived.md`](15-triage-missing-archived.md)).
  That is an app-inventory lifecycle decision; it does not evaluate artifact
  age, delete backing blobs, or create archive candidates/plans.
- **`handlers.BlobSweeper`** — server-side cleanup of orphaned,
  uncommitted CAS uploads. It deletes `blobs/sha256/*` objects with no blob
  row that are older than the 60-minute presigned-upload window plus a
  10-minute grace, every 15 minutes when the release-tools bucket is
  configured. It is not retention policy, never deletes a committed artifact
  blob, and does not require approval. Archive deletion is separate and
  operates only on an approved plan's artifact candidates.

## Retention evaluation (pure, accumulate-only)

`retention.Evaluate` is a pure function over a read-only `retention.Snapshot`
(`retention/retention.go`, FR-1..FR-4, NFR-2). Defaults: 12-week lookback,
7-day non-latest grace, 14-day latest grace. Candidates are superseded
patches inside the lookback past their grace window; the evaluator protects
latest patches, active SCD2 promotions, transitive `VIA_CHART` pins, and
preserved artifacts, and applies `ARCHIVE_EXCLUDED_KINDS` /
`ARCHIVE_EXCLUDED_APPS` exclusions. Unparseable versions are retained.

`worker/archive`'s `ArchiveEvaluationWorkflow` loads the snapshot, evaluates
policy in memory, and records an `archive_plan` with its `archive_candidate`
rows. It never mutates artifact state or deletes backing storage (FR-9).
Daily evaluation is registered idempotently on worker startup as Temporal
schedule `app-registry-archive-evaluation` via `libs/go/temporal`
`UpsertSchedule` with overlap policy `SKIP` and default interval `24h`
(`ARCHIVE_EVALUATION_INTERVAL`). It shares the `app-registry-writeback` task
queue (`archive.TaskQueue`). Manual and backfill evaluations use the same
workflow with a non-schedule trigger and optional historical `Now`.

## Human approval and pure Temporal execution

The admin Archive Queue (`/archive-queue`, `app-registry-admin` gated) reads
accumulated plans, searches/filters candidates, keeps preserved artifacts
out of the default view, and supports select-individual/many/all for bulk
approve or preserve (FR-12, FR-13). Unpreserving is a danger-zone action
with confirmation friction and an append-only preservation audit trail.
While Temporal reports an active `app-registry-archive-execution` run, the
queue renders locked out and disables trigger controls (FR-15).

`ExecuteArchivePlan` requires `app-registry-admin`, checks the active-run
helper, and rejects a concurrent request with `AlreadyExists` before
starting the parent `ArchiveExecutionWorkflow` under the fixed workflow ID
`app-registry-archive-execution`. The parent creates an `archive_run` with
one pending `archive_run_item` per selected candidate and fans out one
deterministic child `ArchiveResourceWorkflow` per resource using the shared
per-item fan-out helper (bounded concurrency, default 4; at-most-once
`REJECT_DUPLICATE` reuse policy; child IDs
`app-registry-archive-resource-<run-id>-...`).

Each child immediately re-validates the candidate before deleting:
already-archived/missing artifacts skip cleanly; active promotion,
transitive chart pin, preserved flag, and S3/CAS refcounts skip with a
recorded reason (FR-3, FR-8). A deletion failure records the item as failed
with its reason and leaves the artifact unarchived; sibling children
continue, and the run ends `succeeded`, `partial_failure`, or `failed`
(FR-11). Retries skip already-archived artifacts and treat missing backing
objects (404 / S3 `NoSuchKey`) as idempotent success. Successful items mark
the artifact `archived`.

## Worker-only delete credentials (NFR-1)

Deletion adapters live in `worker/archivedelete` and are invoked only by the
worker's archive activities: GHCR (`ARCHIVE_GHCR_TOKEN`, `delete:packages`),
ChartMuseum (`ARCHIVE_CHARTMUSEUM_*`, falling back to
`RELEASE_CHART_REPO_*`), and S3/CAS (existing `RELEASE_TOOLS_S3_*` with
delete permission; refcount check across `artifact_version_blob` and
`firmware_provenance.storage_key` before deletion). The API server, UI, MCP,
and CI hold no archive delete credential. The legacy
`.github/workflows/cleanup-releases.yml` delete path is retired and only
points to the Temporal archive workflow/admin Archive Queue. See
[`../ENV.md`](../ENV.md) "Artifact archive lifecycle" and
[`../DEPLOY.md`](../DEPLOY.md) §7 for variable and secret placement.
