package matrix

import (
	"errors"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	appmetapb "github.com/whale-net/everything/tools/appmeta/proto"
)

// --- Promotability guardrail (FR-5, NFR-12) --------------------------------

// TestBuild_ViaChartAppNeverTopLevelRow proves a VIA_CHART app is never a
// top-level Row (and so never a positional sibling of a PROMOTABLE row) --
// it is reachable only via its owning chart's Row.Children.
func TestBuild_ViaChartAppNeverTopLevelRow(t *testing.T) {
	charts := []*pb.Chart{
		{ChartId: "chart-1", Domain: "platform", FullName: "platform-web", AppIds: []string{"app-via-chart"}},
	}
	apps := []*pb.App{
		{AppId: "app-via-chart", Domain: "platform", FullName: "platform-web-api", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_CHART},
		{AppId: "app-standalone", Domain: "platform", FullName: "platform-worker", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_IMAGE},
	}
	environments := []*pb.Environment{{EnvironmentId: "e1", Key: "dev", Rank: 0}}
	columns := map[string]ColumnResult{"dev": {Env: environments[0], Resp: &pb.GetEnvironmentStateResponse{}}}

	m := Build(charts, apps, environments, columns)

	if len(m.Rows) != 2 {
		t.Fatalf("expected exactly 2 top-level rows (chart + standalone image), got %d: %+v", len(m.Rows), m.Rows)
	}
	for _, row := range m.Rows {
		if row.Kind == RowKindViaChartApp {
			t.Fatalf("a VIA_CHART row must never be top-level, found: %+v", row)
		}
		if row.FullName == "platform-web-api" {
			t.Fatalf("the VIA_CHART app rendered as a top-level row/sibling, which FR-5/NFR-12 forbids: %+v", row)
		}
	}

	// It IS reachable as a child of its owning chart's row.
	var chartRow *Row
	for _, row := range m.Rows {
		if row.Kind == RowKindChart {
			chartRow = row
		}
	}
	if chartRow == nil {
		t.Fatal("expected a chart row")
	}
	if len(chartRow.Children) != 1 || chartRow.Children[0].FullName != "platform-web-api" {
		t.Fatalf("expected the VIA_CHART app reachable only via the chart's Children, got %+v", chartRow.Children)
	}
}

// --- Drift rollup (FR-9) ----------------------------------------------------

func TestBuild_DriftRollup_ChartRowAndTotalAndSpecificEntry(t *testing.T) {
	charts := []*pb.Chart{
		{ChartId: "chart-1", Domain: "platform", FullName: "platform-web", AppIds: []string{"app-1"}},
	}
	apps := []*pb.App{
		{AppId: "app-1", Domain: "platform", FullName: "platform-web-api", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_CHART},
	}
	environments := []*pb.Environment{{EnvironmentId: "e1", Key: "prod", Rank: 10}}
	columns := map[string]ColumnResult{
		"prod": {
			Env: environments[0],
			Resp: &pb.GetEnvironmentStateResponse{
				Entries: []*pb.EnvironmentStateEntry{
					{
						Artifact: &pb.Artifact{ChartId: "chart-1", Version: "v2.0.0"},
						Drift: []*pb.DriftEntry{
							{AppId: "app-1", AppFullName: "platform-web-api", ChartPinnedDigest: "sha256:pinned", PromotedDigest: "sha256:override"},
						},
					},
				},
			},
		},
	}

	m := Build(charts, apps, environments, columns)

	var chartRow *Row
	for _, row := range m.Rows {
		if row.Kind == RowKindChart {
			chartRow = row
		}
	}
	if chartRow == nil || !chartRow.AnyDrift {
		t.Fatalf("expected the chart row to be marked AnyDrift, got %+v", chartRow)
	}

	if got := m.TotalDrift(); got != 1 {
		t.Fatalf("TotalDrift() = %d, want 1", got)
	}

	driftRows := m.DriftRows()
	if len(driftRows) != 1 {
		t.Fatalf("DriftRows() len = %d, want 1: %+v", len(driftRows), driftRows)
	}
	dr := driftRows[0]
	if dr.AppFullName != "platform-web-api" || dr.AppID != "app-1" {
		t.Errorf("DriftRows() must identify the SPECIFIC drifted entry, got %+v", dr)
	}
	if dr.ChartFullName != "platform-web" {
		t.Errorf("expected the drift row to name its owning chart, got %+v", dr)
	}

	// FR-9 consistency: the dashboard/drift-audit headline count is the same
	// literal function call in both places -- this proves the count and the
	// per-entry count for a single-drift case agree.
	if m.TotalDrift() != len(driftRows) {
		t.Errorf("TotalDrift()=%d disagrees with len(DriftRows())=%d for a single-entry case", m.TotalDrift(), len(driftRows))
	}
}

// --- Empty/failure states (NFR-6) -------------------------------------------

func TestBuild_ColumnError_NeverRendersAsNotPromoted(t *testing.T) {
	charts := []*pb.Chart{{ChartId: "chart-1", Domain: "platform", FullName: "platform-web"}}
	environments := []*pb.Environment{{EnvironmentId: "e1", Key: "prod", Rank: 10}}
	columns := map[string]ColumnResult{
		"prod": {Env: environments[0], Err: errors.New("simulated GetEnvironmentState failure")},
	}

	m := Build(charts, nil, environments, columns)

	if len(m.Rows) != 1 {
		t.Fatalf("expected 1 row, got %d", len(m.Rows))
	}
	cell := m.Rows[0].Cells[0]
	if cell.ColumnErr == nil {
		t.Fatal("expected the cell to carry the column error explicitly")
	}
	if cell.Entry != nil {
		t.Fatal("a failed column must never carry a non-nil Entry")
	}
	// The distinguishing signal a template branches on: ColumnErr set is a
	// DIFFERENT state than Entry == nil && ColumnErr == nil ("legitimately
	// not promoted") -- prove they're distinguishable, not conflated.
	notPromotedButHealthy := &Cell{EnvKey: "prod"}
	if (cell.ColumnErr != nil) == (notPromotedButHealthy.ColumnErr != nil) {
		t.Fatal("an error cell and a legitimate not-promoted cell must be distinguishable via ColumnErr")
	}

	if len(m.ColumnErrors) != 1 {
		t.Fatalf("expected buildErr to also be summarized in Matrix.ColumnErrors, got %+v", m.ColumnErrors)
	}
}

func TestBuild_BinaryToolApp_StandaloneBinaryRow(t *testing.T) {
	apps := []*pb.App{
		{AppId: "cli-1", Domain: "tools", FullName: "tools-app-registry", AppType: "cli", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE},
		{AppId: "cli-2", Domain: "tools", FullName: "tools-release_helper_go", AppType: "cli", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_IMAGE},
		{AppId: "none-app", Domain: "demo", FullName: "demo-build-only", AppType: "job", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE},
	}
	environments := []*pb.Environment{{EnvironmentId: "e1", Key: "dev", Rank: 0}}
	columns := map[string]ColumnResult{"dev": {Env: environments[0], Resp: &pb.GetEnvironmentStateResponse{}}}

	m := Build(nil, apps, environments, columns)

	if len(m.Rows) != 2 {
		t.Fatalf("expected 2 rows for binary tools (build-only job excluded), got %d: %+v", len(m.Rows), m.Rows)
	}
	for _, row := range m.Rows {
		if row.Kind != RowKindStandaloneBinary {
			t.Errorf("expected row %s to have Kind=RowKindStandaloneBinary, got %v", row.FullName, row.Kind)
		}
	}
}

// --- IsDeployable (#773) ----------------------------------------------------

// TestIsDeployable mirrors Build's own row-inclusion rule above: a
// DEPLOY_UNIT_CHART or DEPLOY_UNIT_IMAGE app, or a cli/binary tool
// regardless of deploy_unit, is deployable; a DEPLOY_UNIT_NONE app that
// isn't a binary tool (the "build-only job", same fixture Build already
// excludes from the matrix entirely) is not -- app detail's
// version-by-environment section has nothing to show for it.
func TestIsDeployable(t *testing.T) {
	tests := []struct {
		name string
		app  *pb.App
		want bool
	}{
		{"via-chart app", &pb.App{DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_CHART}, true},
		{"standalone image app", &pb.App{DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_IMAGE}, true},
		{"cli tool, deploy_unit none", &pb.App{AppType: "cli", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE}, true},
		{"binary tool, deploy_unit none", &pb.App{AppType: "binary", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE}, true},
		{"build-only job, deploy_unit none", &pb.App{AppType: "job", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_NONE}, false},
		{"unspecified deploy_unit, non-binary app_type", &pb.App{AppType: "worker", DeployUnit: appmetapb.DeployUnit_DEPLOY_UNIT_UNSPECIFIED}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsDeployable(tc.app); got != tc.want {
				t.Errorf("IsDeployable(%+v) = %v, want %v", tc.app, got, tc.want)
			}
		})
	}
}

func TestApplyFirmwareRatchet_BadgesBelowRatchetCellsWithAcker(t *testing.T) {
	cell := func(env, v string) *Cell {
		return &Cell{EnvKey: env, Entry: &pb.EnvironmentStateEntry{Artifact: &pb.Artifact{Version: v}}}
	}
	dev, prod := cell("dev", "b2"), cell("prod", "b7")
	promos := []*pb.Promotion{
		{EnvironmentKey: "prod", Version: "b9", ValidTo: 4},
		{EnvironmentKey: "prod", Version: "b7", ValidTo: 0, AntiRollbackAcknowledged: true, AntiRollbackAcknowledgedBy: "alice"},
	}
	ApplyFirmwareRatchet([]*Cell{dev, prod}, promos)
	if dev.BelowRatchet != 9 || prod.BelowRatchet != 9 || prod.AckBy != "alice" || dev.AckBy != "" {
		t.Fatalf("unexpected: dev=%+v prod=%+v", dev, prod)
	}
	ok := cell("prod", "b9")
	ApplyFirmwareRatchet([]*Cell{ok}, promos)
	if ok.BelowRatchet != 0 {
		t.Fatalf("b9 is at the ratchet, must not badge: %+v", ok)
	}
}
