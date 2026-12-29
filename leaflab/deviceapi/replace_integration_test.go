//go:build integration

package main

import (
	"context"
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
	"github.com/whale-net/everything/leaflab/secretscheck"
)

type replaceEnv struct {
	pool  *pgxpool.Pool
	url   string
	owner int64
}

func newReplaceEnv(t *testing.T) *replaceEnv {
	t.Helper()
	base := newLeafLabTestPool(t)
	cfg := base.Config()
	cfg.MaxConns = 16 // concurrent requests plus the test's own lock holders
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	sg, err := NewLocalSigner()
	require.NoError(t, err)
	srv := httptest.NewServer(NewServer(NewPostgresStore(pool), sg,
		TokenConfig{Issuer: "test", ResourceServerID: "rabbitmq", Vhost: "*"}).Handler())
	t.Cleanup(srv.Close)
	return &replaceEnv{pool: pool, url: srv.URL, owner: seedUser(t, pool, "replace-owner")}
}

func (e *replaceEnv) enrol(t *testing.T, dev, cred string) int64 {
	t.Helper()
	code, _, err := enrolment.Issue(context.Background(), e.pool, enrolment.KindEnrol, e.owner, nil, time.Now())
	require.NoError(t, err)
	st, body := call(t, e.url, "/v1/enrol", EnrolRequest{DeviceID: dev, Code: code, Credential: cred})
	require.Equal(t, http.StatusOK, st, body)
	var id int64
	require.NoError(t, e.pool.QueryRow(context.Background(), `SELECT board_id FROM board WHERE device_id=$1`, dev).Scan(&id))
	return id
}

func (e *replaceEnv) token(t *testing.T, dev, cred string) int {
	t.Helper()
	st, _ := call(t, e.url, "/v1/token", TokenRequest{DeviceID: dev, Credential: cred})
	return st
}

func (e *replaceEnv) replace(t *testing.T, dev, cur, next string) int {
	t.Helper()
	st, _ := call(t, e.url, "/v1/credential/replace",
		ReplaceCredentialRequest{DeviceID: dev, Credential: cur, NewCredential: next})
	return st
}

// state returns the current row's hashes and the number of rows for the board.
func (e *replaceEnv) state(t *testing.T, board int64) (current, pending string, rows int) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, e.pool.QueryRow(ctx,
		`SELECT credential_hash, COALESCE(pending_hash,'') FROM device_credential WHERE board_id=$1 AND valid_to IS NULL`,
		board).Scan(&current, &pending))
	require.NoError(t, e.pool.QueryRow(ctx, `SELECT count(*) FROM device_credential WHERE board_id=$1`, board).Scan(&rows))
	return
}

// asyncPost is safe to call off the test goroutine; 0 means transport failure.
func (e *replaceEnv) asyncPost(path, body string) <-chan int {
	ch := make(chan int, 1)
	go func() {
		resp, err := http.Post(e.url+path, "application/json", strings.NewReader(body))
		if err != nil {
			ch <- 0
			return
		}
		_ = resp.Body.Close()
		ch <- resp.StatusCode
	}()
	return ch
}

func (e *replaceEnv) asyncToken(dev, cred string) <-chan int {
	return e.asyncPost("/v1/token", fmt.Sprintf(`{"device_id":%q,"credential":%q}`, dev, cred))
}

func (e *replaceEnv) asyncReplace(dev, cur, next string) <-chan int {
	return e.asyncPost("/v1/credential/replace",
		fmt.Sprintf(`{"device_id":%q,"credential":%q,"new_credential":%q}`, dev, cur, next))
}

// waitBlocked waits until n backends are waiting on a lock.
func (e *replaceEnv) waitBlocked(t *testing.T, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		var got int
		err := e.pool.QueryRow(context.Background(),
			`SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock'`).Scan(&got)
		return err == nil && got >= n
	}, 10*time.Second, 10*time.Millisecond, "expected %d blocked backends", n)
}

func TestReplaceCredential_Integration(t *testing.T) {
	capt := secretscheck.Install(t)
	e := newReplaceEnv(t)

	t.Run("old works until the replacement is first used, then is refused", func(t *testing.T) {
		const dev, old, next = "dev-rotate", "ROTATE-OLD-SECRET", "ROTATE-NEW-SECRET"
		board := e.enrol(t, dev, old)
		require.Equal(t, http.StatusNoContent, e.replace(t, dev, old, next))

		cur, pending, rows := e.state(t, board)
		assert.Equal(t, hashCredential(old), cur)
		assert.Equal(t, hashCredential(next), pending, "only the hash is stored")
		assert.Equal(t, 1, rows)
		for range 2 {
			assert.Equal(t, http.StatusOK, e.token(t, dev, old), "old works before the switch")
		}

		require.Equal(t, http.StatusOK, e.token(t, dev, next), "first exchange with the replacement")
		cur, pending, rows = e.state(t, board)
		assert.Equal(t, hashCredential(next), cur)
		assert.Empty(t, pending)
		assert.Equal(t, 2, rows)

		assert.Equal(t, http.StatusUnauthorized, e.token(t, dev, old), "old refused afterwards")
		assert.Equal(t, http.StatusUnauthorized, e.replace(t, dev, old, "ROTATE-AFTER"), "old cannot register")
		assert.Equal(t, http.StatusOK, e.token(t, dev, next), "the replacement keeps working")
		_, pending, rows = e.state(t, board)
		assert.Empty(t, pending)
		assert.Equal(t, 2, rows)
	})

	t.Run("a newer replacement overwrites the pending one", func(t *testing.T) {
		const dev = "dev-overwrite"
		board := e.enrol(t, dev, "OW-OLD-SECRET")
		require.Equal(t, http.StatusNoContent, e.replace(t, dev, "OW-OLD-SECRET", "OW-FIRST-SECRET"))
		require.Equal(t, http.StatusNoContent, e.replace(t, dev, "OW-OLD-SECRET", "OW-SECOND-SECRET"))
		assert.Equal(t, http.StatusUnauthorized, e.token(t, dev, "OW-FIRST-SECRET"))
		assert.Equal(t, http.StatusOK, e.token(t, dev, "OW-OLD-SECRET"), "refused pending changes nothing")
		assert.Equal(t, http.StatusOK, e.token(t, dev, "OW-SECOND-SECRET"))
		cur, _, rows := e.state(t, board)
		assert.Equal(t, hashCredential("OW-SECOND-SECRET"), cur)
		assert.Equal(t, 2, rows)
	})

	t.Run("unknown, pending, foreign and revoked credentials cannot register", func(t *testing.T) {
		const dev, other = "dev-guard", "dev-guard-other"
		board := e.enrol(t, dev, "GUARD-OLD-SECRET")
		e.enrol(t, other, "GUARD-OTHER-SECRET")
		require.Equal(t, http.StatusNoContent, e.replace(t, dev, "GUARD-OLD-SECRET", "GUARD-PENDING-SECRET"))

		refused := func(name, device, cred string) {
			assert.Equal(t, http.StatusUnauthorized, e.replace(t, device, cred, "GUARD-EVIL-SECRET"), name)
		}
		refused("unknown credential", dev, "GUARD-UNKNOWN-SECRET")
		refused("pending credential", dev, "GUARD-PENDING-SECRET")
		refused("another board's credential", dev, "GUARD-OTHER-SECRET")
		refused("unknown device", "dev-nobody", "GUARD-OLD-SECRET")
		_, pending, _ := e.state(t, board)
		assert.Equal(t, hashCredential("GUARD-PENDING-SECRET"), pending, "refusals change nothing")
		assert.Equal(t, http.StatusUnauthorized, e.token(t, other, "GUARD-PENDING-SECRET"), "pending is bound to its board")
		assert.Equal(t, http.StatusUnauthorized, e.token(t, dev, "GUARD-EVIL-SECRET"))

		_, err := e.pool.Exec(context.Background(), `UPDATE device_credential SET valid_to = NOW() WHERE board_id=$1`, board)
		require.NoError(t, err)
		refused("revoked credential", dev, "GUARD-OLD-SECRET")
		assert.Equal(t, http.StatusUnauthorized, e.token(t, dev, "GUARD-PENDING-SECRET"), "revocation discards pending")
	})

	t.Run("invalid requests are rejected", func(t *testing.T) {
		const dev = "dev-invalid"
		board := e.enrol(t, dev, "INVALID-OLD-SECRET")
		assert.Equal(t, http.StatusBadRequest, e.replace(t, dev, "INVALID-OLD-SECRET", "INVALID-OLD-SECRET"))
		assert.Equal(t, http.StatusBadRequest, e.replace(t, dev, "INVALID-OLD-SECRET", ""))
		assert.Equal(t, http.StatusBadRequest, e.replace(t, dev, "", "x"))
		assert.Equal(t, http.StatusBadRequest, e.replace(t, "", "INVALID-OLD-SECRET", "x"))
		_, pending, _ := e.state(t, board)
		assert.Empty(t, pending)
	})

	t.Run("re-enrolment discards a pending replacement", func(t *testing.T) {
		const dev = "dev-reenrol"
		board := e.enrol(t, dev, "RE-OLD-SECRET")
		require.Equal(t, http.StatusNoContent, e.replace(t, dev, "RE-OLD-SECRET", "RE-PENDING-SECRET"))
		e.enrol(t, dev, "RE-ENROLLED-SECRET")
		assert.Equal(t, http.StatusUnauthorized, e.token(t, dev, "RE-PENDING-SECRET"))
		assert.Equal(t, http.StatusUnauthorized, e.token(t, dev, "RE-OLD-SECRET"))
		assert.Equal(t, http.StatusOK, e.token(t, dev, "RE-ENROLLED-SECRET"))
		cur, pending, rows := e.state(t, board)
		assert.Equal(t, hashCredential("RE-ENROLLED-SECRET"), cur)
		assert.Empty(t, pending)
		assert.Equal(t, 2, rows)
	})

	t.Run("concurrent first exchanges all succeed and promote once", func(t *testing.T) {
		const dev, n = "dev-race-exchange", 5
		ctx := context.Background()
		board := e.enrol(t, dev, "RX-OLD-SECRET")
		require.Equal(t, http.StatusNoContent, e.replace(t, dev, "RX-OLD-SECRET", "RX-NEW-SECRET"))

		// Hold the board lock so every exchange has seen the old state before any promotes.
		tx, err := e.pool.Begin(ctx)
		require.NoError(t, err)
		defer tx.Rollback(ctx) //nolint:errcheck
		_, err = tx.Exec(ctx, `SELECT 1 FROM board WHERE board_id=$1 FOR UPDATE`, board)
		require.NoError(t, err)
		var results []<-chan int
		for range n {
			results = append(results, e.asyncToken(dev, "RX-NEW-SECRET"))
		}
		e.waitBlocked(t, n)
		require.NoError(t, tx.Commit(ctx))
		for _, r := range results {
			assert.Equal(t, http.StatusOK, <-r)
		}
		_, _, rows := e.state(t, board)
		assert.Equal(t, 2, rows)
	})

	t.Run("a newer replacement registered while promotion waits wins", func(t *testing.T) {
		const dev = "dev-race-replace-first"
		ctx := context.Background()
		board := e.enrol(t, dev, "RF-OLD-SECRET")
		require.Equal(t, http.StatusNoContent, e.replace(t, dev, "RF-OLD-SECRET", "RF-FIRST-SECRET"))

		tx, err := e.pool.Begin(ctx)
		require.NoError(t, err)
		defer tx.Rollback(ctx) //nolint:errcheck
		_, err = tx.Exec(ctx, `SELECT 1 FROM board WHERE board_id=$1 FOR UPDATE`, board)
		require.NoError(t, err)
		exchange := e.asyncToken(dev, "RF-FIRST-SECRET")
		e.waitBlocked(t, 1)
		require.Equal(t, http.StatusNoContent, e.replace(t, dev, "RF-OLD-SECRET", "RF-SECOND-SECRET"))
		require.NoError(t, tx.Commit(ctx))

		assert.Equal(t, http.StatusUnauthorized, <-exchange)
		cur, pending, rows := e.state(t, board)
		assert.Equal(t, hashCredential("RF-OLD-SECRET"), cur)
		assert.Equal(t, hashCredential("RF-SECOND-SECRET"), pending)
		assert.Equal(t, 1, rows)
	})

	t.Run("a replacement sent while promotion is committing is refused", func(t *testing.T) {
		const dev = "dev-race-promote-first"
		ctx := context.Background()
		board := e.enrol(t, dev, "PF-OLD-SECRET")
		require.Equal(t, http.StatusNoContent, e.replace(t, dev, "PF-OLD-SECRET", "PF-FIRST-SECRET"))

		// Stall the promotion after it has closed the old row but before commit.
		_, err := e.pool.Exec(ctx, `
			CREATE FUNCTION stall_credential_insert() RETURNS trigger LANGUAGE plpgsql AS
				$$ BEGIN PERFORM pg_advisory_xact_lock(4242); RETURN NEW; END $$;
			CREATE TRIGGER stall_credential_insert BEFORE INSERT ON device_credential
				FOR EACH ROW EXECUTE FUNCTION stall_credential_insert();`)
		require.NoError(t, err)
		defer func() {
			_, err := e.pool.Exec(ctx, `DROP TRIGGER stall_credential_insert ON device_credential;
				DROP FUNCTION stall_credential_insert();`)
			assert.NoError(t, err)
		}()
		tx, err := e.pool.Begin(ctx)
		require.NoError(t, err)
		defer tx.Rollback(ctx) //nolint:errcheck
		_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(4242)`)
		require.NoError(t, err)

		exchange := e.asyncToken(dev, "PF-FIRST-SECRET")
		e.waitBlocked(t, 1)
		register := e.asyncReplace(dev, "PF-OLD-SECRET", "PF-SECOND-SECRET")
		e.waitBlocked(t, 2)
		require.NoError(t, tx.Commit(ctx))

		assert.Equal(t, http.StatusOK, <-exchange)
		assert.Equal(t, http.StatusUnauthorized, <-register)
		cur, pending, rows := e.state(t, board)
		assert.Equal(t, hashCredential("PF-FIRST-SECRET"), cur)
		assert.Empty(t, pending)
		assert.Equal(t, 2, rows)
	})

	t.Run("unsynchronised promote and replace never both succeed", func(t *testing.T) {
		const dev = "dev-race-free"
		board := e.enrol(t, dev, "FREE-0")
		current := "FREE-0"
		for i := range 25 {
			first, second := fmt.Sprintf("FREE-%d-a", i), fmt.Sprintf("FREE-%d-b", i)
			require.Equal(t, http.StatusNoContent, e.replace(t, dev, current, first))
			x, r := e.asyncToken(dev, first), e.asyncReplace(dev, current, second)
			got, reg := <-x, <-r
			switch {
			case got == http.StatusOK && reg == http.StatusUnauthorized:
				current = first
			case got == http.StatusUnauthorized && reg == http.StatusNoContent:
				require.Equal(t, http.StatusOK, e.token(t, dev, second))
				current = second
			default:
				t.Fatalf("iteration %d: exchange=%d register=%d", i, got, reg)
			}
			cur, pending, _ := e.state(t, board)
			require.Equal(t, hashCredential(current), cur)
			require.Empty(t, pending)
		}
	})

	var secrets []secretscheck.Secret
	for _, v := range []string{"ROTATE-OLD-SECRET", "ROTATE-NEW-SECRET", "OW-SECOND-SECRET", "GUARD-EVIL-SECRET",
		"GUARD-PENDING-SECRET", "INVALID-OLD-SECRET", "RX-NEW-SECRET", "PF-SECOND-SECRET"} {
		secrets = append(secrets, secretscheck.Secret{Kind: "device credential", Value: v})
	}
	capt.AssertNoLeaks(t, secrets...)
}
