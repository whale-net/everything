package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const serviceAccountTokenPath = "/var/run/secrets/kubernetes.io/serviceaccount/token"

// KubernetesLogin exchanges the pod's ServiceAccount token for an OpenBao
// token and caches it for most of its lease.
type KubernetesLogin struct {
	Role, Mount, TokenPath string

	mu      sync.Mutex
	cached  string
	renewAt time.Time
}

// token returns the cached token, logging in again when it is due for renewal
// or equals rejected.
func (l *KubernetesLogin) token(ctx context.Context, c *http.Client, addr, rejected string) (string, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.cached != "" && l.cached != rejected && time.Now().Before(l.renewAt) {
		return l.cached, nil
	}
	// Re-read on every login: the projected token rotates.
	jwt, err := os.ReadFile(l.TokenPath)
	if err != nil {
		return "", fmt.Errorf("read service account token: %w", err)
	}
	body, _ := json.Marshal(map[string]string{"role": l.Role, "jwt": strings.TrimSpace(string(jwt))})
	url := strings.TrimRight(addr, "/") + "/v1/auth/" + l.Mount + "/login"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", fmt.Errorf("openbao login: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("openbao login: status %d", resp.StatusCode)
	}
	var out struct {
		Auth struct {
			ClientToken   string `json:"client_token"`
			LeaseDuration int    `json:"lease_duration"`
		} `json:"auth"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("openbao login: %w", err)
	}
	if out.Auth.ClientToken == "" {
		return "", fmt.Errorf("openbao login: no token in response")
	}
	l.cached = out.Auth.ClientToken
	l.renewAt = time.Now().Add(time.Duration(out.Auth.LeaseDuration) * time.Second * 4 / 5)
	return l.cached, nil
}
