//go:build integration

// Real-Postgres coverage for getting a retirement to a board that missed it.
package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

// retireUndelivered stores a retirement and its config the way leaflab-api
// does, without the board receiving it.
func (b *autoSendBoard) retireUndelivered(address uint32) {
	b.t.Helper()
	ctx := context.Background()
	id := b.sensorID(int(address))
	input, err := b.h.composeInput(ctx, autoSendDevice, b.boardID)
	require.NoError(b.t, err)
	raw, err := protojson.Marshal(&configpb.DeviceConfig{DeviceId: autoSendDevice,
		Sensors: configcompose.Compose(configcompose.WithSensorRetired(input, id))})
	require.NoError(b.t, err)

	tx, err := b.pool.Begin(ctx)
	require.NoError(b.t, err)
	_, err = desiredstate.InsertConfig(ctx, tx, b.boardID, raw, 0)
	require.NoError(b.t, err)
	require.NoError(b.t, desiredstate.Retire(ctx, tx, []int64{id}))
	require.NoError(b.t, tx.Commit(ctx))
}

func TestPendingResend_RetirementReachesTheBoard(t *testing.T) {
	ctx := context.Background()
	b := newAutoSendBoard(t)
	b.appliedConfig()
	b.retireUndelivered(0x23)
	sends, versions := len(b.pub.sent), b.versions()

	b.h.ResendPendingChanges(ctx)
	require.Len(t, b.pub.sent, sends+1)
	assert.Equal(t, map[string]uint32{"b": 0x5c}, sentAddresses(b.lastSent()))
	assert.Equal(t, versions, b.versions(), "resending creates no version")

	b.ack(b.lastSent().GetVersion(), true, "")
	sends = len(b.pub.sent)
	b.h.ResendPendingChanges(ctx)
	assert.Len(t, b.pub.sent, sends, "an answered retirement is not sent again")
}

func TestPendingResend_LastSensorRetirementSendsAnEmptyConfig(t *testing.T) {
	ctx := context.Background()
	b := newAutoSendBoard(t)
	b.appliedConfig()
	b.retireUndelivered(0x23)
	b.retireUndelivered(0x5c)
	sends := len(b.pub.sent)

	b.h.ResendPendingChanges(ctx)

	require.Len(t, b.pub.sent, sends+1)
	assert.Empty(t, b.lastSent().GetSensors())
}
