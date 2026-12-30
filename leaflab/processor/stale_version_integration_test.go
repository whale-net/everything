//go:build integration

// Real-Postgres coverage for boards whose saved config version differs from
// LeafLab's records.
package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

// savedBoard answers configs as firmware does, given the version in its flash.
type savedBoard struct {
	*autoSendBoard
	saved    uint64
	applied  *configpb.DeviceConfig
	answered int
}

// answer replies to every publish until LeafLab sends nothing more.
func (b *savedBoard) answer() {
	b.t.Helper()
	for ; b.answered < len(b.pub.sent); b.answered++ {
		require.Less(b.t, b.answered, 50, "publishes did not stop")
		cfg := b.pub.sent[b.answered]
		require.NotZero(b.t, cfg.GetVersion())
		if cfg.GetVersion() <= b.saved {
			b.ack(cfg.GetVersion(), false, desiredstate.StaleVersion)
			continue
		}
		b.saved, b.applied = cfg.GetVersion(), cfg
		b.apply(cfg, sentNames(cfg)[0], sentNames(cfg)[1])
	}
}

func newSavedBoard(t *testing.T, saved uint64) *savedBoard {
	t.Helper()
	b := &savedBoard{autoSendBoard: newAutoSendBoard(t), saved: saved}
	b.ownerRenames(0x23, "canopy")
	return b
}

func TestStaleVersion_BoardAheadOfCountedVersionsAppliesFirstSend(t *testing.T) {
	b := newSavedBoard(t, 1000)
	b.connect(nil)
	b.answer()

	require.NotNil(t, b.applied)
	assert.Equal(t, []string{"canopy", "b"}, sentNames(b.applied))
	assert.Equal(t, 1, b.versions())
}

func TestStaleVersion_BoardAheadOfTheClockRecoversWithoutTheOwner(t *testing.T) {
	saved := uint64(time.Now().Add(12 * time.Hour).UnixMilli())
	b := newSavedBoard(t, saved)
	b.connect(nil)
	b.answer()

	require.NotNil(t, b.applied, "the board never applied a config")
	assert.Greater(t, b.applied.GetVersion(), saved)
	assert.Equal(t, []string{"canopy", "b"}, sentNames(b.applied))
	open, err := desiredstate.OpenChanges(context.Background(), b.pool, b.boardID)
	require.NoError(t, err)
	require.Len(t, open, 1)
	assert.True(t, open[0].Accepted)

	// The environment the board visited leaves it ahead of an accepted config.
	b.saved = b.applied.GetVersion() + 1000
	before := b.versions()
	b.connect(nil)
	b.answer()
	assert.Greater(t, b.applied.GetVersion(), b.saved-1)
	assert.Greater(t, b.versions(), before)

	// A redelivered answer for a superseded version issues nothing.
	versions := b.versions()
	b.ack(b.pub.sent[0].GetVersion(), false, desiredstate.StaleVersion)
	assert.Equal(t, versions, b.versions())
}

// leaflab-api stores config_json before the version exists and publishes itself;
// all the processor sees is the board's answer, or its next connect.
func TestStaleVersion_OwnerPushIsAppliedWithoutResubmission(t *testing.T) {
	for _, tc := range []struct {
		name     string
		answered bool // false: the push was lost and the board reconnects
	}{{"rejected by the board", true}, {"lost and resent on reconnect", false}} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			saved := uint64(time.Now().Add(12 * time.Hour).UnixMilli())
			b := newSavedBoard(t, saved)
			input, err := b.h.composeInput(ctx, autoSendDevice, b.boardID)
			require.NoError(t, err)
			stored, err := protojson.Marshal(&configpb.DeviceConfig{DeviceId: autoSendDevice, Sensors: configcompose.Compose(input)})
			require.NoError(t, err)
			pushed, err := desiredstate.InsertConfig(ctx, b.pool, b.boardID, stored, 0)
			require.NoError(t, err)
			require.NoError(t, desiredstate.MarkOpenSent(ctx, b.pool, b.boardID, pushed))

			if tc.answered {
				b.ack(uint64(pushed), false, desiredstate.StaleVersion)
			} else {
				b.connect(nil)
			}
			b.answer()

			require.NotNil(t, b.applied, "the board never applied a config")
			assert.Greater(t, b.applied.GetVersion(), saved)
			assert.Equal(t, []string{"canopy", "b"}, sentNames(b.applied))
			if !tc.answered {
				// The stored row goes out again under the version it was given.
				assert.Equal(t, uint64(pushed), b.pub.sent[0].GetVersion())
			}
		})
	}
}

// A newer config rejected for its content must not stop an older one, still
// wanted, from being re-issued.
func TestStaleVersion_ContentRejectedNewerConfigDoesNotBlockReissue(t *testing.T) {
	ctx := context.Background()
	saved := uint64(time.Now().Add(12 * time.Hour).UnixMilli())
	b := newSavedBoard(t, saved)
	b.connect(nil) // the first send is never answered
	require.Len(t, b.pub.sent, 1)
	first := b.pub.sent[0].GetVersion()
	b.answered = len(b.pub.sent)

	// A later push the board refuses for what it holds.
	refused, err := desiredstate.InsertConfig(ctx, b.pool, b.boardID, []byte(`{}`), 0)
	require.NoError(t, err)
	b.ack(uint64(refused), false, "too_many_sensors")

	b.connect(nil)
	require.Len(t, b.pub.sent, 2)
	require.Equal(t, first, b.pub.sent[1].GetVersion(), "the standing config is resent")
	b.answer()

	require.NotNil(t, b.applied, "the board never applied a config")
	assert.Greater(t, b.applied.GetVersion(), saved)
	assert.Equal(t, []string{"canopy", "b"}, sentNames(b.applied))
}

func TestStaleVersion_RepeatedRejectionIsBounded(t *testing.T) {
	b := newSavedBoard(t, 1<<62)
	b.connect(nil)
	b.answer()
	want := 1 + len(staleVersionSteps)
	assert.Equal(t, want, b.versions())

	for range 3 {
		b.connect(nil)
		b.answer()
	}
	assert.Equal(t, want, b.versions())
	assert.Nil(t, b.applied)
}
