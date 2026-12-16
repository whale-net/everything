// Package githubactions is the registry server's read-only GitHub Actions
// client: it fetches a workflow run's jobs/steps and a job's log so the
// failure-log read can report the failing step. Its credential is a GitHub
// App with actions:read only, separate from the worker's dispatch and
// writeback Apps. A missing or invalid credential surfaces as a typed error
// at call time, never at server startup.
package githubactions

import (
	"context"
	"errors"
	"net/http"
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
	// errNotImplemented marks scaffold stubs filled in by the implementation.
	errNotImplemented = errors.New("githubactions: not implemented")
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
}

// New returns a Client for cfg. It does not validate the credential.
func New(cfg Config) *Client {
	return &Client{cfg: cfg}
}

// RunJobs returns the jobs (and their steps) of workflow run runID.
func (c *Client) RunJobs(ctx context.Context, runID int64) ([]Job, error) {
	return nil, errNotImplemented
}

// JobLog returns the full plain-text log of job jobID.
func (c *Client) JobLog(ctx context.Context, jobID int64) (string, error) {
	return "", errNotImplemented
}
