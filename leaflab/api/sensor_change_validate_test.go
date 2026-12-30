package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/configcompose"
)

const (
	refusalHumidity = firmwarepb.SensorType_SENSOR_TYPE_HUMIDITY
	refusalBH1750   = configpb.ChipType_CHIP_TYPE_BH1750
)

// refusalHeard is when the offline board of these cases was last heard from.
var refusalHeard = time.Now().Add(-7 * 24 * time.Hour)

// refusalSensor adds a stored sensor whose last reading came silentFor before
// the board was last heard.
func refusalSensor(in *configcompose.ComposeInput, id int64, name string, address uint32, silentFor time.Duration) {
	in.Inventory = append(in.Inventory, configcompose.InventorySensor{
		SensorID: id, Name: name, SensorType: refusalTemp, ChipType: refusalSHT3x, I2CAddress: address,
	})
	if in.Holds == nil {
		in.Holds = map[int64]configcompose.HoldState{}
	}
	last := refusalHeard.Add(-silentFor)
	in.Holds[id] = configcompose.HoldState{LastReadingAt: &last, BoardLastHeardAt: refusalHeard}
}

// refusalBoardOf has n delivering sensors s1..sn at addresses 0x01..n.
func refusalBoardOf(n int) configcompose.ComposeInput {
	var in configcompose.ComposeInput
	for i := 1; i <= n; i++ {
		refusalSensor(&in, int64(i), fmt.Sprintf("s%d", i), uint32(i), 0)
	}
	return in
}

func refusalMux(channel uint32) *pb.AddSensorChipRequest {
	return &pb.AddSensorChipRequest{Mux: &configpb.MuxHop{MuxAddress: 0x70, MuxChannel: channel}}
}

func refusalAdd(address uint32, chip configpb.ChipType, sensors ...*pb.ChipSensorName) *pb.AddSensorChipRequest {
	return &pb.AddSensorChipRequest{I2CAddress: address, ChipType: chip, Sensors: sensors}
}

func validateRefusalAdd(t *testing.T, in configcompose.ComposeInput, req *pb.AddSensorChipRequest) error {
	t.Helper()
	sub, err := addChipSubmission(req)
	if err != nil {
		return err
	}
	_, err = ValidateSensorChange(in, sub)
	return err
}

func TestValidateSensorChange_Refusals(t *testing.T) {
	behindMux := refusalAdd(0x01, refusalSHT3x, refusalNew("behind"))
	behindMux.Mux = refusalMux(2).Mux

	waiting := func(value *configpb.SensorConfig) configcompose.ComposeInput {
		in := refusalBoardOf(1)
		in.Changes = []configcompose.DesiredChange{{ChangeID: 1, Field: configcompose.FieldAdd, Value: value}}
		return in
	}
	pendingAdd := &configpb.SensorConfig{Name: "queued", SensorType: refusalTemp, ChipType: refusalSHT3x, I2CAddress: 0x20}

	full := refusalBoardOf(configcompose.MaxBoardSensors - 1)
	full.Changes = []configcompose.DesiredChange{{ChangeID: 1, Field: configcompose.FieldAdd, Value: pendingAdd}}

	unknownChip := refusalBoardOf(1)
	unknownChip.Inventory[0].ChipType = 0

	cases := []struct {
		name   string
		in     configcompose.ComposeInput
		req    *pb.AddSensorChipRequest
		reason RefusalReason // "" = accepted
		text   string        // the sensor or limit at fault
	}{
		{name: "free name and hardware", in: refusalBoardOf(1), req: refusalAdd(0x20, refusalSHT3x, refusalNew("new"))},
		{name: "other measurement of the same chip", in: refusalBoardOf(1),
			req: refusalAdd(0x01, refusalSHT3x, &pb.ChipSensorName{Name: "new", SensorType: refusalHumidity})},
		{name: "longest name", in: refusalBoardOf(1),
			req: refusalAdd(0x20, refusalSHT3x, refusalNew(strings.Repeat("n", configcompose.MaxSensorNameBytes)))},
		{name: "name too long", in: refusalBoardOf(1),
			req:    refusalAdd(0x20, refusalSHT3x, refusalNew(strings.Repeat("n", configcompose.MaxSensorNameBytes+1))),
			reason: RefusalNameTooLong, text: "31 bytes"},
		{name: "held name", in: refusalBoardOf(1), req: refusalAdd(0x20, refusalSHT3x, refusalNew("s1")),
			reason: RefusalNameHeld, text: `"s1" (sensor 1)`},
		{name: "name given twice", in: refusalBoardOf(1),
			req: refusalAdd(0x20, refusalSHT3x, refusalNew("dup"),
				&pb.ChipSensorName{Name: "dup", SensorType: refusalHumidity}),
			reason: RefusalNameHeld, text: `"dup"`},
		{name: "same measurement on held hardware", in: refusalBoardOf(1), req: refusalAdd(0x01, refusalSHT3x, refusalNew("new")),
			reason: RefusalHardwareHeld, text: `"s1"`},
		{name: "other chip type on held hardware", in: refusalBoardOf(1),
			req:    refusalAdd(0x01, refusalBH1750, &pb.ChipSensorName{Name: "lux", SensorType: refusalHumidity}),
			reason: RefusalHardwareHeld, text: `"s1"`},
		{name: "two new sensors for one measurement", in: refusalBoardOf(1),
			req:    refusalAdd(0x20, refusalSHT3x, refusalNew("one"), refusalNew("two")),
			reason: RefusalHardwareHeld, text: `"one" and "two"`},
		{name: "address direct and behind a mux", in: refusalBoardOf(1), req: behindMux,
			reason: RefusalAddressSplit, text: "0x01"},
		{name: "total capacity", in: refusalBoardOf(configcompose.MaxBoardSensors),
			req:    refusalAdd(0x20, refusalBH1750, refusalNew("new")),
			reason: RefusalCapacity, text: "16 sensors"},
		{name: "chip type capacity", in: refusalBoardOf(configcompose.MaxChipsPerType),
			req:    refusalAdd(0x20, refusalSHT3x, refusalNew("new")),
			reason: RefusalCapacity, text: "8 SHT3X chips"},
		{name: "another chip type still fits", in: refusalBoardOf(configcompose.MaxChipsPerType),
			req: refusalAdd(0x20, refusalBH1750, refusalNew("new"))},
		{name: "holding sensor would be left out", in: unknownChip, req: refusalAdd(0x20, refusalSHT3x, refusalNew("new")),
			reason: RefusalSensorLeftOut, text: `"s1"`},

		{name: "waiting add holds its name", in: waiting(pendingAdd), req: refusalAdd(0x21, refusalSHT3x, refusalNew("queued")),
			reason: RefusalNameHeld, text: `"queued" (waiting for the board)`},
		{name: "waiting add holds its hardware", in: waiting(pendingAdd), req: refusalAdd(0x20, refusalSHT3x, refusalNew("new")),
			reason: RefusalHardwareHeld, text: `"queued"`},
		{name: "waiting add counts to capacity", in: full, req: refusalAdd(0x21, refusalBH1750, refusalNew("new")),
			reason: RefusalCapacity, text: "16 sensors"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := validateRefusalAdd(t, c.in, c.req)
			if c.reason == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, string(c.reason), refusalReasonOf(err), "err: %v", err)
			assert.Contains(t, status.Convert(err).Message(), c.text)
		})
	}
}

func TestValidateSensorChange_CascadedMux(t *testing.T) {
	in := refusalBoardOf(1)
	sub, err := pushSubmission(in, &pb.PushDeviceConfigRequest{
		Sensors: []*configpb.SensorConfig{{Name: "deep", I2CAddress: 0x20, MuxPath: []*configpb.MuxHop{
			{MuxAddress: 0x70}, {MuxAddress: 0x71},
		}}},
	})
	require.NoError(t, err)
	_, err = ValidateSensorChange(in, sub)
	assert.Equal(t, string(RefusalCascadedMux), refusalReasonOf(err), "err: %v", err)
	assert.Contains(t, status.Convert(err).Message(), `"deep"`)
}

func TestValidateSensorChange_Rewire(t *testing.T) {
	in := refusalBoardOf(2)
	rewire := func(address uint32, mux *configpb.MuxHop) error {
		sub, err := rewireSubmission(in, &pb.RewireChipRequest{SensorId: 1, I2CAddress: address, Mux: mux})
		if err != nil {
			return err
		}
		_, err = ValidateSensorChange(in, sub)
		return err
	}

	assert.NoError(t, rewire(0x20, nil))
	assert.Equal(t, string(RefusalHardwareHeld), refusalReasonOf(rewire(0x02, nil)))
	assert.Equal(t, string(RefusalAddressSplit), refusalReasonOf(rewire(0x02, &configpb.MuxHop{MuxAddress: 0x70})))
}

// The same clash is held or not by how long the sensor had been silent when its
// offline board was last heard from, however long ago that was.
func TestValidateSensorChange_OfflineBoardJudgedAsOfLastHeard(t *testing.T) {
	board := func(silentFor time.Duration) configcompose.ComposeInput {
		in := refusalBoardOf(1)
		refusalSensor(&in, 2, "wanted", 0x30, silentFor)
		return in
	}
	add := refusalAdd(0x20, refusalSHT3x, refusalNew("wanted"))

	err := validateRefusalAdd(t, board(time.Minute), add)
	assert.Equal(t, string(RefusalNameHeld), refusalReasonOf(err), "err: %v", err)

	err = validateRefusalAdd(t, board(time.Hour), add)
	assert.Equal(t, []int64{2}, refusalRetireIDs(err), "err: %v", err)
}

func refusalRetireIDs(err error) []int64 {
	var ids []int64
	for _, d := range status.Convert(err).Details() {
		if consent, ok := d.(*pb.RetireConsentRequired); ok {
			for _, s := range consent.Sensors {
				ids = append(ids, s.SensorId)
			}
		}
	}
	return ids
}

// A stored row, and a retired sensor, hold nothing: the first is retired by
// consent and the second is free outright.
func TestValidateSensorChange_StaleAndRetiredRowsHoldNothing(t *testing.T) {
	in := refusalBoardOf(1)
	in.Inventory = append(in.Inventory, configcompose.InventorySensor{
		SensorID: 2, Name: "old", SensorType: refusalTemp, ChipType: refusalSHT3x, I2CAddress: 0x30})
	add := refusalAdd(0x31, refusalSHT3x, refusalNew("old"))

	err := validateRefusalAdd(t, in, add)
	assert.Equal(t, []int64{2}, refusalRetireIDs(err), "err: %v", err)

	add.RetireSensorIds = []int64{2}
	require.NoError(t, validateRefusalAdd(t, in, add))

	add.RetireSensorIds = nil
	in.Inventory[1].Retired = true
	require.NoError(t, validateRefusalAdd(t, in, add))
}

// The name a waiting rename asks for is in use, and so is the one the board
// still reports.
func TestValidateSensorChange_UnreportedRename(t *testing.T) {
	in := refusalBoardOf(2)
	id := int64(1)
	in.Changes = []configcompose.DesiredChange{{ChangeID: 1, SensorID: &id, Field: configcompose.FieldName,
		Value: &configpb.SensorConfig{Name: "canopy"}}}
	for _, name := range []string{"canopy", "s1"} {
		_, err := ValidateSensorChange(in, renameSubmission(&pb.RenameSensorRequest{SensorId: 2, Name: name}))
		assert.Equal(t, string(RefusalNameHeld), refusalReasonOf(err), "%s: %v", name, err)
	}
}

// refusalServer is an owned board with one sensor, "a.b", named before names
// were restricted.
func refusalServer() (*LeafLabAPIServer, *fakeRepository, *fakePublisher) {
	repo := newFakeRepository()
	repo.users["owner-sub"] = 1
	repo.users["admin-sub"] = 2
	repo.admins[2] = true
	repo.owners[100] = 1
	repo.devices["refusal-board"] = 100
	repo.sensorBoards[10] = 100
	repo.inventory = map[int64][]configcompose.InventorySensor{100: {
		{SensorID: 10, Name: "a.b", SensorType: refusalTemp, ChipType: refusalSHT3x, I2CAddress: 0x23},
	}}
	pub := &fakePublisher{}
	return newOwnershipTestServer(repo, pub), repo, pub
}

// refusalWrites submits name by each of the routes that names a sensor.
func refusalWrites(srv *LeafLabAPIServer, ctx context.Context, name string) map[string]error {
	_, rename := srv.RenameSensor(ctx, &pb.RenameSensorRequest{SensorId: 10, Name: name})
	_, push := srv.PushDeviceConfig(ctx, &pb.PushDeviceConfigRequest{DeviceId: "refusal-board",
		Sensors: []*configpb.SensorConfig{{I2CAddress: 0x23, Name: name}}})
	_, add := srv.AddSensorChip(ctx, &pb.AddSensorChipRequest{BoardId: 100, ChipType: refusalSHT3x,
		I2CAddress: 0x44, Sensors: []*pb.ChipSensorName{refusalNew(name)}})
	return map[string]error{"RenameSensor": rename, "PushDeviceConfig": push, "AddSensorChip": add}
}

func TestSensorChangeServer_ReservedNameCharacters(t *testing.T) {
	for _, char := range []string{".", "/", "+", "#"} {
		srv, repo, pub := refusalServer()
		for route, err := range refusalWrites(srv, claimsCtx("owner-sub"), "bad"+char+"name") {
			assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s %q", route, char)
			assert.Equal(t, string(RefusalNameInvalid), refusalReasonOf(err), "%s %q", route, char)
		}
		assert.Empty(t, repo.renamedSensors)
		assert.Empty(t, repo.insertedConfigs)
		assert.Empty(t, pub.published)
	}
}

// Sending a sensor its own name again is not giving it one.
func TestSensorChangeServer_PushKeepsAnExistingName(t *testing.T) {
	srv, _, pub := refusalServer()
	_, err := srv.PushDeviceConfig(claimsCtx("owner-sub"), &pb.PushDeviceConfigRequest{DeviceId: "refusal-board",
		Sensors: []*configpb.SensorConfig{{I2CAddress: 0x23, Name: "a.b", PollIntervalMs: 5000}}})
	require.NoError(t, err)
	assert.Len(t, pub.published, 1)
}

func TestSensorChangeServer_NonOwnerReason(t *testing.T) {
	srv, repo, pub := refusalServer()
	errs := refusalWrites(srv, claimsCtx("admin-sub"), "fine")
	_, errs["RewireChip"] = srv.RewireChip(claimsCtx("admin-sub"), &pb.RewireChipRequest{SensorId: 10, I2CAddress: 0x44})
	for route, err := range errs {
		assert.Equal(t, codes.PermissionDenied, status.Code(err), route)
		assert.Equal(t, string(RefusalNotOwner), refusalReasonOf(err), route)
	}
	assert.Empty(t, repo.renamedSensors)
	assert.Empty(t, repo.insertedConfigs)
	assert.Empty(t, pub.published)
}

// Add and rewire run the refusals before anything else.
func TestSensorChangeServer_AddAndRewireRefuse(t *testing.T) {
	srv, _, _ := refusalServer()
	ctx := claimsCtx("owner-sub")

	// The fake board's sensor is stored but has never delivered.
	_, err := srv.AddSensorChip(ctx, &pb.AddSensorChipRequest{BoardId: 100, ChipType: refusalSHT3x,
		I2CAddress: 0x23, Sensors: []*pb.ChipSensorName{refusalNew("new")}})
	assert.Equal(t, []int64{10}, refusalRetireIDs(err), "err: %v", err)

	_, err = srv.RewireChip(ctx, &pb.RewireChipRequest{SensorId: 10, I2CAddress: 0x80})
	assert.Equal(t, string(RefusalInvalidArgument), refusalReasonOf(err), "err: %v", err)

	resp, err := srv.RewireChip(ctx, &pb.RewireChipRequest{SensorId: 10, I2CAddress: 0x44})
	require.NoError(t, err)
	assert.Equal(t, int64(1), resp.ChangeId)
}
