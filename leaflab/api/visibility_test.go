package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// visibilityTestOwnedSince is the start of the history window used below.
var visibilityTestOwnedSince = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

func TestVisibleBoard_SeesAndClampRespectHistoryWindow(t *testing.T) {
	v := VisibleBoard{BoardID: 1, HistoryFrom: visibilityTestOwnedSince}
	before := visibilityTestOwnedSince.Add(-time.Hour)
	after := visibilityTestOwnedSince.Add(time.Hour)

	assert.False(t, v.Sees(before))
	assert.True(t, v.Sees(visibilityTestOwnedSince), "a read at the window start is inside it")
	assert.True(t, v.Sees(after))

	assert.Equal(t, visibilityTestOwnedSince, v.Clamp(before))
	assert.Equal(t, after, v.Clamp(after))
}

func TestVisibleBoard_ClampPeriodDropsPeriodsEndedBeforeWindow(t *testing.T) {
	v := VisibleBoard{BoardID: 1, HistoryFrom: visibilityTestOwnedSince}
	from := visibilityTestOwnedSince.Add(-3 * time.Hour)
	endedBefore := visibilityTestOwnedSince.Add(-time.Hour)
	endedAtStart := visibilityTestOwnedSince

	_, ok := v.ClampPeriod(from, &endedBefore)
	assert.False(t, ok, "a period that ended before the window is dropped")

	_, ok = v.ClampPeriod(from, &endedAtStart)
	assert.False(t, ok, "a period that ended exactly at the window start is dropped")

	got, ok := v.ClampPeriod(from, nil)
	require.True(t, ok, "an open period is kept")
	assert.Equal(t, visibilityTestOwnedSince, got, "an open period starts at the window start")
}

func TestVisibleBoard_ZeroHistoryFromIsFullHistory(t *testing.T) {
	v := VisibleBoard{BoardID: 1}
	ancient := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	assert.True(t, v.Sees(ancient))
	assert.Equal(t, ancient, v.Clamp(ancient))

	got, ok := v.ClampPeriod(ancient, &ancient)
	require.True(t, ok)
	assert.Equal(t, ancient, got)
}

// A owned, B (someone else's) under A, C owned under B: C's parent is not
// the caller's, so C is top level and its path does not name A or B.
func TestBuildVisibleRegions_ForeignParentTrimsPath(t *testing.T) {
	idA, idC := int64(10), int64(30)
	idB := int64(20)
	rows := []ownedRegionRow{
		{RegionID: idA, Name: "Shed"},
		{RegionID: idC, Name: "Bench", ParentID: &idB},
	}
	got := buildVisibleRegions(rows)

	require.Contains(t, got, idC)
	assert.Nil(t, got[idC].ParentID, "a foreign parent reads as top level")
	assert.Equal(t, []int64{idC}, got[idC].PathIDs)
	assert.Equal(t, "Bench", got[idC].Path)
	assert.NotContains(t, got[idC].Path, "Shed")
}

func TestBuildVisibleRegions_OwnedAncestorsFormPath(t *testing.T) {
	root, mid, leaf := int64(1), int64(2), int64(3)
	rows := []ownedRegionRow{
		{RegionID: root, Name: "Garden", OwnerDisplayName: "Alex"},
		{RegionID: mid, Name: "Bed", ParentID: &root},
		{RegionID: leaf, Name: "Row 1", ParentID: &mid},
	}
	got := buildVisibleRegions(rows)

	assert.Equal(t, []int64{root, mid, leaf}, got[leaf].PathIDs)
	assert.Equal(t, "Garden / Bed / Row 1", got[leaf].Path)
	require.NotNil(t, got[leaf].ParentID)
	assert.Equal(t, mid, *got[leaf].ParentID)
	assert.Equal(t, "Alex", got[root].OwnerDisplayName)
	assert.Nil(t, got[root].ParentID)
}

// The server helpers answer invisible, unknown and hidden sensors with one
// NotFound message, and never reveal which of the three it was.
func TestVisibleSensor_InvisibleAndHiddenLookLikeUnknown(t *testing.T) {
	repo := newFakeRepository()
	repo.users["alice-sub"] = 1
	repo.owners[100] = 1 // alice's board
	repo.owners[200] = 2 // bob's board
	repo.devices["dev-alice"] = 100
	repo.sensorBoards[500] = 100 // visible
	repo.sensorBoards[501] = 100 // hidden: retired before alice's ownership
	repo.hiddenSensors[501] = true
	repo.sensorBoards[502] = 200 // another owner's sensor
	srv := newOwnershipTestServer(repo, &fakePublisher{})
	ctx := claimsCtx("alice-sub")

	v, err := srv.visibleSensor(ctx, 500)
	require.NoError(t, err)
	assert.Equal(t, int64(100), v.BoardID)
	assert.Equal(t, "dev-alice", v.DeviceID)

	// The message names only the id the caller asked for, so the three
	// refusals differ solely in that id.
	for _, id := range []int64{501, 502, 999} {
		_, err := srv.visibleSensor(ctx, id)
		assert.Equal(t, codes.NotFound, status.Code(err), "sensor %d", id)
		assert.Equal(t, fmt.Sprintf("sensor %d not found", id), status.Convert(err).Message())
	}
}

func TestVisibleBoardAndRegion_NotOwnedIsNotFound(t *testing.T) {
	repo := newFakeRepository()
	repo.users["alice-sub"] = 1
	repo.owners[200] = 2
	repo.regions[7] = RegionIdentity{RegionID: 7, Name: "Bob's", OwnerLeaflabUserID: ptrInt64ForVisibility(2)}
	srv := newOwnershipTestServer(repo, &fakePublisher{})
	ctx := claimsCtx("alice-sub")

	_, err := srv.visibleBoard(ctx, 200)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, "board 200 not found", status.Convert(err).Message())

	_, err = srv.visibleRegion(ctx, 7)
	assert.Equal(t, codes.NotFound, status.Code(err))
	assert.Equal(t, "region 7 not found", status.Convert(err).Message())
}

func TestVisibleBoard_NoLeafLabUserSeesNothing(t *testing.T) {
	repo := newFakeRepository()
	repo.owners[100] = 1
	srv := newOwnershipTestServer(repo, &fakePublisher{})

	_, err := srv.visibleBoard(claimsCtx("stranger-sub"), 100)
	assert.Equal(t, codes.NotFound, status.Code(err))
}

func ptrInt64ForVisibility(v int64) *int64 { return &v }

// deviceCfgFilterEntry is an accepted config entry at the given bus address,
// behind the given mux channels (one hop per channel on mux 0x70).
func deviceCfgFilterEntry(name string, addr uint32, muxChannels ...uint32) *configpb.SensorConfig {
	sc := &configpb.SensorConfig{Name: name, I2CAddress: addr}
	for _, ch := range muxChannels {
		sc.MuxPath = append(sc.MuxPath, &configpb.MuxHop{MuxAddress: 0x70, MuxChannel: ch})
	}
	return sc
}

// deviceCfgFilterSensor is a board sensor with its current wiring and every name it has held.
func deviceCfgFilterSensor(id int64, addr uint32, names []string, muxChannels ...uint32) sensorConfigEvidence {
	inv := configcompose.InventorySensor{SensorID: id, I2CAddress: addr, Name: names[len(names)-1]}
	for _, ch := range muxChannels {
		inv.MuxPath = append(inv.MuxPath, &configpb.MuxHop{MuxAddress: 0x70, MuxChannel: ch})
	}
	return sensorConfigEvidence{SensorID: id, HasWiring: true, Wiring: inv, CurrentName: inv.Name, Names: names}
}

// TestConfigEntryHidden covers which accepted entries a non-full-history owner
// is shown. Sensor 1 is the owner's earlier-retired sensor in every case that
// has one; the others are visible.
func TestConfigEntryHidden(t *testing.T) {
	const retired, visible, other = int64(1), int64(2), int64(3)
	hidden := map[int64]bool{retired: true}

	tests := []struct {
		name       string
		entry      *configpb.SensorConfig
		evidence   []sensorConfigEvidence
		hidden     map[int64]bool
		wantHidden bool
	}{
		{
			name:       "retired sensor moved behind a mux, entry still at old position",
			entry:      deviceCfgFilterEntry("bh-a", 0x5c),
			evidence:   []sensorConfigEvidence{deviceCfgFilterSensor(retired, 0x5c, []string{"bh-a"}, 1)},
			hidden:     hidden,
			wantHidden: true,
		},
		{
			name:  "visible sensor now at the retired sensor's old position under another name",
			entry: deviceCfgFilterEntry("bh-a", 0x5c),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"bh-a"}, 1),
				deviceCfgFilterSensor(visible, 0x5c, []string{"bh-b"}),
			},
			hidden:     hidden,
			wantHidden: true,
		},
		{
			name:  "retired sensor renamed before retirement stays hidden under its old accepted name",
			entry: deviceCfgFilterEntry("bh-old", 0x5c),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"bh-old", "bh-new"}),
			},
			hidden:     hidden,
			wantHidden: true,
		},
		{
			name:  "renamed visible sensor at a reused position keeps its accepted name",
			entry: deviceCfgFilterEntry("bh-x", 0x5c),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"bh-old"}),
				deviceCfgFilterSensor(visible, 0x5c, []string{"bh-x", "bh-new"}),
			},
			hidden:     hidden,
			wantHidden: false,
		},
		{
			name:  "renamed visible sensor whose accepted name a retired sensor also held is hidden",
			entry: deviceCfgFilterEntry("bh-old", 0x5c),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"bh-old"}),
				deviceCfgFilterSensor(visible, 0x5c, []string{"bh-old", "bh-new"}),
			},
			hidden:     hidden,
			wantHidden: true,
		},
		{
			name:  "visible sensor that once held a retired sensor's name, moved onto its position, hides the entry",
			entry: deviceCfgFilterEntry("lux", 0x5c),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"lux"}),
				deviceCfgFilterSensor(visible, 0x5c, []string{"lux", "fresh"}),
			},
			hidden:     hidden,
			wantHidden: true,
		},
		{
			name:  "visible sensor now named the entry's name at its wiring keeps it despite a retired holder",
			entry: deviceCfgFilterEntry("lux", 0x5c),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"lux"}),
				deviceCfgFilterSensor(visible, 0x5c, []string{"fresh", "lux"}),
			},
			hidden:     hidden,
			wantHidden: false,
		},
		{
			name:  "visible sensor now named the entry's name at other wiring does not claim it from a retired holder",
			entry: deviceCfgFilterEntry("lux", 0x5c),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"lux"}),
				deviceCfgFilterSensor(visible, 0x23, []string{"lux"}),
			},
			hidden:     hidden,
			wantHidden: true,
		},
		{
			name:  "visible sensor at the same position with the same name is returned",
			entry: deviceCfgFilterEntry("bh-a", 0x5c),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"bh-a"}, 1),
				deviceCfgFilterSensor(visible, 0x5c, []string{"bh-a"}),
			},
			hidden:     hidden,
			wantHidden: false,
		},
		{
			name:  "visible sensor reusing a hidden sensor's name at its own position is returned",
			entry: deviceCfgFilterEntry("bh-a", 0x23),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"bh-a"}),
				deviceCfgFilterSensor(visible, 0x23, []string{"bh-a"}),
			},
			hidden:     hidden,
			wantHidden: false,
		},
		{
			name:  "hidden sensor added again under its old name and position is returned",
			entry: deviceCfgFilterEntry("bh-a", 0x5c),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"bh-a"}),
				deviceCfgFilterSensor(visible, 0x5c, []string{"bh-a"}),
			},
			hidden:     hidden,
			wantHidden: false,
		},
		{
			name:  "visible sensor's stale entry after it moved is returned",
			entry: deviceCfgFilterEntry("bh-b", 0x5c),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"bh-a"}),
				deviceCfgFilterSensor(visible, 0x23, []string{"bh-b"}),
			},
			hidden:     hidden,
			wantHidden: false,
		},
		{
			name:  "unrelated visible entry is returned",
			entry: deviceCfgFilterEntry("lux", 0x23),
			evidence: []sensorConfigEvidence{
				deviceCfgFilterSensor(retired, 0x5c, []string{"bh-a"}),
				deviceCfgFilterSensor(other, 0x23, []string{"lux"}),
			},
			hidden:     hidden,
			wantHidden: false,
		},
		{
			name:       "no name evidence and a hidden sensor at the entry's hardware hides it",
			entry:      deviceCfgFilterEntry("unknown", 0x5c),
			evidence:   []sensorConfigEvidence{deviceCfgFilterSensor(retired, 0x5c, []string{"bh-a"})},
			hidden:     hidden,
			wantHidden: true,
		},
		{
			name:       "accepted add no sensor has reported yet, at a free position beside a hidden sensor, is returned",
			entry:      deviceCfgFilterEntry("fresh", 0x23),
			evidence:   []sensorConfigEvidence{deviceCfgFilterSensor(retired, 0x5c, []string{"bh-a"})},
			hidden:     hidden,
			wantHidden: false,
		},
		{
			name:       "accepted add no sensor has reported yet, at a hidden sensor's position, is hidden",
			entry:      deviceCfgFilterEntry("fresh", 0x5c),
			evidence:   []sensorConfigEvidence{deviceCfgFilterSensor(retired, 0x5c, []string{"bh-a"})},
			hidden:     hidden,
			wantHidden: true,
		},
		{
			name:       "full-history owner hides nothing",
			entry:      deviceCfgFilterEntry("bh-a", 0x5c),
			evidence:   []sensorConfigEvidence{deviceCfgFilterSensor(retired, 0x5c, []string{"bh-a"})},
			hidden:     map[int64]bool{},
			wantHidden: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantHidden, configEntryHidden(tc.entry, tc.evidence, tc.hidden))
		})
	}
}

// TestConfigEntryHiddenPendingAndPastWiring covers a retired sensor's rename that reached the
// board without the manifest, and a visible sensor at a position a retired sensor never held.
func TestConfigEntryHiddenPendingAndPastWiring(t *testing.T) {
	const retired, visible = int64(1), int64(2)
	hidden := map[int64]bool{retired: true}
	inv := func(addr uint32) configcompose.InventorySensor {
		return configcompose.InventorySensor{I2CAddress: addr}
	}

	tests := []struct {
		name       string
		entry      *configpb.SensorConfig
		evidence   []sensorConfigEvidence
		wantHidden bool
	}{
		{
			name:  "retired sensor's pushed rename never reached the manifest, entry under the pushed name is hidden",
			entry: deviceCfgFilterEntry("lux", 0x5c),
			evidence: []sensorConfigEvidence{
				{SensorID: retired, HasWiring: true, Wiring: inv(0x5c), CurrentName: "gone",
					Names: []string{"gone"}, PendingNames: []string{"lux"},
					WiringHistory: []configcompose.InventorySensor{inv(0x5c)}},
				{SensorID: visible, HasWiring: true, Wiring: inv(0x24), CurrentName: "x",
					Names: []string{"lux", "x"}, WiringHistory: []configcompose.InventorySensor{inv(0x24)}},
			},
			wantHidden: true,
		},
		{
			name:  "visible sensor holding the name at a position the retired sensor never held is returned",
			entry: deviceCfgFilterEntry("light", 0x24),
			evidence: []sensorConfigEvidence{
				{SensorID: retired, HasWiring: true, Wiring: inv(0x5c), CurrentName: "shelf",
					Names: []string{"light", "shelf"}, WiringHistory: []configcompose.InventorySensor{inv(0x5c)}},
				{SensorID: visible, HasWiring: true, Wiring: inv(0x24), CurrentName: "kitchen",
					Names: []string{"light", "kitchen"}, WiringHistory: []configcompose.InventorySensor{inv(0x24)}},
			},
			wantHidden: false,
		},
		{
			name:  "hidden sensor formerly wired at the entry's position stays hidden",
			entry: deviceCfgFilterEntry("bh-a", 0x23),
			evidence: []sensorConfigEvidence{
				{SensorID: retired, HasWiring: true, Wiring: inv(0x5c), CurrentName: "bh-a",
					Names: []string{"bh-a"}, WiringHistory: []configcompose.InventorySensor{inv(0x23), inv(0x5c)}},
				{SensorID: visible, HasWiring: true, Wiring: inv(0x23), CurrentName: "bh-new",
					Names: []string{"bh-a", "bh-new"}, WiringHistory: []configcompose.InventorySensor{inv(0x23)}},
			},
			wantHidden: true,
		},
		{
			name:  "hidden sensor with an unrecorded past address cannot rule out the position, so the entry is hidden",
			entry: deviceCfgFilterEntry("light", 0x24),
			evidence: []sensorConfigEvidence{
				{SensorID: retired, HasWiring: true, Wiring: inv(0x5c), CurrentName: "shelf",
					Names: []string{"light", "shelf"}, WiringUnknown: true,
					WiringHistory: []configcompose.InventorySensor{inv(0x5c)}},
				{SensorID: visible, HasWiring: true, Wiring: inv(0x24), CurrentName: "kitchen",
					Names: []string{"light", "kitchen"}, WiringHistory: []configcompose.InventorySensor{inv(0x24)}},
			},
			wantHidden: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantHidden, configEntryHidden(tc.entry, tc.evidence, hidden))
		})
	}
}

// TestFilterDeviceConfigForCaller_RetiredEntryOmittedRestKept: the moved retired
// sensor's entry is left out of the response; the other entries and the version stay.
func TestFilterDeviceConfigForCaller_RetiredEntryOmittedRestKept(t *testing.T) {
	cfg := &configpb.DeviceConfig{
		Version: 7,
		Sensors: []*configpb.SensorConfig{
			deviceCfgFilterEntry("bh-a", 0x5c),
			deviceCfgFilterEntry("bh-b", 0x23),
		},
	}
	evidence := []sensorConfigEvidence{
		deviceCfgFilterSensor(1, 0x5c, []string{"bh-a"}, 1),
		deviceCfgFilterSensor(2, 0x23, []string{"bh-b"}),
	}
	got := filterDeviceConfigForCaller(cfg, evidence, map[int64]bool{1: true}, nil)

	require.EqualValues(t, 7, got.GetVersion())
	require.Len(t, got.GetSensors(), 1)
	assert.Equal(t, "bh-b", got.GetSensors()[0].GetName())
	require.Len(t, cfg.GetSensors(), 2, "the stored config is not modified")
}
