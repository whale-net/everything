package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
)

func reports(t *testing.T, transport *fakeTransport, deviceID string) []*firmwarepb.FirmwareReport {
	t.Helper()
	transport.mu.Lock()
	defer transport.mu.Unlock()
	var out []*firmwarepb.FirmwareReport
	for _, rec := range transport.publishes {
		if rec.topic != firmwareReportTopic(deviceID) {
			continue
		}
		assert.False(t, rec.retained)
		var rep firmwarepb.FirmwareReport
		require.NoError(t, proto.Unmarshal(rec.payload, &rep))
		out = append(out, &rep)
	}
	return out
}

func TestFirmwareReport_PublishedOnConnectWithoutConfig(t *testing.T) {
	board := muxLightTempBoard(t, "leaflab-report01")
	_, transport, _ := startedRunner(t, board)

	reps := reports(t, transport, board.DeviceID)
	require.Len(t, reps, 1)
	assert.Empty(t, reps[0].GetConfigHash())
}

func TestFirmwareReport_ClearedConfigReportsNoneAndReconnectHashesApplied(t *testing.T) {
	board := muxLightTempBoard(t, "leaflab-report02")
	r, transport, _ := startedRunner(t, board)

	cfg := &configpb.DeviceConfig{
		Version: 1,
		Sensors: []*configpb.SensorConfig{{MuxPath: lightMuxPath, I2CAddress: 35, Name: "brightness"}},
	}
	pushConfig(t, transport, board.DeviceID, cfg)
	require.True(t, lastAck(t, transport, board.DeviceID).GetAccepted())

	r.onConnect()
	reps := reports(t, transport, board.DeviceID)
	require.Len(t, reps, 2)
	assert.Equal(t, configcompose.ConfigHash(cfg), reps[1].GetConfigHash())

	// Cleared config: the next connect reports none, and the re-sent
	// config (same version) is accepted again.
	r.ClearConfig()
	r.onConnect()
	reps = reports(t, transport, board.DeviceID)
	require.Len(t, reps, 3)
	assert.Empty(t, reps[2].GetConfigHash())

	pushConfig(t, transport, board.DeviceID, cfg)
	assert.True(t, lastAck(t, transport, board.DeviceID).GetAccepted())
}
