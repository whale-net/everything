//go:build integration

// Real-Postgres coverage for recording which of a board's sensors are missing
// from its sensor reports.
package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// absences counts the open and ended absence rows of a sensor.
func (b *autoSendBoard) absences(id int64) (open, ended int) {
	b.t.Helper()
	require.NoError(b.t, b.pool.QueryRow(context.Background(), `
		SELECT count(*) FILTER (WHERE valid_to IS NULL), count(*) FILTER (WHERE valid_to IS NOT NULL)
		FROM sensor_report_absence_history WHERE sensor_id = $1`, id).Scan(&open, &ended))
	return open, ended
}

func (b *autoSendBoard) assertAbsences(id int64, open, ended int, msg string) {
	b.t.Helper()
	gotOpen, gotEnded := b.absences(id)
	assert.Equal(b.t, [2]int{open, ended}, [2]int{gotOpen, gotEnded}, msg)
}

func TestReportAbsence_FollowsEachSensorReport(t *testing.T) {
	b := newIdentityBoard(t)
	other := seedProcessorBoard(t, b.pool, "other-board")
	otherSensor := seedProcessorSensor(t, b.pool, other, "elsewhere")

	b.report(lux("a", 0x23), lux("b", 0x5c))
	a, second := b.idNamed("a"), b.idNamed("b")
	b.assertAbsences(a, 0, 0, "first report")
	b.assertAbsences(second, 0, 0, "first report")

	b.report(lux("a", 0x23))
	b.report(lux("a", 0x23))
	b.assertAbsences(a, 0, 0, "still reported")
	b.assertAbsences(second, 1, 0, "left out twice")

	b.report(lux("a", 0x23), lux("b", 0x5c))
	b.assertAbsences(second, 0, 1, "reported again")

	b.report()
	b.assertAbsences(a, 1, 0, "empty report")
	b.assertAbsences(second, 1, 1, "empty report")

	b.assertAbsences(otherSensor, 0, 0, "another board's sensor")
}

// A sensor stored before the board's first recorded report counts as present
// until a report leaves it out.
func TestReportAbsence_FirstReportLeavingOutAStoredSensor(t *testing.T) {
	b := newIdentityBoard(t)
	board := seedProcessorBoard(t, b.pool, autoSendDevice)
	old := seedProcessorSensor(t, b.pool, board, "old")
	b.assertAbsences(old, 0, 0, "no report yet")

	b.report(lux("a", 0x23))
	b.assertAbsences(old, 1, 0, "left out of the first report")
}
