package archive

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/tools/app_registry/retention"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/worker/archivedelete"
)

const archiveListPageSize int32 = 100

var archiveActivitiesLog = logging.Get("app-registry-archive-worker")

// Activities is the worker-side implementation of the archive workflow
// activity boundary. Registry and Adapters are injected by worker/main.go.
type Activities struct {
	Registry repository.Registry
	Adapters map[repository.StorageBackend]archivedelete.Adapter
	// BlobRefs, when set, lets RevalidateArchiveCandidate reject a shared
	// S3/CAS blob before any adapter runs; the S3 adapter still performs the
	// same check at deletion time as defense in depth.
	BlobRefs archivedelete.BlobRefCounter
	// RetentionConfig is the worker's configured retention policy, used by
	// RevalidateArchiveCandidate so execution matches evaluation. Falls back
	// to retention.DefaultConfig() when zero-valued.
	RetentionConfig retention.Config
}

func (a *Activities) retentionConfig() retention.Config {
	cfg := a.RetentionConfig
	if cfg.LookbackWeeks == 0 && cfg.NonLatestMinorGraceDays == 0 && cfg.LatestMinorGraceDays == 0 && len(cfg.ExcludedKinds) == 0 && len(cfg.ExcludedApps) == 0 {
		return retention.DefaultConfig()
	}
	return cfg
}

var _ ArchiveActivities = (*Activities)(nil)

func archiveNow() time.Time {
	return time.Now().UTC()
}

// LoadRetentionSnapshot loads the read-only repository state retention
// evaluation runs against.
func (a *Activities) LoadRetentionSnapshot(ctx context.Context, in EvaluationWorkflowInput) (*retention.Snapshot, error) {
	if a.Registry == nil {
		return nil, errors.New("archive activities: Registry not configured")
	}

	now := in.Now
	if now.IsZero() {
		now = archiveNow()
	}

	artifacts, err := a.loadRetentionArtifacts(ctx)
	if err != nil {
		return nil, err
	}
	promotions, err := a.loadActivePromotions(ctx)
	if err != nil {
		return nil, err
	}
	preservations, err := a.Registry.Archives().ListArtifactPreservations(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("load artifact preservations: %w", err)
	}
	preservedIDs := make([]string, 0, len(preservations))
	for _, p := range preservations {
		preservedIDs = append(preservedIDs, p.ArtifactID)
	}

	pins, err := a.loadChartPins(ctx, artifacts)
	if err != nil {
		return nil, err
	}

	return &retention.Snapshot{
		Artifacts:            artifacts,
		ActivePromotions:     promotions,
		ChartPins:            pins,
		PreservedArtifactIDs: preservedIDs,
		Now:                  now,
	}, nil
}

func (a *Activities) loadRetentionArtifacts(ctx context.Context) ([]retention.Artifact, error) {
	appNames := map[string]string{}
	chartNames := map[string]string{}
	out := make([]retention.Artifact, 0)

	token := ""
	for {
		page, next, err := a.Registry.Artifacts().ListArtifacts(ctx, repository.ArtifactListFilter{}, archiveListPageSize, token)
		if err != nil {
			return nil, fmt.Errorf("list artifacts for retention snapshot: %w", err)
		}
		for _, art := range page {
			if art.State != repository.ArtifactStatePublished {
				continue
			}
			ownerID, ownerFullName := a.resolveArtifactOwner(ctx, art, appNames, chartNames)
			out = append(out, retention.Artifact{
				ArtifactID:      art.ArtifactID,
				OwnerID:         ownerID,
				OwnerFullName:   ownerFullName,
				Kind:            art.Kind,
				Version:         art.Version,
				PublishedAt:     art.PublishedAt,
				Repository:      art.Repository,
				Digest:          art.Digest,
				StorageBackend:  artifactStorageBackend(art.Kind),
				TargetReference: artifactTargetReference(art, ownerFullName),
			})
		}
		if next == "" {
			break
		}
		token = next
	}
	return out, nil
}

func (a *Activities) resolveArtifactOwner(ctx context.Context, art repository.Artifact, appNames, chartNames map[string]string) (string, string) {
	if art.Kind == repository.ArtifactKindChart {
		if name, ok := chartNames[art.ChartID]; ok {
			return art.ChartID, name
		}
		if chart, err := a.Registry.Apps().GetChartByID(ctx, art.ChartID); err == nil && chart != nil {
			name := chart.FullName()
			chartNames[art.ChartID] = name
			return art.ChartID, name
		}
		return art.ChartID, art.ChartID
	}
	if name, ok := appNames[art.AppID]; ok {
		return art.AppID, name
	}
	if app, err := a.Registry.Apps().GetAppByID(ctx, art.AppID); err == nil && app != nil {
		name := app.FullName()
		appNames[art.AppID] = name
		return art.AppID, name
	}
	return art.AppID, art.AppID
}

func artifactStorageBackend(kind repository.ArtifactKind) repository.StorageBackend {
	switch kind {
	case repository.ArtifactKindImage:
		return repository.StorageBackendGHCR
	case repository.ArtifactKindChart:
		return repository.StorageBackendChartMuseum
	default:
		return repository.StorageBackendS3
	}
}

func artifactTargetReference(art repository.Artifact, ownerFullName string) string {
	switch art.Kind {
	case repository.ArtifactKindImage:
		ref := strings.TrimSpace(art.Repository)
		if ref == "" {
			ref = "ghcr.io/" + ownerFullName
		}
		return strings.TrimRight(ref, "/") + ":" + art.Version
	case repository.ArtifactKindChart:
		return ownerFullName + ":" + art.Version
	default:
		if art.Digest != "" {
			return art.Digest
		}
		if art.Repository != "" {
			return art.Repository
		}
		return ownerFullName + ":" + art.Version
	}
}

func (a *Activities) loadActivePromotions(ctx context.Context) ([]retention.ActivePromotion, error) {
	out := make([]retention.ActivePromotion, 0)
	token := ""
	for {
		page, next, err := a.Registry.Promotions().ListPromotions(ctx, repository.PromotionListFilter{IncludeHistory: false}, archiveListPageSize, token)
		if err != nil {
			return nil, fmt.Errorf("list active promotions: %w", err)
		}
		for _, p := range page {
			if p.ValidTo != nil || p.ArtifactID == "" {
				continue
			}
			out = append(out, retention.ActivePromotion{
				ArtifactID:     p.ArtifactID,
				EnvironmentKey: p.EnvironmentKey,
			})
		}
		if next == "" {
			break
		}
		token = next
	}
	return out, nil
}

func (a *Activities) loadChartPins(ctx context.Context, artifacts []retention.Artifact) ([]retention.ChartPin, error) {
	out := make([]retention.ChartPin, 0)
	for _, art := range artifacts {
		if art.Kind != repository.ArtifactKindChart {
			continue
		}
		chart, err := a.Registry.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: art.ArtifactID})
		if err != nil {
			if errors.Is(err, repository.ErrNotFound) {
				continue
			}
			return nil, fmt.Errorf("load chart %s pins: %w", art.ArtifactID, err)
		}
		for _, link := range chart.Contains {
			if link.ImageArtifactID == "" {
				continue
			}
			out = append(out, retention.ChartPin{
				ChartArtifactID:  art.ArtifactID,
				PinnedArtifactID: link.ImageArtifactID,
			})
		}
	}
	return out, nil
}

// RecordArchivePlan persists the accumulated candidate plan.
func (a *Activities) RecordArchivePlan(ctx context.Context, in EvaluationWorkflowInput, result *retention.Result) (*RecordArchivePlanResult, error) {
	if a.Registry == nil {
		return nil, errors.New("archive activities: Registry not configured")
	}
	if result == nil {
		return nil, errors.New("archive activities: retention result is required")
	}
	plan := result.Plan
	if plan.CreatedAt.IsZero() {
		plan.CreatedAt = in.Now
		if plan.CreatedAt.IsZero() {
			plan.CreatedAt = archiveNow()
		}
	}
	if plan.TriggerKind == "" {
		plan.TriggerKind = in.TriggerKind
	}
	if plan.TriggerKind == "" {
		plan.TriggerKind = repository.ArchivePlanTriggerSchedule
	}
	if plan.TriggeredBy == "" {
		plan.TriggeredBy = in.TriggeredBy
	}
	if plan.Status == "" {
		plan.Status = repository.ArchivePlanStatusAccumulated
	}

	var created *repository.ArchivePlan
	err := a.Registry.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		var err error
		created, _, err = r.Archives().CreateArchivePlan(ctx, plan, result.Candidates)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("record archive plan: %w", err)
	}
	archiveActivitiesLog.Info("archive plan recorded",
		slog.String("archive_plan_id", created.ArchivePlanID),
		slog.Int("candidate_count", len(result.Candidates)),
		slog.String("trigger_kind", string(created.TriggerKind)),
		slog.String("triggered_by", created.TriggeredBy),
	)
	return &RecordArchivePlanResult{
		PlanID:         created.ArchivePlanID,
		CandidateCount: created.CandidateCount,
	}, nil
}

// CreateArchiveRun persists a run and pending items for the approved
// selection.
func (a *Activities) CreateArchiveRun(ctx context.Context, in ExecutionWorkflowInput) (*CreateArchiveRunResult, error) {
	if a.Registry == nil {
		return nil, errors.New("archive activities: Registry not configured")
	}
	if in.ArchivePlanID == "" {
		return nil, fmt.Errorf("%w: archive_plan_id is required", repository.ErrInvalidArgument)
	}

	plan, candidates, err := a.Registry.Archives().GetArchivePlan(ctx, in.ArchivePlanID)
	if err != nil {
		return nil, fmt.Errorf("load archive plan %s: %w", in.ArchivePlanID, err)
	}

	selected := candidates
	if len(in.ArchiveCandidateIDs) > 0 {
		byID := make(map[string]repository.ArchiveCandidate, len(candidates))
		for _, c := range candidates {
			byID[c.ArchiveCandidateID] = c
		}
		requested := make(map[string]bool, len(in.ArchiveCandidateIDs))
		selected = make([]repository.ArchiveCandidate, 0, len(in.ArchiveCandidateIDs))
		for _, id := range in.ArchiveCandidateIDs {
			if requested[id] {
				continue
			}
			requested[id] = true
			c, ok := byID[id]
			if !ok {
				return nil, fmt.Errorf("%w: archive candidate %s is not on plan %s", repository.ErrInvalidArgument, id, in.ArchivePlanID)
			}
			selected = append(selected, c)
		}
	}

	items := make([]repository.ArchiveRunItem, 0, len(selected))
	for _, c := range selected {
		items = append(items, repository.ArchiveRunItem{
			ArchiveCandidateID: c.ArchiveCandidateID,
			ArtifactID:         c.ArtifactID,
			StorageBackend:     c.StorageBackend,
			TargetReference:    c.TargetReference,
			Status:             repository.ArchiveRunItemStatusPending,
		})
	}

	var run *repository.ArchiveRun
	var createdItems []repository.ArchiveRunItem
	err = a.Registry.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		var err error
		run, createdItems, err = r.Archives().CreateArchiveRun(ctx, repository.ArchiveRun{
			ArchivePlanID: plan.ArchivePlanID,
			Status:        repository.ArchiveRunStatusRunning,
		}, items)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("create archive run for plan %s: %w", in.ArchivePlanID, err)
	}

	byCandidateID := make(map[string]repository.ArchiveCandidate, len(selected))
	for _, c := range selected {
		byCandidateID[c.ArchiveCandidateID] = c
	}
	workItems := make([]ArchiveRunWorkItem, 0, len(createdItems))
	for _, item := range createdItems {
		candidate, ok := byCandidateID[item.ArchiveCandidateID]
		if !ok {
			candidate = repository.ArchiveCandidate{
				ArchiveCandidateID: item.ArchiveCandidateID,
				ArchivePlanID:      plan.ArchivePlanID,
				ArtifactID:         item.ArtifactID,
				StorageBackend:     item.StorageBackend,
				TargetReference:    item.TargetReference,
			}
		}
		workItems = append(workItems, ArchiveRunWorkItem{Item: item, Candidate: candidate})
	}

	archiveActivitiesLog.Info("archive run created",
		slog.String("archive_run_id", run.ArchiveRunID),
		slog.String("archive_plan_id", plan.ArchivePlanID),
		slog.Int("item_count", len(workItems)),
		slog.String("triggered_by", in.TriggeredBy),
	)
	return &CreateArchiveRunResult{RunID: run.ArchiveRunID, Items: workItems}, nil
}

// RevalidateArchiveCandidate re-checks active promotion, chart pin, preserved
// flag, and CAS refcounts immediately before deletion.
func (a *Activities) RevalidateArchiveCandidate(ctx context.Context, candidate repository.ArchiveCandidate) (RevalidationResult, error) {
	if a.Registry == nil {
		return RevalidationResult{}, errors.New("archive activities: Registry not configured")
	}
	if candidate.ArtifactID == "" {
		return RevalidationResult{Skip: true, Reason: "candidate has no artifact id"}, nil
	}

	artifact, err := a.Registry.Artifacts().GetArtifact(ctx, repository.ArtifactLookup{ArtifactID: candidate.ArtifactID})
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return RevalidationResult{Skip: true, Reason: "artifact no longer exists"}, nil
		}
		return RevalidationResult{}, fmt.Errorf("load artifact %s for revalidation: %w", candidate.ArtifactID, err)
	}
	switch artifact.State {
	case repository.ArtifactStateArchived:
		return RevalidationResult{Skip: true, Reason: "artifact is already archived"}, nil
	case repository.ArtifactStatePublished:
	default:
		return RevalidationResult{Skip: true, Reason: fmt.Sprintf("artifact state is %q, not published", artifact.State)}, nil
	}

	preserved, err := a.Registry.Archives().IsArtifactPreserved(ctx, candidate.ArtifactID)
	if err != nil && !errors.Is(err, repository.ErrNotFound) {
		return RevalidationResult{}, fmt.Errorf("check preservation for %s: %w", candidate.ArtifactID, err)
	}
	if preserved {
		return RevalidationResult{Skip: true, Reason: "artifact is preserved"}, nil
	}

	promoted, env, err := a.activePromotionFor(ctx, candidate.ArtifactID)
	if err != nil {
		return RevalidationResult{}, err
	}
	if promoted {
		return RevalidationResult{Skip: true, Reason: fmt.Sprintf("artifact has an active promotion in environment %s", env)}, nil
	}

	if candidate.StorageBackend == repository.StorageBackendS3 && a.BlobRefs != nil {
		digest, storageKey := candidateCASReference(candidate.TargetReference)
		count, err := a.BlobRefs.CountOtherBlobReferences(ctx, digest, storageKey, candidate.ArtifactID)
		if err != nil {
			return RevalidationResult{}, fmt.Errorf("count blob references for %s: %w", candidate.ArtifactID, err)
		}
		if count > 0 {
			return RevalidationResult{
				Skip:   true,
				Reason: fmt.Sprintf("blob %s is still referenced by %d other artifact(s)", storageKey, count),
			}, nil
		}
	}

	snapshot, err := a.LoadRetentionSnapshot(ctx, EvaluationWorkflowInput{Now: archiveNow()})
	if err != nil {
		return RevalidationResult{}, err
	}
	evaluated, err := retention.Evaluate(a.retentionConfig(), *snapshot)
	if err != nil {
		return RevalidationResult{}, fmt.Errorf("re-evaluate retention policy: %w", err)
	}
	candidateSet := make(map[string]bool, len(evaluated.Candidates))
	for _, c := range evaluated.Candidates {
		candidateSet[c.ArtifactID] = true
	}
	if !candidateSet[candidate.ArtifactID] {
		if reason := a.pinSkipReason(ctx, artifact, candidateSet); reason != "" {
			return RevalidationResult{Skip: true, Reason: reason}, nil
		}
		return RevalidationResult{Skip: true, Reason: "artifact is protected by current retention policy"}, nil
	}

	return RevalidationResult{}, nil
}

func (a *Activities) activePromotionFor(ctx context.Context, artifactID string) (bool, string, error) {
	token := ""
	for {
		page, next, err := a.Registry.Promotions().ListPromotions(ctx, repository.PromotionListFilter{IncludeHistory: false}, archiveListPageSize, token)
		if err != nil {
			return false, "", fmt.Errorf("list active promotions: %w", err)
		}
		for _, p := range page {
			if p.ValidTo == nil && p.ArtifactID == artifactID {
				return true, p.EnvironmentKey, nil
			}
		}
		if next == "" {
			break
		}
		token = next
	}
	return false, "", nil
}

func (a *Activities) pinSkipReason(ctx context.Context, artifact *repository.Artifact, candidateSet map[string]bool) string {
	if artifact.Kind != repository.ArtifactKindImage {
		return ""
	}
	pins, err := a.Registry.Artifacts().ListArtifactPins(ctx, repository.ArtifactLookup{ArtifactID: artifact.ArtifactID})
	if err != nil {
		return ""
	}
	for _, pin := range pins {
		if !candidateSet[pin.ArtifactID] {
			return fmt.Sprintf("artifact is transitively pinned by protected chart %s", pin.ArtifactID)
		}
	}
	return ""
}

func candidateCASReference(ref string) (digest, storageKey string) {
	raw := strings.TrimSpace(ref)
	if strings.HasPrefix(raw, "s3://") {
		rest := strings.TrimPrefix(raw, "s3://")
		if slash := strings.Index(rest, "/"); slash >= 0 && slash < len(rest)-1 {
			raw = rest[slash+1:]
		}
	}
	if strings.HasPrefix(raw, "sha256:") {
		if d, err := repository.ParseDigest(raw); err == nil {
			if key, kerr := repository.CASKey(d); kerr == nil {
				return d, key
			}
			return d, raw
		}
		return "", raw
	}
	const blobKeyPrefix = "blobs/sha256/"
	if strings.HasPrefix(raw, blobKeyPrefix) {
		d := "sha256:" + strings.TrimPrefix(raw, blobKeyPrefix)
		if parsed, err := repository.ParseDigest(d); err == nil {
			return parsed, raw
		}
		return "", raw
	}
	if parsed, err := repository.ParseDigest("sha256:" + raw); err == nil {
		if key, kerr := repository.CASKey(parsed); kerr == nil {
			return parsed, key
		}
		return parsed, raw
	}
	return "", raw
}

// DeleteArchiveCandidate deletes one candidate's backing object through its
// storage backend adapter.
func (a *Activities) DeleteArchiveCandidate(ctx context.Context, candidate repository.ArchiveCandidate) (archivedelete.DeleteResult, error) {
	adapter := a.Adapters[candidate.StorageBackend]
	if adapter == nil {
		return archivedelete.DeleteResult{}, fmt.Errorf("archive activities: no delete adapter configured for backend %q", candidate.StorageBackend)
	}
	result, err := adapter.Delete(ctx, candidate)
	if err != nil {
		return archivedelete.DeleteResult{}, fmt.Errorf("delete artifact %s from %s: %w", candidate.ArtifactID, candidate.StorageBackend, err)
	}
	if result.Status == archivedelete.OutcomeSkipped {
		archiveActivitiesLog.Warn("archive deletion skipped",
			slog.String("artifact_id", candidate.ArtifactID),
			slog.String("storage_backend", string(candidate.StorageBackend)),
			slog.String("reason", result.SkipReason),
		)
	}
	return result, nil
}

// RecordArchiveRunItemOutcome records one item outcome and updates the
// artifact's archived state or failure reason.
func (a *Activities) RecordArchiveRunItemOutcome(ctx context.Context, in RecordItemOutcomeInput) error {
	if a.Registry == nil {
		return errors.New("archive activities: Registry not configured")
	}
	now := archiveNow()
	err := a.Registry.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		_, err := r.Archives().RecordArchiveRunItemOutcome(ctx, in.ArchiveRunItemID, in.Status, in.Reason, now)
		return err
	})
	if err != nil {
		return fmt.Errorf("record archive run item %s outcome: %w", in.ArchiveRunItemID, err)
	}

	switch in.Status {
	case repository.ArchiveRunItemStatusSucceeded:
		if _, err := a.Registry.Artifacts().MarkArtifactArchived(ctx, in.ArtifactID, now); err != nil && !errors.Is(err, repository.ErrArtifactArchived) {
			return fmt.Errorf("mark artifact %s archived: %w", in.ArtifactID, err)
		}
		archiveActivitiesLog.Info("artifact archived",
			slog.String("artifact_id", in.ArtifactID),
			slog.String("archive_run_id", in.ArchiveRunID),
			slog.String("archive_run_item_id", in.ArchiveRunItemID),
		)
	case repository.ArchiveRunItemStatusFailed:
		if err := a.Registry.Artifacts().RecordArtifactArchiveFailure(ctx, in.ArtifactID, in.Reason); err != nil && !errors.Is(err, repository.ErrNotFound) {
			return fmt.Errorf("record archive failure for artifact %s: %w", in.ArtifactID, err)
		}
		archiveActivitiesLog.Error("artifact archive failed",
			slog.String("artifact_id", in.ArtifactID),
			slog.String("archive_run_id", in.ArchiveRunID),
			slog.String("archive_run_item_id", in.ArchiveRunItemID),
			slog.String("reason", in.Reason),
		)
	case repository.ArchiveRunItemStatusSkipped:
		archiveActivitiesLog.Warn("artifact archive skipped",
			slog.String("artifact_id", in.ArtifactID),
			slog.String("archive_run_id", in.ArchiveRunID),
			slog.String("archive_run_item_id", in.ArchiveRunItemID),
			slog.String("reason", in.Reason),
		)
	}
	return nil
}

// CompleteArchiveRun stamps the terminal run status and counts.
func (a *Activities) CompleteArchiveRun(ctx context.Context, in CompleteArchiveRunInput) (*repository.ArchiveRun, error) {
	if a.Registry == nil {
		return nil, errors.New("archive activities: Registry not configured")
	}
	var run *repository.ArchiveRun
	err := a.Registry.WithTx(ctx, func(ctx context.Context, r repository.Registry) error {
		var err error
		run, err = r.Archives().CompleteArchiveRun(ctx, in.ArchiveRunID, in.Status, archiveNow())
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("complete archive run %s: %w", in.ArchiveRunID, err)
	}
	archiveActivitiesLog.Info("archive run completed",
		slog.String("archive_run_id", run.ArchiveRunID),
		slog.String("status", string(run.Status)),
		slog.Int("succeeded", int(run.SucceededCount)),
		slog.Int("failed", int(run.FailedCount)),
		slog.Int("skipped", int(run.SkippedCount)),
	)
	return run, nil
}
