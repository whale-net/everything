//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/enrolment"
)

func TestReleasedBoard_ExchangeRefusedThenNextHolderEnrols_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	st := NewPostgresStore(pool)
	h := NewServer(st, nil, TokenConfig{}).Handler()
	alice := seedUser(t, pool, "handoff-alice")
	bob := seedUser(t, pool, "handoff-bob")
	issue := func(user int64) string {
		code, _, err := enrolment.Issue(ctx, pool, enrolment.KindEnrol, user, nil, time.Now())
		require.NoError(t, err)
		return code
	}
	exec := func(sql string, args ...any) {
		_, err := pool.Exec(ctx, sql, args...)
		require.NoError(t, err)
	}

	aliceCode := issue(alice)
	s, body := post(t, h, "dev-handoff", aliceCode, "alice-cred")
	require.Equal(t, 200, s, body)
	require.NoError(t, st.Authenticate(ctx, "dev-handoff", "alice-cred"))
	require.NoError(t, st.RegisterReplacement(ctx, "dev-handoff", "alice-cred", "alice-next"))
	var board int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT board_id FROM board WHERE device_id = 'dev-handoff'`).Scan(&board))

	// The rows leaflab-api's ReleaseBoard closes.
	exec(`UPDATE board_owner_history SET valid_to = NOW() WHERE board_id = $1 AND valid_to IS NULL`, board)
	exec(`UPDATE device_credential SET valid_to = NOW() WHERE board_id = $1 AND valid_to IS NULL`, board)

	assert.ErrorIs(t, st.Authenticate(ctx, "dev-handoff", "alice-cred"), ErrRefused)
	assert.ErrorIs(t, st.Authenticate(ctx, "dev-handoff", "alice-next"), ErrRefused, "pending replacement")
	s, _ = post(t, h, "dev-handoff", aliceCode, "alice-cred")
	assert.Equal(t, 403, s, "replaying the used code does not restore the credential")

	// Firmware left on the unowned board must not reach the next holder.
	exec(`INSERT INTO firmware_offer (board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id)
		VALUES ($1, 'dev', 1, 'aa', 1, 'loc', $2)`, board, alice)
	exec(`INSERT INTO firmware_release (build_number, hardware_target, trust_anchor_marker, signing_key_slot, image_sha256,
		payload_size_bytes, payload_sha256, git_commit, object_key, registry_artifact_id)
		VALUES (1, 'esp32', 'm', 0, repeat('a', 64), 1, repeat('b', 64), 'c', 'k', 'r')`)
	exec(`INSERT INTO firmware_release_approval (board_id, firmware_release_id, approved_by_leaflab_user_id)
		SELECT $1, firmware_release_id, $2 FROM firmware_release`, board, alice)
	exec(`INSERT INTO sensor_desired_change (board_id, target_key, field, value)
		VALUES ($1, 'sensor:1', 'name', '{"name":"stale"}'::jsonb)`, board)

	s, body = post(t, h, "dev-handoff", issue(bob), "bob-cred")
	require.Equal(t, 200, s, body)
	require.NoError(t, st.Authenticate(ctx, "dev-handoff", "bob-cred"))
	offer, err := st.CurrentOffer(ctx, "dev-handoff")
	require.NoError(t, err)
	assert.Nil(t, offer)
	var state string
	require.NoError(t, pool.QueryRow(ctx, `SELECT state FROM firmware_release_approval WHERE board_id = $1`, board).Scan(&state))
	assert.Equal(t, "cancelled", state)
	var openChanges int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM sensor_desired_change
		WHERE board_id = $1 AND valid_to IS NULL`, board).Scan(&openChanges))
	assert.Zero(t, openChanges, "pending changes of the previous owner do not carry over")

	u, n := owner(t, pool, board)
	assert.Equal(t, bob, u)
	assert.Equal(t, 2, n)
	var previous int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM board_owner_history a JOIN board_owner_history b
		ON b.board_id = a.board_id AND b.valid_to IS NULL AND a.valid_to <= b.valid_from
		WHERE a.board_id = $1 AND a.leaflab_user_id = $2`, board, alice).Scan(&previous))
	assert.Equal(t, 1, previous, "alice's period closed before bob's began")
}
