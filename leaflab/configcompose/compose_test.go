package configcompose

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
)

func composeHoldAt(lastReading, lastHeard time.Time) HoldState {
	return HoldState{LastReadingAt: &lastReading, BoardLastHeardAt: lastHeard}
}

func composedNames(sensors []*configpb.SensorConfig) []string {
	out := []string{}
	for _, s := range sensors {
		out = append(out, s.GetName())
	}
	return out
}

func TestHolds(t *testing.T) {
	now := time.Now()
	long := now.Add(-30 * 24 * time.Hour)

	assert.False(t, Holds(HoldState{BoardLastHeardAt: now}), "a stored row alone holds nothing")
	assert.True(t, Holds(composeHoldAt(now.Add(-time.Minute), now)))
	assert.False(t, Holds(composeHoldAt(now.Add(-time.Hour), now)))
	assert.True(t, Holds(composeHoldAt(long, long.Add(time.Minute))), "offline board is judged when last heard")
	slow := composeHoldAt(now.Add(-time.Hour), now)
	slow.PollInterval = 30 * time.Minute
	assert.True(t, Holds(slow), "a slow sensor is delivering within three intervals")
	assert.True(t, Holds(HoldState{ChangeWaiting: true}))
	assert.False(t, Holds(HoldState{ChangeWaiting: true, Retired: true}))
	assert.False(t, Holds(HoldState{ChangeWaiting: true, Rejected: true}))
}

func TestCompose_NameClashKeepsDeliveringSensor(t *testing.T) {
	now := time.Now()
	// The stale row has the higher sensor_id, which would win without readings.
	got := Compose(ComposeInput{
		Inventory: []InventorySensor{inv(0x23, "light", nil), inv(0x5c, "light", nil)},
		Holds:     map[int64]HoldState{0x23: composeHoldAt(now, now)},
	})
	require.Len(t, got, 1)
	assert.Equal(t, uint32(0x23), got[0].GetI2CAddress())
}

func TestCompose_HardwareClashKeepsDeliveringSensor(t *testing.T) {
	now := time.Now()
	live, stale := inv(0x23, "live", nil), inv(0x23, "stale", nil)
	live.SensorID, stale.SensorID = 1, 2
	got := Compose(ComposeInput{
		Inventory: []InventorySensor{stale, live},
		Holds:     map[int64]HoldState{1: composeHoldAt(now, now)},
	})
	assert.Equal(t, []string{"live"}, composedNames(got))
}

func TestCompose_ExcludesRetired_EvenWhenLastAccepted(t *testing.T) {
	retired := inv(0x5c, "gone", nil)
	retired.Retired = true
	got := Compose(ComposeInput{
		Inventory:    []InventorySensor{inv(0x23, "kept", nil), retired},
		LastAccepted: []*configpb.SensorConfig{cfg(0x23, "kept"), cfg(0x5c, "gone")},
	})
	assert.Equal(t, []string{"kept"}, composedNames(got))
}

func TestCompose_LaterRenameKeepsWaitingRewire(t *testing.T) {
	id := int64(0x23)
	got := Compose(ComposeInput{
		Inventory:    []InventorySensor{inv(0x23, "old", nil)},
		LastAccepted: []*configpb.SensorConfig{cfg(0x23, "old")},
		Changes: []DesiredChange{
			{ChangeID: 1, SensorID: &id, Field: FieldWiring, Value: &configpb.SensorConfig{I2CAddress: 0x5c}},
			{ChangeID: 2, SensorID: &id, Field: FieldName, Value: &configpb.SensorConfig{Name: "new"}},
		},
	})
	require.Len(t, got, 1)
	assert.Equal(t, "new", got[0].GetName())
	assert.Equal(t, uint32(0x5c), got[0].GetI2CAddress())
}

func TestPlanChanges_RecordsOnlyWhatDiffers(t *testing.T) {
	in := ComposeInput{
		Inventory:    []InventorySensor{inv(0x23, "a", nil), inv(0x5c, "b", nil)},
		LastAccepted: []*configpb.SensorConfig{cfg(0x23, "a"), cfg(0x5c, "b")},
	}
	got := PlanChanges(in, []*configpb.SensorConfig{cfg(0x23, "a"), cfg(0x5c, "b2")})
	require.Len(t, got, 1)
	assert.Equal(t, FieldName, got[0].Field)
	assert.Equal(t, int64(0x5c), *got[0].SensorID)

	moved := PlanChanges(in, []*configpb.SensorConfig{cfg(0x44, "a")})
	require.Len(t, moved, 1)
	assert.Equal(t, FieldWiring, moved[0].Field, "a name pushed at new hardware is a rewire")
	assert.Equal(t, int64(0x23), *moved[0].SensorID)
}

func TestSameSensors_IgnoresRegionAndOrder(t *testing.T) {
	a, b := cfg(0x23, "a"), cfg(0x5c, "b")
	placed := cfg(0x23, "a")
	placed.RegionId = 7
	assert.True(t, SameSensors([]*configpb.SensorConfig{a, b}, []*configpb.SensorConfig{b, placed}))
	other := cfg(0x23, "a")
	other.SensorType = firmwarepb.SensorType_SENSOR_TYPE_HUMIDITY
	assert.False(t, SameSensors([]*configpb.SensorConfig{a}, []*configpb.SensorConfig{other}))
}

// The board moved a name to another position and put a new sensor where it was.
func TestCompose_NameMovedOffAcceptedPositionKeepsBothSensors(t *testing.T) {
	now := time.Now()
	got := Compose(ComposeInput{
		Inventory:    []InventorySensor{inv(0x23, "newcomer", nil), inv(0x5c, "light", nil)},
		LastAccepted: []*configpb.SensorConfig{cfg(0x23, "light")},
		Holds: map[int64]HoldState{
			0x23: composeHoldAt(now, now),
			0x5c: composeHoldAt(now, now),
		},
	})
	assert.Equal(t, []string{"newcomer", "light"}, composedNames(got))
}

// A board that reports a name nobody gave it is corrected back to the accepted one.
func TestCompose_UnheldAcceptedNameOverridesBoardReportedName(t *testing.T) {
	got := Compose(ComposeInput{
		Inventory:    []InventorySensor{inv(0x23, "firmware-default", nil)},
		LastAccepted: []*configpb.SensorConfig{cfg(0x23, "light")},
	})
	assert.Equal(t, []string{"light"}, composedNames(got))
}
