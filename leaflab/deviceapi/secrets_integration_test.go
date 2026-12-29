//go:build integration

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/enrolment"
	"github.com/whale-net/everything/leaflab/secretscheck"
	"github.com/whale-net/everything/libs/go/db"
)

func plant(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "-" + hex.EncodeToString(b)
}

// leakySigner fails with an error that embeds the location, as a careless
// storage client might.
type leakySigner struct{}

func (leakySigner) SignURL(_ context.Context, location string, _ time.Duration) (string, error) {
	return "", errors.New("presign failed for " + location)
}

// plantedURLSigner returns a signed-looking URL carrying a planted signature.
type plantedURLSigner struct{ url string }

func (p plantedURLSigner) SignURL(context.Context, string, time.Duration) (string, error) {
	return p.url, nil
}

func call(t *testing.T, base, path string, body any) (int, string) {
	t.Helper()
	var raw []byte
	if s, ok := body.(string); ok {
		raw = []byte(s)
	} else {
		raw, _ = json.Marshal(body)
	}
	resp, err := http.Post(base+path, "application/json", bytes.NewReader(raw))
	require.NoError(t, err)
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.String()
}

// TestPlantedSecretsNeverLeak plants known secrets of every kind, drives
// enrolment, credential exchange and offers (including refusal and failure
// paths) through the real HTTP stack and a real database, then searches the
// captured logs and spans for them and checks the stored credential form.
func TestPlantedSecretsNeverLeak(t *testing.T) {
	ctx := context.Background()
	capt := secretscheck.Install(t)

	seedPool := newLeafLabTestPool(t)
	pool, err := db.NewPool(ctx, seedPool.Config().ConnString()) // traced like production
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	sg, err := NewLocalSigner()
	require.NoError(t, err)
	cfg := TokenConfig{Issuer: "test", ResourceServerID: "rabbitmq", Vhost: "*"}

	location := "firmware/" + plant("PLANTEDLOC") + ".bin"
	signedURL := "https://fw.example.test/" + plant("PLANTEDURL") + "?X-Amz-Signature=" + plant("PLANTEDSIG")
	srv := httptest.NewServer(NewServer(NewPostgresStore(pool), sg, cfg).WithURLSigner(plantedURLSigner{signedURL}).Handler())
	t.Cleanup(srv.Close)
	leakySrv := httptest.NewServer(NewServer(NewPostgresStore(pool), sg, cfg).WithURLSigner(leakySigner{}).Handler())
	t.Cleanup(leakySrv.Close)

	alice := seedUser(t, seedPool, "alice")
	bob := seedUser(t, seedPool, "bob")
	now := time.Now()
	issue := func(kind string, user int64, board *int64) string {
		c, _, err := enrolment.Issue(ctx, pool, kind, user, board, now)
		require.NoError(t, err)
		return c
	}

	credA1, credA2, credB := plant("PLANTEDCRED"), plant("PLANTEDCRED"), plant("PLANTEDCRED")
	const devA, devB = "leaflab-aaaaaaaaaaaa", "leaflab-bbbbbbbbbbbb"
	enrolCodeA, enrolCodeB := issue(enrolment.KindEnrol, alice, nil), issue(enrolment.KindEnrol, bob, nil)
	wrongCode := "ZZZZZ-" + strings.ToUpper(plant("WRONG"))[:5]

	// Enrolment: success, wrong code, another owner's board with an ordinary code.
	st, _ := call(t, srv.URL, "/v1/enrol", EnrolRequest{DeviceID: devA, Code: enrolCodeA, Credential: credA1})
	require.Equal(t, http.StatusOK, st)
	st, _ = call(t, srv.URL, "/v1/enrol", EnrolRequest{DeviceID: devA, Code: wrongCode, Credential: credB})
	require.Equal(t, http.StatusForbidden, st)
	st, _ = call(t, srv.URL, "/v1/enrol", EnrolRequest{DeviceID: devA, Code: enrolCodeB, Credential: credB})
	require.Equal(t, http.StatusForbidden, st)

	var boardA int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT board_id FROM board WHERE device_id=$1`, devA).Scan(&boardA))

	// Re-pair by the owner replaces credA1 with credA2.
	repairCode := issue(enrolment.KindRepair, alice, &boardA)
	st, _ = call(t, srv.URL, "/v1/enrol", EnrolRequest{DeviceID: devA, Code: repairCode, Credential: credA2})
	require.Equal(t, http.StatusOK, st)

	// Credential exchange: current, superseded, unknown device, malformed body.
	st, body := call(t, srv.URL, "/v1/token", TokenRequest{DeviceID: devA, Credential: credA2})
	require.Equal(t, http.StatusOK, st)
	var tr TokenResponse
	require.NoError(t, json.Unmarshal([]byte(body), &tr))
	jwt := tr.Password
	require.NotEmpty(t, jwt)
	st, _ = call(t, srv.URL, "/v1/token", TokenRequest{DeviceID: devA, Credential: credA1})
	require.Equal(t, http.StatusUnauthorized, st)
	st, _ = call(t, srv.URL, "/v1/token", TokenRequest{DeviceID: devB, Credential: credB})
	require.Equal(t, http.StatusUnauthorized, st)
	st, _ = call(t, srv.URL, "/v1/token", `{"device_id":"`+devA+`","credential":"`+credA2+`"`+wrongCode+`}`)
	require.Equal(t, http.StatusBadRequest, st)

	// Offers: queued offer reaches the board; a failing signer must not echo the location.
	_, err = pool.Exec(ctx, `INSERT INTO firmware_offer
		(board_id, channel, build_number, image_sha256, size_bytes, download_location, queued_by_leaflab_user_id)
		VALUES ($1,'dev',7,$2,1024,$3,$4)`, boardA, strings.Repeat("ab", 32), location, alice)
	require.NoError(t, err)
	st, body = call(t, srv.URL, "/v1/token", TokenRequest{DeviceID: devA, Credential: credA2})
	require.Equal(t, http.StatusOK, st)
	require.Contains(t, body, signedURL, "the board itself must receive the offer URL")
	st, _ = call(t, leakySrv.URL, "/v1/token", TokenRequest{DeviceID: devA, Credential: credA2})
	require.Equal(t, http.StatusInternalServerError, st)

	// Database failure paths: an SQL error must not echo bound secrets.
	_, err = pool.Exec(ctx, `ALTER TABLE device_credential RENAME TO device_credential_moved`)
	require.NoError(t, err)
	st, _ = call(t, srv.URL, "/v1/token", TokenRequest{DeviceID: devA, Credential: credA2})
	assert.Equal(t, http.StatusInternalServerError, st)
	st, _ = call(t, srv.URL, "/v1/enrol", EnrolRequest{DeviceID: devB, Code: enrolCodeB, Credential: credB})
	assert.Equal(t, http.StatusInternalServerError, st)
	_, err = pool.Exec(ctx, `ALTER TABLE device_credential_moved RENAME TO device_credential`)
	require.NoError(t, err)

	secrets := []secretscheck.Secret{
		{Kind: "device credential", Value: credA1}, {Kind: "device credential", Value: credA2}, {Kind: "device credential", Value: credB},
		{Kind: "enrolment code", Value: enrolCodeA}, {Kind: "enrolment code", Value: enrolment.Normalize(enrolCodeA)},
		{Kind: "enrolment code", Value: enrolCodeB}, {Kind: "enrolment code", Value: enrolment.Normalize(enrolCodeB)},
		{Kind: "re-pair code", Value: repairCode}, {Kind: "re-pair code", Value: enrolment.Normalize(repairCode)},
		{Kind: "wrong code", Value: wrongCode},
		{Kind: "broker JWT", Value: jwt},
		{Kind: "firmware download URL", Value: signedURL}, {Kind: "firmware URL signature", Value: signedURL[strings.Index(signedURL, "X-Amz"):]},
		{Kind: "firmware location", Value: location},
	}
	capt.AssertNoLeaks(t, secrets...)
	assert.Greater(t, capt.SpanCount(), 10, "request and database spans must be recorded")

	// Stored credentials are irrecoverable hashes of the planted values.
	hexSHA := regexp.MustCompile(`^[0-9a-f]{64}$`)
	rows, err := pool.Query(ctx, `SELECT credential_hash FROM device_credential`)
	require.NoError(t, err)
	defer rows.Close()
	stored := 0
	for rows.Next() {
		var h string
		require.NoError(t, rows.Scan(&h))
		stored++
		assert.Regexp(t, hexSHA, h)
		for _, c := range []string{credA1, credA2, credB} {
			assert.NotContains(t, h, c)
			assert.NotEqual(t, h, hex.EncodeToString([]byte(c)), "stored value must not be a reversible encoding")
		}
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, 2, stored, "credA1 (superseded) and credA2 are stored")
	var cols []string
	crow, err := pool.Query(ctx, `SELECT column_name FROM information_schema.columns WHERE table_name='device_credential'`)
	require.NoError(t, err)
	defer crow.Close()
	for crow.Next() {
		var c string
		require.NoError(t, crow.Scan(&c))
		cols = append(cols, c)
	}
	assert.ElementsMatch(t, []string{"device_credential_id", "board_id", "credential_hash", "pending_hash", "valid_from", "valid_to"}, cols,
		"device_credential must hold no plaintext column")
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM enrolment_code WHERE code_hash LIKE '%'||$1||'%' OR code_hash LIKE '%'||$2||'%'`,
		enrolment.Normalize(enrolCodeA), enrolment.Normalize(repairCode)).Scan(&n))
	assert.Zero(t, n, "enrolment codes are stored only as hashes")
}
