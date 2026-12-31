//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/enrolment"
)

func seedUser(t *testing.T, pool *pgxpool.Pool, sub string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, pool.QueryRow(context.Background(),
		`INSERT INTO leaflab_user (oidc_sub) VALUES ($1) RETURNING leaflab_user_id`, sub).Scan(&id))
	return id
}

func seedBoard(t *testing.T, pool *pgxpool.Pool, dev string, owner int64) int64 {
	t.Helper()
	ctx := context.Background()
	var id int64
	require.NoError(t, pool.QueryRow(ctx, `INSERT INTO board (device_id) VALUES ($1) RETURNING board_id`, dev).Scan(&id))
	if owner != 0 {
		_, err := pool.Exec(ctx, `INSERT INTO board_owner_history (board_id, leaflab_user_id) VALUES ($1,$2)`, id, owner)
		require.NoError(t, err)
	}
	return id
}

func post(t *testing.T, h http.Handler, dev, code, cred string) (int, string) {
	t.Helper()
	b, _ := json.Marshal(EnrolRequest{DeviceID: dev, Code: code, Credential: cred})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/enrol", bytes.NewReader(b)))
	return rec.Code, rec.Body.String()
}

func owner(t *testing.T, pool *pgxpool.Pool, boardID int64) (int64, int) {
	t.Helper()
	var n int
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT count(*) FROM board_owner_history WHERE board_id=$1`, boardID).Scan(&n))
	var u int64
	_ = pool.QueryRow(context.Background(),
		`SELECT leaflab_user_id FROM board_owner_history WHERE board_id=$1 AND valid_to IS NULL`, boardID).Scan(&u)
	return u, n
}

func credHashes(t *testing.T, pool *pgxpool.Pool, boardID int64) (current string, total int) {
	t.Helper()
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT count(*) FROM device_credential WHERE board_id=$1`, boardID).Scan(&total))
	_ = pool.QueryRow(context.Background(),
		`SELECT credential_hash FROM device_credential WHERE board_id=$1 AND valid_to IS NULL`, boardID).Scan(&current)
	return
}

func TestEnrol_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	h := NewServer(NewPostgresStore(pool), nil, TokenConfig{}).Handler()
	alice := seedUser(t, pool, "alice")
	bob := seedUser(t, pool, "bob")
	now := time.Now()
	issue := func(kind string, user int64, board *int64) string {
		c, _, err := enrolment.Issue(ctx, pool, kind, user, board, now)
		require.NoError(t, err)
		return c
	}

	t.Run("unknown device creates board owned by issuer", func(t *testing.T) {
		code := issue(enrolment.KindEnrol, alice, nil)
		status, body := post(t, h, "dev-new", code, "cred-new-secret")
		require.Equal(t, 200, status, body)
		var bid int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT board_id FROM board WHERE device_id='dev-new'`).Scan(&bid))
		u, n := owner(t, pool, bid)
		assert.Equal(t, alice, u)
		assert.Equal(t, 1, n)
		cur, total := credHashes(t, pool, bid)
		assert.Equal(t, hashCredential("cred-new-secret"), cur)
		assert.NotContains(t, cur, "cred-new-secret")
		assert.Equal(t, 1, total)
		var recorded int64
		require.NoError(t, pool.QueryRow(ctx, `SELECT enrolled_board_id FROM enrolment_code
			WHERE issuer_leaflab_user_id = $1 AND consumed_at IS NOT NULL`, alice).Scan(&recorded))
		assert.Equal(t, bid, recorded, "the code names the board that used it")
		// code is single use
		status, _ = post(t, h, "dev-new2", code, "x")
		assert.Equal(t, 403, status)
		// a board that lost the reply repeats the same request
		status, body = post(t, h, "dev-new", code, "cred-new-secret")
		assert.Equal(t, 200, status, body)
		_, total = credHashes(t, pool, bid)
		assert.Equal(t, 1, total, "repeat writes nothing")
		status, _ = post(t, h, "dev-new", code, "other-cred")
		assert.Equal(t, 403, status)
	})

	t.Run("board with no owner is claimed, history stays on board", func(t *testing.T) {
		bid := seedBoard(t, pool, "dev-ownerless", 0)
		status, body := post(t, h, "dev-ownerless", issue(enrolment.KindEnrol, bob, nil), "c1")
		require.Equal(t, 200, status, body)
		var got EnrolResponse
		require.NoError(t, json.Unmarshal([]byte(body), &got))
		assert.Equal(t, bid, got.BoardID)
		u, _ := owner(t, pool, bid)
		assert.Equal(t, bob, u)
	})

	t.Run("issuer already owner re-enrols and replaces credential", func(t *testing.T) {
		bid := seedBoard(t, pool, "dev-mine", alice)
		require.Equal(t, 200, func() int { s, _ := post(t, h, "dev-mine", issue(enrolment.KindEnrol, alice, nil), "old"); return s }())
		s, body := post(t, h, "dev-mine", issue(enrolment.KindEnrol, alice, nil), "new")
		require.Equal(t, 200, s, body)
		cur, total := credHashes(t, pool, bid)
		assert.Equal(t, hashCredential("new"), cur)
		assert.Equal(t, 2, total)
		u, n := owner(t, pool, bid)
		assert.Equal(t, alice, u)
		assert.Equal(t, 1, n)
	})

	t.Run("stored credential plus fresh code re-enrols with that same key", func(t *testing.T) {
		st := NewPostgresStore(pool)
		bid := seedBoard(t, pool, "dev-stored-key", alice)
		_, _ = post(t, h, "dev-stored-key", issue(enrolment.KindEnrol, alice, nil), "stored-key")
		before, _ := credHashes(t, pool, bid)
		assert.Equal(t, hashCredential("stored-key"), before)

		s, body := post(t, h, "dev-stored-key", issue(enrolment.KindEnrol, alice, nil), "stored-key")
		require.Equal(t, 200, s, body)
		cur, _ := credHashes(t, pool, bid)
		assert.Equal(t, hashCredential("stored-key"), cur)
		u, n := owner(t, pool, bid)
		assert.Equal(t, alice, u)
		assert.Equal(t, 1, n)
		require.NoError(t, st.Authenticate(ctx, "dev-stored-key", "stored-key"))
	})

	t.Run("stored credential and code claims an unowned board with that key", func(t *testing.T) {
		st := NewPostgresStore(pool)
		bid := seedBoard(t, pool, "dev-unowned-key", 0)
		s, body := post(t, h, "dev-unowned-key", issue(enrolment.KindEnrol, bob, nil), "stored-key-2")
		require.Equal(t, 200, s, body)
		u, n := owner(t, pool, bid)
		assert.Equal(t, bob, u)
		assert.Equal(t, 1, n)
		cur, _ := credHashes(t, pool, bid)
		assert.Equal(t, hashCredential("stored-key-2"), cur)
		require.NoError(t, st.Authenticate(ctx, "dev-unowned-key", "stored-key-2"))
	})

	t.Run("another owner's board refuses ordinary code and changes nothing", func(t *testing.T) {
		bid := seedBoard(t, pool, "dev-alices", alice)
		_, _ = post(t, h, "dev-alices", issue(enrolment.KindEnrol, alice, nil), "alice-cred")
		before, _ := credHashes(t, pool, bid)
		code := issue(enrolment.KindEnrol, bob, nil)
		s, _ := post(t, h, "dev-alices", code, "bob-cred")
		assert.Equal(t, 403, s)
		u, n := owner(t, pool, bid)
		assert.Equal(t, alice, u)
		assert.Equal(t, 1, n)
		after, total := credHashes(t, pool, bid)
		assert.Equal(t, before, after)
		assert.Equal(t, 1, total)
		var attempts int
		require.NoError(t, pool.QueryRow(ctx, `SELECT failed_attempts FROM enrolment_code WHERE consumed_at IS NULL AND issuer_leaflab_user_id=$1 AND kind='enrol' ORDER BY enrolment_code_id DESC LIMIT 1`, bob).Scan(&attempts))
		assert.Equal(t, 1, attempts)
	})

	t.Run("re-pair code from current owner succeeds and replaces credential", func(t *testing.T) {
		bid := seedBoard(t, pool, "dev-repair", alice)
		_, _ = post(t, h, "dev-repair", issue(enrolment.KindEnrol, alice, nil), "orig")
		s, body := post(t, h, "dev-repair", issue(enrolment.KindRepair, alice, &bid), "repaired")
		require.Equal(t, 200, s, body)
		cur, total := credHashes(t, pool, bid)
		assert.Equal(t, hashCredential("repaired"), cur)
		assert.Equal(t, 2, total)
		u, _ := owner(t, pool, bid)
		assert.Equal(t, alice, u)
	})

	t.Run("re-pair code is refused for a different board or a non-owner issuer", func(t *testing.T) {
		b1 := seedBoard(t, pool, "dev-rp1", alice)
		b2 := seedBoard(t, pool, "dev-rp2", alice)
		s, _ := post(t, h, "dev-rp2", issue(enrolment.KindRepair, alice, &b1), "c")
		assert.Equal(t, 403, s)
		s, _ = post(t, h, "dev-rp1", issue(enrolment.KindRepair, bob, &b1), "c")
		assert.Equal(t, 403, s)
		for _, b := range []int64{b1, b2} {
			u, n := owner(t, pool, b)
			assert.Equal(t, alice, u)
			assert.Equal(t, 1, n)
			_, total := credHashes(t, pool, b)
			assert.Zero(t, total)
		}
	})

	t.Run("bad code and malformed body", func(t *testing.T) {
		s, _ := post(t, h, "dev-x", "AAAAA-AAAAA", "c")
		assert.Equal(t, 403, s)
		s, _ = post(t, h, "", "c", "c")
		assert.Equal(t, 400, s)
	})
}

func TestEnrol_NoSecretsInLogs_Integration(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	h := NewServer(NewPostgresStore(pool), nil, TokenConfig{}).Handler()
	alice := seedUser(t, pool, "alice")
	code, _, err := enrolment.Issue(ctx, pool, enrolment.KindEnrol, alice, nil, time.Now())
	require.NoError(t, err)
	s, body := post(t, h, "dev-leak", code, "SECRET-CRED-123")
	require.Equal(t, 200, s, body)
	post(t, h, "dev-leak", code, "SECRET-CRED-456")
	out := buf.String() + body
	for _, secret := range []string{code, enrolment.Normalize(code), "SECRET-CRED-123", "SECRET-CRED-456"} {
		assert.NotContains(t, out, secret)
	}
}

func TestCurrentOffer_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	st := NewPostgresStore(pool)
	user := seedUser(t, pool, "offer-user")
	board := seedBoard(t, pool, "dev-offer", user)

	o, err := st.CurrentOffer(ctx, "dev-offer")
	require.NoError(t, err)
	assert.Nil(t, o)

	_, err = pool.Exec(ctx, `INSERT INTO firmware_offer (board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id, superseded_at)
		VALUES ($1,'dev',1,'aa',10,'old',$2,NOW())`, board, user)
	require.NoError(t, err)
	o, err = st.CurrentOffer(ctx, "dev-offer")
	require.NoError(t, err)
	assert.Nil(t, o, "superseded offer is not carried")

	_, err = pool.Exec(ctx, `INSERT INTO firmware_offer (board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id)
		VALUES ($1,'dev',2,'bb',20,'new',$2)`, board, user)
	require.NoError(t, err)
	o, err = st.CurrentOffer(ctx, "dev-offer")
	require.NoError(t, err)
	require.NotNil(t, o)
	assert.EqualValues(t, 2, o.Build)
	assert.Equal(t, "new", o.Location)
}

// A new ownership clears the board's name; a re-pair by the current owner
// opens no ownership, so the name and the ownership start stay.
func TestEnrol_OwnershipBoundaryBoardName_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	h := NewServer(NewPostgresStore(pool), nil, TokenConfig{}).Handler()
	alice := seedUser(t, pool, "name-alice")
	bob := seedUser(t, pool, "name-bob")
	issue := func(user int64) string {
		c, _, err := enrolment.Issue(ctx, pool, enrolment.KindEnrol, user, nil, time.Now())
		require.NoError(t, err)
		return c
	}
	boardName := func(bid int64) *string {
		var n *string
		require.NoError(t, pool.QueryRow(ctx, `SELECT name FROM board WHERE board_id=$1`, bid).Scan(&n))
		return n
	}

	t.Run("new ownership clears the board name", func(t *testing.T) {
		bid := seedBoard(t, pool, "dev-name-new", 0)
		_, err := pool.Exec(ctx, `UPDATE board SET name='old label' WHERE board_id=$1`, bid)
		require.NoError(t, err)
		s, body := post(t, h, "dev-name-new", issue(bob), "cred-name-new")
		require.Equal(t, 200, s, body)
		assert.Nil(t, boardName(bid), "the previous label must not reach the new owner")
	})

	t.Run("re-pair by the current owner keeps name and ownership start", func(t *testing.T) {
		bid := seedBoard(t, pool, "dev-name-keep", alice)
		_, err := pool.Exec(ctx, `UPDATE board SET name='kept label' WHERE board_id=$1`, bid)
		require.NoError(t, err)
		var startBefore time.Time
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT valid_from FROM board_owner_history WHERE board_id=$1 AND valid_to IS NULL`, bid).Scan(&startBefore))

		s, body := post(t, h, "dev-name-keep", issue(alice), "cred-name-keep")
		require.Equal(t, 200, s, body)

		require.NotNil(t, boardName(bid))
		assert.Equal(t, "kept label", *boardName(bid))
		var startAfter time.Time
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT valid_from FROM board_owner_history WHERE board_id=$1 AND valid_to IS NULL`, bid).Scan(&startAfter))
		assert.True(t, startBefore.Equal(startAfter), "re-pair opens no new ownership")
	})
}
