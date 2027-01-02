// Package twilio is calling's small HTTP client for Twilio. It places, ends
// and fetches calls. It never searches calls by number.
package twilio

import (
	"context"
	"errors"
	"net/http"
)

// ErrRejected means Twilio refused the create, so no call was placed.
var ErrRejected = errors.New("calling/twilio: call rejected")

// ErrUnclear means the create may have been accepted, because the reply was
// lost or unreadable after the request was sent. The caller must not retry.
var ErrUnclear = errors.New("calling/twilio: outcome unclear")

// ErrNotImplemented marks a method whose body lands in a later phase.
var ErrNotImplemented = errors.New("calling/twilio: not implemented")

// Config holds the account and endpoint. AuthToken is never printed.
type Config struct {
	BaseURL    string
	AccountSID string
	AuthToken  string
}

// Client talks to Twilio's REST API.
type Client struct {
	cfg  Config
	http *http.Client
}

// New returns a Client that uses hc, or the default client when hc is nil.
func New(cfg Config, hc *http.Client) *Client {
	if hc == nil {
		hc = http.DefaultClient
	}
	return &Client{cfg: cfg, http: hc}
}

// CreateCallInput is one dial. Every field is set by the caller.
type CreateCallInput struct {
	To                  string
	From                string
	URL                 string
	StatusCallback      string
	TimeLimitSeconds    int
	TimeoutSeconds      int
	MachineDetection    string
	AsyncAmdTimeoutSecs int
	Record              bool
}

// Call is the part of Twilio's reply that calling keeps.
type Call struct {
	SID    string
	Status string
}

// CreateCall places one call.
func (c *Client) CreateCall(ctx context.Context, in CreateCallInput) (Call, error) {
	_ = ctx
	_ = in
	return Call{}, ErrNotImplemented
}

// EndCall ends the call sid.
func (c *Client) EndCall(ctx context.Context, sid string) error {
	_ = ctx
	_ = sid
	return ErrNotImplemented
}

// FetchCall reads the call sid.
func (c *Client) FetchCall(ctx context.Context, sid string) (Call, error) {
	_ = ctx
	_ = sid
	return Call{}, ErrNotImplemented
}
