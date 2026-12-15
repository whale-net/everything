package release

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/fake"
	appmetapb "github.com/whale-net/everything/tools/appmeta/proto"
)

const fwApp = "leaflab-sensorboard"

// fwFixture seeds a firmware app and returns activities wired to a fake
// plan binary that resolves fwApp to version.
func fwFixture(t *testing.T, version string) (*Activities, *fake.Registry, string) {
	t.Helper()
	repo := newTestRegistry(t)
	_, err := repo.Reconcile(context.Background(), []*appmetapb.AppManifest{
		{Domain: "leaflab", Name: "sensorboard", AppType: "firmware", HardwareTarget: "esp32-s3", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE},
		{Domain: "demo", Name: "hello-go", AppType: "external-api", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_IMAGE},
	}, nil, repository.ReconcileSource{DiscoveredAt: 1}, false)
	require.NoError(t, err)
	app, err := repo.Apps().GetAppByFullName(context.Background(), fwApp)
	require.NoError(t, err)
	out := `{"matrix":{"include":[{"app":"sensorboard","domain":"leaflab","version":"` + version + `"},{"app":"hello-go","domain":"demo","version":"v1.0.0"}]},"apps":["leaflab-sensorboard","demo-hello-go"],"versions":{"leaflab-sensorboard":"` + version + `","demo-hello-go":"v1.0.0"}}`
	bin, _ := writeFakePlanBinary(t, out)
	now := func() time.Time { return time.Unix(1_900_000_000, 0) }
	return &Activities{Registry: repo, PlanBinaryPath: bin, Now: now}, repo, app.AppID
}

func fwTargets(dev bool) []ReleaseTarget {
	return []ReleaseTarget{
		{OwnerFullName: fwApp, Kind: repository.ArtifactKindFirmware, Dev: dev},
		{OwnerFullName: "demo-hello-go", Kind: repository.ArtifactKindImage},
	}
}

func seedProvenance(t *testing.T, repo *fake.Registry, appID string, build int64) {
	t.Helper()
	art := repo.SeedArtifact(repository.Artifact{Kind: repository.ArtifactKindFirmware, AppID: appID, Version: "v", State: repository.ArtifactStatePublished})
	require.NoError(t, repo.Artifacts().InsertFirmwareProvenance(context.Background(), repository.FirmwareProvenance{ArtifactID: art.ArtifactID, AppID: appID, BuildNumber: build, ImageSHA256: art.ArtifactID}))
}

func seedRunWithPlan(t *testing.T, repo *fake.Registry, state repository.ReleaseRunTargetState, f PlanFirmware) string {
	t.Helper()
	run, ts := createTestReleaseRun(t, repo, []repository.ReleaseRunTarget{{OwnerFullName: fwApp, Kind: repository.ArtifactKindFirmware}})
	raw, err := json.Marshal(map[string]any{"firmware": []PlanFirmware{f}})
	require.NoError(t, err)
	require.NoError(t, repo.ReleaseRuns().SetResolvedPlan(context.Background(), run.ReleaseRunID, raw))
	path := []repository.ReleaseRunTargetState{repository.ReleaseRunTargetStateBuilding}
	if state != repository.ReleaseRunTargetStateBuilding {
		path = append(path, state)
	}
	for _, st := range path {
		require.NoError(t, repo.ReleaseRuns().UpdateTargetState(context.Background(), ts[0].ReleaseRunTargetID, st, "", ""))
	}
	return run.ReleaseRunID
}

func TestResolvePlan_FirmwareInResolvedPlanOnly(t *testing.T) {
	a, _, _ := fwFixture(t, "v1.2.3")
	plan, err := runResolvePlan(t, a, fwTargets(false))
	require.NoError(t, err)
	require.Equal(t, []PlanFirmware{{App: fwApp, Kind: "FIRMWARE", Version: "v1.2.3", BuildNumber: 1_002_003, HardwareTarget: "esp32-s3"}}, plan.Firmware)

	var doc struct {
		Apps     []string `json:"apps"`
		Matrix   struct{ Include []map[string]string }
		Firmware []PlanFirmware
		Binaries []PlanBinary
	}
	require.NoError(t, json.Unmarshal(plan.RawJSON, &doc))
	require.Equal(t, []string{"demo-hello-go"}, doc.Apps)
	require.Len(t, doc.Matrix.Include, 1)
	require.Equal(t, "hello-go", doc.Matrix.Include[0]["app"])
	require.Len(t, doc.Firmware, 1)
	require.Empty(t, doc.Binaries)
}

func TestResolvePlan_FirmwareSameVersionSameNumber(t *testing.T) {
	a, _, _ := fwFixture(t, "v1.2.3")
	p1, err := runResolvePlan(t, a, fwTargets(false))
	require.NoError(t, err)
	p2, err := runResolvePlan(t, a, fwTargets(false))
	require.NoError(t, err)
	require.Equal(t, p1.Firmware[0].BuildNumber, p2.Firmware[0].BuildNumber)
}

func TestResolvePlan_FirmwareNumberAtOrBelowProvenanceFails(t *testing.T) {
	for _, n := range []int64{1_002_003, 2_000_000} {
		a, repo, appID := fwFixture(t, "v1.2.3")
		seedProvenance(t, repo, appID, n)
		_, err := runResolvePlan(t, a, fwTargets(false))
		require.Error(t, err)
		require.Contains(t, err.Error(), "recorded maximum")
		require.Contains(t, err.Error(), "re-run the run holding")
	}
}

func TestResolvePlan_FirmwareNumberAtOrBelowInFlightRunFails(t *testing.T) {
	for _, state := range []repository.ReleaseRunTargetState{repository.ReleaseRunTargetStateBuilding, repository.ReleaseRunTargetStateFailed} {
		a, repo, _ := fwFixture(t, "v1.2.3")
		seedRunWithPlan(t, repo, state, PlanFirmware{App: fwApp, Version: "v1.3.0", BuildNumber: 1_003_000})
		_, err := runResolvePlan(t, a, fwTargets(false))
		require.Error(t, err)
		require.Contains(t, err.Error(), "1003000")
	}
}

func TestResolvePlan_FirmwareRerunOfMaximumHolderPasses(t *testing.T) {
	a, repo, _ := fwFixture(t, "v1.2.3")
	runID := seedRunWithPlan(t, repo, repository.ReleaseRunTargetStateFailed, PlanFirmware{App: fwApp, Version: "v1.2.3", BuildNumber: 1_002_003})
	targets := fwTargets(false)
	targets[0].ReleaseRunID = runID
	plan, err := runResolvePlan(t, a, targets)
	require.NoError(t, err)
	require.Equal(t, uint32(1_002_003), plan.Firmware[0].BuildNumber)
}

func TestResolvePlan_FirmwareNewRunAtHeldNumberFails(t *testing.T) {
	a, repo, _ := fwFixture(t, "v1.2.3")
	seedRunWithPlan(t, repo, repository.ReleaseRunTargetStateFailed, PlanFirmware{App: fwApp, Version: "v1.2.3", BuildNumber: 1_002_003})
	for _, id := range []string{"", "some-other-run"} {
		targets := fwTargets(false)
		targets[0].ReleaseRunID = id
		_, err := runResolvePlan(t, a, targets)
		require.Error(t, err)
		require.Contains(t, err.Error(), "recorded maximum")
		require.Contains(t, err.Error(), "re-run the run holding")
	}
}

func TestResolvePlan_DevNumberNeverRaisesProdMaximum(t *testing.T) {
	a, repo, appID := fwFixture(t, "v1.2.3-dev.4")
	plan, err := runResolvePlan(t, a, fwTargets(true))
	require.NoError(t, err, "suffixed dev version must plan")
	require.Equal(t, uint32(1_900_000_000), plan.Firmware[0].BuildNumber)
	require.True(t, plan.Firmware[0].Dev)

	// The dev run's plan is recorded; a later prod plan must ignore it.
	seedRunWithPlan(t, repo, repository.ReleaseRunTargetStateFailed, plan.Firmware[0])
	list, err := repo.Artifacts().ListFirmwareProvenanceAfterBuild(context.Background(), appID, 0, 10)
	require.NoError(t, err)
	require.Empty(t, list, "dev must write no firmware_provenance")

	a2, _, _ := fwFixture(t, "v1.2.3")
	a2.Registry = repo
	plan, err = runResolvePlan(t, a2, fwTargets(false))
	require.NoError(t, err)
	require.Equal(t, uint32(1_002_003), plan.Firmware[0].BuildNumber)
}

func TestResolvePlan_ProdSuffixedVersionFails(t *testing.T) {
	a, _, _ := fwFixture(t, "v1.2.3-rc1")
	_, err := runResolvePlan(t, a, fwTargets(false))
	require.Error(t, err)
	require.Contains(t, err.Error(), "plain vMAJOR.MINOR.PATCH")
}

func TestResolvePlan_FirmwareWithoutManifestHardwareTargetFails(t *testing.T) {
	a, _, _ := fwFixture(t, "v1.2.3")
	_, err := a.Registry.Apps().Reconcile(context.Background(), []*appmetapb.AppManifest{
		{Domain: "leaflab", Name: "nohw", AppType: "firmware", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE},
	}, nil, repository.ReconcileSource{DiscoveredAt: 2}, false)
	require.NoError(t, err)
	_, err = runResolvePlan(t, a, []ReleaseTarget{{OwnerFullName: "leaflab-nohw", Kind: repository.ArtifactKindFirmware}})
	require.ErrorContains(t, err, "no hardware_target")
}

// allocFirmware allocates the next firmware version for appID.
func allocFirmware(t *testing.T, repo *fake.Registry, appID string) string {
	t.Helper()
	alloc, err := repo.Artifacts().AllocateVersion(context.Background(), repository.ArtifactKindFirmware, appID, "leaflab/sensorboard", "patch", "")
	require.NoError(t, err)
	return alloc.Version
}

func reapAll(t *testing.T, repo *fake.Registry) {
	t.Helper()
	n, err := repo.Artifacts().ExpireStale(context.Background(), -time.Minute)
	require.NoError(t, err)
	require.Positive(t, n, "reaper must fail the allocated row")
}

// A prod run on v0.0.1 (build 1) is reaped; the next allocation must move
// forward to v0.0.2 and pass the recorded-maximum check.
func TestResolvePlan_ReapedProdRunNextAllocationPassesMaximum(t *testing.T) {
	_, repo, appID := fwFixture(t, "v0.0.1")
	v1 := allocFirmware(t, repo, appID)
	require.Equal(t, "v0.0.1", v1)
	seedRunWithPlan(t, repo, repository.ReleaseRunTargetStateFailed, PlanFirmware{App: fwApp, Version: v1, BuildNumber: 1})
	reapAll(t, repo)

	v2 := allocFirmware(t, repo, appID)
	require.Equal(t, "v0.0.2", v2)
	a2, _, _ := fwFixture(t, v2)
	a2.Registry = repo
	plan, err := runResolvePlan(t, a2, fwTargets(false))
	require.NoError(t, err)
	require.Equal(t, uint32(2), plan.Firmware[0].BuildNumber)
}

// A reaped dev run (unix-time number) must not raise the maximum for the
// next prod plan.
func TestResolvePlan_ReapedDevRunDoesNotRaiseProdMaximum(t *testing.T) {
	a, repo, appID := fwFixture(t, "v0.0.1")
	dev, err := runResolvePlan(t, a, fwTargets(true))
	require.NoError(t, err)
	require.Equal(t, uint32(1_900_000_000), dev.Firmware[0].BuildNumber)
	allocFirmware(t, repo, appID)
	seedRunWithPlan(t, repo, repository.ReleaseRunTargetStateFailed, dev.Firmware[0])
	reapAll(t, repo)

	v := allocFirmware(t, repo, appID)
	require.Equal(t, "v0.0.2", v)
	a2, _, _ := fwFixture(t, v)
	a2.Registry = repo
	plan, err := runResolvePlan(t, a2, fwTargets(false))
	require.NoError(t, err)
	require.Equal(t, uint32(2), plan.Firmware[0].BuildNumber)
}

// Contrast: re-planning the reaped prod run's version (the old reuse
// behaviour) is rejected by the maximum check.
func TestResolvePlan_ReusingReapedProdVersionFailsMaximum(t *testing.T) {
	a, repo, _ := fwFixture(t, "v0.0.1")
	seedRunWithPlan(t, repo, repository.ReleaseRunTargetStateFailed, PlanFirmware{App: fwApp, Version: "v0.0.1", BuildNumber: 1})
	_, err := runResolvePlan(t, a, fwTargets(false))
	require.Error(t, err)
	require.Contains(t, err.Error(), "does not exceed the recorded maximum")
}
