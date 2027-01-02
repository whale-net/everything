// Package twilio is calling's small HTTP client for Twilio. It places, ends
// and fetches calls, and checks Twilio's request signature. It never searches
// calls by number.
package twilio

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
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

// SignatureHeader is the header Twilio signs every callback and live
// connection with.
const SignatureHeader = "X-Twilio-Signature"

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

// Call is the part of Twilio's reply that calling keeps. AnsweredBy is
// Twilio's voicemail result; Price and PriceUnit are reported once Twilio has
// priced the line.
type Call struct {
	SID        string
	Status     string
	AnsweredBy string
	Price      *string
	PriceUnit  *string
}

// SignatureChecker checks that a request carries Twilio's signature. The signed
// address is always built from the configured public address, because the
// ingress changes the host and scheme the server sees.
type SignatureChecker struct {
	authToken string
}

// NewSignatureChecker returns a checker for authToken. An empty token refuses
// every request.
func NewSignatureChecker(authToken string) *SignatureChecker {
	return &SignatureChecker{authToken: authToken}
}

// PublicURL builds the address Twilio signed from the configured public base
// address and the request's path and query. It never uses the host the ingress
// presents.
func PublicURL(publicBaseURL, path string, query url.Values) string {
	signed := strings.TrimSuffix(publicBaseURL, "/")
	if path != "" {
		if !strings.HasPrefix(path, "/") {
			path = "/" + path
		}
		signed += path
	}
	if len(query) > 0 {
		signed += "?" + query.Encode()
	}
	return signed
}

// Verify reports whether signature is Twilio's signature for signedURL and
// params, in constant time. params are the posted form fields, or the query
// parameters of the live connection. It reads nothing but what it is given.
func (c *SignatureChecker) Verify(signedURL string, params url.Values, signature string) bool {
	if c == nil || c.authToken == "" || signedURL == "" || signature == "" {
		return false
	}
	mac := hmac.New(sha1.New, []byte(c.authToken))
	_, _ = mac.Write([]byte(signaturePayload(signedURL, params)))
	expected := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	return hmac.Equal([]byte(expected), []byte(signature))
}

// signaturePayload is the address Twilio signed followed by each parameter's
// name and value in name order.
func signaturePayload(signedURL string, params url.Values) string {
	if len(params) == 0 {
		return signedURL
	}
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteString(signedURL)
	for _, name := range names {
		for _, value := range params[name] {
			b.WriteString(name)
			b.WriteString(value)
		}
	}
	return b.String()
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

// decodeCall reads the sid, status, voicemail result and price from a Twilio
// call reply. A price Twilio has not reported is nil, never zero.
func decodeCall(raw []byte) (Call, error) {
	var reply struct {
		SID        string  `json:"sid"`
		Status     string  `json:"status"`
		AnsweredBy string  `json:"answered_by"`
		Price      *string `json:"price"`
		PriceUnit  *string `json:"price_unit"`
	}
	if err := json.Unmarshal(raw, &reply); err != nil {
		return Call{}, err
	}
	if reply.SID == "" {
		return Call{}, errors.New("no sid")
	}
	return Call{
		SID:        reply.SID,
		Status:     reply.Status,
		AnsweredBy: reply.AnsweredBy,
		Price:      nonBlank(reply.Price),
		PriceUnit:  nonBlank(reply.PriceUnit),
	}, nil
}

// nonBlank returns s unless it is nil or blank, so an empty field reads as
// unknown.
func nonBlank(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	return s
}
