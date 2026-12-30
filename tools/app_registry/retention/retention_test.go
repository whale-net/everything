package retention

import (
	"reflect"
	"testing"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

func testNow() time.Time {
	return time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
}

func img(id, owner, version string, ageDays int) Artifact {
	return Artifact{
		ArtifactID:      id,
		OwnerID:         owner,
		OwnerFullName:   owner,
		Kind:            repository.ArtifactKindImage,
		Version:         version,
		PublishedAt:     testNow().Add(-time.Duration(ageDays) * 24 * time.Hour),
		StorageBackend:  repository.StorageBackendGHCR,
		TargetReference: "ghcr.io/acme/" + owner + ":" + version,
	}
}

func chart(id, owner, version string, ageDays int) Artifact {
	a := img(id, owner, version, ageDays)
	a.Kind = repository.ArtifactKindChart
	a.StorageBackend = repository.StorageBackendChartMuseum
	a.TargetReference = "chartmuseum/acme/" + owner + ":" + version
	return a
}

func fw(id, owner, version string, ageDays int) Artifact {
	a := img(id, owner, version, ageDays)
	a.Kind = repository.ArtifactKindFirmware
	a.StorageBackend = repository.StorageBackendS3
	a.TargetReference = "s3://bucket/" + owner + "/" + version
	return a
}

func candIDs(res *Result) []string {
	ids := make([]string, 0, len(res.Candidates))
	for _, c := range res.Candidates {
		ids = append(ids, c.ArtifactID)
	}
	return ids
}

func hasCandidate(res *Result, id string) bool {
	for _, c := range res.Candidates {
		if c.ArtifactID == id {
			return true
		}
	}
	return false
}

func evaluateDefault(t *testing.T, snap Snapshot) *Result {
	t.Helper()
	res, err := Evaluate(DefaultConfig(), snap)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	return res
}

func TestRetainLatestPatchPerMinorLineSemver(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			img("a100", "acme-widget", "v1.0.0", 20),
			img("a101", "acme-widget", "v1.0.1", 20),
			img("a110", "acme-widget", "v1.1.0", 20),
		},
	}
	res := evaluateDefault(t, snap)
	if got := candIDs(res); !reflect.DeepEqual(got, []string{"a100"}) {
		t.Fatalf("candidates = %v, want [a100]", got)
	}
	if res.Candidates[0].Reason != ReasonSupersededNonLatest {
		t.Fatalf("reason = %q, want %q", res.Candidates[0].Reason, ReasonSupersededNonLatest)
	}
	if res.Plan.CandidateCount != 1 || res.Plan.ProtectedCount != 2 {
		t.Fatalf("counts = %+v, want 1 candidate, 2 protected", res.Plan)
	}
}

func TestFirmwareBuildsMapToOneMinorLine(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			fw("b1", "acme-fw", "b1", 20),
			fw("b2", "acme-fw", "b2", 20),
			fw("b3", "acme-fw", "b3", 20),
		},
	}
	res := evaluateDefault(t, snap)
	got := candIDs(res)
	if len(got) != 2 || hasCandidate(res, "b3") {
		t.Fatalf("candidates = %v, want b1,b2 and not retained highest b3", got)
	}
	for _, c := range res.Candidates {
		if c.Reason != ReasonSupersededLatest {
			t.Fatalf("firmware reason = %q, want latest-minor reason", c.Reason)
		}
	}
}

func TestGraceWindows(t *testing.T) {
	t.Run("non-latest minor 7d", func(t *testing.T) {
		// v1.0.0 is 8 days old and superseded by v1.0.1 (7d grace).
		snap := Snapshot{
			Now: testNow(),
			Artifacts: []Artifact{
				img("old", "acme-widget", "v1.0.0", 8),
				img("keep", "acme-widget", "v1.0.1", 8),
				img("latest", "acme-widget", "v1.1.0", 8),
			},
		}
		res := evaluateDefault(t, snap)
		if !hasCandidate(res, "old") {
			t.Fatalf("expected 8d non-latest patch to be a candidate")
		}

		snap.Artifacts[0].PublishedAt = testNow().Add(-6 * 24 * time.Hour)
		res = evaluateDefault(t, snap)
		if hasCandidate(res, "old") {
			t.Fatalf("expected 6d non-latest patch inside 7d grace to be protected")
		}
	})

	t.Run("latest minor 14d", func(t *testing.T) {
		snap := Snapshot{
			Now: testNow(),
			Artifacts: []Artifact{
				img("old", "acme-widget", "v1.1.0", 13),
				img("keep", "acme-widget", "v1.1.1", 13),
			},
		}
		res := evaluateDefault(t, snap)
		if hasCandidate(res, "old") {
			t.Fatalf("expected 13d latest-minor patch inside 14d grace to be protected")
		}

		snap.Artifacts[0].PublishedAt = testNow().Add(-15 * 24 * time.Hour)
		res = evaluateDefault(t, snap)
		if !hasCandidate(res, "old") {
			t.Fatalf("expected 15d latest-minor patch beyond 14d grace to be a candidate")
		}
	})
}

func TestLookbackWindowCutoff(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			img("recent", "acme-widget", "v1.0.0", 80), // within 12w=84d
			img("too-old", "acme-widget", "v1.0.1", 85),
			img("keep", "acme-widget", "v1.0.2", 10),
		},
	}
	res := evaluateDefault(t, snap)
	if !hasCandidate(res, "recent") {
		t.Fatalf("expected 80d artifact within 12w lookback to be a candidate")
	}
	if hasCandidate(res, "too-old") {
		t.Fatalf("expected 85d artifact outside 12w lookback to be excluded from candidates")
	}
}

func TestConfigurableWindowsAndExclusions(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			img("cand", "acme-widget", "v1.0.0", 4),
			img("keep", "acme-widget", "v1.0.1", 4),
			img("latest", "acme-widget", "v1.1.0", 4),
			img("excluded-app", "acme-other", "v1.0.0", 20),
			img("excluded-app-keep", "acme-other", "v1.0.1", 20),
			chart("excluded-kind-keep", "acme-chart", "v2.0.0", 20),
		},
	}

	cfg := DefaultConfig()
	cfg.NonLatestMinorGraceDays = 3
	res, err := Evaluate(cfg, snap)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if !hasCandidate(res, "cand") {
		t.Fatalf("4d artifact should become a candidate under a 3d grace window")
	}
	if res.Plan.CandidateCount != 2 {
		t.Fatalf("counts = %+v, want 2 candidates", res.Plan)
	}

	cfg.ExcludedApps = []string{"acme-widget"}
	res, err = Evaluate(cfg, snap)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if res.Plan.ExcludedCount != 3 || res.Plan.CandidateCount != 1 || hasCandidate(res, "cand") {
		t.Fatalf("counts = %+v, want widget artifacts excluded", res.Plan)
	}

	cfg = DefaultConfig()
	cfg.ExcludedKinds = []repository.ArtifactKind{repository.ArtifactKindImage}
	res, err = Evaluate(cfg, snap)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if res.Plan.ExcludedCount != 5 || res.Plan.ProtectedCount != 1 || res.Plan.CandidateCount != 0 {
		t.Fatalf("counts = %+v, want 5 images excluded and chart protected", res.Plan)
	}
}

func TestConfigNormalizationAndValidation(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			img("old", "acme-widget", "v1.0.0", 20),
			img("keep", "acme-widget", "v1.0.1", 20),
		},
	}
	res, err := Evaluate(Config{}, snap)
	if err != nil {
		t.Fatalf("Evaluate with zero config: %v", err)
	}
	if !hasCandidate(res, "old") {
		t.Fatalf("zero config should normalize to default windows")
	}

	cfg := DefaultConfig()
	cfg.LookbackWeeks = -1
	if _, err := Evaluate(cfg, snap); err == nil {
		t.Fatalf("expected negative lookback to be rejected")
	}
	cfg = DefaultConfig()
	cfg.NonLatestMinorGraceDays = -1
	if _, err := Evaluate(cfg, snap); err == nil {
		t.Fatalf("expected negative non-latest grace to be rejected")
	}
	cfg = DefaultConfig()
	cfg.LatestMinorGraceDays = -1
	if _, err := Evaluate(cfg, snap); err == nil {
		t.Fatalf("expected negative latest grace to be rejected")
	}
	snap.Now = time.Time{}
	if _, err := Evaluate(DefaultConfig(), snap); err == nil {
		t.Fatalf("expected missing Now to be rejected")
	}
}

func TestPromotedChartPinProtection(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			chart("promoted-old-chart", "acme-chart", "v1.0.0", 20),
			chart("promoted-old-chart-keep", "acme-chart", "v1.0.1", 20),
			chart("latest-chart", "acme-chart", "v2.0.0", 20),
			img("pinned-by-promoted", "acme-img", "v1.0.0", 20),
			img("pinned-by-promoted-keep", "acme-img", "v1.0.1", 20),
		},
		ActivePromotions: []ActivePromotion{{ArtifactID: "promoted-old-chart", EnvironmentKey: "prod"}},
		ChartPins: []ChartPin{
			{ChartArtifactID: "promoted-old-chart", PinnedArtifactID: "pinned-by-promoted"},
		},
	}
	res := evaluateDefault(t, snap)
	if hasCandidate(res, "promoted-old-chart") {
		t.Fatalf("actively promoted chart must be protected")
	}
	if hasCandidate(res, "pinned-by-promoted") {
		t.Fatalf("artifact pinned by an actively promoted chart must be protected")
	}
}

func TestPinnedChartProtectionPropagatesTransitively(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			chart("root", "acme-chart", "v3.0.0", 20),
			chart("child-old", "acme-chart", "v2.0.0", 20),
			chart("child-old-keep", "acme-chart", "v2.0.1", 20),
			img("leaf", "acme-img", "v1.0.0", 20),
			img("leaf-keep", "acme-img", "v1.0.1", 20),
		},
		ChartPins: []ChartPin{
			{ChartArtifactID: "root", PinnedArtifactID: "child-old"},
			{ChartArtifactID: "child-old", PinnedArtifactID: "leaf"},
		},
	}
	res := evaluateDefault(t, snap)
	if hasCandidate(res, "child-old") || hasCandidate(res, "leaf") {
		t.Fatalf("transitively pinned chart and image must be protected, candidates=%v", candIDs(res))
	}
}

func TestExclusionByApp(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			img("cand", "acme-widget", "v1.0.0", 20),
			img("keep", "acme-widget", "v1.0.1", 20),
			img("excluded", "acme-other", "v1.0.0", 20),
			img("excluded-keep", "acme-other", "v1.0.1", 20),
		},
	}
	cfg := DefaultConfig()
	cfg.ExcludedApps = []string{"acme-other"}
	res, err := Evaluate(cfg, snap)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if !hasCandidate(res, "cand") {
		t.Fatalf("expected non-excluded app candidate")
	}
	if hasCandidate(res, "excluded") {
		t.Fatalf("expected excluded app artifact not to be a candidate")
	}
	if res.Plan.ExcludedCount != 2 || res.Plan.CandidateCount != 1 || res.Plan.ProtectedCount != 1 {
		t.Fatalf("counts = %+v, want excluded=2 candidate=1 protected=1", res.Plan)
	}
}

func TestActivePromotionProtection(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			img("old", "acme-widget", "v1.0.0", 20),
			img("keep", "acme-widget", "v1.0.1", 20),
		},
		ActivePromotions: []ActivePromotion{{ArtifactID: "old", EnvironmentKey: "prod"}},
	}
	res := evaluateDefault(t, snap)
	if hasCandidate(res, "old") {
		t.Fatalf("expected actively promoted artifact to be protected")
	}
	if res.Plan.ProtectedCount != 2 || res.Plan.CandidateCount != 0 {
		t.Fatalf("counts = %+v", res.Plan)
	}
}

func TestTransitiveChartPinProtection(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			chart("chart-root", "acme-chart", "v2.0.0", 20),
			chart("chart-mid-old", "acme-chart", "v1.0.0", 20),
			chart("chart-mid-keep", "acme-chart", "v1.0.1", 20),
			img("pinned-img", "acme-img", "v1.0.0", 20),
			img("pinned-img-keep", "acme-img", "v1.0.1", 20),
			img("free-img", "acme-free", "v1.0.0", 20),
			img("free-img-keep", "acme-free", "v1.0.1", 20),
		},
		ChartPins: []ChartPin{
			{ChartArtifactID: "chart-root", PinnedArtifactID: "chart-mid-old"},
			{ChartArtifactID: "chart-mid-old", PinnedArtifactID: "pinned-img"},
		},
	}
	res := evaluateDefault(t, snap)
	if hasCandidate(res, "chart-mid-old") {
		t.Fatalf("chart-mid-old should be transitively protected via chart-root pin")
	}
	if hasCandidate(res, "pinned-img") {
		t.Fatalf("pinned-img should be transitively protected via chart-mid-old pin")
	}
	if !hasCandidate(res, "free-img") {
		t.Fatalf("unrelated free-img should remain a candidate")
	}
}

func TestPreservedExemption(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			img("preserved", "acme-widget", "v1.0.0", 20),
			img("keep", "acme-widget", "v1.0.1", 20),
		},
		PreservedArtifactIDs: []string{"preserved"},
	}
	res := evaluateDefault(t, snap)
	if hasCandidate(res, "preserved") {
		t.Fatalf("preserved artifact must not be a candidate")
	}
	if res.Plan.PreservedCount != 1 || res.Plan.CandidateCount != 0 {
		t.Fatalf("counts = %+v, want preserved=1 candidate=0", res.Plan)
	}
}

func TestSummaryCountsAndNoMutation(t *testing.T) {
	snap := Snapshot{
		Now: testNow(),
		Artifacts: []Artifact{
			img("cand", "acme-widget", "v1.0.0", 20),
			img("keep", "acme-widget", "v1.0.1", 20),
			img("promoted", "acme-other", "v1.0.0", 20),
			img("excluded", "acme-skip", "v1.0.0", 20),
			img("preserved", "acme-keep", "v1.0.0", 20),
		},
		ActivePromotions:     []ActivePromotion{{ArtifactID: "promoted", EnvironmentKey: "dev"}},
		PreservedArtifactIDs: []string{"preserved"},
	}
	cfg := DefaultConfig()
	cfg.ExcludedApps = []string{"acme-skip"}
	beforeArtifacts := append([]Artifact(nil), snap.Artifacts...)
	beforePromos := append([]ActivePromotion(nil), snap.ActivePromotions...)
	beforePreserved := append([]string(nil), snap.PreservedArtifactIDs...)

	res, err := Evaluate(cfg, snap)
	if err != nil {
		t.Fatalf("Evaluate: %v", err)
	}
	if !reflect.DeepEqual(snap.Artifacts, beforeArtifacts) ||
		!reflect.DeepEqual(snap.ActivePromotions, beforePromos) ||
		!reflect.DeepEqual(snap.PreservedArtifactIDs, beforePreserved) {
		t.Fatalf("Evaluate mutated its snapshot input")
	}
	if res.Plan.CandidateCount != int32(len(res.Candidates)) || res.Plan.CandidateCount != 1 {
		t.Fatalf("candidate count = %d, candidates = %d, want 1", res.Plan.CandidateCount, len(res.Candidates))
	}
	if res.Plan.ProtectedCount != 2 || res.Plan.ExcludedCount != 1 || res.Plan.PreservedCount != 1 {
		t.Fatalf("counts = %+v, want protected=2 excluded=1 preserved=1", res.Plan)
	}
	total := res.Plan.CandidateCount + res.Plan.ProtectedCount + res.Plan.ExcludedCount + res.Plan.PreservedCount
	if int(total) != len(snap.Artifacts) {
		t.Fatalf("summary total = %d, want %d", total, len(snap.Artifacts))
	}
	c := res.Candidates[0]
	if c.ArtifactID != "cand" || c.OwnerID != "acme-widget" || c.OwnerFullName != "acme-widget" ||
		c.Kind != repository.ArtifactKindImage || c.Version != "v1.0.0" ||
		c.StorageBackend != repository.StorageBackendGHCR ||
		c.TargetReference != "ghcr.io/acme/acme-widget:v1.0.0" || c.Reason == "" {
		t.Fatalf("candidate preview missing fields: %+v", c)
	}
}
