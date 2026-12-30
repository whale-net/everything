//go:build integration

// Real-Postgres coverage for AddSensorChip and RewireChip: what is stored and
// what config the board is sent.
package main

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
)

type submitCapture struct {
	sent []*configpb.DeviceConfig
	down bool
}

func (c *submitCapture) Publish(_ context.Context, _, _ string, body interface{}) error {
	if c.down {
		return errors.New("broker unavailable")
	}
	cfg := &configpb.DeviceConfig{}
	if err := proto.Unmarshal(body.([]byte), cfg); err != nil {
		return err
	}
	c.sent = append(c.sent, cfg)
	return nil
}

type submitBoard struct {
	*ownerPushBoard
	pub *submitCapture
}

const (
	submitHumidity = firmwarepb.SensorType_SENSOR_TYPE_HUMIDITY
	submitLux      = firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE
)

// newSubmitBoard is an owned board with a delivering BH1750 sensor "light" at
// 0x23, and a chip catalog of BH1750 and SHT3x.
func newSubmitBoard(t *testing.T) *submitBoard {
	t.Helper()
	b := &submitBoard{ownerPushBoard: newOwnerPushBoard(t), pub: &submitCapture{}}
	b.srv = NewLeafLabAPIServer(b.srv.repo, b.pub, slog.Default())
	b.catalogChip("BH1750", []string{"illuminance"}, 0x23, 0x5c)
	b.catalogChip("SHT3x", []string{"temperature", "humidity"}, 0x44, 0x45)
	b.chipSensor("light", "illuminance", "BH1750", 0x23)
	return b
}

func (b *submitBoard) catalogChip(name string, types []string, addresses ...int) {
	b.t.Helper()
	b.refusalExec(`INSERT INTO sensor_chip (name) VALUES ($1) ON CONFLICT (name) DO NOTHING`, name)
	for _, typeName := range types {
		seedSensorType(b.t, b.pool, typeName)
		b.refusalExec(`INSERT INTO sensor_chip_type (sensor_chip_id, sensor_type_id)
			SELECT c.sensor_chip_id, st.sensor_type_id FROM sensor_chip c, sensor_type st
			WHERE c.name = $1 AND st.name = $2 ON CONFLICT DO NOTHING`, name, typeName)
	}
	for i, address := range addresses {
		b.refusalExec(`INSERT INTO sensor_chip_address (sensor_chip_id, i2c_address, is_default)
			SELECT sensor_chip_id, $2, $3 FROM sensor_chip WHERE name = $1 ON CONFLICT DO NOTHING`, name, address, i == 0)
	}
}

// chipSensor seeds a reported sensor that is delivering readings.
func (b *submitBoard) chipSensor(name, typeName, chip string, address int) int64 {
	b.t.Helper()
	var id int64
	require.NoError(b.t, b.pool.QueryRow(context.Background(), `
		INSERT INTO sensor (board_id, sensor_type_id, name, unit, i2c_address, sensor_chip_id)
		VALUES ($1, $2, $3, 'unit', $4, (SELECT sensor_chip_id FROM sensor_chip WHERE name = $5))
		RETURNING sensor_id`, b.boardID, seedSensorType(b.t, b.pool, typeName), name, address, chip).Scan(&id))
	b.reading(id)
	return id
}

// acceptedConfig makes the board's current sensors its accepted config.
func (b *submitBoard) acceptedConfig() {
	b.t.Helper()
	b.push()
	b.refusalExec(`UPDATE device_config SET accepted = TRUE WHERE board_id = $1`, b.boardID)
}

func (b *submitBoard) lastSent() map[string]*configpb.SensorConfig {
	b.t.Helper()
	require.NotEmpty(b.t, b.pub.sent)
	cfg := b.pub.sent[len(b.pub.sent)-1]
	out := map[string]*configpb.SensorConfig{}
	for _, s := range cfg.GetSensors() {
		out[s.GetName()] = s
	}
	require.Len(b.t, out, len(cfg.GetSensors()), "duplicate names in %v", cfg)
	return out
}

func assertWired(t *testing.T, s *configpb.SensorConfig, address uint32, mux ...uint32) {
	t.Helper()
	require.NotNil(t, s)
	assert.Equal(t, address, s.GetI2CAddress(), "%s address", s.GetName())
	var got []uint32
	for _, h := range s.GetMuxPath() {
		got = append(got, h.GetMuxAddress(), h.GetMuxChannel())
	}
	assert.Equal(t, mux, got, "%s mux", s.GetName())
}

func (b *submitBoard) addSHT3x(address uint32, sensors ...*pb.ChipSensorName) int64 {
	b.t.Helper()
	res, err := b.srv.AddSensorChip(b.ctx, &pb.AddSensorChipRequest{BoardId: b.boardID, ChipType: refusalSHT3x,
		I2CAddress: address, Sensors: sensors})
	require.NoError(b.t, err)
	return res.ChangeId
}

func (b *submitBoard) rewire(sensorID int64, address uint32, mux *configpb.MuxHop) int64 {
	b.t.Helper()
	res, err := b.srv.RewireChip(b.ctx, &pb.RewireChipRequest{SensorId: sensorID, I2CAddress: address, Mux: mux})
	require.NoError(b.t, err)
	return res.ChangeId
}

// openValues counts the wanted values of a change that are still carried.
func (b *submitBoard) openValues(changeID int64) (n int) {
	b.t.Helper()
	require.NoError(b.t, b.pool.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM sensor_desired_change WHERE sensor_change_id = $1 AND valid_to IS NULL`,
		changeID).Scan(&n))
	return n
}

func TestSubmitSensorChange_AddLeavesExistingSensorsIntact(t *testing.T) {
	b := newSubmitBoard(t)
	b.acceptedConfig()
	before := b.lastSent()["light"]

	changeID := b.addSHT3x(0x44, refusalNew("air"), &pb.ChipSensorName{Name: "damp", SensorType: submitHumidity})

	sent := b.lastSent()
	require.Len(t, sent, 3)
	assert.True(t, proto.Equal(before, sent["light"]), "existing sensor changed: %v -> %v", before, sent["light"])
	for name, sensorType := range map[string]firmwarepb.SensorType{"air": refusalTemp, "damp": submitHumidity} {
		assertWired(t, sent[name], 0x44)
		assert.Equal(t, sensorType, sent[name].GetSensorType())
		assert.Equal(t, refusalSHT3x, sent[name].GetChipType())
	}

	// The record, its wanted values and its config version are stored together.
	var kind, chip, submitted string
	var address int
	var version int64
	require.NoError(t, b.pool.QueryRow(context.Background(), `
		SELECT kind, chip_type, i2c_address, first_sent_version, sensors::text
		FROM sensor_change WHERE sensor_change_id = $1`, changeID).Scan(&kind, &chip, &address, &version, &submitted))
	assert.Equal(t, []any{"add", "SHT3x", 0x44}, []any{kind, chip, address})
	assert.Equal(t, int64(b.pub.sent[len(b.pub.sent)-1].GetVersion()), version)
	assert.Contains(t, submitted, `"damp"`)
	assert.Equal(t, 2, b.openValues(changeID))
}

func TestSubmitSensorChange_AddRefusesWhatTheChipCannotDo(t *testing.T) {
	b := newSubmitBoard(t)
	for name, req := range map[string]*pb.AddSensorChipRequest{
		"measurement": {ChipType: refusalSHT3x, Sensors: []*pb.ChipSensorName{{Name: "x", SensorType: submitLux}}},
		"chip":        {ChipType: configpb.ChipType_CHIP_TYPE_CCS811, Sensors: []*pb.ChipSensorName{refusalNew("x")}},
	} {
		req.BoardId, req.I2CAddress = b.boardID, 0x44
		_, err := b.srv.AddSensorChip(b.ctx, req)
		assert.Equal(t, codes.InvalidArgument, status.Code(err), "%s: %v", name, err)
	}
	b.assertNothingSaved()
	assert.Zero(t, b.count("sensor_change"))
	assert.Empty(t, b.pub.sent)
}

func TestSubmitSensorChange_RewireMovesEverySensorOfTheChip(t *testing.T) {
	b := newSubmitBoard(t)
	air := b.chipSensor("air", "temperature", "SHT3x", 0x44)
	b.chipSensor("damp", "humidity", "SHT3x", 0x44)
	b.acceptedConfig()
	lightBefore := b.lastSent()["light"]

	changeID := b.rewire(air, 0x45, &configpb.MuxHop{MuxAddress: 0x70, MuxChannel: 2})

	sent := b.lastSent()
	require.Len(t, sent, 3, "no extra sensor")
	assertWired(t, sent["air"], 0x45, 0x70, 2)
	assertWired(t, sent["damp"], 0x45, 0x70, 2)
	assert.True(t, proto.Equal(lightBefore, sent["light"]))
	assert.Equal(t, 2, b.openValues(changeID))
}

// A sensor added to a chip but not yet reported moves with it, and its earlier
// add is not sent again.
func TestSubmitSensorChange_RewireMovesAWaitingAdd(t *testing.T) {
	b := newSubmitBoard(t)
	air := b.chipSensor("air", "temperature", "SHT3x", 0x44)
	b.acceptedConfig()
	added := b.addSHT3x(0x44, &pb.ChipSensorName{Name: "damp", SensorType: submitHumidity})

	moved := b.rewire(air, 0x45, nil)

	sent := b.lastSent()
	require.Len(t, sent, 3)
	assertWired(t, sent["air"], 0x45)
	assertWired(t, sent["damp"], 0x45)
	assert.Zero(t, b.openValues(added))
	assert.Equal(t, 2, b.openValues(moved))
}

func TestSubmitSensorChange_LaterRewireReplacesEarlier(t *testing.T) {
	b := newSubmitBoard(t)
	air := b.chipSensor("air", "temperature", "SHT3x", 0x44)
	b.acceptedConfig()

	first := b.rewire(air, 0x45, nil)
	second := b.rewire(air, 0x45, &configpb.MuxHop{MuxAddress: 0x70, MuxChannel: 1})

	assert.Greater(t, second, first)
	assert.Zero(t, b.openValues(first))
	assert.Equal(t, 1, b.openValues(second))
	assertWired(t, b.lastSent()["air"], 0x45, 0x70, 1)
	b.push()
	require.Len(t, b.lastSent(), 2)
	assertWired(t, b.lastSent()["air"], 0x45, 0x70, 1)
}

func TestSubmitSensorChange_RenameAndRewireBothSurvive(t *testing.T) {
	for _, order := range []string{"rename first", "rewire first"} {
		t.Run(order, func(t *testing.T) {
			b := newSubmitBoard(t)
			air := b.chipSensor("air", "temperature", "SHT3x", 0x44)
			b.acceptedConfig()
			rename := func() {
				_, err := b.srv.RenameSensor(b.ctx, &pb.RenameSensorRequest{SensorId: air, Name: "canopy"})
				require.NoError(t, err)
			}
			if order == "rename first" {
				rename()
				b.rewire(air, 0x45, nil)
			} else {
				b.rewire(air, 0x45, nil)
				rename()
			}
			b.push()

			sent := b.lastSent()
			require.Len(t, sent, 2)
			assertWired(t, sent["canopy"], 0x45)
		})
	}
}

// A change the broker does not take is accepted, and stored for resending.
func TestSubmitSensorChange_AcceptedWhenNotDelivered(t *testing.T) {
	b := newSubmitBoard(t)
	b.pub.down = true

	changeID := b.addSHT3x(0x44, refusalNew("air"))

	assert.NotZero(t, changeID)
	assert.Equal(t, 1, b.openValues(changeID))
	var raw []byte
	require.NoError(t, b.pool.QueryRow(context.Background(),
		`SELECT config_json FROM device_config WHERE board_id = $1 ORDER BY version DESC LIMIT 1`, b.boardID).Scan(&raw))
	var cfg configpb.DeviceConfig
	require.NoError(t, protojson.Unmarshal(raw, &cfg))
	assert.Len(t, cfg.Sensors, 2)
}

func TestSubmitSensorChange_ChipCatalogAndSensorWiringAreReadable(t *testing.T) {
	b := newSubmitBoard(t)

	chips, err := b.srv.ListChipTypes(b.ctx, &pb.ListChipTypesRequest{})
	require.NoError(t, err)
	var sht *pb.ChipTypeInfo
	for _, c := range chips.ChipTypes {
		if c.ChipType == refusalSHT3x {
			sht = c
		}
	}
	require.NotNil(t, sht)
	var measurements []firmwarepb.SensorType
	for _, m := range sht.Measurements {
		measurements = append(measurements, m.SensorType)
	}
	assert.ElementsMatch(t, []firmwarepb.SensorType{refusalTemp, submitHumidity}, measurements)
	require.Len(t, sht.Addresses, 2)
	assert.Equal(t, uint32(0x44), sht.Addresses[0].I2CAddress)
	assert.True(t, sht.Addresses[0].IsDefault)

	b.refusalExec(`UPDATE sensor SET mux_path = '[{"muxAddress":112,"muxChannel":3}]' WHERE name = 'light'`)
	detail, err := b.srv.GetBoardDetail(b.ctx, &pb.GetBoardDetailRequest{BoardId: b.boardID})
	require.NoError(t, err)
	require.Len(t, detail.Sensors, 1)
	s := detail.Sensors[0]
	assert.Equal(t, configpb.ChipType_CHIP_TYPE_BH1750, s.ChipType)
	assert.Equal(t, uint32(0x23), s.GetI2CAddress())
	require.Len(t, s.MuxPath, 1)
	assert.Equal(t, uint32(0x70), s.MuxPath[0].MuxAddress)
	assert.Equal(t, uint32(3), s.MuxPath[0].MuxChannel)
}

func TestSensorChangeRead_ListsAndMarksReplacedChanges(t *testing.T) {
	ctx := context.Background()
	b := newSubmitBoard(t)
	b.acceptedConfig()
	added := b.addSHT3x(0x44, refusalNew("air"))

	got, err := b.srv.GetSensorChange(ctx, &pb.GetSensorChangeRequest{ChangeId: added})
	require.NoError(t, err)
	assert.Equal(t, pb.SensorChangeStatus_SENSOR_CHANGE_STATUS_WAITING, got.Change.Status)
	assert.Equal(t, pb.SensorChangeKind_SENSOR_CHANGE_KIND_ADD, got.Change.Kind)
	assert.Equal(t, refusalSHT3x, got.Change.ChipType)
	assert.Equal(t, refusalTemp, got.Change.Sensors[0].SensorType)
	assert.False(t, got.Change.Superseded)

	light := b.lightID()
	rewired := b.rewire(light, 0x5c, nil)
	again := b.rewire(light, 0x23, nil)

	list, err := b.srv.ListSensorChanges(ctx, &pb.ListSensorChangesRequest{BoardId: b.boardID})
	require.NoError(t, err)
	require.Len(t, list.Changes, 3)
	superseded := map[int64]bool{}
	for _, c := range list.Changes {
		superseded[c.ChangeId] = c.Superseded
	}
	assert.Equal(t, map[int64]bool{added: false, rewired: true, again: false}, superseded)
	assert.Equal(t, again, list.Changes[0].ChangeId, "newest first")

	_, err = b.srv.GetSensorChange(ctx, &pb.GetSensorChangeRequest{ChangeId: again + 1})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

func (b *submitBoard) lightID() (id int64) {
	b.t.Helper()
	require.NoError(b.t, b.pool.QueryRow(context.Background(),
		`SELECT sensor_id FROM sensor WHERE board_id = $1 AND name = 'light'`, b.boardID).Scan(&id))
	return id
}
