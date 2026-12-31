//go:build integration

// Real-Postgres coverage for one reconnect, whose manifest and firmware report
// can be handled in either order, sending a config version once.
package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
)

var reconnectOrders = []struct {
	name          string
	manifestFirst bool
}{{"manifest then report", true}, {"report then manifest", false}}

// reconnect publishes both connect messages of a board naming its light first
// and holding applied (nil = wiped).
func (b *autoSendBoard) reconnect(manifestFirst bool, first string, applied *configpb.DeviceConfig) {
	b.t.Helper()
	if manifestFirst {
		b.manifest(first, "b")
		b.connect(applied)
		return
	}
	b.connect(applied)
	b.manifest(first, "b")
}

// renameWhileOffline renames the light as leaflab-api does, storing a config
// for the board only when stored is set.
func (b *autoSendBoard) renameWhileOffline(name string, stored bool) {
	b.t.Helper()
	ctx := context.Background()
	id := b.sensorID(0x23)
	_, err := b.pool.Exec(ctx,
		`UPDATE sensor_name_history SET valid_to = NOW() WHERE sensor_id = $1 AND valid_to IS NULL`, id)
	require.NoError(b.t, err)
	_, err = b.pool.Exec(ctx, `INSERT INTO sensor_name_history (sensor_id, name) VALUES ($1, $2)`, id, name)
	require.NoError(b.t, err)
	_, err = b.pool.Exec(ctx, `UPDATE sensor SET name = $2 WHERE sensor_id = $1`, id, name)
	require.NoError(b.t, err)
	if !stored {
		b.ownerRenames(0x23, name)
		return
	}
	b.submit(configcompose.DesiredChange{SensorID: &id, Field: configcompose.FieldName,
		Value: &configpb.SensorConfig{Name: name}})
}

// acceptSince accepts the one config sent since sends and checks nothing
// further goes out.
func (b *autoSendBoard) acceptSince(sends int) {
	b.t.Helper()
	require.Len(b.t, b.pub.sent, sends+1)
	cfg := b.lastSent()
	versions := b.versions()
	b.apply(cfg, sentNames(cfg)[0], sentNames(cfg)[1])
	assert.Len(b.t, b.pub.sent, sends+1)
	assert.Equal(b.t, versions, b.versions())
}

func TestReconnectPair_PendingRenameIsSentOnce(t *testing.T) {
	for _, stored := range []bool{true, false} {
		for _, order := range reconnectOrders {
			name := order.name + "/config stored"
			if !stored {
				name = order.name + "/no config yet"
			}
			t.Run(name, func(t *testing.T) {
				b := newAutoSendBoard(t)
				applied := b.appliedConfig()
				versions := b.versions()
				b.renameWhileOffline("lux", stored)
				sends := len(b.pub.sent)

				b.reconnect(order.manifestFirst, "canopy", applied)

				require.Len(t, b.pub.sent, sends+1)
				assert.Equal(t, []string{"lux", "b"}, sentNames(b.lastSent()))
				assert.Equal(t, versions+1, b.versions(), "only the rename's version")
				b.acceptSince(sends)
			})
		}
	}
}

// The manifest cannot show that the board was wiped, so handled first it sends
// a new version; the report shows it and the version on record is re-sent.
func TestReconnectPair_WipedBoardIsSentOnce(t *testing.T) {
	for _, order := range reconnectOrders {
		t.Run(order.name, func(t *testing.T) {
			b := newAutoSendBoard(t)
			applied := b.appliedConfig()
			versions, sends := b.versions(), len(b.pub.sent)

			b.reconnect(order.manifestFirst, "a", nil)

			require.Len(t, b.pub.sent, sends+1)
			assert.Equal(t, []string{"canopy", "b"}, sentNames(b.lastSent()))
			if order.manifestFirst {
				assert.Equal(t, versions+1, b.versions())
				assert.Greater(t, b.lastSent().GetVersion(), applied.GetVersion())
			} else {
				assert.Equal(t, versions, b.versions())
				assert.Equal(t, applied.GetVersion(), b.lastSent().GetVersion())
			}
			b.acceptSince(sends)
		})
	}
}

func TestReconnectPair_UnansweredSendGoesOutOnTheNextReconnect(t *testing.T) {
	for _, order := range reconnectOrders {
		for _, wiped := range []bool{true, false} {
			name := order.name + "/pending rename"
			if wiped {
				name = order.name + "/wiped board"
			}
			t.Run(name, func(t *testing.T) {
				b := newAutoSendBoard(t)
				applied := b.appliedConfig()
				reported := "a"
				if !wiped {
					b.renameWhileOffline("lux", false)
					reported = "canopy"
				} else {
					applied = nil
				}
				sends := len(b.pub.sent)
				b.reconnect(order.manifestFirst, reported, applied)
				require.Len(t, b.pub.sent, sends+1)
				lost, versions := b.lastSent(), b.versions()

				b.reconnect(order.manifestFirst, reported, applied)
				require.Len(t, b.pub.sent, sends+2)
				assert.Equal(t, lost.GetVersion(), b.lastSent().GetVersion())
				assert.Equal(t, versions, b.versions())
			})
		}
	}
}

func TestReconnectPair_UnansweredChangeIsResentPeriodically(t *testing.T) {
	for _, order := range reconnectOrders {
		t.Run(order.name, func(t *testing.T) {
			b := newAutoSendBoard(t)
			applied := b.appliedConfig()
			b.renameWhileOffline("lux", false)
			sends := len(b.pub.sent)
			b.reconnect(order.manifestFirst, "canopy", applied)
			require.Len(t, b.pub.sent, sends+1)
			lost := b.lastSent()

			b.h.ResendPendingChanges(context.Background())

			require.Len(t, b.pub.sent, sends+2)
			assert.Equal(t, lost.GetVersion(), b.lastSent().GetVersion())
		})
	}
}
