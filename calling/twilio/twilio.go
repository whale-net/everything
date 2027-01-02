// Package twilio is calling's small HTTP client for Twilio. It places, ends
// and fetches calls. It never searches calls by number.
package twilio

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// ErrRejected means Twilio refused the create, so no call was placed.
var ErrRejected = errors.New("calling/twilio: call rejected")

// ErrUnclear means the create may have been accepted, because the reply was
// lost or unreadable after the request was sent. The caller must not retry.
var ErrUnclear = errors.New("calling/twilio: outcome unclear")

// ErrRequestFailed is returned when an end or fetch did not succeed. Its text
// never carries Twilio's reply.
var ErrRequestFailed = errors.New("calling/twilio: request failed")

// maxReplyBytes caps how much of a Twilio reply is read.
const maxReplyBytes = 64 << 10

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
	// AsyncAmdStatusCallback receives the background voicemail result.
	AsyncAmdStatusCallback string
	Record                 bool
}

// Call is the part of Twilio's reply that calling keeps.
type Call struct {
	SID    string
	Status string
}

// CreateCall places one call. A refusal is ErrRejected; any failure after
// the request was sent is ErrUnclear.
func (c *Client) CreateCall(ctx context.Context, in CreateCallInput) (Call, error) {
	form := url.Values{}
	form.Set("To", in.To)
	form.Set("From", in.From)
	form.Set("Url", in.URL)
	form.Set("Method", http.MethodPost)
	form.Set("StatusCallback", in.StatusCallback)
	form.Set("StatusCallbackMethod", http.MethodPost)
	form.Set("Timeout", strconv.Itoa(in.TimeoutSeconds))
	form.Set("TimeLimit", strconv.Itoa(in.TimeLimitSeconds))
	form.Set("Record", strconv.FormatBool(in.Record))
	form.Set("MachineDetection", in.MachineDetection)
	form.Set("AsyncAmd", "true")
	form.Set("AsyncAmdStatusCallback", in.AsyncAmdStatusCallback)
	form.Set("AsyncAmdStatusCallbackMethod", http.MethodPost)
	form.Set("MachineDetectionTimeout", strconv.Itoa(in.AsyncAmdTimeoutSecs))

	resp, body, err := c.do(ctx, http.MethodPost, c.callsPath(), form)
	if err != nil {
		return Call{}, ErrUnclear
	}
	if resp.StatusCode >= 400 && resp.StatusCode < 500 {
		return Call{}, ErrRejected
	}
	if resp.StatusCode != http.StatusCreated {
		return Call{}, ErrUnclear
	}
	call, err := decodeCall(body)
	if err != nil {
		return Call{}, ErrUnclear
	}
	return call, nil
}

// EndCall ends the call sid.
func (c *Client) EndCall(ctx context.Context, sid string) error {
	form := url.Values{}
	form.Set("Status", "completed")
	resp, _, err := c.do(ctx, http.MethodPost, c.callPath(sid), form)
	if err != nil || resp.StatusCode/100 != 2 {
		return ErrRequestFailed
	}
	return nil
}

// FetchCall reads the call sid.
func (c *Client) FetchCall(ctx context.Context, sid string) (Call, error) {
	resp, body, err := c.do(ctx, http.MethodGet, c.callPath(sid), nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		return Call{}, ErrRequestFailed
	}
	call, err := decodeCall(body)
	if err != nil {
		return Call{}, ErrRequestFailed
	}
	return call, nil
}

// callsPath is the account's call collection.
func (c *Client) callsPath() string {
	return "/2010-04-01/Accounts/" + url.PathEscape(c.cfg.AccountSID) + "/Calls.json"
}

// callPath is one call's resource.
func (c *Client) callPath(sid string) string {
	return "/2010-04-01/Accounts/" + url.PathEscape(c.cfg.AccountSID) + "/Calls/" + url.PathEscape(sid) + ".json"
}

// do sends one authenticated request and reads its reply. The returned error
// is the transport's, and callers replace it with a fixed sentinel.
func (c *Client) do(ctx context.Context, method, path string, form url.Values) (*http.Response, []byte, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(c.cfg.BaseURL, "/")+path, body)
	if err != nil {
		return nil, nil, err
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	req.SetBasicAuth(c.cfg.AccountSID, c.cfg.AuthToken)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes))
	if err != nil {
		return resp, nil, err
	}
	return resp, raw, nil
}

// decodeCall reads the sid and status from a Twilio call reply.
func decodeCall(raw []byte) (Call, error) {
	var reply struct {
		SID    string `json:"sid"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return Call{}, err
	}
	if reply.SID == "" {
		return Call{}, errors.New("no sid")
	}
	return Call{SID: reply.SID, Status: reply.Status}, nil
}
