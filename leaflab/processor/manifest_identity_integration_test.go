//go:build integration

// Real-Postgres coverage for which stored sensor each sensor of a board report
// is when names and wiring move.
package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

// newIdentityBoard is a board with a seeded chip catalog and no sensors yet.
func newIdentityBoard(t *testing.T) *autoSendBoard {
	t.Helper()
	repo, pool := newProcessorIntegrationTestDB(t)
	_, err := pool.Exec(context.Background(),
		`INSERT INTO sensor_chip (name) VALUES ('BH1750'), ('VEML7700') ON CONFLICT (name) DO NOTHING`)
	require.NoError(t, err)
	pub := &autoSendCapture{}
	return &autoSendBoard{t: t, pool: pool, pub: pub,
		h: NewMessageHandler(slog.Default(), repo, NewSensorCache(), pub)}
}

// lux is a BH1750 on the root bus; muxedLux puts it behind a mux channel.
func lux(name string, address uint32) *firmwarepb.SensorDescriptor {
	return &firmwarepb.SensorDescriptor{Name: name, Type: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE,
		Unit: "lx", I2CAddress: address, ChipModel: "BH1750"}
}

func muxedLux(name string, address, channel uint32) *firmwarepb.SensorDescriptor {
	d := lux(name, address)
	d.MuxAddress, d.MuxChannel = 0x70, channel
	return d
}

func (b *autoSendBoard) report(sensors ...*firmwarepb.SensorDescriptor) {
	b.t.Helper()
	b.handle("manifest", &firmwarepb.DeviceManifest{DeviceId: autoSendDevice, Sensors: sensors})
	require.NoError(b.t, b.pool.QueryRow(context.Background(),
		`SELECT board_id FROM board WHERE device_id = $1`, autoSendDevice).Scan(&b.boardID))
}

func (b *autoSendBoard) reading(name string, value float32) {
	b.t.Helper()
	b.handle("sensor."+name, &firmwarepb.SensorReading{Value: value, UptimeMs: 1000})
}

func (b *autoSendBoard) readings(id int64) []float64 {
	b.t.Helper()
	var out []float64
	require.NoError(b.t, b.pool.QueryRow(context.Background(), `
		SELECT COALESCE(array_agg(value::float8 ORDER BY value), '{}')
		FROM sensor_reading WHERE sensor_id = $1`, id).Scan(&out))
	return out
}

type identityRow struct {
	Name, Chip     string
	Address, Muxes int
	Holds, Retired bool
}

func (b *autoSendBoard) row(id int64) identityRow {
	b.t.Helper()
	var r identityRow
	require.NoError(b.t, b.pool.QueryRow(context.Background(), `
		SELECT s.name, COALESCE(sc.name, ''), COALESCE(s.i2c_address, 0), jsonb_array_length(s.mux_path),
		       s.holds_name, EXISTS (SELECT 1 FROM sensor_retirement_history h
		                             WHERE h.sensor_id = s.sensor_id AND h.valid_to IS NULL)
		FROM sensor s LEFT JOIN sensor_chip sc ON sc.sensor_chip_id = s.sensor_chip_id
		WHERE s.sensor_id = $1`, id).Scan(&r.Name, &r.Chip, &r.Address, &r.Muxes, &r.Holds, &r.Retired))
	return r
}

// idNamed is the holder of name.
func (b *autoSendBoard) idNamed(name string) int64 {
	b.t.Helper()
	var id int64
	require.NoError(b.t, b.pool.QueryRow(context.Background(),
		`SELECT sensor_id FROM sensor WHERE board_id = $1 AND name = $2 AND holds_name`,
		b.boardID, name).Scan(&id))
	return id
}

func (b *autoSendBoard) sensorCount() int {
	b.t.Helper()
	var n int
	require.NoError(b.t, b.pool.QueryRow(context.Background(),
		`SELECT COUNT(*) FROM sensor WHERE board_id = $1`, b.boardID).Scan(&n))
	return n
}

func (b *autoSendBoard) retire(id int64) {
	b.t.Helper()
	ctx := context.Background()
	tx, err := b.pool.Begin(ctx)
	require.NoError(b.t, err)
	require.NoError(b.t, desiredstate.Retire(ctx, tx, []int64{id}))
	require.NoError(b.t, tx.Commit(ctx))
}

// acceptConfig records a config push and the board's acceptance of it.
func (b *autoSendBoard) acceptConfig(version uint64) {
	b.t.Helper()
	b.handle("config", &configpb.DeviceConfig{DeviceId: autoSendDevice, Version: version})
	b.ack(version, true, "")
}

func TestManifestIdentity_MuxToDirectRewireKeepingNameIngestsFirstTime(t *testing.T) {
	b := newIdentityBoard(t)
	b.report(muxedLux("canopy", 0x23, 2), lux("floor", 0x5c))
	canopy, floor := b.idNamed("canopy"), b.idNamed("floor")
	b.reading("canopy", 1)

	b.report(lux("canopy", 0x23), lux("floor", 0x5c))
	b.reading("canopy", 2)
	b.reading("floor", 3)

	assert.Equal(t, 2, b.sensorCount())
	assert.Equal(t, canopy, b.idNamed("canopy"))
	assert.Equal(t, floor, b.idNamed("floor"))
	assert.Equal(t, identityRow{"canopy", "BH1750", 0x23, 0, true, false}, b.row(canopy))
	assert.Equal(t, []float64{1, 2}, b.readings(canopy))
	assert.Equal(t, []float64{3}, b.readings(floor))
}

func TestManifestIdentity_NameMovingOntoAnotherSensorsPosition(t *testing.T) {
	b := newIdentityBoard(t)
	b.report(lux("a", 0x23), lux("b", 0x5c))
	a, other := b.idNamed("a"), b.idNamed("b")

	b.report(lux("a", 0x5c))
	b.reading("a", 7)

	assert.Equal(t, a, b.idNamed("a"))
	assert.Equal(t, 2, b.sensorCount())
	assert.Equal(t, []float64{7}, b.readings(a))
	assert.Empty(t, b.readings(other))
}

func TestManifestIdentity_DifferentChipTypeSameNameIsANewSensor(t *testing.T) {
	b := newIdentityBoard(t)
	b.report(lux("light", 0x23))
	old := b.idNamed("light")
	b.reading("light", 1)

	veml := lux("light", 0x10)
	veml.ChipModel = "VEML7700"
	b.report(veml)
	b.reading("light", 2)

	fresh := b.idNamed("light")
	require.NotEqual(t, old, fresh)
	assert.Equal(t, identityRow{"light", "BH1750", 0x23, 0, false, false}, b.row(old))
	assert.Equal(t, identityRow{"light", "VEML7700", 0x10, 0, true, false}, b.row(fresh))
	assert.Equal(t, []float64{1}, b.readings(old))
	assert.Equal(t, []float64{2}, b.readings(fresh))
}

func TestManifestIdentity_DifferentMeasurementSameNameIsANewSensor(t *testing.T) {
	b := newIdentityBoard(t)
	b.report(lux("x", 0x23))
	old := b.idNamed("x")

	b.report(&firmwarepb.SensorDescriptor{Name: "x",
		Type: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE, Unit: "C", I2CAddress: 0x23})

	require.NotEqual(t, old, b.idNamed("x"))
	var unit, typeName string
	require.NoError(t, b.pool.QueryRow(context.Background(), `
		SELECT s.unit, st.name FROM sensor s JOIN sensor_type st USING (sensor_type_id)
		WHERE s.sensor_id = $1`, old).Scan(&unit, &typeName))
	assert.Equal(t, "lx", unit)
	assert.Equal(t, "illuminance", typeName)
}

// A live sensor renamed onto a retired sensor's name keeps its own identity;
// the retired one keeps its history and stays retired.
func TestManifestIdentity_RenameOntoRetiredName(t *testing.T) {
	// The owner's rename stores the new name at once (a single rename) or only
	// once the board reports it (a whole-board push).
	for _, route := range []string{"rename", "push"} {
		// The board reports in its own sensor order.
		for _, retiredFirst := range []bool{false, true} {
			order := "live sensor first"
			if retiredFirst {
				order = "retired sensor first"
			}
			t.Run(route+"/"+order, func(t *testing.T) {
				b := newIdentityBoard(t)
				b.report(lux("a", 0x23), lux("old", 0x5c))
				a, old := b.idNamed("a"), b.idNamed("old")
				b.reading("old", 1)
				b.acceptConfig(1)
				b.retire(old)

				b.ownerRenames(0x23, "old")
				if route == "rename" {
					_, err := b.pool.Exec(context.Background(), `
						WITH closed AS (
							UPDATE sensor_name_history SET valid_to = NOW()
							WHERE sensor_id = $1 AND valid_to IS NULL
						), opened AS (
							INSERT INTO sensor_name_history (sensor_id, name) VALUES ($1, 'old')
						)
						UPDATE sensor SET name = 'old' WHERE sensor_id = $1`, a)
					require.NoError(t, err)
				}

				// Reconnect before the board has the rename.
				stale := []*firmwarepb.SensorDescriptor{lux("a", 0x23), lux("old", 0x5c)}
				if retiredFirst {
					stale[0], stale[1] = stale[1], stale[0]
				}
				b.report(stale...)
				require.Equal(t, 2, b.sensorCount(), "no sensor may be minted")
				assert.Equal(t, 0x23, b.row(a).Address)
				assert.Equal(t, 0x5c, b.row(old).Address)
				assert.True(t, b.row(old).Retired)

				b.report(lux("old", 0x23))
				b.reading("old", 2)
				assert.Equal(t, 2, b.sensorCount())
				assert.Equal(t, a, b.idNamed("old"))
				assert.Equal(t, []float64{2}, b.readings(a))
				assert.Equal(t, []float64{1}, b.readings(old))
				assert.True(t, b.row(old).Retired)
				assert.False(t, b.row(old).Holds)
			})
		}
	}
}

func TestManifestIdentity_RetiredSensorReturnsOnlyAfterAnAcceptedConfig(t *testing.T) {
	b := newIdentityBoard(t)
	b.report(lux("a", 0x23), lux("b", 0x5c))
	old := b.idNamed("b")
	b.acceptConfig(1) // accepted before the retirement: does not count
	b.retire(old)

	b.report(lux("a", 0x23), muxedLux("b", 0x5c, 3))
	b.reading("b", 1)
	assert.Equal(t, 2, b.sensorCount())
	assert.True(t, b.row(old).Retired)
	assert.False(t, b.row(old).Holds)
	assert.Equal(t, []float64{1}, b.readings(old))

	b.acceptConfig(2)
	b.report(lux("a", 0x23), muxedLux("b", 0x5c, 4))
	b.reading("b", 2)
	assert.Equal(t, 2, b.sensorCount())
	assert.Equal(t, old, b.idNamed("b"))
	assert.False(t, b.row(old).Retired)
	assert.Equal(t, []float64{1, 2}, b.readings(old))
}

func TestManifestIdentity_NameHeldByAnotherChipDoesNotBringTheRetiredSensorBack(t *testing.T) {
	b := newIdentityBoard(t)
	b.report(lux("b", 0x5c))
	old := b.idNamed("b")
	b.retire(old)
	b.acceptConfig(1)

	veml := lux("b", 0x10)
	veml.ChipModel = "VEML7700"
	b.report(veml)

	require.NotEqual(t, old, b.idNamed("b"))
	assert.True(t, b.row(old).Retired)
}

func TestManifestIdentity_PushingARetiredSensorBackEndsItsRetirement(t *testing.T) {
	ctx := context.Background()
	b := newIdentityBoard(t)
	b.report(lux("b", 0x5c))
	old := b.idNamed("b")
	b.retire(old)

	tx, err := b.pool.Begin(ctx)
	require.NoError(t, err)
	require.NoError(t, desiredstate.RecordChanges(ctx, tx, b.boardID, []configcompose.DesiredChange{{
		Field: configcompose.FieldAdd, Value: &configpb.SensorConfig{Name: "b", I2CAddress: 0x23,
			SensorType: firmwarepb.SensorType_SENSOR_TYPE_ILLUMINANCE},
	}}))
	require.NoError(t, tx.Commit(ctx))

	assert.False(t, b.row(old).Retired)
	assert.True(t, b.row(old).Holds)
}
