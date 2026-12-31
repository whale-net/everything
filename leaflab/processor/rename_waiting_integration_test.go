//go:build integration

// Real-Postgres coverage for board reports arriving while an owner's rename
// waits on the board.
package main

import (
	"context"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/desiredstate"
)

// apiRenames renames as the API's RenameSensor does: the wanted change, the
// name history and the stored name all move at once.
func (b *autoSendBoard) apiRenames(address int, name string) {
	b.t.Helper()
	ctx := context.Background()
	id := b.sensorID(address)
	b.ownerRenames(address, name)
	_, err := b.pool.Exec(ctx,
		`UPDATE sensor_name_history SET valid_to = NOW() WHERE sensor_id = $1 AND valid_to IS NULL`, id)
	require.NoError(b.t, err)
	_, err = b.pool.Exec(ctx, `INSERT INTO sensor_name_history (sensor_id, name) VALUES ($1, $2)`, id, name)
	require.NoError(b.t, err)
	_, err = b.pool.Exec(ctx, `UPDATE sensor SET name = $2 WHERE sensor_id = $1`, id, name)
	require.NoError(b.t, err)
}

// nameHistory is the sensor's names, oldest first.
func (b *autoSendBoard) nameHistory(id int64) []string {
	b.t.Helper()
	var names []string
	require.NoError(b.t, b.pool.QueryRow(context.Background(), `
		SELECT ARRAY(SELECT name FROM sensor_name_history WHERE sensor_id = $1
		             ORDER BY valid_from, valid_to NULLS LAST)`, id).Scan(&names))
	return names
}

// restart drops the handler's in-memory state, as a processor restart does.
func (b *autoSendBoard) restart() {
	b.h = NewMessageHandler(slog.Default(), b.h.repo, NewSensorCache(), b.pub)
}

func TestWaitingRename_OldNameReportKeepsNewName(t *testing.T) {
	b := newAutoSendBoard(t)
	id, other := b.sensorID(0x23), b.sensorID(0x5c)
	b.apiRenames(0x23, "canopy")

	// The board reconnects, reports, and does not answer the config.
	for range 2 {
		b.manifest("a", "b")
		b.connect(nil)
	}
	b.reading("a", 1)
	b.restart()
	b.reading("a", 2)

	assert.Equal(t, 2, b.sensorCount())
	assert.Equal(t, id, b.idNamed("canopy"))
	assert.Equal(t, other, b.idNamed("b"))
	assert.Equal(t, []string{"a", "canopy"}, b.nameHistory(id))
	assert.Equal(t, []float64{1, 2}, b.readings(id))
	assert.Equal(t, []string{"canopy", "b"}, sentNames(b.lastSent()))

	// The board applies it and reports the new name.
	b.apply(b.lastSent(), "canopy", "b")
	b.reading("canopy", 3)

	assert.Equal(t, 2, b.sensorCount())
	assert.Equal(t, id, b.idNamed("canopy"))
	assert.Equal(t, []string{"a", "canopy"}, b.nameHistory(id))
	assert.Equal(t, []float64{1, 2, 3}, b.readings(id))
}

func TestWaitingRename_RejectedNoLongerPinsTheName(t *testing.T) {
	b := newAutoSendBoard(t)
	id := b.sensorID(0x23)
	b.apiRenames(0x23, "canopy")
	b.connect(nil)
	b.ack(b.lastSent().GetVersion(), false, "too_many_sensors")

	b.manifest("a", "b")

	assert.Equal(t, 2, b.sensorCount())
	assert.Equal(t, id, b.idNamed("a"))
	assert.Equal(t, []string{"a", "canopy", "a"}, b.nameHistory(id))
	open, err := desiredstate.OpenChanges(context.Background(), b.pool, b.boardID)
	require.NoError(t, err)
	assert.Empty(t, open)
}

func TestWaitingRename_ReplacedRenameKeepsTheLatestName(t *testing.T) {
	b := newAutoSendBoard(t)
	id := b.sensorID(0x23)
	b.apiRenames(0x23, "canopy")
	b.apiRenames(0x23, "top")

	// Either earlier name may be what the board still holds.
	for _, reported := range []string{"a", "canopy"} {
		b.manifest(reported, "b")
		assert.Equal(t, id, b.idNamed("top"), reported)
	}
	assert.Equal(t, 2, b.sensorCount())
	assert.Equal(t, []string{"a", "canopy", "top"}, b.nameHistory(id))
}

// One waiting rename takes the name another is leaving.
func TestWaitingRename_ChainedRenamesSurviveAnOldReport(t *testing.T) {
	b := newAutoSendBoard(t)
	first, second := b.sensorID(0x23), b.sensorID(0x5c)
	b.apiRenames(0x23, "x")
	b.apiRenames(0x5c, "a")

	b.manifest("a", "b")

	assert.Equal(t, 2, b.sensorCount())
	assert.Equal(t, first, b.idNamed("x"))
	assert.Equal(t, second, b.idNamed("a"))
	assert.Equal(t, []string{"a", "x"}, b.nameHistory(first))
	assert.Equal(t, []string{"b", "a"}, b.nameHistory(second))
}

// The board itself reports the wanted name on another sensor.
func TestWaitingRename_NewNameReportedElsewhereIsThatSensors(t *testing.T) {
	b := newAutoSendBoard(t)
	first, second := b.sensorID(0x23), b.sensorID(0x5c)
	b.apiRenames(0x23, "canopy")

	b.manifest("a", "canopy")

	assert.Equal(t, 2, b.sensorCount())
	assert.Equal(t, first, b.idNamed("a"))
	assert.Equal(t, second, b.idNamed("canopy"))
}
