package release

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
	appmetapb "github.com/whale-net/everything/tools/appmeta/proto"
	"google.golang.org/grpc"
)

// spyReleaseRunRepo wraps a repository.ReleaseRunRepository, recording every
// UpdateTargetState call (by target label, not raw row id) into *calls
// before delegating -- lets a test assert the exact interleaving
// FinalizePublish's per-target loops produce (FR2/FR3, issue #1701), not
// just the final settled state GetReleaseRun would show.
type spyReleaseRunRepo struct {
	repository.ReleaseRunRepository
	rowLabel map[string]string // ReleaseRunTargetID -> "<kind>:<owner>"
	calls    *[]string
}

func (s spyReleaseRunRepo) UpdateTargetState(ctx context.Context, releaseRunTargetID string, newState repository.ReleaseRunTargetState, buildID, errorDetail string) error {
	*s.calls = append(*s.calls, fmt.Sprintf("%s->%s", s.rowLabel[releaseRunTargetID], newState))
	return s.ReleaseRunRepository.UpdateTargetState(ctx, releaseRunTargetID, newState, buildID, errorDetail)
}

// GetReleaseRun is also spied on: RecordTargetState (record.go) calls it
// exactly once per top-level invocation (to resolve the row and check its
// current state), before ever reaching UpdateTargetState -- counting these
// calls is what distinguishes "two separate RecordTargetState calls per
// target" (FR2/FR3's actual requirement) from a single call whose internal
// walk happens to write the same two UpdateTargetState rows, which
// UpdateTargetState-only counting cannot tell apart.
func (s spyReleaseRunRepo) GetReleaseRun(ctx context.Context, releaseRunID string) (*repository.ReleaseRun, []repository.ReleaseRunTarget, error) {
	*s.calls = append(*s.calls, "GetReleaseRun")
	return s.ReleaseRunRepository.GetReleaseRun(ctx, releaseRunID)
}

// spyRegistry wraps a *fake.Registry, overriding only ReleaseRuns() to
// return a spyReleaseRunRepo -- every other repository (Apps, Builds, ...)
// is the plain fake, promoted unchanged via embedding.
type spyRegistry struct {
	*fake.Registry
	rowLabel map[string]string
	calls    *[]string
}

func (s spyRegistry) ReleaseRuns() repository.ReleaseRunRepository {
	return spyReleaseRunRepo{ReleaseRunRepository: s.Registry.ReleaseRuns(), rowLabel: s.rowLabel, calls: s.calls}
}

// runFinalizePublish executes a.FinalizePublish through a real Temporal
// activity environment rather than calling it directly with
// context.Background(): FinalizePublish calls activity.GetInfo(ctx) (for
// finalize-app/finalize-chart's --idempotency-key-prefix), which panics
// outside a real activity context -- mirrors plan_test.go's
// runResolvePlan, the SDK's own way to unit test an activity method that
// does this.
func runFinalizePublish(t *testing.T, a *Activities, plan ResolvedPlan, ref BuildRef) (FinalizeResult, error) {
	t.Helper()
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestActivityEnvironment()
	env.RegisterActivity(a.FinalizePublish)
	// releaseRunID (FR2/FR3, issue #1701): every test in this file already
	// stamps plan.ReleaseRunID, so reuse it rather than adding a fifth
	// parameter every call site here would need to pass.
	val, err := env.ExecuteActivity(a.FinalizePublish, plan.ReleaseRunID, plan, ref)
	if err != nil {
		return FinalizeResult{}, err
	}
	var result FinalizeResult
	require.NoError(t, val.Get(&result))
	return result, nil
}

// zipDir builds a zip archive (the format GitHub's artifact download
// endpoint returns) from a map of relative-path -> file content, mirroring
// what actions/upload-artifact -> actions/download-artifact round trip
// produces.
func zipDir(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		f, err := w.Create(name)
		require.NoError(t, err)
		_, err = f.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, w.Close())
	return buf.Bytes()
}

func TestUnzipTo_ExtractsNestedFiles(t *testing.T) {
	dest := t.TempDir()
	data := zipDir(t, map[string]string{
		"demo-widget.json":            `{"full_name":"demo-widget"}`,
		"helm-demo/Chart.yaml":        "name: demo\nversion: 0.0.0\n",
		"helm-demo/templates/dep.yml": "kind: Deployment\n",
	})

	require.NoError(t, unzipTo(data, dest))

	got, err := os.ReadFile(filepath.Join(dest, "demo-widget.json"))
	require.NoError(t, err)
	require.Equal(t, `{"full_name":"demo-widget"}`, string(got))

	got, err = os.ReadFile(filepath.Join(dest, "helm-demo", "Chart.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(got), "version: 0.0.0")
}

func TestUnzipTo_RejectsPathTraversal(t *testing.T) {
	dest := t.TempDir()
	data := zipDir(t, map[string]string{"../escape.txt": "nope"})
	err := unzipTo(data, dest)
	require.Error(t, err)
	require.Contains(t, err.Error(), "escapes destination directory")
}

func TestLoadAppManifests_ReadsEveryJSONFileKeyedByFullName(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-widget.json"), []byte(`{
		"domain": "demo", "app": "widget", "full_name": "demo-widget",
		"repository": "ghcr.io/whale-net/demo-widget", "digest": "sha256:aaa"
	}`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-gadget.json"), []byte(`{
		"domain": "demo", "app": "gadget", "full_name": "demo-gadget",
		"repository": "ghcr.io/whale-net/demo-gadget", "digest": "sha256:bbb"
	}`), 0644))
	// A non-.json file must be ignored, not fail the whole load.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("ignore me"), 0644))

	got, err := loadAppManifests(dir)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, "sha256:aaa", got["demo-widget"].Digest)
	require.Equal(t, "ghcr.io/whale-net/demo-gadget", got["demo-gadget"].Repository)
}

func TestLoadAppManifests_MissingDirIsNotAnError(t *testing.T) {
	got, err := loadAppManifests(filepath.Join(t.TempDir(), "does-not-exist"))
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestLoadChartManifest_ReadsManifestJSONKeyedByFullName(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.json"), []byte(`[
		{"chart_name": "helm-demo", "domain": "demo", "full_name": "demo-demo", "chart_dir": "helm-demo"}
	]`), 0644))

	got, err := loadChartManifest(dir)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, "helm-demo", got["demo-demo"].ChartName)
	require.Equal(t, "helm-demo", got["demo-demo"].ChartDir)
}

func TestLoadChartManifest_MissingDirIsNotAnError(t *testing.T) {
	got, err := loadChartManifest(filepath.Join(t.TempDir(), "does-not-exist"))
	require.NoError(t, err)
	require.Empty(t, got)
}

// fakeFinalizeAppScript is a minimal stand-in for release_helper_go
// finalize-app: it doesn't retag or publish anything, but it does write the
// --output-dir result file (echoing --version back as effective_version)
// FinalizePublish now requires reading back after every finalize-app call
// -- see finalize.go's readFinalizeResult. Good enough for tests that
// exercise FinalizePublish's own orchestration (workspace handling,
// artifact download/parsing), not finalize-app's own no-op-detection
// logic (covered by finalize_app_test.go/cmd_test instead).
func fakeFinalizeAppScript() []byte {
	return []byte(`#!/bin/sh
domain=""; app=""; version=""; outdir=""
while [ $# -gt 0 ]; do
  case "$1" in
    --domain) domain="$2"; shift 2;;
    --app) app="$2"; shift 2;;
    --version) version="$2"; shift 2;;
    --output-dir) outdir="$2"; shift 2;;
    *) shift;;
  esac
done
if [ -n "$outdir" ]; then
  mkdir -p "$outdir"
  printf '{"effective_version":"%s"}' "$version" > "$outdir/$domain-$app.json"
fi
exit 0
`)
}

// fakeFinalizeAppScriptCapturingArgs is fakeFinalizeAppScript's twin, but
// additionally dumps every arg it was invoked with to argsFile (one per
// line, mirroring plan_test.go's writeFakePlanBinary) -- for tests that
// need to assert on flags this activity passes through
// (--idempotency-key-prefix, --build-id) rather than just on the
// resulting FinalizeResult.
func fakeFinalizeAppScriptCapturingArgs(argsFile string) []byte {
	return []byte(fmt.Sprintf(`#!/bin/sh
for a in "$@"; do printf '%%s\n' "$a"; done > %q
domain=""; app=""; version=""; outdir=""
while [ $# -gt 0 ]; do
  case "$1" in
    --domain) domain="$2"; shift 2;;
    --app) app="$2"; shift 2;;
    --version) version="$2"; shift 2;;
    --output-dir) outdir="$2"; shift 2;;
    *) shift;;
  esac
done
if [ -n "$outdir" ]; then
  mkdir -p "$outdir"
  printf '{"effective_version":"%%s"}' "$version" > "$outdir/$domain-$app.json"
fi
exit 0
`, argsFile))
}

func TestPlanBuildID_ExtractsFieldOrEmpty(t *testing.T) {
	require.Equal(t, "", planBuildID(nil))
	require.Equal(t, "", planBuildID([]byte("not json")))
	require.Equal(t, "", planBuildID([]byte(`{"version":"v1.0.0"}`)))
	require.Equal(t, "build-123", planBuildID([]byte(`{"build_id":"build-123","version":"v1.0.0"}`)))
}

// TestActivities_FinalizePublish_WorkspaceRootUnset_Succeeds proves
// FinalizePublish does not require a.WorkspaceRoot at all -- neither
// finalize-app nor finalize-chart needs a real git checkout any more (see
// finalize.go's package doc comment), so an unset a.WorkspaceRoot must not
// hard-fail or attempt any clone. The fake release_helper_go binary is a
// no-op (exit 0): this test is about FinalizePublish's own orchestration,
// not finalize-app/finalize-chart's logic.
func TestActivities_FinalizePublish_WorkspaceRootUnset_Succeeds(t *testing.T) {
	appManifest := `{"domain":"demo","app":"widget","full_name":"demo-widget","repository":"ghcr.io/whale-net/demo-widget","digest":"sha256:aaa"}`
	buildManifestZip := zipDir(t, map[string]string{"demo-widget.json": appManifest})

	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"artifacts":[{"id":7,"name":"build-manifest","expired":false}]}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/7/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(buildManifestZip)
	})

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "fake-release-helper-go")
	require.NoError(t, os.WriteFile(bin, fakeFinalizeAppScript(), 0o755))

	a := &Activities{
		Registry:       newTestRegistry(t),
		GitHub:         newTestDispatcher(t, mux),
		PlanBinaryPath: bin,
		GHCRToken:      "test-ghcr-token",
	}

	plan := ResolvedPlan{
		ReleaseRunID: "release-run-1",
		Versions:     map[string]string{"image:demo-widget": "v1.2.3"},
	}
	ref := BuildRef{ReleaseRunID: "release-run-1", RunID: "42"}

	result, err := runFinalizePublish(t, a, plan, ref)
	require.NoError(t, err, "WorkspaceRoot unset must not hard-fail -- FinalizePublish needs no git checkout at all")
	require.True(t, result.Succeeded, "detail: %s", result.Detail)
}

// TestActivities_FinalizePublish_PassesIdempotencyKeyPrefixToFinalizeApp is
// the direct regression test for a latent bug found while auditing #1069/
// #1090's own bug class: finalize-app/finalize-chart never received
// --idempotency-key-prefix from this activity. Without it,
// tools/release_helper_go/cmd/releaser.go's ExecuteRelease falls back to
// GITHUB_RUN_ID/GITHUB_RUN_ATTEMPT env reads -- absent in this activity's
// subprocess environment, same gap as #1069/#1090 -- landing on the
// literal placeholder "local-1" every single time. Unlike #1090 (a
// silently skipped read), that's a write-path risk: since the prefix
// never varies, every app/chart finalized through this path would
// collide on the exact same BeginPublish/RecordArtifact idempotency key,
// and the registry's idempotent-replay contract means the second-ever
// such call would replay the FIRST one's cached response instead of
// recording the real new version. Confirmed empty in prod
// (data.idempotency_key has zero rows matching "local-1-%") only because
// no real image/chart release has yet reached this path successfully via
// the Temporal worker -- this fixes it before it does.
func TestActivities_FinalizePublish_PassesIdempotencyKeyPrefixToFinalizeApp(t *testing.T) {
	appManifest := `{"domain":"demo","app":"widget","full_name":"demo-widget","repository":"ghcr.io/whale-net/demo-widget","digest":"sha256:aaa"}`
	buildManifestZip := zipDir(t, map[string]string{"demo-widget.json": appManifest})

	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"artifacts":[{"id":7,"name":"build-manifest","expired":false}]}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/7/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(buildManifestZip)
	})

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "fake-release-helper-go")
	argsFile := filepath.Join(binDir, "args.txt")
	require.NoError(t, os.WriteFile(bin, fakeFinalizeAppScriptCapturingArgs(argsFile), 0o755))

	a := &Activities{
		Registry:       newTestRegistry(t),
		GitHub:         newTestDispatcher(t, mux),
		PlanBinaryPath: bin,
		GHCRToken:      "test-ghcr-token",
	}

	plan := ResolvedPlan{
		ReleaseRunID: "release-run-1",
		Versions:     map[string]string{"image:demo-widget": "v1.2.3"},
		// RawJSON deliberately empty, matching real prod (#1090) -- proves
		// the idempotency-key-prefix comes from the Temporal activity's own
		// RunID, not from anything plan-derived.
	}
	ref := BuildRef{ReleaseRunID: "release-run-1", RunID: "42"}

	result, err := runFinalizePublish(t, a, plan, ref)
	require.NoError(t, err)
	require.True(t, result.Succeeded, "detail: %s", result.Detail)

	argsBytes, err := os.ReadFile(argsFile)
	require.NoError(t, err)
	joined := strings.Join(strings.Split(strings.TrimRight(string(argsBytes), "\n"), "\n"), " ")
	require.Contains(t, joined, "--idempotency-key-prefix default-test-run-id",
		"must key on the Temporal WorkflowExecution run id (unique per execution), the same fix #1084 already applied to ResolvePlan")
	require.NotContains(t, joined, "local-1",
		"must never fall through to release_helper_go's own GITHUB_RUN_ID-absent placeholder -- every app/chart finalized this way would collide on the same idempotency key")
}

// TestActivities_FinalizePublish_NoGHCRToken_FailsBatch is the regression
// test for issue #996: a GitHub App installation token cannot write to
// organization-owned GHCR packages outside a GitHub Actions run, so
// FinalizePublish no longer mints one via a.GitHub.token(ctx) for the
// finalize-app retag -- it requires the static a.GHCRToken (RELEASE_GHCR_TOKEN)
// instead. An unset a.GHCRToken must fail fast with a clear error, for any
// batch with app targets, rather than attempting (and failing at the
// registry with a confusing DENIED) an App-minted token.
func TestActivities_FinalizePublish_NoGHCRToken_FailsBatch(t *testing.T) {
	appManifest := `{"domain":"demo","app":"widget","full_name":"demo-widget","repository":"ghcr.io/whale-net/demo-widget","digest":"sha256:aaa"}`
	buildManifestZip := zipDir(t, map[string]string{"demo-widget.json": appManifest})

	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"artifacts":[{"id":7,"name":"build-manifest","expired":false}]}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/7/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(buildManifestZip)
	})

	a := &Activities{
		Registry: newTestRegistry(t),
		GitHub:   newTestDispatcher(t, mux),
	}

	plan := ResolvedPlan{
		ReleaseRunID: "release-run-1",
		Versions:     map[string]string{"image:demo-widget": "v1.2.3"},
	}
	ref := BuildRef{ReleaseRunID: "release-run-1", RunID: "42"}

	_, err := runFinalizePublish(t, a, plan, ref)
	require.ErrorContains(t, err, "GHCR token not configured")
}

// TestActivities_FinalizePublish_AllCLITargets_NoBuildManifestOrGHCR_Succeeds
// is the direct regression test for a real prod failure: the "tools"
// domain's own release (targets tools-app-registry/tools-release_helper_go,
// both app_type "cli") failed with `finalize publish: run 32654699873
// produced no "build-manifest" artifact for 2 app target(s)` even though the
// GHA run (release-v2.yml) succeeded end-to-end -- its build-app step
// deliberately writes no build-manifest entry for a "cli" app (see the isCLI
// skip in the per-app loop below), so a CLI-only batch's CI run legitimately
// never produces a build-manifest artifact at all (if-no-files-found:
// ignore matches zero .json files). FinalizePublish must not demand a
// build-manifest artifact, or a GHCR token, when every app target in the
// batch is CLI-only -- neither is ever touched for such a batch.
func TestActivities_FinalizePublish_AllCLITargets_NoBuildManifestOrGHCR_Succeeds(t *testing.T) {
	cliBinariesZip := zipDir(t, map[string]string{
		"tools/release_helper_go/release_helper_go-linux-amd64": "linux-amd64-binary",
		"tools/release_helper_go/checksums.txt":                 "deadbeef  release_helper_go-linux-amd64\n",
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		// No "build-manifest" artifact at all -- matches the real prod run
		// exactly: only "cli-binaries" was ever uploaded for an all-CLI
		// batch.
		_, _ = w.Write([]byte(`{"artifacts":[{"id":9,"name":"cli-binaries","expired":false}]}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/9/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(cliBinariesZip)
	})

	repo := newTestRegistry(t)
	_, err := repo.Reconcile(context.Background(), []*appmetapb.AppManifest{
		{Domain: "tools", Name: "release_helper_go", AppType: "cli"},
	}, nil, repository.ReconcileSource{DiscoveredAt: 1}, false)
	require.NoError(t, err)
	app, err := repo.Apps().GetAppByFullName(context.Background(), "tools-release_helper_go")
	require.NoError(t, err)
	repo.SeedArtifact(repository.Artifact{
		AppID:   app.AppID,
		Kind:    repository.ArtifactKindBinary,
		Version: "v1.2.3",
		State:   repository.ArtifactStateAllocated,
	})

	broker := newFakeBroker(t)
	a := &Activities{
		Registry: repo,
		GitHub:   newTestDispatcher(t, mux),
		Broker:   broker,
		// a.GHCRToken deliberately left unset -- an all-CLI batch must not
		// require it (the second half of this regression).
	}

	plan := ResolvedPlan{
		ReleaseRunID: "release-run-1",
		Versions:     map[string]string{"image:tools-release_helper_go": "v1.2.3"},
		Binaries: []PlanBinary{{Domain: "tools", App: "release_helper_go", Platforms: []PlanBinaryPlatform{
			{Name: "linux_amd64", OS: "linux", Arch: "amd64"},
		}}},
		// RawJSON deliberately empty/no build_id -- proves buildID
		// synthesis (this file's FinalizePublish, right after loading
		// chartManifests) still lets artifact recording succeed even when
		// the plan carries no App Registry build_id, matching the exact
		// real prod shape this test's own doc comment describes.
	}
	ref := BuildRef{ReleaseRunID: "release-run-1", RunID: "42"}

	result, err := runFinalizePublish(t, a, plan, ref)
	require.NoError(t, err, "an all-CLI batch must not require a build-manifest artifact or a GHCR token")
	require.True(t, result.Succeeded, "detail: %s", result.Detail)
	require.Len(t, broker.blobs, 2)

	artifact, err := repo.Artifacts().GetArtifact(context.Background(), repository.ArtifactLookup{
		OwnerFullName:   "tools-release_helper_go",
		Kind:            repository.ArtifactKindBinary,
		LatestPublished: true,
	})
	require.NoError(t, err, "buildID synthesis must let the artifact actually reach state \"published\", not just upload to S3")
	require.Equal(t, repository.ArtifactStatePublished, artifact.State)

	// Regression for the FK-violation recurrence (#1090 followed by this
	// fix): the synthesized buildID must name a REAL `build` row, not an
	// unresolvable random UUID -- migration 001's `artifact.build_id
	// REFERENCES build (build_id)` was never dropped (migration 007 only
	// relaxed NOT NULL for the "allocated" state), so a made-up id makes
	// BeginPublish's UPDATE/RecordArtifact's INSERT fail with
	// artifact_build_id_fkey against real Postgres -- a failure this
	// package's fake.Registry doesn't model, which is exactly how #1090's
	// UUID-only synthesis shipped without this test catching it. Asserting
	// the build row actually exists, and is keyed off ref.RunID rather
	// than an arbitrary UUID, is the fake-registry-reachable proxy for
	// that FK invariant.
	build, err := repo.Builds().GetBuild(context.Background(), artifact.BuildID)
	require.NoError(t, err, "artifact.BuildID must resolve to a real build row")
	require.Equal(t, "42", build.WorkflowRunID, "the synthesized build should be keyed off the GitHub Actions run FinalizePublish already knows about (ref.RunID), not an unrelated random UUID")
}

// TestActivities_FinalizePublish_NoOpApp_ChartPinsEffectiveVersion is the
// regression test for the bug found alongside release.yml's
// release-helm-charts (PR #961): a member app whose finalize-app call is a
// no-op rebuild (identical digest to an already-published version) reuses
// that older version instead of publishing under plan.Versions' plan-time
// version -- see finalizeCLIResult's doc comment. finalize-chart's
// --app-versions must reflect that actual effective version, not the
// unpublished plan-time one, or chart composition fails the same
// "chart pins N unpublished app(s)" hermeticity check
// https://github.com/whale-net/everything/actions/runs/32581668230/job/97053015545
// hit in release.yml.
func TestActivities_FinalizePublish_NoOpApp_ChartPinsEffectiveVersion(t *testing.T) {
	appManifest := `{"domain":"demo","app":"widget","full_name":"demo-widget","repository":"ghcr.io/whale-net/demo-widget","digest":"sha256:aaa"}`
	buildManifestZip := zipDir(t, map[string]string{"demo-widget.json": appManifest})
	chartManifestJSON := `[{"chart_name":"helm-demo","domain":"demo","full_name":"demo-demo","chart_dir":"helm-demo"}]`
	chartSourcesZip := zipDir(t, map[string]string{"manifest.json": chartManifestJSON})

	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"artifacts":[{"id":7,"name":"build-manifest","expired":false},{"id":8,"name":"chart-sources","expired":false}]}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/7/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(buildManifestZip)
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/8/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(chartSourcesZip)
	})

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "fake-release-helper-go")
	appArgsFile := filepath.Join(binDir, "app-args.txt")
	chartArgsFile := filepath.Join(binDir, "chart-args.txt")
	// finalize-app always reports effective_version "v1.0.0" -- simulating
	// a no-op rebuild reusing an older published version regardless of the
	// plan-time --version ("v1.2.3") this test's plan requests. finalize-app
	// and finalize-chart each record their full argument list (appArgsFile/
	// chartArgsFile) so this test can also assert neither is invoked with
	// --create-git-tag -- see the regression assertions below, guarding
	// against that flag (and the ephemeral-clone plumbing it required in
	// finalize.go) being reintroduced (issue #982, FR17-FR19 of #979).
	script := fmt.Sprintf(`#!/bin/sh
cmd="$1"; shift
if [ "$cmd" = "finalize-app" ]; then
  for a in "$@"; do printf '%%s\n' "$a"; done > %q
  domain=""; app=""; outdir=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --domain) domain="$2"; shift 2;;
      --app) app="$2"; shift 2;;
      --output-dir) outdir="$2"; shift 2;;
      *) shift;;
    esac
  done
  mkdir -p "$outdir"
  printf '{"effective_version":"v1.0.0"}' > "$outdir/$domain-$app.json"
  exit 0
elif [ "$cmd" = "finalize-chart" ]; then
  for a in "$@"; do printf '%%s\n' "$a"; done > %q
  domain=""; chart=""; version=""; outdir=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --domain) domain="$2"; shift 2;;
      --chart) chart="$2"; shift 2;;
      --version) version="$2"; shift 2;;
      --output-dir) outdir="$2"; shift 2;;
      *) shift;;
    esac
  done
  if [ -n "$outdir" ]; then
    mkdir -p "$outdir"
    printf '{"effective_version":"%%s"}' "$version" > "$outdir/$domain-$chart.json"
  fi
  exit 0
fi
exit 0
`, appArgsFile, chartArgsFile)
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o755))

	a := &Activities{
		Registry:       newTestRegistry(t),
		GitHub:         newTestDispatcher(t, mux),
		PlanBinaryPath: bin,
		GHCRToken:      "test-ghcr-token",
	}

	plan := ResolvedPlan{
		ReleaseRunID: "release-run-1",
		Versions: map[string]string{
			"image:demo-widget": "v1.2.3",
			"chart:demo-demo":   "v2.0.0",
		},
	}
	ref := BuildRef{ReleaseRunID: "release-run-1", RunID: "42"}

	result, err := runFinalizePublish(t, a, plan, ref)
	require.NoError(t, err)
	require.True(t, result.Succeeded, "detail: %s", result.Detail)

	appData, err := os.ReadFile(appArgsFile)
	require.NoError(t, err)
	require.NotContains(t, string(appData), "--create-git-tag", "finalize-app must not be invoked with --create-git-tag -- FinalizePublish's version-of-record lives in App Registry, not a git tag (issue #982)")

	data, err := os.ReadFile(chartArgsFile)
	require.NoError(t, err)
	joined := string(data)
	require.Contains(t, joined, `"demo-widget":"v1.0.0"`, "chart's --app-versions must pin the app's actual effective (published) version")
	require.NotContains(t, joined, `"demo-widget":"v1.2.3"`, "chart's --app-versions must not pin the unpublished plan-time version")
	require.NotContains(t, joined, "--create-git-tag", "finalize-chart must not be invoked with --create-git-tag -- FinalizePublish's version-of-record lives in App Registry, not a git tag (issue #982)")

	// FinalizeResult.Targets must reflect the app's actual reused
	// EffectiveVersion ("v1.0.0"), not the unpublished plan-time version
	// ("v1.2.3") -- this is what lets VerifyPublished (record.go) compare
	// correctly instead of misreporting a legitimate no-op rebuild as a
	// failure (issue #973's PR #976 first-pass gap).
	require.Equal(t, FinalizeTargetOutcome{EffectiveVersion: "v1.0.0"}, result.Targets["image:demo-widget"])
	require.Equal(t, FinalizeTargetOutcome{EffectiveVersion: "v2.0.0"}, result.Targets["chart:demo-demo"])
}

// TestActivities_FinalizePublish_MissingFinalizeAppResult_NoTargetEntry is
// this PR's Finding 1 regression test: a target whose finalize-app
// subprocess exited 0 (the actual retag/publish/RecordArtifact work
// succeeded) but never wrote a readable --output-dir result file (e.g. a
// disk-full/permission error writing the bookkeeping sidecar, or an older
// release_helper_go binary that doesn't support --output-dir yet) must NOT
// be reported as a per-target failure here. A bookkeeping-only write
// failure has no bearing on whether the actual publish succeeded, and must
// not have the power to falsely fail a release that actually succeeded --
// this target is left with no entry in FinalizeResult.Targets at all, so
// workflow.go's ReleaseWorkflow falls through to VerifyPublished's real
// presence/version check (record.go's defensive fallback) to decide its
// fate from actual App Registry state, instead of a guess made here. (Prior
// to this fix, this exact scenario populated Failed: true here, which
// bypassed VerifyPublished entirely and always failed the release --
// wrongly, since the publish had already succeeded.)
func TestActivities_FinalizePublish_MissingFinalizeAppResult_NoTargetEntry(t *testing.T) {
	appManifest := `{"domain":"demo","app":"widget","full_name":"demo-widget","repository":"ghcr.io/whale-net/demo-widget","digest":"sha256:aaa"}`
	buildManifestZip := zipDir(t, map[string]string{"demo-widget.json": appManifest})

	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"artifacts":[{"id":7,"name":"build-manifest","expired":false}]}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/7/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(buildManifestZip)
	})

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "fake-release-helper-go")
	// finalize-app exits 0 (publish succeeded) but never writes an
	// --output-dir result file -- simulating the bookkeeping-sidecar
	// write failure this test guards against (or an older CLI binary that
	// predates --output-dir support).
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nexit 0\n"), 0o755))

	a := &Activities{
		Registry:       newTestRegistry(t),
		GitHub:         newTestDispatcher(t, mux),
		PlanBinaryPath: bin,
		GHCRToken:      "test-ghcr-token",
	}

	plan := ResolvedPlan{
		ReleaseRunID: "release-run-1",
		Versions:     map[string]string{"image:demo-widget": "v1.2.3"},
	}
	ref := BuildRef{ReleaseRunID: "release-run-1", RunID: "42"}

	result, err := runFinalizePublish(t, a, plan, ref)
	require.NoError(t, err)
	require.True(t, result.Succeeded, "a missing bookkeeping result file must not be reported as a finalize failure, detail: %s", result.Detail)
	require.Empty(t, result.Detail)

	_, ok := result.Targets["image:demo-widget"]
	require.False(t, ok, "FinalizeResult.Targets must have NO entry for demo-widget -- VerifyPublished's real check must decide its fate, not a guess made here")
}

// TestActivities_FinalizePublish_MissingFinalizeAppResult_ChartStillGetsAppVersionsEntry
// is this PR's Finding 1 regression test: the same bookkeeping-write-
// failure scenario as
// TestActivities_FinalizePublish_MissingFinalizeAppResult_NoTargetEntry
// above, but with the affected app composed into a chart in the same
// batch. Before this fix, `continue` ran before appVersions[fullName] was
// ever set, so the app was silently missing from the JSON marshaled into
// finalize-chart's --app-versions -- not merely absent from
// FinalizeResult.Targets (correct), but also invisible to
// finalize_chart.go's hermeticity-pin check (which only iterates keys
// present in AppVersions) and build_helm.go's packageChartWithVersion
// (which only rewrites values.yaml imageTag entries for keys present in
// the map). The chart would then ship whatever imageTag was baked in at
// build time, with the release recorded fully Succeeded and no signal of
// the stale pin. The fix falls back to the plan-time requested version for
// appVersions in this case -- safe because ExecuteRelease's Build step
// (the real crane.Tag registry write) already ran unconditionally before
// any no-op-rebuild bookkeeping decision, so that version tag already
// points at the right digest regardless (see finalize.go's apps loop for
// the full reasoning).
func TestActivities_FinalizePublish_MissingFinalizeAppResult_ChartStillGetsAppVersionsEntry(t *testing.T) {
	appManifest := `{"domain":"demo","app":"widget","full_name":"demo-widget","repository":"ghcr.io/whale-net/demo-widget","digest":"sha256:aaa"}`
	buildManifestZip := zipDir(t, map[string]string{"demo-widget.json": appManifest})
	chartManifestJSON := `[{"chart_name":"helm-demo","domain":"demo","full_name":"demo-demo","chart_dir":"helm-demo"}]`
	chartSourcesZip := zipDir(t, map[string]string{"manifest.json": chartManifestJSON})

	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"artifacts":[{"id":7,"name":"build-manifest","expired":false},{"id":8,"name":"chart-sources","expired":false}]}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/7/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(buildManifestZip)
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/8/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(chartSourcesZip)
	})

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "fake-release-helper-go")
	chartArgsFile := filepath.Join(binDir, "chart-args.txt")
	// finalize-app exits 0 (publish succeeded) but never writes an
	// --output-dir result file -- the same bookkeeping-write failure as
	// TestActivities_FinalizePublish_MissingFinalizeAppResult_NoTargetEntry
	// above. finalize-chart records its full argument list (including
	// --app-versions) to chartArgsFile so the test can inspect it.
	script := fmt.Sprintf(`#!/bin/sh
cmd="$1"; shift
if [ "$cmd" = "finalize-app" ]; then
  exit 0
elif [ "$cmd" = "finalize-chart" ]; then
  for a in "$@"; do printf '%%s\n' "$a"; done > %q
  domain=""; chart=""; version=""; outdir=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --domain) domain="$2"; shift 2;;
      --chart) chart="$2"; shift 2;;
      --version) version="$2"; shift 2;;
      --output-dir) outdir="$2"; shift 2;;
      *) shift;;
    esac
  done
  if [ -n "$outdir" ]; then
    mkdir -p "$outdir"
    printf '{"effective_version":"%%s"}' "$version" > "$outdir/$domain-$chart.json"
  fi
  exit 0
fi
exit 0
`, chartArgsFile)
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o755))

	a := &Activities{
		Registry:       newTestRegistry(t),
		GitHub:         newTestDispatcher(t, mux),
		PlanBinaryPath: bin,
		GHCRToken:      "test-ghcr-token",
	}

	plan := ResolvedPlan{
		ReleaseRunID: "release-run-1",
		Versions: map[string]string{
			"image:demo-widget": "v1.2.3",
			"chart:demo-demo":   "v2.0.0",
		},
	}
	ref := BuildRef{ReleaseRunID: "release-run-1", RunID: "42"}

	result, err := runFinalizePublish(t, a, plan, ref)
	require.NoError(t, err)
	require.True(t, result.Succeeded, "a missing bookkeeping result file must not be reported as a finalize failure, detail: %s", result.Detail)

	_, ok := result.Targets["image:demo-widget"]
	require.False(t, ok, "the app must still have NO entry in FinalizeResult.Targets -- VerifyPublished's real check decides its fate, not this function")

	data, err := os.ReadFile(chartArgsFile)
	require.NoError(t, err)
	joined := string(data)
	require.Contains(t, joined, `"demo-widget":"v1.2.3"`, "the composed chart's --app-versions must still pin the app to its plan-time requested version, not silently drop the key (this PR's Finding 1)")
}

// TestActivities_FinalizePublish_FinalizeAppCLIFailure_FailsThatTarget
// proves a target whose finalize-app subprocess itself exits non-zero
// (e.g. GHCR retag DENIED -- issue #973's original report) is reported as
// a per-target failure in FinalizeResult.Targets -- the signal
// workflow.go's ReleaseWorkflow now routes straight to that target's
// Failed state, without depending on VerifyPublished's indirect presence
// check at all.
func TestActivities_FinalizePublish_FinalizeAppCLIFailure_FailsThatTarget(t *testing.T) {
	appManifest := `{"domain":"demo","app":"widget","full_name":"demo-widget","repository":"ghcr.io/whale-net/demo-widget","digest":"sha256:aaa"}`
	buildManifestZip := zipDir(t, map[string]string{"demo-widget.json": appManifest})

	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"artifacts":[{"id":7,"name":"build-manifest","expired":false}]}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/7/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(buildManifestZip)
	})

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "fake-release-helper-go")
	// Simulates a GHCR retag DENIED: finalize-app always exits non-zero.
	require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\necho 'DENIED: permission_denied' >&2\nexit 1\n"), 0o755))

	a := &Activities{
		Registry:       newTestRegistry(t),
		GitHub:         newTestDispatcher(t, mux),
		PlanBinaryPath: bin,
		GHCRToken:      "test-ghcr-token",
	}

	plan := ResolvedPlan{
		ReleaseRunID: "release-run-1",
		Versions:     map[string]string{"image:demo-widget": "v1.2.3"},
	}
	ref := BuildRef{ReleaseRunID: "release-run-1", RunID: "42"}

	result, err := runFinalizePublish(t, a, plan, ref)
	require.NoError(t, err)
	require.False(t, result.Succeeded)

	outcome, ok := result.Targets["image:demo-widget"]
	require.True(t, ok)
	require.True(t, outcome.Failed)
	require.Contains(t, outcome.Detail, "finalize-app")
	require.Contains(t, outcome.Detail, "DENIED")
}

// TestActivities_FinalizePublish_FinalizeChartCLIFailure_FailsThatTarget is
// the chart-side equivalent of the app CLI-failure test above: a chart
// target whose finalize-chart subprocess exits non-zero must be reported
// Failed in FinalizeResult.Targets.
func TestActivities_FinalizePublish_FinalizeChartCLIFailure_FailsThatTarget(t *testing.T) {
	chartManifestJSON := `[{"chart_name":"helm-demo","domain":"demo","full_name":"demo-demo","chart_dir":"helm-demo"}]`
	chartSourcesZip := zipDir(t, map[string]string{"manifest.json": chartManifestJSON})

	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"artifacts":[{"id":8,"name":"chart-sources","expired":false}]}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/8/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(chartSourcesZip)
	})

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "fake-release-helper-go")
	script := `#!/bin/sh
cmd="$1"; shift
if [ "$cmd" = "finalize-chart" ]; then
  echo "chart upload failed" >&2
  exit 1
fi
exit 0
`
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o755))

	a := &Activities{
		Registry:       newTestRegistry(t),
		GitHub:         newTestDispatcher(t, mux),
		PlanBinaryPath: bin,
		GHCRToken:      "test-ghcr-token",
	}

	plan := ResolvedPlan{
		ReleaseRunID: "release-run-1",
		Versions:     map[string]string{"chart:demo-demo": "v2.0.0"},
	}
	ref := BuildRef{ReleaseRunID: "release-run-1", RunID: "42"}

	result, err := runFinalizePublish(t, a, plan, ref)
	require.NoError(t, err)
	require.False(t, result.Succeeded)

	outcome, ok := result.Targets["chart:demo-demo"]
	require.True(t, ok)
	require.True(t, outcome.Failed)
	require.Contains(t, outcome.Detail, "finalize-chart")
	require.Contains(t, outcome.Detail, "chart upload failed")
}

// TestActivities_FinalizePublish_NoOpChart_ReportsEffectiveVersion is the
// chart-side inverse regression test to
// TestActivities_FinalizePublish_NoOpApp_ChartPinsEffectiveVersion: a chart
// target itself (not just a member app) can hit ExecuteRelease's no-op-
// rebuild path and get reused an older EffectiveVersion than the plan-time
// --version requested. FinalizeResult.Targets must report that actual
// EffectiveVersion, still as a success (not Failed) -- this is exactly the
// case PR #976's resolved-plan-JSON comparison would have misreported as a
// version mismatch / failure (issue #973's proper-fix requirement).
func TestActivities_FinalizePublish_NoOpChart_ReportsEffectiveVersion(t *testing.T) {
	chartManifestJSON := `[{"chart_name":"helm-demo","domain":"demo","full_name":"demo-demo","chart_dir":"helm-demo"}]`
	chartSourcesZip := zipDir(t, map[string]string{"manifest.json": chartManifestJSON})

	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"artifacts":[{"id":8,"name":"chart-sources","expired":false}]}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/8/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(chartSourcesZip)
	})

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "fake-release-helper-go")
	// finalize-chart always reports effective_version "v1.9.0" -- simulating
	// a no-op rebuild reusing an older published chart version regardless of
	// the plan-time --version ("v2.0.0") this test's plan requests.
	script := `#!/bin/sh
cmd="$1"; shift
if [ "$cmd" = "finalize-chart" ]; then
  domain=""; chart=""; outdir=""
  while [ $# -gt 0 ]; do
    case "$1" in
      --domain) domain="$2"; shift 2;;
      --chart) chart="$2"; shift 2;;
      --output-dir) outdir="$2"; shift 2;;
      *) shift;;
    esac
  done
  mkdir -p "$outdir"
  printf '{"effective_version":"v1.9.0"}' > "$outdir/$domain-$chart.json"
  exit 0
fi
exit 0
`
	require.NoError(t, os.WriteFile(bin, []byte(script), 0o755))

	a := &Activities{
		Registry:       newTestRegistry(t),
		GitHub:         newTestDispatcher(t, mux),
		PlanBinaryPath: bin,
		GHCRToken:      "test-ghcr-token",
	}

	plan := ResolvedPlan{
		ReleaseRunID: "release-run-1",
		Versions:     map[string]string{"chart:demo-demo": "v2.0.0"},
	}
	ref := BuildRef{ReleaseRunID: "release-run-1", RunID: "42"}

	result, err := runFinalizePublish(t, a, plan, ref)
	require.NoError(t, err, "detail: %s", result.Detail)
	require.True(t, result.Succeeded, "a no-op rebuild reusing an older chart version is a legitimate success, detail: %s", result.Detail)

	require.Equal(t, FinalizeTargetOutcome{EffectiveVersion: "v1.9.0"}, result.Targets["chart:demo-demo"])
}

// fakeBroker is the BlobBroker test seam. PUTs land on its httptest server;
// commit moves pending bytes into blobs after verifying their digest.
type fakeBroker struct {
	t        *testing.T
	srv      *httptest.Server
	mu       sync.Mutex
	blobs    map[string][]byte // committed, by digest
	pending  map[string][]byte // PUT, by digest
	puts     int
	requests int
	refs     map[string]map[string]string // artifact id -> role -> digest
	down     error                        // fails every RPC
	mismatch bool                         // commit reports DIGEST_MISMATCH
}

func newFakeBroker(t *testing.T) *fakeBroker {
	b := &fakeBroker{t: t, blobs: map[string][]byte{}, pending: map[string][]byte{}, refs: map[string]map[string]string{}}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		b.mu.Lock()
		b.puts++
		b.pending["sha256:"+strings.TrimPrefix(r.URL.Path, "/")] = data
		b.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func (b *fakeBroker) RequestBlobUpload(_ context.Context, in *pb.RequestBlobUploadRequest, _ ...grpc.CallOption) (*pb.RequestBlobUploadResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.requests++
	if b.down != nil {
		return nil, b.down
	}
	if _, ok := b.blobs[in.Digest]; ok {
		return &pb.RequestBlobUploadResponse{Exists: true}, nil
	}
	return &pb.RequestBlobUploadResponse{UploadUrl: b.srv.URL + "/" + strings.TrimPrefix(in.Digest, "sha256:")}, nil
}

func (b *fakeBroker) CommitBlobUpload(_ context.Context, in *pb.CommitBlobUploadRequest, _ ...grpc.CallOption) (*pb.CommitBlobUploadResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.down != nil {
		return nil, b.down
	}
	data := b.pending[in.Digest]
	sum := sha256.Sum256(data)
	if b.mismatch || "sha256:"+hex.EncodeToString(sum[:]) != in.Digest {
		return nil, errors.New("DIGEST_MISMATCH")
	}
	b.blobs[in.Digest] = data
	return &pb.CommitBlobUploadResponse{}, nil
}

func (b *fakeBroker) SetArtifactVersionBlobs(_ context.Context, in *pb.SetArtifactVersionBlobsRequest, _ ...grpc.CallOption) (*pb.SetArtifactVersionBlobsResponse, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.down != nil {
		return nil, b.down
	}
	if b.refs[in.ArtifactId] == nil {
		b.refs[in.ArtifactId] = map[string]string{}
	}
	for _, r := range in.Refs {
		b.refs[in.ArtifactId][r.Role] = r.Digest
	}
	return &pb.SetArtifactVersionBlobsResponse{}, nil
}

func digestOf(data string) string {
	sum := sha256.Sum256([]byte(data))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// testPlatforms is the platform set the binary tests build for.
var testPlatforms = []PlanBinaryPlatform{
	{Name: "linux_amd64", OS: "linux", Arch: "amd64"},
	{Name: "darwin_arm64", OS: "darwin", Arch: "arm64"},
}

// writeBinaryFiles creates binariesDir/<domain>/<app>/ with a fake packaged
// set: one binary per testPlatforms entry (content tagged with the domain),
// checksums.txt, and a SHA256SUMS file that must never be published.
func writeBinaryFiles(t *testing.T, binariesDir, domain, app string) {
	t.Helper()
	dir := filepath.Join(binariesDir, domain, app)
	require.NoError(t, os.MkdirAll(dir, 0o755))
	for _, pl := range testPlatforms {
		name := app + "-" + pl.OS + "-" + pl.Arch
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(domain+":"+name), 0o644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "checksums.txt"), []byte("deadbeef  "+app+"\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "SHA256SUMS"), []byte("not-published"), 0o644))
}

func binaryPlan(version string, bins ...[2]string) ResolvedPlan {
	plan := ResolvedPlan{Versions: map[string]string{}}
	for _, b := range bins {
		plan.Binaries = append(plan.Binaries, PlanBinary{Domain: b[0], App: b[1], Platforms: testPlatforms})
		plan.Versions["image:"+b[0]+"-"+b[1]] = version
	}
	return plan
}

func TestPublishPlanBinaries_UploadsContentAddressedBlobs(t *testing.T) {
	dir := t.TempDir()
	writeBinaryFiles(t, dir, "tools", "release_helper_go")
	broker := newFakeBroker(t)
	a := &Activities{Broker: broker}
	finalizeTargets := map[string]FinalizeTargetOutcome{}

	failures := a.publishPlanBinaries(context.Background(), "run-1", []string{"tools-release_helper_go"}, binaryPlan("v1.2.3", [2]string{"tools", "release_helper_go"}), finalizeTargets, dir, true, "")

	require.Empty(t, failures)
	require.Equal(t, FinalizeTargetOutcome{EffectiveVersion: "v1.2.3"}, finalizeTargets["image:tools-release_helper_go"])
	require.Len(t, broker.blobs, 3)
	require.Equal(t, []byte("tools:release_helper_go-linux-amd64"), broker.blobs[digestOf("tools:release_helper_go-linux-amd64")])
	require.Contains(t, broker.blobs, digestOf("tools:release_helper_go-darwin-arm64"))
	require.Contains(t, broker.blobs, digestOf("deadbeef  release_helper_go\n"))
	require.NotContains(t, broker.blobs, digestOf("not-published"))
}

// Identical content already stored is not PUT again, and a rerun converges.
func TestPublishPlanBinaries_DedupAndRerun_NoSecondPut(t *testing.T) {
	dir := t.TempDir()
	writeBinaryFiles(t, dir, "tools", "cli")
	broker := newFakeBroker(t)
	a := &Activities{Broker: broker}
	plan := binaryPlan("v1.0.0", [2]string{"tools", "cli"})

	for i := 0; i < 2; i++ {
		failures := a.publishPlanBinaries(context.Background(), "run-1", []string{"tools-cli"}, plan, map[string]FinalizeTargetOutcome{}, dir, true, "")
		require.Empty(t, failures)
	}
	require.Equal(t, 3, broker.puts, "second run must skip every PUT")
	require.Len(t, broker.blobs, 3)
}

func TestPublishPlanBinaries_DigestMismatch_FailsTarget(t *testing.T) {
	dir := t.TempDir()
	writeBinaryFiles(t, dir, "tools", "cli")
	broker := newFakeBroker(t)
	broker.mismatch = true
	a := &Activities{Broker: broker}
	finalizeTargets := map[string]FinalizeTargetOutcome{}

	failures := a.publishPlanBinaries(context.Background(), "run-1", []string{"tools-cli"}, binaryPlan("v1.0.0", [2]string{"tools", "cli"}), finalizeTargets, dir, true, "")

	require.Len(t, failures, 1)
	require.Contains(t, failures[0], "DIGEST_MISMATCH")
	require.True(t, finalizeTargets["image:tools-cli"].Failed)
}

// A down broker fails loudly and nothing is PUT anywhere (no direct-storage fallback).
func TestPublishPlanBinaries_BrokerDown_FailsWithoutUpload(t *testing.T) {
	dir := t.TempDir()
	writeBinaryFiles(t, dir, "tools", "cli")
	broker := newFakeBroker(t)
	broker.down = errors.New("broker unavailable")
	a := &Activities{Broker: broker}
	finalizeTargets := map[string]FinalizeTargetOutcome{}

	failures := a.publishPlanBinaries(context.Background(), "run-1", []string{"tools-cli"}, binaryPlan("v1.0.0", [2]string{"tools", "cli"}), finalizeTargets, dir, true, "")

	require.Len(t, failures, 1)
	require.Contains(t, failures[0], "broker unavailable")
	require.Zero(t, broker.puts)
	require.True(t, finalizeTargets["image:tools-cli"].Failed)
}

func TestPublishPlanBinaries_NoBroker_FailsLoudly(t *testing.T) {
	dir := t.TempDir()
	writeBinaryFiles(t, dir, "tools", "cli")
	a := &Activities{}
	finalizeTargets := map[string]FinalizeTargetOutcome{}

	failures := a.publishPlanBinaries(context.Background(), "run-1", []string{"tools-cli"}, binaryPlan("v1.0.0", [2]string{"tools", "cli"}), finalizeTargets, dir, true, "")

	require.Len(t, failures, 1)
	require.Contains(t, failures[0], "broker not configured")
}

func TestPublishPlanBinaries_RecordsArtifactWithPlatformSHA256(t *testing.T) {
	repo := newTestRegistry(t)
	_, err := repo.Reconcile(context.Background(), []*appmetapb.AppManifest{
		{Domain: "tools", Name: "release_helper_go", AppType: "cli"},
	}, nil, repository.ReconcileSource{DiscoveredAt: 1}, false)
	require.NoError(t, err)
	app, err := repo.Apps().GetAppByFullName(context.Background(), "tools-release_helper_go")
	require.NoError(t, err)
	repo.SeedArtifact(repository.Artifact{AppID: app.AppID, Kind: repository.ArtifactKindBinary, Version: "v1.2.3", State: repository.ArtifactStateAllocated})

	dir := t.TempDir()
	writeBinaryFiles(t, dir, "tools", "release_helper_go")
	broker := newFakeBroker(t)
	a := &Activities{
		Registry: repo,
		Broker:   broker,
		GitHub:   &GitHubDispatcher{Config: GitHubDispatcherConfig{Owner: "whale-net", Repo: "everything"}},
	}
	finalizeTargets := map[string]FinalizeTargetOutcome{}

	failures := a.publishPlanBinaries(context.Background(), "run-1", []string{"tools-release_helper_go"}, binaryPlan("v1.2.3", [2]string{"tools", "release_helper_go"}), finalizeTargets, dir, true, "build-123")

	require.Empty(t, failures)
	artifact, err := repo.Artifacts().GetArtifact(context.Background(), repository.ArtifactLookup{
		OwnerFullName: "tools-release_helper_go", Kind: repository.ArtifactKindBinary, LatestPublished: true,
	})
	require.NoError(t, err)
	require.Equal(t, repository.ArtifactStatePublished, artifact.State)
	require.Equal(t, "build-123", artifact.BuildID)
	require.True(t, strings.HasPrefix(artifact.Digest, "sha256:"))

	bins, err := repo.Artifacts().ListBinaryArtifactsByApp(context.Background(), "tools", "release_helper_go")
	require.NoError(t, err)
	require.Len(t, bins, 1)
	bin := bins[0]
	require.Equal(t, map[string]string{
		"linux-amd64":   digestOf("tools:release_helper_go-linux-amd64"),
		"darwin-arm64":  digestOf("tools:release_helper_go-darwin-arm64"),
		"checksums.txt": digestOf("deadbeef  release_helper_go\n"),
	}, broker.refs[artifact.ArtifactID])
	require.Len(t, bin.Platforms, len(testPlatforms), "every built platform gets a row")
	for _, p := range bin.Platforms {
		sum := sha256.Sum256([]byte("tools:release_helper_go-" + p.OS + "-" + p.Arch))
		require.Equal(t, hex.EncodeToString(sum[:]), p.SHA256)
		require.NotEqual(t, artifact.Digest, "sha256:"+p.SHA256, "per-platform hash must not be the artifact digest")
		require.Equal(t, "blobs/sha256/"+p.SHA256, p.ObjectKey)
	}
}

func TestPublishPlanBinaries_EmptyBuildID_SkipsRecording(t *testing.T) {
	dir := t.TempDir()
	writeBinaryFiles(t, dir, "tools", "release_helper_go")
	a := &Activities{Broker: newFakeBroker(t)}
	finalizeTargets := map[string]FinalizeTargetOutcome{}

	failures := a.publishPlanBinaries(context.Background(), "run-1", []string{"tools-release_helper_go"}, binaryPlan("v1.2.3", [2]string{"tools", "release_helper_go"}), finalizeTargets, dir, true, "")

	require.Empty(t, failures)
	require.Equal(t, FinalizeTargetOutcome{EffectiveVersion: "v1.2.3"}, finalizeTargets["image:tools-release_helper_go"])
}

// An app not declared in plan.Binaries is never touched.
func TestPublishPlanBinaries_NonBinaryApp_NeverTouched(t *testing.T) {
	a := &Activities{Broker: newFakeBroker(t)}
	plan := ResolvedPlan{Versions: map[string]string{"image:demo-widget": "v1.0.0"}}
	original := FinalizeTargetOutcome{EffectiveVersion: "v1.0.0"}
	finalizeTargets := map[string]FinalizeTargetOutcome{"image:demo-widget": original}

	failures := a.publishPlanBinaries(context.Background(), "run-1", []string{"demo-widget"}, plan, finalizeTargets, t.TempDir(), true, "")

	require.Empty(t, failures)
	require.Equal(t, original, finalizeTargets["image:demo-widget"])
}

func TestPublishPlanBinaries_NoVersion_NeverUploads(t *testing.T) {
	dir := t.TempDir()
	writeBinaryFiles(t, dir, "tools", "app-registry")
	a := &Activities{Broker: newFakeBroker(t)}
	plan := binaryPlan("", [2]string{"tools", "app-registry"})
	finalizeTargets := map[string]FinalizeTargetOutcome{}

	failures := a.publishPlanBinaries(context.Background(), "run-1", []string{"tools-app-registry"}, plan, finalizeTargets, dir, true, "")

	require.Empty(t, failures)
	require.Empty(t, finalizeTargets)
}

func TestPublishPlanBinaries_MissingBinariesArtifact_FailsThatTarget(t *testing.T) {
	broker := newFakeBroker(t)
	a := &Activities{Broker: broker}
	finalizeTargets := map[string]FinalizeTargetOutcome{}

	failures := a.publishPlanBinaries(context.Background(), "run-1", []string{"tools-release_helper_go"}, binaryPlan("v1.2.3", [2]string{"tools", "release_helper_go"}), finalizeTargets, t.TempDir(), false, "")

	require.Len(t, failures, 1)
	require.Contains(t, failures[0], "no binaries artifact entry")
	require.Zero(t, broker.requests)
	require.True(t, finalizeTargets["image:tools-release_helper_go"].Failed)
}

// TestActivities_FinalizePublish_RecordsPublishingThenRecordingPerTarget is
// FR2/FR3's own regression test (issue #1701): for a two-target plan (both
// app targets, so both go through the same apps loop), the recorded state
// sequence is Publishing then Recording for the FIRST target, and only then
// Publishing then Recording for the SECOND target -- proving the two
// RecordTargetState calls per target are genuinely interleaved per-target
// (as two separate call sites in the loop body, per the issue's FR2/FR3),
// not batched (every target's Publishing first, then every target's
// Recording).
func TestActivities_FinalizePublish_RecordsPublishingThenRecordingPerTarget(t *testing.T) {
	gadgetManifest := `{"domain":"demo","app":"gadget","full_name":"demo-gadget","repository":"ghcr.io/whale-net/demo-gadget","digest":"sha256:bbb"}`
	widgetManifest := `{"domain":"demo","app":"widget","full_name":"demo-widget","repository":"ghcr.io/whale-net/demo-widget","digest":"sha256:aaa"}`
	buildManifestZip := zipDir(t, map[string]string{
		"demo-gadget.json": gadgetManifest,
		"demo-widget.json": widgetManifest,
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"artifacts":[{"id":7,"name":"build-manifest","expired":false}]}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/7/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(buildManifestZip)
	})

	binDir := t.TempDir()
	bin := filepath.Join(binDir, "fake-release-helper-go")
	require.NoError(t, os.WriteFile(bin, fakeFinalizeAppScript(), 0o755))

	repo := newTestRegistry(t)
	run, targets := createTestReleaseRun(t, repo, []repository.ReleaseRunTarget{
		{OwnerFullName: "demo-gadget", Kind: repository.ArtifactKindImage},
		{OwnerFullName: "demo-widget", Kind: repository.ArtifactKindImage},
	})
	rowLabel := map[string]string{}
	for _, tgt := range targets {
		rowLabel[tgt.ReleaseRunTargetID] = repository.TargetKey(tgt.Kind, tgt.OwnerFullName)
	}
	var calls []string
	spy := spyRegistry{Registry: repo, rowLabel: rowLabel, calls: &calls}

	a := &Activities{
		Registry:       spy,
		GitHub:         newTestDispatcher(t, mux),
		PlanBinaryPath: bin,
		GHCRToken:      "test-ghcr-token",
	}

	plan := ResolvedPlan{
		ReleaseRunID: run.ReleaseRunID,
		Versions: map[string]string{
			"image:demo-gadget": "v1.0.0",
			"image:demo-widget": "v1.0.0",
		},
	}
	ref := BuildRef{ReleaseRunID: run.ReleaseRunID, RunID: "42"}

	// Match production ordering (workflow.go's ReleaseWorkflow): FR1's
	// Building loop always runs before FinalizePublish is ever invoked, so
	// pre-advance both targets to Building here and reset the spy's call
	// log -- this test is only about the Publishing/Recording interleaving
	// FinalizePublish's own loop produces (FR2/FR3), not RecordTargetState's
	// separately-tested Queued->Building walk.
	for _, tgt := range []ReleaseTarget{
		{OwnerFullName: "demo-gadget", Kind: repository.ArtifactKindImage},
		{OwnerFullName: "demo-widget", Kind: repository.ArtifactKindImage},
	} {
		require.NoError(t, a.RecordTargetState(context.Background(), run.ReleaseRunID, tgt, repository.ReleaseRunTargetStateBuilding, "", ""))
	}
	calls = nil

	result, err := runFinalizePublish(t, a, plan, ref)
	require.NoError(t, err)
	require.True(t, result.Succeeded, "detail: %s", result.Detail)

	// A "GetReleaseRun" entry precedes each transition because
	// RecordTargetState (record.go) calls it exactly once per top-level
	// invocation -- so two "GetReleaseRun"s per target here is what proves
	// this is genuinely two separate RecordTargetState calls (FR2's
	// Publishing call, FR3's later Recording call), not one call whose
	// internal walk happens to write both rows -- see spyReleaseRunRepo's
	// GetReleaseRun override.
	require.Equal(t, []string{
		// Publishing's own call walks image targets through built/pushed
		// first (releaseRunTargetStateOrderImage) -- these
		// targets never called ReportTargetProgress in this test, so the
		// walk synthesizes both in one burst, still as part of the single
		// "GetReleaseRun"-preceded Publishing call, not a separate one.
		"GetReleaseRun", "image:demo-gadget->built", "image:demo-gadget->pushed", "image:demo-gadget->publishing",
		"GetReleaseRun", "image:demo-gadget->recording",
		"GetReleaseRun", "image:demo-widget->built", "image:demo-widget->pushed", "image:demo-widget->publishing",
		"GetReleaseRun", "image:demo-widget->recording",
	}, calls, "each target's Publishing and Recording transitions must be written back-to-back for that target as two separate RecordTargetState calls (FR2/FR3, issue #1701), not batched across targets nor merged into a single walking call")
}

// TestActivities_RecordTargetState_RetryIdempotency_PerTargetLoop is FR5's
// regression test (issue #1701): re-running FinalizePublish's exact
// per-target call shape (Publishing then Recording, per target) a second
// time -- simulating a Temporal retry of FinalizePublish after a partial
// prior attempt -- must be a no-op for every call that has already landed,
// with no error, and must converge on the identical final per-target state
// a single clean run would reach. Includes the case the issue calls out
// explicitly: the first attempt already advanced target A to Recording
// while target B was never touched at all.
func TestActivities_RecordTargetState_RetryIdempotency_PerTargetLoop(t *testing.T) {
	repo := newTestRegistry(t)
	run, _ := createTestReleaseRun(t, repo, []repository.ReleaseRunTarget{
		{OwnerFullName: "demo-widget", Kind: repository.ArtifactKindImage}, // target A
		{OwnerFullName: "demo-gadget", Kind: repository.ArtifactKindImage}, // target B
	})

	a := &Activities{Registry: repo}
	targetA := ReleaseTarget{OwnerFullName: "demo-widget", Kind: repository.ArtifactKindImage}
	targetB := ReleaseTarget{OwnerFullName: "demo-gadget", Kind: repository.ArtifactKindImage}

	// "First attempt": target A reaches Recording; target B is left
	// completely untouched (still Queued), simulating a FinalizePublish
	// execution that crashed/was retried partway through its loop.
	require.NoError(t, a.RecordTargetState(context.Background(), run.ReleaseRunID, targetA, repository.ReleaseRunTargetStatePublishing, "", ""))
	require.NoError(t, a.RecordTargetState(context.Background(), run.ReleaseRunID, targetA, repository.ReleaseRunTargetStateRecording, "", ""))

	// "Retry": FinalizePublish's per-target loop re-runs from the top for
	// every target, re-requesting Publishing then Recording for BOTH.
	runLoop := func() error {
		for _, tgt := range []ReleaseTarget{targetA, targetB} {
			if err := a.RecordTargetState(context.Background(), run.ReleaseRunID, tgt, repository.ReleaseRunTargetStatePublishing, "", ""); err != nil {
				return err
			}
			if err := a.RecordTargetState(context.Background(), run.ReleaseRunID, tgt, repository.ReleaseRunTargetStateRecording, "", ""); err != nil {
				return err
			}
		}
		return nil
	}
	require.NoError(t, runLoop(), "a retried per-target loop must not error even though target A's Publishing request is now BEHIND its already-Recording state")

	_, gotTargets, err := repo.ReleaseRuns().GetReleaseRun(context.Background(), run.ReleaseRunID)
	require.NoError(t, err)
	byOwner := map[string]repository.ReleaseRunTargetState{}
	for _, tgt := range gotTargets {
		byOwner[tgt.OwnerFullName] = tgt.State
	}
	require.Equal(t, repository.ReleaseRunTargetStateRecording, byOwner["demo-widget"], "target A must remain at Recording, not regress or error on the backwards Publishing request")
	require.Equal(t, repository.ReleaseRunTargetStateRecording, byOwner["demo-gadget"], "target B must advance to Recording exactly as a single clean run would")

	// A single clean run (no partial first attempt) from Queued must reach
	// the identical final state -- proving retry idempotency doesn't leave
	// any target somewhere a clean run wouldn't.
	repo2 := newTestRegistry(t)
	run2, _ := createTestReleaseRun(t, repo2, []repository.ReleaseRunTarget{
		{OwnerFullName: "demo-widget", Kind: repository.ArtifactKindImage},
		{OwnerFullName: "demo-gadget", Kind: repository.ArtifactKindImage},
	})
	a2 := &Activities{Registry: repo2}
	for _, tgt := range []ReleaseTarget{targetA, targetB} {
		require.NoError(t, a2.RecordTargetState(context.Background(), run2.ReleaseRunID, tgt, repository.ReleaseRunTargetStatePublishing, "", ""))
		require.NoError(t, a2.RecordTargetState(context.Background(), run2.ReleaseRunID, tgt, repository.ReleaseRunTargetStateRecording, "", ""))
	}
	_, cleanTargets, err := repo2.ReleaseRuns().GetReleaseRun(context.Background(), run2.ReleaseRunID)
	require.NoError(t, err)
	cleanByOwner := map[string]repository.ReleaseRunTargetState{}
	for _, tgt := range cleanTargets {
		cleanByOwner[tgt.OwnerFullName] = tgt.State
	}
	require.Equal(t, cleanByOwner["demo-widget"], byOwner["demo-widget"], "retried loop must converge on the same final state a single clean run reaches")
	require.Equal(t, cleanByOwner["demo-gadget"], byOwner["demo-gadget"], "retried loop must converge on the same final state a single clean run reaches")
}

// A rebuild with byte-identical binaries gets a new planned version but must
// reuse the already-published one, not fail on the duplicate digest.
func TestPublishPlanBinaries_UnchangedRebuild_ReusesPublishedVersion(t *testing.T) {
	dir := t.TempDir()
	writeBinaryFiles(t, dir, "tools", "cli")
	repo := newTestRegistry(t)
	seedCLIApp(t, repo, "tools", "cli")
	a := &Activities{Broker: newFakeBroker(t), Registry: repo, GitHub: &GitHubDispatcher{}}

	for _, v := range []string{"v1.0.0", "v1.0.1"} {
		targets := map[string]FinalizeTargetOutcome{}
		failures := a.publishPlanBinaries(context.Background(), "run-1", []string{"tools-cli"}, binaryPlan(v, [2]string{"tools", "cli"}), targets, dir, true, "build-1")
		require.Empty(t, failures, v)
		require.Equal(t, "v1.0.0", targets["image:tools-cli"].EffectiveVersion, v)
	}
}

// finalizeFirmwareFixture returns activities with a fake release-helper and a
// registry holding the image app and a firmware app.
func finalizeFirmwareFixture(t *testing.T, mux *http.ServeMux) (*Activities, *fake.Registry) {
	t.Helper()
	repo := newTestRegistry(t)
	_, err := repo.Reconcile(context.Background(), []*appmetapb.AppManifest{
		{Domain: "demo", Name: "widget", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_IMAGE},
		{Domain: "leaflab", Name: "sensorboard", AppType: "firmware", HardwareTarget: "esp32-s3", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE},
	}, nil, repository.ReconcileSource{DiscoveredAt: 1}, false)
	require.NoError(t, err)
	bin := filepath.Join(t.TempDir(), "fake-release-helper-go")
	require.NoError(t, os.WriteFile(bin, fakeFinalizeAppScript(), 0o755))
	return &Activities{Registry: repo, GitHub: newTestDispatcher(t, mux), PlanBinaryPath: bin, GHCRToken: "test-ghcr-token"}, repo
}

func finalizeMux(artifacts string, zip []byte) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/app/installations/1/access_tokens", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"token":"ghs_test"}`))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/runs/42/artifacts", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(artifacts))
	})
	mux.HandleFunc("/repos/whale-net/everything/actions/artifacts/7/zip", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(zip)
	})
	return mux
}

// A firmware-only batch has no apps or charts, so no build-manifest is needed.
func TestActivities_FinalizePublish_FirmwareOnly_NoManifestGuardError(t *testing.T) {
	a, _ := finalizeFirmwareFixture(t, finalizeMux(`{"artifacts":[]}`, nil))
	plan := ResolvedPlan{ReleaseRunID: "release-run-1", Versions: map[string]string{"firmware:leaflab-sensorboard": "v1.2.3"}}
	result, err := runFinalizePublish(t, a, plan, BuildRef{ReleaseRunID: "release-run-1", RunID: "42"})
	require.NoError(t, err)
	require.True(t, result.Succeeded, "detail: %s", result.Detail)
}

// A mixed batch finalizes only the image target; firmware is left to its own workflow.
func TestActivities_FinalizePublish_FirmwareAndImage_FinalizesImageOnly(t *testing.T) {
	appManifest := `{"domain":"demo","app":"widget","full_name":"demo-widget","repository":"ghcr.io/whale-net/demo-widget","digest":"sha256:aaa"}`
	mux := finalizeMux(`{"artifacts":[{"id":7,"name":"build-manifest","expired":false}]}`, zipDir(t, map[string]string{"demo-widget.json": appManifest}))
	a, repo := finalizeFirmwareFixture(t, mux)
	plan := ResolvedPlan{ReleaseRunID: "release-run-1", Versions: map[string]string{
		"firmware:leaflab-sensorboard": "v1.2.3",
		"image:demo-widget":            "v1.2.3",
	}}
	result, err := runFinalizePublish(t, a, plan, BuildRef{ReleaseRunID: "release-run-1", RunID: "42"})
	require.NoError(t, err)
	require.True(t, result.Succeeded, "detail: %s", result.Detail)
	_, ok := result.Targets["firmware:leaflab-sensorboard"]
	require.False(t, ok, "firmware must not be finalized by the generic path")
	_, err = repo.Artifacts().GetArtifact(context.Background(), repository.ArtifactLookup{OwnerFullName: "leaflab-sensorboard", Kind: repository.ArtifactKindFirmware, LatestPublished: true})
	require.Error(t, err)
}
