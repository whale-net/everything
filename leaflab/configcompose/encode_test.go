package configcompose

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	"google.golang.org/protobuf/proto"
)

func TestEncodeForBoard_RefusesVersionZero(t *testing.T) {
	wire, err := EncodeForBoard(&configpb.DeviceConfig{DeviceId: "leaflab-a"})
	assert.ErrorIs(t, err, ErrNoConfigVersion)
	assert.Nil(t, wire)
}

func TestEncodeForBoard_EncodesVersionedConfig(t *testing.T) {
	wire, err := EncodeForBoard(&configpb.DeviceConfig{DeviceId: "leaflab-a", Version: 1_700_000_000_000})
	require.NoError(t, err)
	var got configpb.DeviceConfig
	require.NoError(t, proto.Unmarshal(wire, &got))
	assert.Equal(t, uint64(1_700_000_000_000), got.Version)
}
