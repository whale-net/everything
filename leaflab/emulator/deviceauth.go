// deviceauth.go gives each simulated board the real per-board credential
// flow: obtain a one-time enrolment code from leaflab-api, enrol with
// leaflab-device-api, then exchange the board credential for a short-lived
// broker JWT that is renewed before it expires. Secrets (codes, credential,
// JWT) are never logged.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// renewMargin is how long before expiry a board swaps to a fresh login.
const renewMargin = 10 * time.Minute

// Login is a broker login returned by POST /v1/token.
type Login struct {
	Username  string `json:"username"`
	ClientID  string `json:"client_id"`
	Password  string `json:"password"` // the JWT
	ExpiresAt int64  `json:"expires_at"`
}

// Expiry returns the login's expiry time.
func (l Login) Expiry() time.Time { return time.Unix(l.ExpiresAt, 0) }

// CodeSource hands out one-time enrolment codes.
type CodeSource interface {
	NewCode(ctx context.Context) (string, error)
}

// grpcCodeSource issues codes through leaflab-api's CreateEnrolmentCode.
type grpcCodeSource struct {
	client pb.LeafLabAPIClient
}

// newGRPCCodeSource dials leaflab-api (plaintext; dev stack only).
func newGRPCCodeSource(addr string) (*grpcCodeSource, *grpc.ClientConn, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, nil, err
	}
	return &grpcCodeSource{client: pb.NewLeafLabAPIClient(conn)}, conn, nil
}

func (g *grpcCodeSource) NewCode(ctx context.Context) (string, error) {
	resp, err := g.client.CreateEnrolmentCode(ctx, &pb.CreateEnrolmentCodeRequest{})
	if err != nil {
		return "", fmt.Errorf("create enrolment code: %w", err)
	}
	return resp.GetCode(), nil
}

// Authenticator enrols one board and serves its current broker login.
type Authenticator struct {
	deviceAPI string
	deviceID  string
	codes     CodeSource
	http      *http.Client
	now       func() time.Time

	credential string

	mu  sync.Mutex
	cur Login
}

// NewAuthenticator builds an Authenticator with a fresh random board credential.
func NewAuthenticator(deviceAPIURL, deviceID string, codes CodeSource) (*Authenticator, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	return &Authenticator{
		deviceAPI:  strings.TrimRight(deviceAPIURL, "/"),
		deviceID:   deviceID,
		codes:      codes,
		http:       &http.Client{Timeout: 10 * time.Second},
		now:        time.Now,
		credential: hex.EncodeToString(buf),
	}, nil
}

// Enrol obtains a code and enrols the board, retrying while the stack
// comes up (api and device API start concurrently under Tilt).
func (a *Authenticator) Enrol(ctx context.Context) error {
	var err error
	for attempt := 0; attempt < 30; attempt++ {
		if err = a.enrolOnce(ctx); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
	return fmt.Errorf("enrol %s: %w", a.deviceID, err)
}

func (a *Authenticator) enrolOnce(ctx context.Context) error {
	code, err := a.codes.NewCode(ctx)
	if err != nil {
		return err
	}
	return a.post(ctx, "/v1/enrol", map[string]string{
		"device_id": a.deviceID, "code": code, "credential": a.credential,
	}, nil)
}

// Token returns the cached login, fetching a new one when none is held or
// the held one is within renewMargin of expiry.
func (a *Authenticator) Token(ctx context.Context) (Login, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cur.Password != "" && a.now().Before(a.cur.Expiry().Add(-renewMargin)) {
		return a.cur, nil
	}
	return a.refreshLocked(ctx)
}

// Refresh forces a new login regardless of the cached one's age.
func (a *Authenticator) Refresh(ctx context.Context) (Login, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.refreshLocked(ctx)
}

func (a *Authenticator) refreshLocked(ctx context.Context) (Login, error) {
	var l Login
	err := a.post(ctx, "/v1/token", map[string]string{
		"device_id": a.deviceID, "credential": a.credential,
	}, &l)
	if err != nil {
		return Login{}, err
	}
	a.cur = l
	return l, nil
}

// NextRenewal is when the held login should be replaced.
func (a *Authenticator) NextRenewal() time.Time {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cur.Expiry().Add(-renewMargin)
}

// post sends a JSON request; the error text never includes request or
// response bodies, which carry secrets.
func (a *Authenticator) post(ctx context.Context, path string, body any, out any) error {
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.deviceAPI+path, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return fmt.Errorf("POST %s: transport error", path)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("POST %s: status %d", path, resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return fmt.Errorf("POST %s: bad response", path)
		}
	}
	return nil
}
