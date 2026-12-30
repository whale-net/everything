//go:build integration

// Real-Postgres coverage for wiring history and for a rename and rewire the
// board reports together.
package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	configpb "github.com/whale-net/everything/firmware/proto/config"
	"github.com/whale-net/everything/leaflab/configcompose"
	"github.com/whale-net/everything/leaflab/desiredstate"
)

// wiringPeriods renders a sensor's history oldest first, as
// "address mux open|closed".
func (b *autoSendBoard) wiringPeriods(id int64) []string {
	b.t.Helper()
	var out []string
	require.NoError(b.t, b.pool.QueryRow(context.Background(), `
		SELECT COALESCE(array_agg(COALESCE(i2c_address::text, '-') || ' ' || mux_path::text ||
		       CASE WHEN valid_to IS NULL THEN ' open' ELSE ' closed' END
		       ORDER BY valid_from), '{}')
		FROM sensor_hw_history WHERE sensor_id = $1`, id).Scan(&out))
	return out
}

func TestWiringHistory_EachChangeAddsOnePeriod(t *testing.T) {
	const (
		direct = "[]"
		ch2    = `[{"muxAddress": 112, "muxChannel": 2}]`
		ch3    = `[{"muxAddress": 112, "muxChannel": 3}]`
	)
	b := newIdentityBoard(t)
	b.report(muxedLux("canopy", 0x23, 2))
	id := b.idNamed("canopy")
	assert.Equal(t, []string{"35 " + ch2 + " open"}, b.wiringPeriods(id))

	b.report(muxedLux("canopy", 0x23, 2))
	assert.Len(t, b.wiringPeriods(id), 1, "unchanged report")

	b.report(muxedLux("canopy", 0x5c, 2)) // address only
	assert.Equal(t, []string{"35 " + ch2 + " closed", "92 " + ch2 + " open"}, b.wiringPeriods(id))

	b.report(muxedLux("canopy", 0x5c, 3)) // mux only
	assert.Equal(t, []string{"35 " + ch2 + " closed", "92 " + ch2 + " closed", "92 " + ch3 + " open"}, b.wiringPeriods(id))

	b.report(lux("canopy", 0x23)) // both
	assert.Equal(t, []string{"35 " + ch2 + " closed", "92 " + ch2 + " closed", "92 " + ch3 + " closed",
		"35 " + direct + " open"}, b.wiringPeriods(id))

	b.report(lux("canopy", 0)) // no address reported
	assert.Len(t, b.wiringPeriods(id), 4)

	var gaps int
	require.NoError(t, b.pool.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM sensor_hw_history h WHERE h.sensor_id = $1 AND h.valid_to IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM sensor_hw_history n
		                  WHERE n.sensor_id = h.sensor_id AND n.valid_from = h.valid_to)`, id).Scan(&gaps))
	assert.Zero(t, gaps, "each period ends where the next begins")
}

func TestWiringHistory_MissingAddressIsFilledWithoutANewPeriod(t *testing.T) {
	b := newIdentityBoard(t)
	b.report(lux("canopy", 0x23))
	id := b.idNamed("canopy")
	_, err := b.pool.Exec(context.Background(), `UPDATE sensor_hw_history SET i2c_address = NULL`)
	require.NoError(t, err)

	b.report(lux("canopy", 0x23))

	assert.Equal(t, []string{"35 [] open"}, b.wiringPeriods(id))
}

func TestManifestIdentity_RenameAndRewireReportedTogetherStayOneSensor(t *testing.T) {
	for _, when := range []string{"before the ack", "after the ack"} {
		t.Run(when, func(t *testing.T) {
			ctx := context.Background()
			b := newIdentityBoard(t)
			b.report(lux("canopy", 0x23))
			id := b.idNamed("canopy")
			b.reading("canopy", 1)

			tx, err := b.pool.Begin(ctx)
			require.NoError(t, err)
			require.NoError(t, desiredstate.RecordChanges(ctx, tx, b.boardID, []configcompose.DesiredChange{
				{SensorID: &id, Field: configcompose.FieldName, Value: &configpb.SensorConfig{Name: "shelf"}},
				{SensorID: &id, Field: configcompose.FieldWiring, Value: &configpb.SensorConfig{I2CAddress: 0x5c}},
			}))
			version, err := desiredstate.InsertConfig(ctx, tx, b.boardID, []byte(`{}`), 0)
			require.NoError(t, err)
			require.NoError(t, desiredstate.MarkOpenSent(ctx, tx, b.boardID, version))
			require.NoError(t, tx.Commit(ctx))
			if when == "after the ack" {
				b.ack(uint64(version), true, "")
			}

			b.report(lux("shelf", 0x5c))
			b.reading("shelf", 2)

			assert.Equal(t, 1, b.sensorCount())
			assert.Equal(t, id, b.idNamed("shelf"))
			assert.Equal(t, []float64{1, 2}, b.readings(id))
			assert.Equal(t, []string{"35 [] closed", "92 [] open"}, b.wiringPeriods(id))
		})
	}
}
