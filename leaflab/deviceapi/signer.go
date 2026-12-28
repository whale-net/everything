package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	jose "github.com/go-jose/go-jose/v4"
)

// Signer signs JWT signing inputs (base64url(header).base64url(payload)) with
// ES256 and publishes every public key still needed to verify issued tokens.
type Signer interface {
	// Sign returns the JWS compact serialization for the payload.
	Sign(ctx context.Context, payload []byte) (string, error)
	// PublicKeys returns every retained key version, so rotation never
	// invalidates a token issued before it.
	PublicKeys(ctx context.Context) (jose.JSONWebKeySet, error)
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func jwsHeader(kid string) []byte {
	h, _ := json.Marshal(map[string]string{"alg": "ES256", "typ": "JWT", "kid": kid})
	return h
}

func signingInput(kid string, payload []byte) string {
	return b64(jwsHeader(kid)) + "." + b64(payload)
}

// LocalSigner is an in-process ES256 signer with retained key versions; the
// local-dev stand-in for OpenBao transit.
type LocalSigner struct {
	mu     sync.RWMutex
	keys   map[int]*ecdsa.PrivateKey
	latest int
	// prefix makes key ids unique per process, so a broker that cached the
	// JWKS of a previous run never matches a stale key by id.
	prefix string
}

func NewLocalSigner() (*LocalSigner, error) {
	pb := make([]byte, 4)
	if _, err := rand.Read(pb); err != nil {
		return nil, err
	}
	s := &LocalSigner{keys: map[int]*ecdsa.PrivateKey{}, prefix: hex.EncodeToString(pb) + "-"}
	if err := s.Rotate(); err != nil {
		return nil, err
	}
	return s, nil
}

// Rotate adds a new signing key version; older versions stay published.
func (s *LocalSigner) Rotate() error {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.latest++
	s.keys[s.latest] = k
	return nil
}

func (s *LocalSigner) Sign(_ context.Context, payload []byte) (string, error) {
	s.mu.RLock()
	k, v := s.keys[s.latest], s.latest
	s.mu.RUnlock()
	in := signingInput(s.prefix+"v"+strconv.Itoa(v), payload)
	h := sha256.Sum256([]byte(in))
	r, sg, err := ecdsa.Sign(rand.Reader, k, h[:])
	if err != nil {
		return "", err
	}
	raw := make([]byte, 64)
	r.FillBytes(raw[:32])
	sg.FillBytes(raw[32:])
	return in + "." + b64(raw), nil
}

func (s *LocalSigner) PublicKeys(context.Context) (jose.JSONWebKeySet, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var set jose.JSONWebKeySet
	for v, k := range s.keys {
		set.Keys = append(set.Keys, publicJWK(&k.PublicKey, s.prefix+"v"+strconv.Itoa(v)))
	}
	sortKeys(&set)
	return set, nil
}

func publicJWK(pub *ecdsa.PublicKey, kid string) jose.JSONWebKey {
	return jose.JSONWebKey{Key: pub, KeyID: kid, Algorithm: "ES256", Use: "sig"}
}

func sortKeys(set *jose.JSONWebKeySet) {
	sort.Slice(set.Keys, func(i, j int) bool { return set.Keys[i].KeyID < set.Keys[j].KeyID })
}

// TransitSigner signs with an OpenBao/Vault transit ES256 key using JWS
// marshaling; the private key never leaves OpenBao.
type TransitSigner struct {
	Addr, Token, Mount, Key string
	HTTP                    *http.Client
	// Login, when set, supplies the token in place of the static Token.
	Login *KubernetesLogin
}

func (t *TransitSigner) client() *http.Client {
	if t.HTTP != nil {
		return t.HTTP
	}
	return &http.Client{Timeout: 5 * time.Second}
}

func (t *TransitSigner) send(ctx context.Context, method, path, token string, body any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(t.Addr, "/")+"/v1/"+t.Mount+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Vault-Token", token)
	resp, err := t.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("transit request: %w", err)
	}
	return resp, nil
}

func (t *TransitSigner) do(ctx context.Context, method, path string, body any, out any) error {
	token := t.Token
	var err error
	if t.Login != nil {
		if token, err = t.Login.token(ctx, t.client(), t.Addr, ""); err != nil {
			return err
		}
	}
	resp, err := t.send(ctx, method, path, token, body)
	if err != nil {
		return err
	}
	// A 403 can mean the token was revoked before its lease ran out.
	if resp.StatusCode == http.StatusForbidden && t.Login != nil {
		resp.Body.Close()
		if token, err = t.Login.token(ctx, t.client(), t.Addr, token); err != nil {
			return err
		}
		if resp, err = t.send(ctx, method, path, token, body); err != nil {
			return err
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("transit %s: status %d", path, resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (t *TransitSigner) Sign(ctx context.Context, payload []byte) (string, error) {
	// The kid goes in the signed header, so pin the latest version first.
	latest, err := t.latestVersion(ctx)
	if err != nil {
		return "", err
	}
	in := signingInput("v"+strconv.Itoa(latest), payload)
	var out struct {
		Data struct {
			Signature string `json:"signature"`
		} `json:"data"`
	}
	err = t.do(ctx, http.MethodPost, "/sign/"+t.Key+"/sha2-256", map[string]any{
		"input":                b64Std([]byte(in)),
		"key_version":          latest,
		"marshaling_algorithm": "jws",
	}, &out)
	if err != nil {
		return "", err
	}
	// Signature format: vault:v<N>:<base64url raw r||s>.
	parts := strings.SplitN(out.Data.Signature, ":", 3)
	if len(parts) != 3 || parts[1] != "v"+strconv.Itoa(latest) {
		return "", errors.New("transit: unexpected signature format")
	}
	return in + "." + parts[2], nil
}

func b64Std(b []byte) string { return base64.StdEncoding.EncodeToString(b) }

type transitKeys struct {
	Data struct {
		LatestVersion int `json:"latest_version"`
		Keys          map[string]struct {
			PublicKey string `json:"public_key"`
		} `json:"keys"`
	} `json:"data"`
}

func (t *TransitSigner) latestVersion(ctx context.Context) (int, error) {
	var k transitKeys
	if err := t.do(ctx, http.MethodGet, "/keys/"+t.Key, nil, &k); err != nil {
		return 0, err
	}
	return k.Data.LatestVersion, nil
}

func (t *TransitSigner) PublicKeys(ctx context.Context) (jose.JSONWebKeySet, error) {
	var k transitKeys
	if err := t.do(ctx, http.MethodGet, "/keys/"+t.Key, nil, &k); err != nil {
		return jose.JSONWebKeySet{}, err
	}
	var set jose.JSONWebKeySet
	for ver, e := range k.Data.Keys {
		blk, _ := pem.Decode([]byte(e.PublicKey))
		if blk == nil {
			return set, errors.New("transit: bad public key pem")
		}
		pk, err := x509.ParsePKIXPublicKey(blk.Bytes)
		if err != nil {
			return set, err
		}
		ec, ok := pk.(*ecdsa.PublicKey)
		if !ok {
			return set, errors.New("transit: key is not ECDSA")
		}
		set.Keys = append(set.Keys, publicJWK(ec, "v"+ver))
	}
	sortKeys(&set)
	return set, nil
}

// signRaw signs a precomputed signing input and returns the raw signature
// segment; used to emulate transit in tests.
func (s *LocalSigner) signRaw(in string) (string, error) {
	s.mu.RLock()
	k := s.keys[s.latest]
	s.mu.RUnlock()
	h := sha256.Sum256([]byte(in))
	r, sg, err := ecdsa.Sign(rand.Reader, k, h[:])
	if err != nil {
		return "", err
	}
	raw := make([]byte, 64)
	r.FillBytes(raw[:32])
	sg.FillBytes(raw[32:])
	return b64(raw), nil
}
