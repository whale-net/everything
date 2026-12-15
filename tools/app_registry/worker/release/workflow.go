// Package release implements the Temporal ReleaseWorkflow saga described in
// issue #889 (FR6-9, FR11, FR14, NFR1-3): resolve one release plan for a
// batch, dispatch the existing GHA build job with that locked plan, poll it
// to completion, and verify/record outcomes. It is a new package inside the
// existing app-registry-worker binary -- see
// ../../architecture/12-writeback-outbox-temporal.md for the sibling
// WritebackWorkflow this package's structure mirrors, and PLAN.md's AR-5
// scope for the root plan this closes.
//
// # Determinism
//
// ReleaseWorkflow is replayed by the Temporal SDK, so its code must be
// deterministic: no direct network/disk I/O, no time.Now(), no map
// iteration whose order matters, nothing that could produce a different
// result on replay than it did the first time. Every side effect (resolving
// a version plan, calling the GitHub Actions API, calling the AppRegistry
// API, writing release_run_target rows) lives behind the ReleaseActivities
// interface below and is invoked only via workflow.ExecuteActivity. See
// worker/writeback/workflow.go's identical discipline and AGENTS.md/PLAN.md's
// "Workflow determinism" hazard.
//
// # Implementation status
//
// Every ReleaseActivities method has a real implementation as of issue
// #889's Implementation phase: CheckApproval (approval.go, FR14's true
// no-op -- see architecture/18-future-approval-gate.md), ResolvePlan
// (plan.go, an interim release_helper_go CLI shell-out -- see that file's
// package doc comment), DispatchBuild/PollBuild (activities.go/github.go,
// the GitHub Actions workflow_dispatch integration), and VerifyPublished/
// RecordTargetState (record.go, direct repository.Registry reads/writes).
// The workflow control flow itself (ReleaseWorkflow below) was fixed at
// scaffold time and is unchanged here: its dispatch order and failure-
// propagation behavior are the part of FR6/FR11 the scaffold settled, so
// Testing-phase work asserts against it as-is.
package release

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/worker/writeback"
)

// TaskQueue is the Temporal task queue ReleaseWorkflow and its activities
// are registered/dispatched on. Same value as writeback.TaskQueue -- the
// root plan's settled design decision is "no new binary, same default task
// queue as WritebackWorkflow initially" (see issue #889's Summary); do not
// invent a second queue name at this phase.
const TaskQueue = writeback.TaskQueue

// Activity name constants. ReleaseWorkflow dispatches activities by these
// string names (not by Go function/method value) so the ReleaseActivities
// interface -- not a concrete implementation -- is the boundary the
// workflow depends on, mirroring writeback.ActivityRenderEnvironmentState's
// doc comment. The worker registers whatever ReleaseActivities
// implementation it is built with under these same names (see
// ../main.go).
const (
	ActivityCheckApproval      = "CheckApproval"
	ActivityResolvePlan        = "ResolvePlan"
	ActivityRecordResolvedPlan = "RecordResolvedPlan"
	ActivityDispatchBuild      = "DispatchBuild"
	ActivityPollBuild          = "PollBuild"
	ActivityFinalizePublish    = "FinalizePublish"
	ActivityVerifyPublished    = "VerifyPublished"
	ActivityVerifyFirmware     = "VerifyFirmwareRecorded"
	ActivityRecordTargetState  = "RecordTargetState"
)

// ReleaseTarget is one target (app image or chart) in a release batch, as
// carried on ReleaseWorkflowInput. Deliberately does not carry the
// release_run_target row's own id (repository.ReleaseRunTarget has one) --
// activities that need to mutate a specific row (RecordTargetState) resolve
// it from ReleaseWorkflowInput.ReleaseRunID + OwnerFullName + Kind via
// GetReleaseRun, keeping this input shape independent of storage-layer
// primary keys.
type ReleaseTarget struct {
	OwnerFullName string
	Kind          repository.ArtifactKind
	// Digest, when non-empty, is FR2's "release exactly this
	// already-built artifact" input (hotfix / re-release flow). Threaded
	// through the input/activity signatures at this phase, but consuming
	// it is out of scope for issue #889's implementation -- see
	// DispatchBuild's doc comment.
	Digest string
	// VersionSelection is this target's own version choice, independent of
	// every other target in the batch (the release-trigger UI's per-target
	// picker, issue #889 follow-up). Empty means "auto-patch-bump" (this
	// activity's long-standing default, unchanged); "major"/"minor"/"patch"
	// picks that bump type via the same AllocateVersion path a batch-wide
	// bump already used; "vX.Y.Z" hardcodes the version, bypassing
	// AllocateVersion/git entirely for this target. See ResolvePlan
	// (plan.go) for how this becomes release_helper_go's
	// --version-selections input.
	VersionSelection string
	// Dev selects the dev channel for a FIRMWARE target: its build number is
	// Unix time at plan time and it never enters the recorded maximum.
	Dev bool `json:",omitempty"`
	// HardwareTarget is a FIRMWARE target's discovered hardware_target,
	// carried into the resolved plan verbatim.
	HardwareTarget string `json:",omitempty"`
	// ReleaseRunID is the run this target belongs to; the firmware build
	// number ratchet exempts only the run already holding the number.
	ReleaseRunID string `json:",omitempty"`
}

// key returns the same "<kind>:<owner>" identity repository.TargetKey uses
// for promotion targets, reused here rather than inventing a second format.
func (t ReleaseTarget) key() string {
	return repository.TargetKey(t.Kind, t.OwnerFullName)
}

// ReleaseWorkflowInput is ReleaseWorkflow's single argument.
type ReleaseWorkflowInput struct {
	ReleaseRunID string
	Targets      []ReleaseTarget
}

// ReleaseTargetResult is one target's outcome, as reported in
// ReleaseWorkflowResult.
type ReleaseTargetResult struct {
	OwnerFullName string
	Kind          repository.ArtifactKind
	State         repository.ReleaseRunTargetState
	ErrorDetail   string
}

// ReleaseWorkflowResult is ReleaseWorkflow's return value: the terminal
// state recorded for every target in the batch.
type ReleaseWorkflowResult struct {
	ReleaseRunID string
	Targets      []ReleaseTargetResult
}

// ResolvedPlan is ResolvePlan's output: the single version plan for the
// whole batch (FR7/FR8), computed once and threaded unchanged into
// DispatchBuild -- no downstream activity may independently resolve a
// version.
type ResolvedPlan struct {
	ReleaseRunID string
	// Versions maps a target's key() (repository.TargetKey format) to the
	// version resolved for it.
	Versions map[string]string
	// RawJSON is the resolved plan as persisted verbatim onto
	// release_run.ResolvedPlan (see repository.ReleaseRun's doc comment) --
	// opaque to the workflow, whatever shape the plan-resolution logic
	// (tools/release_helper_go/cmd/plan.go et al) produces.
	RawJSON []byte
	// Binaries is the plan's distributable-binary list (release_helper_go
	// plan's `binaries`), passed through verbatim so FinalizePublish publishes
	// whatever the plan declares rather than a hardcoded tool list.
	Binaries []PlanBinary
	// Firmware lists the plan's FIRMWARE targets; they are in no image,
	// binary or helm matrix.
	Firmware []PlanFirmware
}

// PlanBinary mirrors release_helper_go's plan DistributableBinary: one
// released app built per platform and published as a binary artifact.
type PlanBinary struct {
	Domain       string               `json:"domain"`
	App          string               `json:"app"`
	BazelTargets []string             `json:"bazel_targets,omitempty"`
	Platforms    []PlanBinaryPlatform `json:"platforms"`
}

// PlanBinaryPlatform is one build target platform of a PlanBinary.
type PlanBinaryPlatform struct {
	Name          string `json:"name"`
	OS            string `json:"os"`
	Arch          string `json:"arch"`
	BazelPlatform string `json:"bazel_platform,omitempty"`
}

// BuildRef identifies the single GitHub Actions run DispatchBuild started
// for the whole batch -- one build covers every target in ResolvedPlan, not
// one build per target.
type BuildRef struct {
	ReleaseRunID string
	// RunID is the GitHub Actions run id, used by PollBuild to poll it.
	RunID string
	// RunURL is informational only, for operator visibility / linking from
	// the admin UI.
	RunURL string
}

// BuildStatus is PollBuild's outcome once the GitHub Actions run reaches a
// terminal state (success/failure/cancelled).
type BuildStatus struct {
	Succeeded bool
	Detail    string
}

// SignalBuildCompleted is the workflow signal NotifyBuildComplete (see
// server/handlers/release.go) delivers onto a running ReleaseWorkflow
// execution: the release-v2 build job reporting its own run's terminal
// state via release_helper notify-build, so the workflow can skip
// PollBuild's polling loop. PollBuild remains the fallback for a
// notification that never arrives -- see awaitBuildCompletion.
const SignalBuildCompleted = "build-completed"

// BuildCompletedSignal is SignalBuildCompleted's payload: the same
// terminal outcome PollBuild would have reported, handed over by the
// build job instead. The server side (server/handlers/release.go's
// NotifyBuildComplete) constructs this exact type so the default data
// converter round-trips it across the service boundary -- keep the two
// sides in sync.
type BuildCompletedSignal struct {
	// GitHubRunID is the notifying GHA Actions run's id. The workflow
	// ignores a signal whose id doesn't match the DispatchBuild-started
	// run's BuildRef.RunID (or that is empty) -- a stale notification from
	// some other run must not decide this workflow's build outcome. Empty
	// is treated as "unverifiable, trust the notify" rather than ignored,
	// so a future caller without a run id still works.
	GitHubRunID string
	// Succeeded is the build run's terminal outcome -- same meaning as
	// BuildStatus.Succeeded.
	Succeeded bool
	// Detail is a human-readable one-liner, threaded into the same
	// recordFailure/verify paths as BuildStatus.Detail.
	Detail string
}

// SignalTargetProgress is the workflow signal ReportTargetProgress (see
// server/handlers/release.go) delivers onto a running ReleaseWorkflow
// execution: one target reporting BUILDING, BUILT, or PUSHED, ahead of
// SignalBuildCompleted's batch-wide terminal signal. This is the only
// source of a target's entry into BUILDING -- the build reports it as it
// reaches that target, so only the in-flight target is BUILDING. Unlike
// SignalBuildCompleted, receiving this signal never decides
// awaitBuildCompletion's outcome -- it only records the target's
// intermediate state and the wait continues.
const SignalTargetProgress = "target-progress"

// TargetProgressSignal is SignalTargetProgress's payload. The server side
// (server/handlers/release.go's ReportTargetProgress) constructs this exact
// type so the default data converter round-trips it across the service
// boundary -- keep the two sides in sync.
type TargetProgressSignal struct {
	// GitHubRunID mirrors BuildCompletedSignal.GitHubRunID -- a signal
	// whose id doesn't match the DispatchBuild-started run (and isn't
	// empty/unverifiable) is a stale notification from some other run and
	// is ignored.
	GitHubRunID string
	// OwnerFullName + Kind identify which target in the batch this
	// progress report is for (repository.ReleaseRunTarget's own key).
	OwnerFullName string
	Kind          repository.ArtifactKind
	// State is the reported progress state -- Built or Pushed. Any other
	// value is rejected by the server handler before it ever reaches this
	// signal.
	State repository.ReleaseRunTargetState
	// Detail is a human-readable one-liner, threaded straight into
	// RecordTargetState's errorDetail parameter (repurposed here as a
	// non-error detail string on non-terminal states -- see that
	// activity's UpdateTargetState contract).
	Detail string
}

// VerifyResult is VerifyPublished's outcome: whether every target in the
// batch reached published/succeeded (FR12's "same registry-visible end
// state as v1"), and which ones didn't.
type VerifyResult struct {
	AllPublished bool
	// Failed lists the key() of every target that did not reach
	// published/succeeded, so RecordTargetState knows which rows to mark
	// failed vs succeeded.
	Failed map[string]string // key() -> failure detail
}

// ReleaseActivities is the activity interface ReleaseWorkflow drives. Every
// method is a Temporal activity: it may perform I/O, must be idempotent
// under Temporal's at-least-once activity retry (see issue #889's
// Implementation scope "Idempotency (NFR3, FR11)"), and must never be
// invoked directly from workflow code -- only via workflow.ExecuteActivity
// (see the package doc comment's "Determinism" section). Mirrors
// writeback.Writeback's role for WritebackWorkflow.
type ReleaseActivities interface {
	// CheckApproval implements FR14's approval-gate extension point: today
	// a true no-op that always returns true immediately (see approval.go
	// and architecture/18-future-approval-gate.md). Called once per
	// workflow execution, before ResolvePlan.
	CheckApproval(ctx context.Context, releaseRunID string) (bool, error)

	// ResolvePlan resolves versions once for the whole batch (FR7/FR8).
	// Called exactly once per workflow execution; its result is the only
	// version source threaded into DispatchBuild.
	ResolvePlan(ctx context.Context, targets []ReleaseTarget) (ResolvedPlan, error)

	// RecordResolvedPlan persists plan.RawJSON onto release_run.resolved_plan
	// for releaseRunID (issue #906, validation finding #903), via
	// repository.ReleaseRunRepository.SetResolvedPlan. Called exactly once
	// per workflow execution, immediately after ResolvePlan succeeds --
	// CreateReleaseRun (server/handlers/release.go's TriggerRelease) leaves
	// resolved_plan NULL, since ResolvePlan cannot run synchronously inside
	// that gRPC handler (it shells out to `release_helper_go plan` against
	// a full monorepo checkout, only available in the app-registry-worker
	// process this workflow itself runs in). This is the one write that
	// fills it in.
	RecordResolvedPlan(ctx context.Context, releaseRunID string, resolvedPlan []byte) error

	// DispatchBuild invokes the GHA build job with plan as direct input,
	// bypassing that workflow's own plan-release resolution for this
	// trigger. digestOverrides carries FR2's per-target pinned-digest input
	// (ReleaseTarget.Digest, keyed by key()); the empty map means "build
	// fresh" for every target.
	DispatchBuild(ctx context.Context, plan ResolvedPlan, digestOverrides map[string]string) (BuildRef, error)

	// PollBuild polls the GitHub Actions run identified by ref until it
	// reaches a terminal state.
	PollBuild(ctx context.Context, ref BuildRef) (BuildStatus, error)

	// FinalizePublish implements issue #928's post-build "finalize and
	// publish" step: called once per workflow execution, immediately after
	// PollBuild reports success, before VerifyPublished. The merged
	// release-trigger GHA job (ref) has already built and pushed every app
	// image by digest and composed every chart's source tree, but assigned
	// no final version, uploaded nothing to ChartMuseum, and mutated no
	// App Registry state -- FinalizePublish does all of that, per target,
	// reusing the same BeginPublish/FailPublish/RecordArtifact machinery
	// release-app/release-charts already used inline in GHA (see
	// finalize.go's package doc comment). A FinalizeResult with
	// Succeeded=false (some targets failed to finalize, not a batch-level
	// error) still lets the workflow proceed to VerifyPublished -- but
	// FinalizeResult.Targets (issue #973's proper fix, see
	// FinalizeTargetOutcome's doc comment) is now itself the authoritative
	// per-target signal for any target it has an entry for: ReleaseWorkflow
	// routes a target reported Failed here straight to that target's Failed
	// state, without depending on VerifyPublished's inference at all (see
	// ReleaseWorkflow's body).
	//
	// releaseRunID (FR2/FR3, issue #1701) lets FinalizePublish itself
	// record each target's PUBLISHING (work on this target begins) and
	// RECORDING (this target's artifact-record write is about to happen)
	// transitions in place, as ordinary *Activities method calls rather
	// than through workflow.ExecuteActivity -- see finalize.go's per-target
	// loops.
	FinalizePublish(ctx context.Context, releaseRunID string, plan ResolvedPlan, ref BuildRef) (FinalizeResult, error)

	// VerifyPublished confirms every target in releaseRunID reached
	// published/succeeded via GetRelease/GetReleaseRun (FR12).
	// expectedVersions (repository.TargetKey format -> EffectiveVersion) is
	// derived by ReleaseWorkflow directly from FinalizeResult.Targets (see
	// that type's doc comment) -- not re-derived from resolved_plan JSON --
	// so a legitimate no-op-rebuild's reused older version compares
	// correctly instead of being misreported as a mismatch.
	VerifyPublished(ctx context.Context, releaseRunID string, expectedVersions map[string]string) (VerifyResult, error)

	// VerifyFirmwareRecorded checks each prod firmware in fw has a
	// firmware_provenance row for its app and planned build number, returning
	// failure detail by target key for each that does not.
	VerifyFirmwareRecorded(ctx context.Context, fw []PlanFirmware) (map[string]string, error)

	// RecordTargetState updates the release_run_target row identified by
	// releaseRunID+target (see ReleaseTarget's doc comment on why this
	// resolves the row id itself rather than taking one) to newState,
	// giving FR10's live status visibility. buildID/errorDetail follow
	// repository.ReleaseRunRepository.UpdateTargetState's "empty string
	// leaves the existing value unchanged" contract.
	RecordTargetState(ctx context.Context, releaseRunID string, target ReleaseTarget, newState repository.ReleaseRunTargetState, buildID, errorDetail string) error
}

// WorkflowID returns the deterministic Temporal workflow id for a batch of
// targets: "release-" followed by the hex SHA-256 digest of the batch's
// target keys (repository.TargetKey format), newline-joined after a
// lexicographic sort so the id is independent of the caller's input order.
//
// This is the id issue #888's TriggerRelease must construct identically
// (replacing its release-<uuid> placeholder) so that Temporal's own
// WorkflowExecutionAlreadyStarted rejection on ExecuteWorkflow -- not a DB
// constraint -- is the authoritative FR5/NFR2 "at most one non-terminal
// release per target" guarantee: two TriggerRelease calls whose batches
// share even one target produce colliding workflow ids only when their
// batches are identical; overlapping-but-not-identical batches are a known
// gap left to the caller-side fast-fail check (server/handlers/release.go's
// rejectIfAlreadyReleasing) -- see that function's doc comment.
//
// Deliberately NOT derived from ReleaseRunID: ReleaseRunID is minted fresh
// per TriggerRelease call (see repository.ReleaseRun's doc comment), so
// keying on it would let two calls for the same batch always start two
// distinct workflow executions -- defeating the dedup guarantee this
// function exists to provide.
func WorkflowID(targets []ReleaseTarget) string {
	keys := make([]string, len(targets))
	for i, t := range targets {
		keys[i] = t.key()
	}
	sort.Strings(keys)
	sum := sha256.Sum256([]byte(strings.Join(keys, "\n")))
	return "release-" + hex.EncodeToString(sum[:])
}

// defaultActivityOptions applies to every activity ReleaseWorkflow executes
// except PollBuild, which needs a much longer StartToCloseTimeout since a
// GitHub Actions run can take many minutes -- see pollBuildActivityOptions.
var defaultActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 30 * time.Second,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 5,
	},
}

// pollBuildActivityOptions applies only to PollBuild -- which now runs
// inside awaitBuildCompletion (raced against NotifyBuildComplete's signal
// rather than being the sole decider) but keeps the same long
// StartToCloseTimeout for the polling-loop fallback.
var pollBuildActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 30 * time.Minute,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 3,
	},
}

// finalizePublishActivityOptions applies only to FinalizePublish (issue
// #928): a much longer StartToCloseTimeout than defaultActivityOptions'
// 30s, since a batch can retag several images and package/upload several
// charts to ChartMuseum in one activity execution -- each of those is a
// network call, and unlike PollBuild's long-poll this activity has no
// internal progress reporting, so the timeout must cover the whole batch's
// worst case in one shot. A lower MaximumAttempts than the 5-attempt
// default: FinalizePublish's per-target work already has its own
// idempotent retry story via BeginPublish/FailPublish's two-phase
// reservation (see finalize.go's package doc comment) -- a whole-activity
// retry on top of that mainly guards against transient batch-level
// failures (a GitHub API blip fetching artifacts), not per-target ones.
var finalizePublishActivityOptions = workflow.ActivityOptions{
	StartToCloseTimeout: 15 * time.Minute,
	RetryPolicy: &temporal.RetryPolicy{
		MaximumAttempts: 3,
	},
}

// ReleaseWorkflow carries in.ReleaseRunID's batch from trigger through
// build, publish, and record (FR6): CheckApproval, then ResolvePlan (plus
// RecordResolvedPlan, issue #906 -- see that activity's doc comment; only
// called when ResolvePlan actually returns RawJSON, so it does not
// interpose an extra dispatch on a test double or future ResolvePlan
// implementation that omits it), then DispatchBuild, then
// awaitBuildCompletion (NotifyBuildComplete's build-completed signal raced
// against the PollBuild activity -- signal first when it arrives, poll as
// the fallback -- which also drains SignalTargetProgress, so a target
// enters BUILDING when its own build starts rather than the whole batch
// entering it at dispatch), then FinalizePublish (which itself records each
// target's PUBLISHING and RECORDING transitions in place as it does that
// target's real work -- FR2/FR3, issue #1701, see finalize.go), then
// VerifyPublished,
// then RecordTargetState once per target with its terminal state -- in that
// exact order, matching the dispatch sequence
// worker/release/workflow_test.go (Testing phase) asserts against. A
// failure at any step before
// RecordTargetState still causes every target to be recorded failed (via
// the recordFailure branch below)
// rather than left stuck in whatever state ResolvePlan/DispatchBuild left
// them in -- see issue #889's Testing scope: "a DispatchBuild failure
// should mark targets failed, not hang or silently succeed".
//
// Its workflow id is always WorkflowID(in.Targets) (set by the caller of
// ExecuteWorkflow -- see server/handlers/release.go's TriggerRelease), so
// Temporal's own workflow-id collision handling is the authoritative
// FR5/NFR2 dedup guarantee -- see WorkflowID's doc comment.
//
// See the package doc comment for the determinism rules this function must
// follow.
func ReleaseWorkflow(ctx workflow.Context, in ReleaseWorkflowInput) (ReleaseWorkflowResult, error) {
	ctx = workflow.WithActivityOptions(ctx, defaultActivityOptions)

	approved, err := checkApproval(ctx, in.ReleaseRunID)
	if err != nil {
		return recordFailure(ctx, in, fmt.Errorf("check approval: %w", err))
	}
	if !approved {
		// FR14's gate is a true no-op today (CheckApproval always returns
		// true -- see approval.go), so this branch is unreachable in
		// practice. It exists so a future real CheckApproval implementation
		// can return false without a workflow redesign: targets are left in
		// whatever state RecordTargetState hasn't yet touched (still
		// 'queued'), and the workflow completes without dispatching a
		// build.
		return ReleaseWorkflowResult{ReleaseRunID: in.ReleaseRunID}, nil
	}

	plan, err := resolvePlan(ctx, in.Targets)
	if err != nil {
		return recordFailure(ctx, in, fmt.Errorf("resolve plan: %w", err))
	}
	// Stamp the release run id onto the resolved plan before dispatching:
	// production ResolvePlan (plan.go) shells out to release_helper plan
	// and its PlanResult JSON carries no release-run identity, so without
	// this stamp DispatchBuild's same-run check-before-dispatch and
	// SetBuildRef persistence (both keyed on plan.ReleaseRunID) were dead
	// in production, and the release-v2 dispatch carried no release_run_id
	// input for NotifyBuildComplete to signal back with. Deterministic
	// local data change -- no activity, no I/O.
	plan.ReleaseRunID = in.ReleaseRunID
	if len(plan.RawJSON) > 0 {
		// See RecordResolvedPlan's doc comment (issue #906): stamp the now-
		// resolved plan onto release_run.resolved_plan before proceeding.
		// Guarded on non-empty RawJSON rather than unconditional so a
		// ResolvePlan implementation that legitimately returns no RawJSON
		// (e.g. a test double) doesn't fail the workflow on a
		// SetResolvedPlan empty-value rejection -- see that repository
		// method's doc comment.
		if rerr := recordResolvedPlan(ctx, in.ReleaseRunID, plan.RawJSON); rerr != nil {
			return recordFailure(ctx, in, fmt.Errorf("record resolved plan: %w", rerr))
		}
	}

	buildRef, err := dispatchBuild(ctx, plan, digestOverrides(in.Targets))
	if err != nil {
		return recordFailure(ctx, in, fmt.Errorf("dispatch build: %w", err))
	}

	// release_run_target.build_id is a UUID FK into the `build` table
	// (migration 016) -- it is NOT buildRef.RunID, which is GitHub's
	// numeric Actions run id (used only by PollBuild/FinalizePublish to
	// address that run). planBuildID extracts the same App Registry
	// build_id field FinalizePublish already threads through to
	// finalize-app/finalize-chart's --build-id (finalize.go); passing
	// buildRef.RunID here instead made every RecordTargetState call fail
	// in production with "invalid input syntax for type uuid".
	buildID := planBuildID(plan.RawJSON)

	// Targets are NOT moved to BUILDING here. DispatchBuild is batch-scoped
	// (one GitHub Actions run covers every target), so the workflow has no
	// per-target moment of its own to pin BUILDING to -- but the build does:
	// release_helper_go reports "building" per target as it reaches that
	// target in its own build loop, and awaitBuildCompletion drains those
	// SignalTargetProgress reports into the same RecordTargetState activity
	// this loop used to call. So a target enters BUILDING when its own build
	// starts rather than when the whole batch was dispatched, and a
	// multi-target run shows one BUILDING target instead of N.
	//
	// A target that never reports "building" is not stranded: RecordTargetState
	// walks forward one adjacent step at a time (see record.go), so that
	// target's later "built" report still takes it through BUILDING, and
	// FinalizePublish's walk-forward writes self-heal any target that reports
	// nothing at all.
	buildStatus, err := awaitBuildCompletion(ctx, in.ReleaseRunID, buildID, in.Targets, buildRef)
	if err != nil {
		return recordFailure(ctx, in, fmt.Errorf("poll build: %w", err))
	}
	if !buildStatus.Succeeded {
		return recordBuildFailure(ctx, in, buildStatus.Detail)
	}

	// Issue #928: the merged build job (buildRef) only built and pushed
	// artifacts by digest -- finalize them (registry retag, chart
	// packaging, ChartMuseum upload, App Registry recording) before
	// checking what actually got published. A FinalizeResult with
	// Succeeded=false is NOT treated as a workflow-level failure here --
	// only a hard activity error is. Per-target finalize failures ARE,
	// however, surfaced directly and precisely below: finalizeResult.Targets
	// (see FinalizeTargetOutcome's doc comment, issue #973's proper fix)
	// is FinalizePublish's own authoritative knowledge of which targets
	// actually finalized, split into finalizeFailures (routed straight to
	// that target's Failed state, bypassing verifyPublished entirely for
	// it) and expectedVersions (the EffectiveVersion verifyPublished must
	// compare a published artifact against for every other target) below.
	finalizeResult, err := finalizePublish(workflow.WithActivityOptions(ctx, finalizePublishActivityOptions), in.ReleaseRunID, plan, buildRef)
	if err != nil {
		return recordFailure(ctx, in, fmt.Errorf("finalize publish: %w", err))
	}
	finalizeFailures := map[string]string{}
	expectedVersions := map[string]string{}
	for key, outcome := range finalizeResult.Targets {
		if outcome.Failed {
			finalizeFailures[key] = outcome.Detail
		} else {
			expectedVersions[key] = outcome.EffectiveVersion
		}
	}

	verify, err := verifyPublished(ctx, in.ReleaseRunID, expectedVersions)
	if err != nil {
		return recordFailure(ctx, in, fmt.Errorf("verify published: %w", err))
	}

	// Dev firmware is never recorded, so only prod firmware is verified.
	var prodFirmware []PlanFirmware
	for _, f := range plan.Firmware {
		if !f.Dev {
			prodFirmware = append(prodFirmware, f)
		}
	}
	var firmwareFailures map[string]string
	if len(prodFirmware) > 0 {
		firmwareFailures, err = verifyFirmwareRecorded(ctx, prodFirmware)
		if err != nil {
			return recordFailure(ctx, in, fmt.Errorf("verify firmware recorded: %w", err))
		}
	}

	result := ReleaseWorkflowResult{ReleaseRunID: in.ReleaseRunID}
	for _, t := range in.Targets {
		state := repository.ReleaseRunTargetStateSucceeded
		detail := ""
		if d, failed := finalizeFailures[t.key()]; failed {
			// FinalizePublish already knows precisely this target's
			// finalize-app/finalize-chart call failed (e.g. a GHCR retag
			// DENIED) -- record that directly, full stop. Do not consult
			// verify.Failed for it: this target may not even be a key
			// verifyPublished was asked to check (it never reached
			// RecordArtifact), and its indirect presence/version check is
			// not needed when FinalizePublish's own signal is authoritative.
			state = repository.ReleaseRunTargetStateFailed
			detail = d
		} else if verify.Failed != nil {
			if d, failed := verify.Failed[t.key()]; failed {
				state = repository.ReleaseRunTargetStateFailed
				detail = d
			}
		}
		if d, failed := firmwareFailures[t.key()]; failed && state == repository.ReleaseRunTargetStateSucceeded {
			state = repository.ReleaseRunTargetStateFailed
			detail = d
		}
		if recErr := recordTargetState(ctx, in.ReleaseRunID, t, state, buildID, detail); recErr != nil {
			return ReleaseWorkflowResult{}, fmt.Errorf("record target state for %s: %w", t.key(), recErr)
		}
		result.Targets = append(result.Targets, ReleaseTargetResult{
			OwnerFullName: t.OwnerFullName,
			Kind:          t.Kind,
			State:         state,
			ErrorDetail:   detail,
		})
	}
	return result, nil
}

// recordFailure marks every target in in.Targets failed with cause's
// message and returns a ReleaseWorkflowResult reflecting that, alongside
// the original error -- see ReleaseWorkflow's doc comment on why a failure
// at any step must not leave targets stuck mid-flight.
func recordFailure(ctx workflow.Context, in ReleaseWorkflowInput, cause error) (ReleaseWorkflowResult, error) {
	result := ReleaseWorkflowResult{ReleaseRunID: in.ReleaseRunID}
	for _, t := range in.Targets {
		detail := cause.Error()
		// Best-effort: a RecordTargetState failure here must not mask
		// cause, the actual reason the release failed.
		_ = recordTargetState(ctx, in.ReleaseRunID, t, repository.ReleaseRunTargetStateFailed, "", detail)
		result.Targets = append(result.Targets, ReleaseTargetResult{
			OwnerFullName: t.OwnerFullName,
			Kind:          t.Kind,
			State:         repository.ReleaseRunTargetStateFailed,
			ErrorDetail:   detail,
		})
	}
	return result, cause
}

// Firmware signing-gate reasons: the Environment gate ending the sign job
// is reported through the notify detail, and surfaces on the target as one
// of these phrases.
const (
	GateReasonRejected = "rejected"
	GateReasonTimedOut = "timed out"
)

// firmwareGateReason classifies a failed build's notify detail as a
// signing-gate rejection or wait-limit timeout; "" when it is neither.
func firmwareGateReason(detail string) string {
	d := strings.ToLower(detail)
	switch {
	case strings.Contains(d, "rejected"):
		return GateReasonRejected
	case strings.Contains(d, "timed out"), strings.Contains(d, "timed_out"), strings.Contains(d, "timeout"), strings.Contains(d, "expired"):
		return GateReasonTimedOut
	}
	return ""
}

// recordBuildFailure fails every target for an unsuccessful build. A
// firmware target whose sign gate was rejected or timed out carries that
// reason; nothing is finalized or recorded on this path.
func recordBuildFailure(ctx workflow.Context, in ReleaseWorkflowInput, detail string) (ReleaseWorkflowResult, error) {
	cause := fmt.Errorf("build did not succeed: %s", detail)
	reason := firmwareGateReason(detail)
	result := ReleaseWorkflowResult{ReleaseRunID: in.ReleaseRunID}
	for _, t := range in.Targets {
		d := cause.Error()
		if t.Kind == repository.ArtifactKindFirmware && reason != "" {
			d = fmt.Sprintf("firmware signing %s: %s", reason, detail)
		}
		// Best-effort: must not mask the build failure itself.
		_ = recordTargetState(ctx, in.ReleaseRunID, t, repository.ReleaseRunTargetStateFailed, "", d)
		result.Targets = append(result.Targets, ReleaseTargetResult{
			OwnerFullName: t.OwnerFullName,
			Kind:          t.Kind,
			State:         repository.ReleaseRunTargetStateFailed,
			ErrorDetail:   d,
		})
	}
	return result, cause
}

// digestOverrides builds DispatchBuild's digestOverrides map from
// in.Targets, keyed by ReleaseTarget.key().
func digestOverrides(targets []ReleaseTarget) map[string]string {
	out := map[string]string{}
	for _, t := range targets {
		if t.Digest != "" {
			out[t.key()] = t.Digest
		}
	}
	return out
}

// The checkApproval/resolvePlan/dispatchBuild/verifyPublished/
// recordTargetState helpers below all call workflow.ExecuteActivity by the
// Activity* name constants (see this file's "Activity name constants"
// section) rather than a Go method value, keeping ReleaseWorkflow's
// dependency on the ReleaseActivities interface rather than a concrete
// implementation -- see the package doc comment's "Scaffold status".

func checkApproval(ctx workflow.Context, releaseRunID string) (bool, error) {
	var approved bool
	err := workflow.ExecuteActivity(ctx, ActivityCheckApproval, releaseRunID).Get(ctx, &approved)
	return approved, err
}

func resolvePlan(ctx workflow.Context, targets []ReleaseTarget) (ResolvedPlan, error) {
	var plan ResolvedPlan
	err := workflow.ExecuteActivity(ctx, ActivityResolvePlan, targets).Get(ctx, &plan)
	return plan, err
}

func recordResolvedPlan(ctx workflow.Context, releaseRunID string, resolvedPlan []byte) error {
	return workflow.ExecuteActivity(ctx, ActivityRecordResolvedPlan, releaseRunID, resolvedPlan).Get(ctx, nil)
}

func dispatchBuild(ctx workflow.Context, plan ResolvedPlan, digests map[string]string) (BuildRef, error) {
	var ref BuildRef
	err := workflow.ExecuteActivity(ctx, ActivityDispatchBuild, plan, digests).Get(ctx, &ref)
	return ref, err
}

// awaitBuildCompletion decides the build outcome by racing NotifyBuild-
// Complete's signal (the notify half) against the PollBuild activity (the
// poll half): the signal usually arrives long before the poll loop would
// notice the run finished, so it wins and cancels the poll activity; when
// no notification arrives (endpoint down, notify job skipped, an older
// release-v2 revision, ...) PollBuild keeps polling exactly as before and
// its result decides. Either way the returned BuildStatus is what the rest
// of ReleaseWorkflow already consumed, so the split is invisible to the
// finalize/verify/record steps.
//
// Determinism: everything here is workflow code -- the signal channels are
// registered deterministically, the poll future is deterministic, and the
// only branching is on received data, so replay is stable. A signal that
// arrives after the poll decided is simply never read again (no-ops in
// Temporal); a stale signal (GitHubRunID mismatch) is ignored and the
// selector keeps waiting -- see BuildCompletedSignal.GitHubRunID.
//
// releaseRunID/buildID/targets let this same loop also drain
// SignalTargetProgress: a progress signal never decides the loop (decided
// stays false, the selector keeps waiting) -- it just records the reported
// target's Building/Built/Pushed state via RecordTargetState, so it is
// idempotent and best-effort (a failed write here is logged and the
// release proceeds regardless -- a progress-reporting hiccup must
// never fail a real build). This is also the sole source of a target's
// entry into BUILDING, so a build that never reports one still self-heals:
// RecordTargetState walks forward one step at a time from whatever state
// the target is in, and FinalizePublish walks it the rest of the way.
func awaitBuildCompletion(ctx workflow.Context, releaseRunID, buildID string, targets []ReleaseTarget, ref BuildRef) (BuildStatus, error) {
	// The poll runs under its own activity options (long StartToClose for
	// the polling loop -- see pollBuildActivityOptions) in a cancellable
	// child context, so the signal path can stop it the moment the notify
	// arrives instead of letting a pointless poll keep running.
	pollCtx, cancelPoll := workflow.WithCancel(workflow.WithActivityOptions(ctx, pollBuildActivityOptions))
	pollFuture := workflow.ExecuteActivity(pollCtx, ActivityPollBuild, ref)
	// A release run can legitimately outlast one poll activity's retry
	// budget (a firmware sign job waiting on Environment approval for
	// days), so a poll that merely timed out is restarted rather than
	// treated as the build's outcome: the workflow imposes no wait limit.
	signalCh := workflow.GetSignalChannel(ctx, SignalBuildCompleted)
	progressCh := workflow.GetSignalChannel(ctx, SignalTargetProgress)
	logger := workflow.GetLogger(ctx)

	var status BuildStatus
	var statusErr error
	decided := false
	for !decided {
		sel := workflow.NewSelector(ctx)
		sel.AddFuture(pollFuture, func(f workflow.Future) {
			if gerr := f.Get(ctx, &status); gerr != nil {
				if temporal.IsTimeoutError(gerr) {
					logger.Info("poll build timed out; restarting poll", "release_run_id", releaseRunID)
					pollFuture = workflow.ExecuteActivity(pollCtx, ActivityPollBuild, ref)
					return
				}
				statusErr = gerr
			}
			decided = true
		})
		sel.AddReceive(signalCh, func(c workflow.ReceiveChannel, more bool) {
			var sig BuildCompletedSignal
			if !c.Receive(ctx, &sig) {
				return
			}
			if sig.GitHubRunID != "" && sig.GitHubRunID != ref.RunID {
				// Stale signal from a different run -- ignore it and keep
				// waiting (the loop re-selects; the channel may still hold
				// a matching signal behind this one).
				return
			}
			status = BuildStatus{Succeeded: sig.Succeeded, Detail: sig.Detail}
			decided = true
		})
		sel.AddReceive(progressCh, func(c workflow.ReceiveChannel, more bool) {
			var sig TargetProgressSignal
			if !c.Receive(ctx, &sig) {
				return
			}
			if sig.GitHubRunID != "" && sig.GitHubRunID != ref.RunID {
				// Stale signal from a different run -- same ignore-and-
				// keep-waiting rule as the build-completed signal above.
				return
			}
			target, found := findReleaseTarget(targets, sig.OwnerFullName, sig.Kind)
			if !found {
				logger.Warn("target progress: no matching target in batch; ignoring",
					"release_run_id", releaseRunID, "owner_full_name", sig.OwnerFullName, "kind", sig.Kind, "state", sig.State)
				return
			}
			if rerr := recordTargetState(ctx, releaseRunID, target, sig.State, buildID, sig.Detail); rerr != nil {
				logger.Warn("target progress: record target state failed; continuing build",
					"release_run_id", releaseRunID, "target", target.key(), "state", sig.State, "error", rerr)
			}
		})
		sel.Select(ctx)
	}
	// Stop the poll on the signal path (cancelling an already-completed
	// activity future is a no-op on the poll path, so this is unconditional
	// rather than tracked per branch).
	cancelPoll()
	return status, statusErr
}

// findReleaseTarget looks up the ReleaseTarget in targets matching
// ownerFullName+kind -- SignalTargetProgress identifies its target the same
// way RecordTargetState's own row lookup does (repository.ReleaseRunTarget's
// key).
func findReleaseTarget(targets []ReleaseTarget, ownerFullName string, kind repository.ArtifactKind) (ReleaseTarget, bool) {
	for _, t := range targets {
		if t.OwnerFullName == ownerFullName && t.Kind == kind {
			return t, true
		}
	}
	return ReleaseTarget{}, false
}

func finalizePublish(ctx workflow.Context, releaseRunID string, plan ResolvedPlan, ref BuildRef) (FinalizeResult, error) {
	var result FinalizeResult
	err := workflow.ExecuteActivity(ctx, ActivityFinalizePublish, releaseRunID, plan, ref).Get(ctx, &result)
	return result, err
}

func verifyPublished(ctx workflow.Context, releaseRunID string, expectedVersions map[string]string) (VerifyResult, error) {
	var result VerifyResult
	err := workflow.ExecuteActivity(ctx, ActivityVerifyPublished, releaseRunID, expectedVersions).Get(ctx, &result)
	return result, err
}

func verifyFirmwareRecorded(ctx workflow.Context, fw []PlanFirmware) (map[string]string, error) {
	var failed map[string]string
	err := workflow.ExecuteActivity(ctx, ActivityVerifyFirmware, fw).Get(ctx, &failed)
	return failed, err
}

func recordTargetState(ctx workflow.Context, releaseRunID string, target ReleaseTarget, state repository.ReleaseRunTargetState, buildID, errorDetail string) error {
	return workflow.ExecuteActivity(ctx, ActivityRecordTargetState, releaseRunID, target, state, buildID, errorDetail).Get(ctx, nil)
}
