// Package keycloak provides calling's read-only tester number source.
package keycloak

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const DefaultNumberAttribute = "calling_phone_number"

const (
	lookupTimeout = 5 * time.Second
	maxReplyBytes = 256 << 10
)

// Config identifies the tester realm and calling's read-only service account.
type Config struct {
	Issuer          string
	ClientID        string
	ClientSecret    string
	NumberAttribute string
}

// NumberSource supplies a number to the dial step without keeping a copy.
type NumberSource struct {
	cfg    Config
	client *http.Client
}

func New(cfg Config, client *http.Client) *NumberSource {
	if client == nil {
		client = http.DefaultClient
	}
	if cfg.NumberAttribute == "" {
		cfg.NumberAttribute = DefaultNumberAttribute
	}
	// Do not send credentials to redirects or follow a different user path.
	hc := *client
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &NumberSource{cfg: cfg, client: &hc}
}

var errNumberRead = errors.New("number could not be read")

// TesterNumber reads one user by ID. An empty result means no usable number.
func (s *NumberSource) TesterNumber(ctx context.Context, userID string) (string, error) {
	issuer, err := url.Parse(s.cfg.Issuer)
	if err != nil || issuer.Host == "" || (issuer.Scheme != "https" && issuer.Scheme != "http") ||
		issuer.User != nil || issuer.RawQuery != "" || issuer.ForceQuery || issuer.Fragment != "" ||
		s.cfg.ClientID == "" || s.cfg.ClientSecret == "" || !pathSegment(userID) {
		return "", errNumberRead
	}
	mount, realm, ok := strings.Cut(strings.TrimRight(issuer.EscapedPath(), "/"), "/realms/")
	decodedRealm, err := url.PathUnescape(realm)
	if !ok || err != nil || !pathSegment(decodedRealm) {
		return "", errNumberRead
	}

	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	base := issuer.Scheme + "://" + issuer.Host + mount
	tokenURL := base + "/realms/" + realm + "/protocol/openid-connect/token"
	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader("grant_type=client_credentials"))
	if err != nil {
		return "", errNumberRead
	}
	tokenReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	tokenReq.SetBasicAuth(s.cfg.ClientID, s.cfg.ClientSecret)
	var token struct {
		AccessToken string `json:"access_token"`
	}
	if !s.readJSON(tokenReq, &token) || token.AccessToken == "" {
		return "", errNumberRead
	}

	userURL := base + "/admin/realms/" + realm + "/users/" + url.PathEscape(userID)
	userReq, err := http.NewRequestWithContext(ctx, http.MethodGet, userURL, nil)
	if err != nil {
		return "", errNumberRead
	}
	userReq.Header.Set("Authorization", "Bearer "+token.AccessToken)
	var user *struct {
		Attributes map[string]json.RawMessage `json:"attributes"`
	}
	if !s.readJSON(userReq, &user) || user == nil {
		return "", errNumberRead
	}
	var values []string
	if json.Unmarshal(user.Attributes[s.cfg.NumberAttribute], &values) != nil || len(values) != 1 {
		return "", nil
	}
	return values[0], nil // dial validates the full international format.
}

func pathSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\")
}

func (s *NumberSource) readJSON(req *http.Request, dst any) bool {
	resp, err := s.client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes+1))
	return err == nil && len(body) <= maxReplyBytes && json.Unmarshal(body, dst) == nil
}
