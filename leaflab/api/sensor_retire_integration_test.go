//go:build integration

// Real-Postgres coverage for RetireSensor.
package main

import (
	"context"
	"log/slog"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

func (b *submitBoard) retireSensor(id int64) {
	b.t.Helper()
	_, err := b.srv.RetireSensor(b.ctx, &pb.RetireSensorRequest{SensorId: id})
	require.NoError(b.t, err)
}

func (b *submitBoard) sensorNamed(name string) (id int64) {
	b.t.Helper()
	require.NoError(b.t, b.pool.QueryRow(context.Background(),
		`SELECT sensor_id FROM sensor WHERE board_id = $1 AND name = $2`, b.boardID, name).Scan(&id))
	return id
}

func TestRetireSensor_SendsAConfigWithoutItAndKeepsReadings(t *testing.T) {
	b := newSubmitBoard(t)
	b.chipSensor("air", "temperature", "SHT3x", 0x44)
	b.acceptedConfig()
	light := b.sensorNamed("light")
	sends := len(b.pub.sent)

	b.retireSensor(light)

	require.Len(t, b.pub.sent, sends+1, "sent at once")
	assert.NotContains(t, b.lastSent(), "light")
	assert.Contains(t, b.lastSent(), "air")
	assert.Equal(t, 1, b.count("sensor_reading WHERE sensor_id = "+strconv.FormatInt(light, 10)))
	assert.NotContains(t, b.push(), "light", "no later config includes it")

	// Retiring it again changes nothing.
	sends, configs := len(b.pub.sent), b.count("device_config")
	b.retireSensor(light)
	assert.Len(t, b.pub.sent, sends)
	assert.Equal(t, configs, b.count("device_config"))
}

// The last sensor's retirement sends an empty sensor list.
func TestRetireSensor_LastSensorSendsAnEmptyConfig(t *testing.T) {
	b := newSubmitBoard(t)
	b.acceptedConfig()
	sends := len(b.pub.sent)

	b.retireSensor(b.sensorNamed("light"))

	require.Len(t, b.pub.sent, sends+1)
	cfg := b.pub.sent[sends]
	assert.Empty(t, cfg.GetSensors())
	assert.Equal(t, ownerPushDevice, cfg.GetDeviceId())
	assert.NotZero(t, cfg.GetVersion())
}

func TestRetireSensor_StandsWhenTheBrokerIsDown(t *testing.T) {
	b := newSubmitBoard(t)
	b.acceptedConfig()
	b.pub.down = true

	b.retireSensor(b.sensorNamed("light"))

	assert.Equal(t, 1, b.count("sensor_retirement_history WHERE valid_to IS NULL"))
}

// The name is free at once, and the old position does not come back with it.
func TestRetireSensor_NameCanBeAddedAgainAtOnce(t *testing.T) {
	for name, address := range map[string]uint32{"same position": 0x23, "other position": 0x5c} {
		t.Run(name, func(t *testing.T) {
			b := newSubmitBoard(t)
			b.acceptedConfig()
			light := b.sensorNamed("light")
			b.retireSensor(light)

			_, err := b.srv.AddSensorChip(b.ctx, &pb.AddSensorChipRequest{BoardId: b.boardID,
				ChipType: configpb.ChipType_CHIP_TYPE_BH1750, I2CAddress: address,
				Sensors: []*pb.ChipSensorName{{Name: "light", SensorType: submitLux}}})
			require.NoError(t, err)

			require.Len(t, b.lastSent(), 1)
			assertWired(t, b.lastSent()["light"], address)
			assert.Equal(t, map[string]uint32{"light": address}, b.push())
			assert.Zero(t, b.count("sensor_retirement_history WHERE valid_to IS NULL"), "history continues")
			assert.Equal(t, light, b.sensorNamed("light"))
		})
	}
}

func TestRetireSensor_OwnerOnly(t *testing.T) {
	b := newSubmitBoard(t)
	light := b.sensorNamed("light")
	seedLeafLabUser(t, b.pool, "other-sub")

	_, err := b.srv.RetireSensor(boardRegionCallerCtx("other-sub"), &pb.RetireSensorRequest{SensorId: light})
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
	_, err = b.srv.RetireSensor(b.ctx, &pb.RetireSensorRequest{SensorId: 999999})
	assert.Equal(t, codes.NotFound, status.Code(err), "%v", err)

	assert.Zero(t, b.count("sensor_retirement_history"))
	assert.Empty(t, b.pub.sent)
}

// Through the real interceptor: an owner's read-only token changes nothing, and
// one with change access retires the sensor.
func TestRetireSensor_ReadOnlyTokenRefused(t *testing.T) {
	ctx := context.Background()
	b := newSubmitBoard(t)
	light := b.sensorNamed("light")
	store, err := apitoken.NewStore(ctx, b.pool)
	require.NoError(t, err)
	interceptor := selectiveUnaryInterceptor(nil, store)
	readOnly, _, err := store.MintTokensPage(ctx, "owner-push-sub", "read-only", false)
	require.NoError(t, err)
	writable, _, err := store.MintTokensPage(ctx, "owner-push-sub", "writable", true)
	require.NoError(t, err)
	srv := NewLeafLabAPIServer(b.srv.repo, b.pub, slog.Default())
	retire := func(raw string) error {
		_, err := interceptor(
			metadata.NewIncomingContext(ctx, metadata.Pairs("authorization", "Bearer "+raw)), nil,
			&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/RetireSensor"},
			func(ctx context.Context, _ any) (any, error) {
				return srv.RetireSensor(ctx, &pb.RetireSensorRequest{SensorId: light})
			})
		return err
	}

	err = retire(readOnly)
	assert.Equal(t, codes.PermissionDenied, status.Code(err), "%v", err)
	assert.ErrorContains(t, err, "change access")
	assert.Zero(t, b.count("sensor_retirement_history"))
	assert.Zero(t, b.count("device_config"))
	assert.Empty(t, b.pub.sent)

	require.NoError(t, retire(writable))
	assert.Equal(t, 1, b.count("sensor_retirement_history WHERE valid_to IS NULL"))
	assert.Len(t, b.pub.sent, 1)
}

// A retired sensor's name and position go to other sensors at once, without
// consent to retire anything.
func TestRetireSensor_FreesNameAndPositionForOtherSensors(t *testing.T) {
	b := newSubmitBoard(t)
	air := b.chipSensor("air", "temperature", "SHT3x", 0x44)
	b.acceptedConfig()
	light := b.sensorNamed("light")
	b.retireSensor(light)

	_, err := b.srv.RenameSensor(b.ctx, &pb.RenameSensorRequest{SensorId: air, Name: "light"})
	require.NoError(t, err)
	_, err = b.srv.AddSensorChip(b.ctx, &pb.AddSensorChipRequest{BoardId: b.boardID,
		ChipType: configpb.ChipType_CHIP_TYPE_BH1750, I2CAddress: 0x23,
		Sensors: []*pb.ChipSensorName{{Name: "lamp", SensorType: submitLux}}})
	require.NoError(t, err)

	assertWired(t, b.lastSent()["lamp"], 0x23)
	assertWired(t, b.lastSent()["light"], 0x44)
	assert.Equal(t, map[int64]bool{light: true}, b.retired())
}

// Readings taken before a sensor's retirement ended do not count towards it
// holding its name and position once it is back.
func TestRetireSensor_EarlierReadingsHoldNothingOnceBack(t *testing.T) {
	ctx := context.Background()
	b := newSubmitBoard(t)
	light := b.sensorNamed("light")
	lastReading := func() bool {
		states, err := desiredstate.HoldStates(ctx, b.pool, b.boardID)
		require.NoError(t, err)
		return states[light].LastReadingAt != nil
	}
	require.True(t, lastReading())

	b.retireSensor(light)
	require.NoError(t, desiredstate.Unretire(ctx, b.pool, light))
	assert.False(t, lastReading(), "the old reading still counts")
	assert.Equal(t, 1, b.count("sensor_reading WHERE sensor_id = "+strconv.FormatInt(light, 10)))

	b.reading(light)
	assert.True(t, lastReading())
}
