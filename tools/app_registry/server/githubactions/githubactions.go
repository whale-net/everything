// Package githubactions is the registry server's read-only GitHub Actions
// client: it fetches a workflow run's jobs/steps and a job's log so the
// failure-log read can report the failing step. Its credential is a GitHub
// App with actions:read only, separate from the worker's dispatch and
// writeback Apps. A missing or invalid credential surfaces as a typed error
// at call time, never at server startup.
package githubactions

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Config is the server's read-only GitHub Actions credential and target repo.
type Config struct {
	// AppID, InstallationID and PrivateKeyPEM identify the actions:read
	// GitHub App. All three empty means the credential is not configured.
	AppID          string
	InstallationID string
	// PrivateKeyPEM is never logged.
	PrivateKeyPEM string
	// Owner and Repo name the repository whose workflow runs are read.
	Owner string
	Repo  string
	// BaseURL defaults to https://api.github.com; overridden in tests.
	BaseURL string
	// HTTPClient defaults to http.DefaultClient.
	HTTPClient *http.Client
}

// Configured reports whether any part of the credential was supplied.
func (c Config) Configured() bool {
	return c.AppID != "" || c.InstallationID != "" || c.PrivateKeyPEM != ""
}

var (
	// ErrCredentialMissing: no credential is configured on this server.
	ErrCredentialMissing = errors.New("github actions credential missing")
	// ErrCredentialInvalid: the credential is malformed, expired or rejected.
	ErrCredentialInvalid = errors.New("github actions credential invalid or expired")
	// ErrLogsExpired: GitHub no longer has the run's or job's logs (404/410).
	ErrLogsExpired = errors.New("github actions logs expired")
	// ErrUnreachable: GitHub could not be reached or returned a server error.
	ErrUnreachable = errors.New("github unreachable")
	// ErrRateLimited: GitHub rate-limited the request (429, or 403 with
	// x-ratelimit-remaining: 0 or Retry-After).
	ErrRateLimited = errors.New("github rate limited")
)

// Step is one step of a workflow job.
type Step struct {
	Number     int
	Name       string
	Status     string
	Conclusion string
}

// Job is one job of a workflow run, with its steps.
type Job struct {
	ID         int64
	Name       string
	Status     string
	Conclusion string
	Steps      []Step
}

// Client reads workflow runs from GitHub Actions. Construction never fails
// and never contacts GitHub; credential problems surface per call.
type Client struct {
	cfg Config

	keyOnce sync.Once
	key     *rsa.PrivateKey
	keyErr  error

	mu          sync.Mutex
	token       string
	tokenExpiry time.Time
}

// New returns a Client for cfg. It does not validate the credential.
func New(cfg Config) *Client {
	return &Client{cfg: cfg}
}

// RunJobs returns the jobs (and their steps) of workflow run runID, from the
// run's latest attempt.
func (c *Client) RunJobs(ctx context.Context, runID int64) ([]Job, error) {
	var jobs []Job
	for page := 1; ; page++ {
		path := fmt.Sprintf("/repos/%s/%s/actions/runs/%d/jobs?filter=latest&per_page=%d&page=%d",
			url.PathEscape(c.cfg.Owner), url.PathEscape(c.cfg.Repo), runID, jobsPageSize, page)
		resp, err := c.get(ctx, path)
		if err != nil {
			return nil, fmt.Errorf("list jobs of run %d: %w", runID, err)
		}
		var body struct {
			TotalCount int `json:"total_count"`
			Jobs       []struct {
				ID         int64  `json:"id"`
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				Steps      []struct {
					Number     int    `json:"number"`
					Name       string `json:"name"`
					Status     string `json:"status"`
					Conclusion string `json:"conclusion"`
				} `json:"steps"`
			} `json:"jobs"`
		}
		err = json.NewDecoder(resp.Body).Decode(&body)
		resp.Body.Close() //nolint:errcheck
		if err != nil {
			return nil, fmt.Errorf("list jobs of run %d: decode: %w", runID, err)
		}
		for _, j := range body.Jobs {
			job := Job{ID: j.ID, Name: j.Name, Status: j.Status, Conclusion: j.Conclusion}
			for _, s := range j.Steps {
				job.Steps = append(job.Steps, Step{Number: s.Number, Name: s.Name, Status: s.Status, Conclusion: s.Conclusion})
			}
			jobs = append(jobs, job)
		}
		if len(body.Jobs) < jobsPageSize || len(jobs) >= body.TotalCount || page >= maxJobPages {
			return jobs, nil
		}
	}
}

// JobLog returns the full plain-text log of job jobID, capped at the last
// maxLogBytes bytes.
func (c *Client) JobLog(ctx context.Context, jobID int64) (string, error) {
	path := fmt.Sprintf("/repos/%s/%s/actions/jobs/%d/logs",
		url.PathEscape(c.cfg.Owner), url.PathEscape(c.cfg.Repo), jobID)
	resp, err := c.get(ctx, path)
	if err != nil {
		return "", fmt.Errorf("download log of job %d: %w", jobID, err)
	}
	defer resp.Body.Close() //nolint:errcheck
	data, err := readTail(resp.Body, maxLogBytes)
	if err != nil {
		return "", fmt.Errorf("download log of job %d: %w: %v", jobID, ErrUnreachable, err)
	}
	return string(data), nil
}

const (
	jobsPageSize = 100
	maxJobPages  = 10
	// maxLogBytes bounds memory per log; callers only need the tail.
	maxLogBytes = 8 << 20
	// tokenRefreshMargin renews a cached installation token before expiry.
	tokenRefreshMargin = 5 * time.Minute
)

// get issues an authenticated GET and maps non-2xx statuses to the package's
// typed errors. The caller closes the returned body.
func (c *Client) get(ctx context.Context, path string) (*http.Response, error) {
	token, err := c.installationToken(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL()+path, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	resp.Body.Close() //nolint:errcheck
	if resp.StatusCode == http.StatusUnauthorized {
		// A rejected cached token: drop it so the next call re-mints.
		c.mu.Lock()
		c.token = ""
		c.mu.Unlock()
	}
	return nil, statusError(resp)
}

// statusError maps a non-2xx GitHub API response to a typed error.
func statusError(resp *http.Response) error {
	code := resp.StatusCode
	switch {
	case isRateLimited(resp):
		return fmt.Errorf("%w: status %d", ErrRateLimited, code)
	case code == http.StatusNotFound || code == http.StatusGone:
		return fmt.Errorf("%w: status %d", ErrLogsExpired, code)
	case code == http.StatusUnauthorized || code == http.StatusForbidden:
		return fmt.Errorf("%w: status %d", ErrCredentialInvalid, code)
	default:
		return fmt.Errorf("%w: status %d", ErrUnreachable, code)
	}
}

// isRateLimited reports whether resp is GitHub's primary or secondary rate
// limit response rather than a permission denial.
func isRateLimited(resp *http.Response) bool {
	switch resp.StatusCode {
	case http.StatusTooManyRequests:
		return true
	case http.StatusForbidden:
		return resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != ""
	default:
		return false
	}
}

// installationToken returns a cached installation token, minting a new one
// when none is cached or the cached one is near expiry.
func (c *Client) installationToken(ctx context.Context) (string, error) {
	if !c.cfg.Configured() {
		return "", ErrCredentialMissing
	}
	if c.cfg.AppID == "" || c.cfg.InstallationID == "" || c.cfg.PrivateKeyPEM == "" {
		return "", fmt.Errorf("%w: app id, installation id and private key must all be set", ErrCredentialInvalid)
	}
	key, err := c.privateKey()
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrCredentialInvalid, err)
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.token != "" && time.Until(c.tokenExpiry) > tokenRefreshMargin {
		return c.token, nil
	}

	jwt, err := signAppJWT(c.cfg.AppID, key, time.Now())
	if err != nil {
		return "", fmt.Errorf("%w: sign app jwt: %v", ErrCredentialInvalid, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL()+"/app/installations/"+url.PathEscape(c.cfg.InstallationID)+"/access_tokens", nil)
	if err != nil {
		return "", fmt.Errorf("mint installation token: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+jwt)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return "", fmt.Errorf("mint installation token: %w: %v", ErrUnreachable, err)
	}
	defer resp.Body.Close() //nolint:errcheck
	switch {
	case resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusOK:
	case isRateLimited(resp):
		return "", fmt.Errorf("mint installation token: %w: status %d", ErrRateLimited, resp.StatusCode)
	case resp.StatusCode >= 500:
		return "", fmt.Errorf("mint installation token: %w: status %d", ErrUnreachable, resp.StatusCode)
	default:
		// 401/403/404 here mean a wrong app id, key or installation.
		return "", fmt.Errorf("mint installation token: %w: status %d", ErrCredentialInvalid, resp.StatusCode)
	}
	var body struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return "", fmt.Errorf("mint installation token: %w: decode: %v", ErrUnreachable, err)
	}
	if body.Token == "" {
		return "", fmt.Errorf("mint installation token: %w: response had no token", ErrCredentialInvalid)
	}
	if body.ExpiresAt.IsZero() {
		body.ExpiresAt = time.Now().Add(time.Hour)
	}
	c.token, c.tokenExpiry = body.Token, body.ExpiresAt
	return c.token, nil
}

func (c *Client) privateKey() (*rsa.PrivateKey, error) {
	c.keyOnce.Do(func() {
		c.key, c.keyErr = parsePrivateKeyPEM(c.cfg.PrivateKeyPEM)
	})
	return c.key, c.keyErr
}

func (c *Client) httpClient() *http.Client {
	if c.cfg.HTTPClient != nil {
		return c.cfg.HTTPClient
	}
	return http.DefaultClient
}

func (c *Client) baseURL() string {
	if c.cfg.BaseURL != "" {
		return strings.TrimSuffix(c.cfg.BaseURL, "/")
	}
	return "https://api.github.com"
}

// readTail reads r to EOF, keeping only its last limit bytes.
func readTail(r io.Reader, limit int) ([]byte, error) {
	buf := make([]byte, 0, 64<<10)
	chunk := make([]byte, 64<<10)
	for {
		n, err := r.Read(chunk)
		buf = append(buf, chunk[:n]...)
		if len(buf) > 2*limit {
			buf = append(buf[:0], buf[len(buf)-limit:]...)
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if len(buf) > limit {
		buf = buf[len(buf)-limit:]
	}
	return buf, nil
}

// signAppJWT builds the RS256 GitHub App JWT the installation-token endpoint
// requires. iat is backdated 60s for clock drift; exp stays under 10 minutes.
func signAppJWT(appID string, key *rsa.PrivateKey, now time.Time) (string, error) {
	headerJSON, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	if err != nil {
		return "", err
	}
	claimsJSON, err := json.Marshal(map[string]any{
		"iat": now.Add(-60 * time.Second).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": appID,
	})
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(claimsJSON)
	hash := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
	if err != nil {
		return "", fmt.Errorf("sign: %w", err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// parsePrivateKeyPEM accepts PKCS#1 (GitHub's download format) or PKCS#8.
func parsePrivateKeyPEM(pemStr string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(pemStr))
	if block == nil {
		return nil, errors.New("parse private key: no PEM block found")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	keyAny, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	rsaKey, ok := keyAny.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("parse private key: not an RSA key")
	}
	return rsaKey, nil
}
