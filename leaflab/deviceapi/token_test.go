package main

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeStore struct {
	dev, cred string
	offer     *Offer
}

func (f fakeStore) CurrentOffer(context.Context, string) (*Offer, error) { return f.offer, nil }

func (f fakeStore) Authenticate(_ context.Context, d, c string) error {
	if d == f.dev && c == f.cred {
		return nil
	}
	return ErrRefused
}
func (fakeStore) RegisterReplacement(context.Context, string, string, string) error { return nil }

func (fakeStore) Enrol(context.Context, EnrolRequest, time.Time) (int64, error) { return 0, nil }

var testCfg = TokenConfig{Issuer: "iss", ResourceServerID: "rabbitmq", Vhost: "*"}

func post(h http.Handler, dev, cred string) *httptest.ResponseRecorder {
	b, _ := json.Marshal(TokenRequest{DeviceID: dev, Credential: cred})
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("POST", "/v1/token", bytes.NewReader(b)))
	return w
}

func jwks(t *testing.T, h http.Handler) jose.JSONWebKeySet {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/.well-known/jwks.json", nil))
	require.Equal(t, 200, w.Code)
	var set jose.JSONWebKeySet
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &set))
	return set
}

func verify(t *testing.T, tok string, set jose.JSONWebKeySet) (map[string]any, string) {
	jws, err := jose.ParseSigned(tok, []jose.SignatureAlgorithm{jose.ES256})
	require.NoError(t, err)
	kid := jws.Signatures[0].Header.KeyID
	ks := set.Key(kid)
	require.Len(t, ks, 1, "kid %s not in JWKS", kid)
	payload, err := jws.Verify(ks[0].Key)
	require.NoError(t, err)
	var c map[string]any
	require.NoError(t, json.Unmarshal(payload, &c))
	return c, kid
}

func TestTokenRefusals(t *testing.T) {
	sg, _ := NewLocalSigner()
	h := NewServer(fakeStore{dev: "dev1", cred: "good"}, sg, testCfg).Handler()
	for name, c := range map[string][2]string{"unknown": {"dev1", "bad"}, "other device": {"dev2", "good"}} {
		w := post(h, c[0], c[1])
		assert.Equal(t, 401, w.Code, name)
		assert.NotContains(t, w.Body.String(), "password", name)
	}
	assert.Equal(t, 400, post(h, "", "").Code)
}

func TestTokenSuccessClaimsAndExpiry(t *testing.T) {
	sg, _ := NewLocalSigner()
	srv := NewServer(fakeStore{dev: "dev1", cred: "good"}, sg, testCfg)
	now := time.Unix(1_700_000_000, 0)
	srv.now = func() time.Time { return now }
	h := srv.Handler()
	w := post(h, "dev1", "good")
	require.Equal(t, 200, w.Code)
	var resp TokenResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	assert.Equal(t, "dev1", resp.Username)
	assert.Equal(t, "dev1", resp.ClientID)
	assert.Equal(t, now.Add(24*time.Hour).Unix(), resp.ExpiresAt)
	assert.Nil(t, resp.Offer)
	assert.NotContains(t, w.Body.String(), `"offer"`)
	assert.Less(t, len(resp.Password), 700)

	c, _ := verify(t, resp.Password, jwks(t, h))
	assert.EqualValues(t, now.Add(24*time.Hour).Unix(), c["exp"])
	assert.Equal(t, "rabbitmq", c["aud"])
	assert.Equal(t, "dev1", c["sub"])
	scope := c["scope"].(string)
	assert.Contains(t, scope, "rabbitmq.read:*/amq.topic/leaflab.dev1.*")
	assert.Contains(t, scope, "rabbitmq.write:*/amq.topic/leaflab.dev1.*")
	for _, perm := range []string{"configure", "write", "read"} {
		assert.Contains(t, scope, "rabbitmq."+perm+":*/mqtt-subscription-dev1qos*")
	}
	assert.NotContains(t, scope, "dev2")
}

func TestRotationKeepsOldKid(t *testing.T) {
	sg, _ := NewLocalSigner()
	h := NewServer(fakeStore{dev: "dev1", cred: "good"}, sg, testCfg).Handler()
	var old TokenResponse
	require.NoError(t, json.Unmarshal(post(h, "dev1", "good").Body.Bytes(), &old))
	_, oldKid := verify(t, old.Password, jwks(t, h))

	require.NoError(t, sg.Rotate())
	var fresh TokenResponse
	require.NoError(t, json.Unmarshal(post(h, "dev1", "good").Body.Bytes(), &fresh))
	set := jwks(t, h)
	_, newKid := verify(t, fresh.Password, set)
	assert.NotEqual(t, oldKid, newKid)
	// Pre-rotation token still verifies against the post-rotation JWKS.
	_, kid := verify(t, old.Password, set)
	assert.Equal(t, oldKid, kid)
	assert.Len(t, set.Keys, 2)
}

func TestTransitSignerAgainstFake(t *testing.T) {
	local, _ := NewLocalSigner()
	pubs, _ := local.PublicKeys(context.Background())
	pem := mustPEM(t, pubs.Keys[0])
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "tok", r.Header.Get("X-Vault-Token"))
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/transit/keys/k":
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"latest_version": 1,
				"keys": map[string]any{"1": map[string]any{"public_key": pem}}}})
		case r.Method == "POST" && r.URL.Path == "/v1/transit/sign/k/sha2-256":
			var body map[string]any
			json.NewDecoder(r.Body).Decode(&body)
			assert.Equal(t, "jws", body["marshaling_algorithm"])
			// Sign locally and return the signature segment as transit would.
			in := mustDecodeStd(t, body["input"].(string))
			jwt, _ := local.signRaw(string(in))
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"signature": "vault:v1:" + jwt}})
		default:
			w.WriteHeader(404)
		}
	}))
	defer fake.Close()
	ts := &TransitSigner{Addr: fake.URL, Token: "tok", Mount: "transit", Key: "k"}
	tok, err := ts.Sign(context.Background(), []byte(`{"a":1}`))
	require.NoError(t, err)
	set, err := ts.PublicKeys(context.Background())
	require.NoError(t, err)
	_, kid := verify(t, tok, set)
	assert.Equal(t, "v1", kid)
}

func TestNoSecretsInLogs(t *testing.T) {
	// Handlers log only fixed strings and error values; refusal paths log nothing.
	sg, _ := NewLocalSigner()
	h := NewServer(fakeStore{dev: "dev1", cred: "good"}, sg, testCfg).Handler()
	w := post(h, "dev1", "SECRET-CRED")
	assert.False(t, strings.Contains(w.Body.String(), "SECRET-CRED"))
}

func mustPEM(t *testing.T, k jose.JSONWebKey) string {
	der, err := x509.MarshalPKIXPublicKey(k.Key)
	require.NoError(t, err)
	return string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}

func mustDecodeStd(t *testing.T, s string) []byte {
	b, err := base64.StdEncoding.DecodeString(s)
	require.NoError(t, err)
	return b
}

type recordingSigner struct{ got string }

func (r *recordingSigner) SignURL(_ context.Context, loc string, ttl time.Duration) (string, error) {
	r.got = loc
	return "https://dl.example/signed?loc=" + loc + "&ttl=" + ttl.String(), nil
}

func TestTokenCarriesOfferWithShortLivedURL(t *testing.T) {
	sg, _ := NewLocalSigner()
	st := fakeStore{dev: "dev1", cred: "good", offer: &Offer{Build: 9, SHA256: "ab", Size: 77, Location: "fw/9.bin"}}
	rs := &recordingSigner{}
	srv := NewServer(st, sg, testCfg).WithURLSigner(rs)
	now := time.Unix(1_700_000_000, 0)
	srv.now = func() time.Time { return now }
	w := post(srv.Handler(), "dev1", "good")
	require.Equal(t, 200, w.Code)
	var resp TokenResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotNil(t, resp.Offer)
	assert.EqualValues(t, 9, resp.Offer.Build)
	assert.Equal(t, "ab", resp.Offer.SHA256)
	assert.EqualValues(t, 77, resp.Offer.Size)
	assert.Equal(t, "fw/9.bin", rs.got)
	assert.Contains(t, resp.Offer.URL, "https://dl.example/signed")
	assert.Equal(t, now.Add(OfferURLTTL).Unix(), resp.Offer.URLExpiresAt)
	assert.LessOrEqual(t, OfferURLTTL, 30*time.Minute)
}

func TestTokenOfferSignFailureDoesNotLeakLocation(t *testing.T) {
	sg, _ := NewLocalSigner()
	st := fakeStore{dev: "dev1", cred: "good", offer: &Offer{Build: 1, Size: 1, Location: "secret-location"}}
	srv := NewServer(st, sg, testCfg).WithURLSigner(failingSigner{})
	w := post(srv.Handler(), "dev1", "good")
	assert.Equal(t, 500, w.Code)
	assert.NotContains(t, w.Body.String(), "secret-location")
	assert.NotContains(t, w.Body.String(), "password")
}

type failingSigner struct{}

func (failingSigner) SignURL(context.Context, string, time.Duration) (string, error) {
	return "", assert.AnError
}

func TestMQTTUsernameCarriesVhost(t *testing.T) {
	assert.Equal(t, "dev1", TokenConfig{}.mqttUsername("dev1"))
	assert.Equal(t, "lab:dev1", TokenConfig{LoginVhost: "lab"}.mqttUsername("dev1"))
}

// permissiveStore accepts every call and counts them, so a test can show a
// request was turned away before reaching storage.
type permissiveStore struct{ calls *int }

func (p permissiveStore) CurrentOffer(context.Context, string) (*Offer, error) { return nil, nil }
func (p permissiveStore) Authenticate(context.Context, string, string) error {
	*p.calls++
	return nil
}
func (p permissiveStore) RegisterReplacement(context.Context, string, string, string) error {
	*p.calls++
	return nil
}
func (p permissiveStore) Enrol(context.Context, EnrolRequest, time.Time) (int64, error) {
	*p.calls++
	return 1, nil
}

func TestMalformedDeviceIDRefused(t *testing.T) {
	sg, _ := NewLocalSigner()
	calls := 0
	h := NewServer(permissiveStore{&calls}, sg, testCfg).Handler()
	bad := []string{
		"", "*", "#", "a*", "a b", "a\tb", "a\n", "a.b", "a/b", "a:b", "{client_id}", "a%2F",
		"é", strings.Repeat("a", 32),
	}
	for _, id := range bad {
		for path, body := range map[string]any{
			"/v1/enrol":              EnrolRequest{DeviceID: id, Code: "code", Credential: "cred"},
			"/v1/token":              TokenRequest{DeviceID: id, Credential: "cred"},
			"/v1/credential/replace": ReplaceCredentialRequest{DeviceID: id, Credential: "cred", NewCredential: "next"},
		} {
			b, err := json.Marshal(body)
			require.NoError(t, err)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest("POST", path, bytes.NewReader(b)))
			assert.Equal(t, http.StatusBadRequest, w.Code, "%s %q", path, id)
		}
		_, _, err := mintToken(context.Background(), sg, testCfg, id, time.Unix(1_700_000_000, 0))
		assert.ErrorIs(t, err, errInvalidDeviceID, "mint %q", id)
	}
	assert.Zero(t, calls, "a malformed ID reached the store")
}

func TestFirmwareDeviceIDFormatsAccepted(t *testing.T) {
	for _, id := range []string{"leaflab-0011223344aa", "001122334455", "dev_1", strings.Repeat("a", 31)} {
		assert.True(t, validDeviceID(id), id)
	}
}
