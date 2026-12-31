package main

import (
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
)

func disabledSensorInventory(id int64, name string, address uint32, channel uint32) configcompose.InventorySensor {
	inv := configcompose.InventorySensor{
		SensorID: id, Name: name, I2CAddress: address,
		SensorType: firmwarepb.SensorType(1), ChipType: configpb.ChipType_CHIP_TYPE_SHT3X,
	}
	if channel > 0 {
		inv.MuxPath = []*configpb.MuxHop{{MuxAddress: 0x70, MuxChannel: channel}}
	}
	return inv
}

func disabledSensorEntry(name string, address, channel uint32, enabled *bool) *configpb.SensorConfig {
	inv := disabledSensorInventory(0, name, address, channel)
	return &configpb.SensorConfig{
		Name: name, I2CAddress: address, MuxPath: inv.MuxPath,
		SensorType: inv.SensorType, ChipType: inv.ChipType, Enabled: enabled,
	}
}

// boardDetailDisabled is the sensor ids GetBoardDetail marks disabled.
func boardDetailDisabled(t *testing.T, inventory []configcompose.InventorySensor, accepted []*configpb.SensorConfig) []int64 {
	t.Helper()
	repo := newFakeRepository()
	repo.users[apiTokenTestSub] = 1
	repo.owners[100] = 1
	repo.boardIdentity[100] = BoardIdentity{DeviceID: "dev-100"}
	repo.inventory[100] = inventory
	for _, inv := range inventory {
		repo.sensorDetails[100] = append(repo.sensorDetails[100], SensorDetailRow{SensorID: inv.SensorID, Retired: inv.Retired})
	}
	if accepted != nil {
		repo.lastAccepted["dev-100"] = &configpb.DeviceConfig{Sensors: accepted}
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	resp, err := srv.GetBoardDetail(claimsCtx(apiTokenTestSub), &pb.GetBoardDetailRequest{BoardId: 100})
	require.NoError(t, err)
	require.Len(t, resp.Sensors, len(inventory))
	var out []int64
	for _, s := range resp.Sensors {
		if s.Disabled {
			out = append(out, s.SensorId)
		}
	}
	return out
}

func TestGetBoardDetail_DisabledFollowsTheLastAcceptedConfig(t *testing.T) {
	no, yes := false, true
	inventory := []configcompose.InventorySensor{
		disabledSensorInventory(1, "off", 0x44, 1),
		disabledSensorInventory(2, "on", 0x44, 2),
		disabledSensorInventory(3, "unset", 0x44, 3),
	}

	assert.Equal(t, []int64{1}, boardDetailDisabled(t, inventory, []*configpb.SensorConfig{
		disabledSensorEntry("off", 0x44, 1, &no),
		disabledSensorEntry("on", 0x44, 2, &yes),
		disabledSensorEntry("unset", 0x44, 3, nil),
	}))
	assert.Empty(t, boardDetailDisabled(t, inventory, nil), "no accepted config")
}

// Two sensors recorded at one position: only the one the config names is
// disabled, not the one it replaced.
func TestGetBoardDetail_DisabledMatchesByNameAtASharedPosition(t *testing.T) {
	no := false
	inventory := []configcompose.InventorySensor{
		disabledSensorInventory(1, "replaced", 0x44, 0),
		disabledSensorInventory(2, "current", 0x44, 0),
	}

	assert.Equal(t, []int64{2}, boardDetailDisabled(t, inventory,
		[]*configpb.SensorConfig{disabledSensorEntry("current", 0x44, 0, &no)}))
}

func TestGetBoardDetail_RetiredSensorIsNotMarkedDisabled(t *testing.T) {
	no := false
	retired := disabledSensorInventory(1, "gone", 0x44, 0)
	retired.Retired = true

	assert.Empty(t, boardDetailDisabled(t, []configcompose.InventorySensor{retired},
		[]*configpb.SensorConfig{disabledSensorEntry("gone", 0x44, 0, &no)}))
}
