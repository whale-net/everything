//go:build integration

// Two owners on one device API: each board's enrolment, credentials and broker
// login reach only that board, and a handover ends the previous owner's access.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/enrolment"
)

// twoOwnerScope returns the broker scope of a token response. The signature is
// not checked: the test reads only what the device was given.
func twoOwnerScope(t *testing.T, body string) string {
	t.Helper()
	var tok TokenResponse
	require.NoError(t, json.Unmarshal([]byte(body), &tok), body)
	jws, err := jose.ParseSigned(tok.Password, []jose.SignatureAlgorithm{jose.ES256})
	require.NoError(t, err)
	var claims map[string]any
	require.NoError(t, json.Unmarshal(jws.UnsafePayloadWithoutVerification(), &claims))
	scope, _ := claims["scope"].(string)
	return scope
}

func TestTwoOwner_DeviceAPIPaths_Integration(t *testing.T) {
	ctx := context.Background()
	env := newReplaceEnv(t)
	alice := env.owner
	bob := seedUser(t, env.pool, "two-owner-bob")

	issue := func(user int64, kind string, board *int64) string {
		t.Helper()
		code, _, err := enrolment.Issue(ctx, env.pool, kind, user, board, time.Now())
		require.NoError(t, err)
		return code
	}
	enrolAs := func(user int64, dev, cred string) (int, string) {
		t.Helper()
		return call(t, env.url, "/v1/enrol", EnrolRequest{DeviceID: dev,
			Code: issue(user, enrolment.KindEnrol, nil), Credential: cred})
	}
	tokenFor := func(dev, cred string) (int, string) {
		t.Helper()
		return call(t, env.url, "/v1/token", TokenRequest{DeviceID: dev, Credential: cred})
	}
	boardOf := func(dev string) int64 {
		t.Helper()
		var id int64
		require.NoError(t, env.pool.QueryRow(ctx, `SELECT board_id FROM board WHERE device_id=$1`, dev).Scan(&id))
		return id
	}
	// ownerRows returns the current owner and the number of ownership periods.
	ownerRows := func(board int64) (int64, int) { return owner(t, env.pool, board) }
	openOwnerStart := func(board int64) time.Time {
		t.Helper()
		var at time.Time
		require.NoError(t, env.pool.QueryRow(ctx,
			`SELECT valid_from FROM board_owner_history WHERE board_id=$1 AND valid_to IS NULL`, board).Scan(&at))
		return at
	}
	// release closes the rows the ReleaseBoard write closes.
	release := func(board int64) {
		t.Helper()
		_, err := env.pool.Exec(ctx, `UPDATE board_owner_history SET valid_to = NOW() WHERE board_id=$1 AND valid_to IS NULL`, board)
		require.NoError(t, err)
		_, err = env.pool.Exec(ctx, `UPDATE device_credential SET valid_to = NOW() WHERE board_id=$1 AND valid_to IS NULL`, board)
		require.NoError(t, err)
	}

	st, body := enrolAs(alice, "dev-two-a", "two-a-cred")
	require.Equal(t, http.StatusOK, st, body)
	st, body = enrolAs(bob, "dev-two-b", "two-b-cred")
	require.Equal(t, http.StatusOK, st, body)
	boardA, boardB := boardOf("dev-two-a"), boardOf("dev-two-b")

	t.Run("token and broker scope reach only the board's own topics", func(t *testing.T) {
		st, body := tokenFor("dev-two-a", "two-a-cred")
		require.Equal(t, http.StatusOK, st, body)
		scope := twoOwnerScope(t, body)
		assert.Contains(t, scope, "leaflab.dev-two-a.*")
		assert.NotContains(t, scope, "dev-two-b")
		assert.NotContains(t, body, "two-b-cred")

		st, _ = tokenFor("dev-two-a", "two-b-cred")
		assert.Equal(t, http.StatusUnauthorized, st, "B's credential does not open A")
		st, _ = tokenFor("dev-two-b", "two-a-cred")
		assert.Equal(t, http.StatusUnauthorized, st, "A's credential does not open B")
	})

	t.Run("the other owner cannot enrol a board they do not own", func(t *testing.T) {
		before, _ := credHashes(t, env.pool, boardA)
		st, _ := enrolAs(bob, "dev-two-a", "bob-takeover")
		assert.Equal(t, http.StatusForbidden, st)
		u, n := ownerRows(boardA)
		assert.Equal(t, alice, u)
		assert.Equal(t, 1, n)
		after, _ := credHashes(t, env.pool, boardA)
		assert.Equal(t, before, after)
	})

	t.Run("the owner's re-pair keeps ownership start and name", func(t *testing.T) {
		_, err := env.pool.Exec(ctx, `UPDATE board SET name='kept label' WHERE board_id=$1`, boardA)
		require.NoError(t, err)
		startBefore := openOwnerStart(boardA)

		st, body := enrolAs(alice, "dev-two-a", "two-a-cred-2")
		require.Equal(t, http.StatusOK, st, body)
		assert.Equal(t, startBefore, openOwnerStart(boardA), "re-pair opens no new ownership")
		var name *string
		require.NoError(t, env.pool.QueryRow(ctx, `SELECT name FROM board WHERE board_id=$1`, boardA).Scan(&name))
		require.NotNil(t, name)
		assert.Equal(t, "kept label", *name)

		st, _ = tokenFor("dev-two-a", "two-a-cred-2")
		assert.Equal(t, http.StatusOK, st, "re-paired credential is current")
		st, _ = tokenFor("dev-two-a", "two-a-cred")
		assert.Equal(t, http.StatusUnauthorized, st, "replaced credential is refused")
	})

	t.Run("credential replace by the board's own credential", func(t *testing.T) {
		st, _ := env.replaceStatus(t, "dev-two-a", "two-b-cred", "two-a-cred-3")
		assert.Equal(t, http.StatusUnauthorized, st, "another board's credential cannot replace")
		st, _ = env.replaceStatus(t, "dev-two-a", "two-a-cred-2", "two-a-cred-3")
		require.Equal(t, http.StatusNoContent, st)

		st, _ = tokenFor("dev-two-a", "two-a-cred-3")
		assert.Equal(t, http.StatusOK, st, "first use of the pending credential makes it current")
		st, _ = tokenFor("dev-two-a", "two-a-cred-2")
		assert.Equal(t, http.StatusUnauthorized, st)
	})

	t.Run("handover ends the previous owner's access and clears the name", func(t *testing.T) {
		_, err := env.pool.Exec(ctx, `UPDATE board SET name='alice label' WHERE board_id=$1`, boardA)
		require.NoError(t, err)
		release(boardA)
		st, _ := tokenFor("dev-two-a", "two-a-cred-3")
		assert.Equal(t, http.StatusUnauthorized, st, "released board refuses the old owner")

		st, body := enrolAs(bob, "dev-two-a", "bob-cred-a")
		require.Equal(t, http.StatusOK, st, body)
		u, n := ownerRows(boardA)
		assert.Equal(t, bob, u)
		assert.Equal(t, 2, n)
		var name *string
		require.NoError(t, env.pool.QueryRow(ctx, `SELECT name FROM board WHERE board_id=$1`, boardA).Scan(&name))
		assert.Nil(t, name, "the previous owner's label does not reach the new owner")

		st, _ = tokenFor("dev-two-a", "bob-cred-a")
		assert.Equal(t, http.StatusOK, st)
		st, _ = tokenFor("dev-two-a", "two-a-cred-3")
		assert.Equal(t, http.StatusUnauthorized, st)
	})

	t.Run("a claim after release opens a new ownership even for the previous owner", func(t *testing.T) {
		bobStart := openOwnerStart(boardA)
		release(boardA)

		st, body := enrolAs(alice, "dev-two-a", "alice-again")
		require.Equal(t, http.StatusOK, st, body)
		u, n := ownerRows(boardA)
		assert.Equal(t, alice, u)
		assert.Equal(t, 3, n)
		assert.True(t, openOwnerStart(boardA).After(bobStart), "the new ownership starts after the released one")
		st, _ = tokenFor("dev-two-a", "bob-cred-a")
		assert.Equal(t, http.StatusUnauthorized, st)
	})

	t.Run("board B is untouched by A's enrolment, replace and handover", func(t *testing.T) {
		u, n := ownerRows(boardB)
		assert.Equal(t, bob, u)
		assert.Equal(t, 1, n)
		st, _ := tokenFor("dev-two-b", "two-b-cred")
		assert.Equal(t, http.StatusOK, st)
	})
}

// replaceStatus posts a credential replacement and returns the status.
func (e *replaceEnv) replaceStatus(t *testing.T, dev, cur, next string) (int, string) {
	t.Helper()
	return call(t, e.url, "/v1/credential/replace", ReplaceCredentialRequest{DeviceID: dev, Credential: cur, NewCredential: next})
}
