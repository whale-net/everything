//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/enrolment"
)

type approvedOfferSigner struct{}

func (approvedOfferSigner) SignURL(_ context.Context, location string, ttl time.Duration) (string, error) {
	return fmt.Sprintf("https://signed.invalid/%s?ttl=%d", location, int(ttl.Seconds())), nil
}

var (
	approvedOfferImageSHA   = strings.Repeat("a", 64)
	approvedOfferPayloadSHA = strings.Repeat("b", 64)
)

func approvedOfferRelease(t *testing.T, pool *pgxpool.Pool, build int64) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(context.Background(), `INSERT INTO firmware_release (build_number,
		hardware_target, trust_anchor_marker, signing_key_slot, image_sha256, payload_size_bytes, payload_sha256,
		git_commit, object_key, registry_artifact_id)
		VALUES ($1, 'esp32', 'marker', 0, $2, 4096, $3, 'abc', $4, $5) RETURNING firmware_release_id`,
		build, approvedOfferImageSHA, approvedOfferPayloadSHA,
		fmt.Sprintf("releases/%d.ota", build), fmt.Sprintf("artifact-%d", build)).Scan(&id))
	return id
}

func approvedOfferExec(t *testing.T, pool *pgxpool.Pool, query string, args ...any) {
	t.Helper()
	_, err := pool.Exec(context.Background(), query, args...)
	require.NoError(t, err)
}

func approvedOfferApprove(t *testing.T, pool *pgxpool.Pool, board, release, by int64) {
	t.Helper()
	approvedOfferExec(t, pool, `INSERT INTO firmware_release_approval (board_id, firmware_release_id,
		approved_by_leaflab_user_id) VALUES ($1, $2, $3)`, board, release, by)
}

// The /v1/token response carries an approved release, and only while the
// approval stands.
func TestApprovedOffer_TokenExchange_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	sg, err := NewLocalSigner()
	require.NoError(t, err)
	srv := httptest.NewServer(NewServer(NewPostgresStore(pool), sg,
		TokenConfig{Issuer: "test", ResourceServerID: "rabbitmq", Vhost: "*"}).
		WithURLSigner(approvedOfferSigner{}).Handler())
	t.Cleanup(srv.Close)
	user := seedUser(t, pool, "approved-owner")

	enrol := func(dev string) int64 {
		code, _, err := enrolment.Issue(ctx, pool, enrolment.KindEnrol, user, nil, time.Now())
		require.NoError(t, err)
		st, body := call(t, srv.URL, "/v1/enrol", EnrolRequest{DeviceID: dev, Code: code, Credential: "cred-" + dev})
		require.Equal(t, http.StatusOK, st, body)
		var got EnrolResponse
		require.NoError(t, json.Unmarshal([]byte(body), &got))
		return got.BoardID
	}
	offer := func(dev string) *OfferResponse {
		st, body := call(t, srv.URL, "/v1/token", TokenRequest{DeviceID: dev, Credential: "cred-" + dev})
		require.Equal(t, http.StatusOK, st, body)
		var got TokenResponse
		require.NoError(t, json.Unmarshal([]byte(body), &got))
		return got.Offer
	}
	board := enrol("approved-board")
	enrol("approved-bystander")

	release := approvedOfferRelease(t, pool, 5)
	assert.Nil(t, offer("approved-board"), "publishing alone offers nothing")

	approvedOfferApprove(t, pool, board, release, user)
	got := offer("approved-board")
	require.NotNil(t, got)
	assert.EqualValues(t, 5, got.Build)
	assert.EqualValues(t, 4096, got.Size, "payload size")
	assert.Equal(t, approvedOfferPayloadSHA, got.SHA256, "payload digest")
	assert.Equal(t, "https://signed.invalid/releases/5.ota?ttl=900", got.URL)
	assert.InDelta(t, time.Now().Add(OfferURLTTL).Unix(), got.URLExpiresAt, 60)
	assert.Nil(t, offer("approved-bystander"), "only the approved board is offered it")

	for _, state := range []string{"installed", "cancelled", "superseded"} {
		approvedOfferExec(t, pool, `UPDATE firmware_release_approval SET state = $2 WHERE board_id = $1`, board, state)
		assert.Nil(t, offer("approved-board"), state)
	}
	approvedOfferExec(t, pool, `UPDATE firmware_release_approval SET state = 'pending' WHERE board_id = $1`, board)

	// The offer lapses when the approver stops owning the board.
	next := seedUser(t, pool, "approved-next-owner")
	approvedOfferExec(t, pool, `UPDATE board_owner_history SET valid_to = NOW() WHERE board_id = $1 AND valid_to IS NULL`, board)
	assert.Nil(t, offer("approved-board"), "unowned")
	approvedOfferExec(t, pool, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1, $2)`, board, next)
	assert.Nil(t, offer("approved-board"), "new owner has approved nothing")

	approvedOfferExec(t, pool, `UPDATE firmware_release_approval SET approved_by_leaflab_user_id = $2 WHERE board_id = $1`, board, next)
	require.NotNil(t, offer("approved-board"))
	// Withdrawal stops the offer even if the approval row is still pending.
	approvedOfferExec(t, pool, `UPDATE firmware_release SET withdrawn_at = NOW(), withdrawn_by = 'op',
		withdraw_reason = 'bad' WHERE firmware_release_id = $1`, release)
	assert.Nil(t, offer("approved-board"), "withdrawn")
}

func TestApprovedOffer_DevPrecedence_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	st := NewPostgresStore(pool)
	user := seedUser(t, pool, "precedence-owner")
	board := seedBoard(t, pool, "precedence-board", user)
	approvedOfferApprove(t, pool, board, approvedOfferRelease(t, pool, 5), user)
	approvedOfferExec(t, pool, `INSERT INTO firmware_offer (board_id, channel, build_number, image_sha256, size_bytes,
		download_location, queued_by_leaflab_user_id) VALUES ($1, 'dev', 100, 'aa', 1, 'dev.ota', $2)`, board, user)

	build := func() int64 {
		o, err := st.CurrentOffer(ctx, "precedence-board")
		require.NoError(t, err)
		require.NotNil(t, o)
		return o.Build
	}
	report := func(devOTA bool) {
		approvedOfferExec(t, pool, `INSERT INTO board_firmware_report (board_id, dev_ota, login_kind)
			VALUES ($1, $2, 'own')`, board, devOTA)
	}

	assert.EqualValues(t, 5, build(), "no report: dev updates are not known to be on")
	report(true)
	assert.EqualValues(t, 100, build(), "a dev offer queued after approval wins")
	report(false)
	assert.EqualValues(t, 5, build(), "a board with dev updates off would reject the dev offer")
}
