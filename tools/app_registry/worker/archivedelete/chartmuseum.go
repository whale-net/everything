package archivedelete

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

const chartMuseumRequestTimeout = 30 * time.Second

// ChartMuseumConfig holds worker-held ChartMuseum delete credentials (NFR-1).
type ChartMuseumConfig struct {
	BaseURL  string
	Username string
	Password string
}

// ChartMuseumAdapter deletes Helm chart versions from ChartMuseum (FR-7).
type ChartMuseumAdapter struct {
	cfg    ChartMuseumConfig
	base   string
	client *http.Client
}

// NewChartMuseumAdapter validates cfg and returns a ChartMuseum adapter.
func NewChartMuseumAdapter(cfg ChartMuseumConfig) (*ChartMuseumAdapter, error) {
	if cfg.BaseURL == "" {
		return nil, errors.New("chartmuseum base URL is required")
	}
	if cfg.Username == "" || cfg.Password == "" {
		return nil, errors.New("chartmuseum delete credentials are required")
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if _, err := url.ParseRequestURI(base); err != nil {
		return nil, fmt.Errorf("invalid chartmuseum base URL: %w", err)
	}
	return &ChartMuseumAdapter{
		cfg:    cfg,
		base:   base,
		client: &http.Client{Timeout: chartMuseumRequestTimeout},
	}, nil
}

// Backend implements Adapter.
func (a *ChartMuseumAdapter) Backend() repository.StorageBackend {
	return repository.StorageBackendChartMuseum
}

// Delete implements Adapter. A chart version already absent (404) is an
// idempotent success (FR-11).
func (a *ChartMuseumAdapter) Delete(ctx context.Context, candidate repository.ArchiveCandidate) (DeleteResult, error) {
	op := "chartmuseum:" + candidate.ArtifactID
	name, version, err := parseChartMuseumReference(candidate.TargetReference, candidate.Version)
	if err != nil {
		return DeleteResult{}, permanentError(op, err)
	}

	delURL := fmt.Sprintf("%s/api/charts/%s/%s", a.base, url.PathEscape(name), url.PathEscape(version))
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, delURL, nil)
	if err != nil {
		return DeleteResult{}, transientError(op, err)
	}
	req.SetBasicAuth(a.cfg.Username, a.cfg.Password)

	resp, err := a.client.Do(req)
	if err != nil {
		return DeleteResult{}, transientError(op, err)
	}
	if resp.StatusCode == http.StatusNotFound {
		readResponseBody(resp)
		return DeleteResult{Status: OutcomeDeleted}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body := readResponseBody(resp)
		return DeleteResult{}, classifyHTTPFailure(op, resp.StatusCode, body)
	}
	readResponseBody(resp)

	slog.InfoContext(ctx, "chartmuseum chart version deleted",
		"artifact_id", candidate.ArtifactID,
		"chart", name,
		"version", version,
	)
	return DeleteResult{Status: OutcomeDeleted}, nil
}

// parseChartMuseumReference accepts a chart name, a chart URL, or a
// <chart>:<version> / <chart>@<version> reference. fallbackVersion supplies the
// version when the reference carries none.
func parseChartMuseumReference(ref, fallbackVersion string) (string, string, error) {
	raw := strings.TrimSpace(ref)
	if raw == "" {
		return "", "", errors.New("chartmuseum target reference is empty")
	}

	namePart := raw
	version := ""
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		u, err := url.Parse(raw)
		if err != nil {
			return "", "", fmt.Errorf("invalid chartmuseum target reference %q: %w", ref, err)
		}
		namePart = strings.Trim(u.Path, "/")
		if namePart == "" {
			return "", "", fmt.Errorf("chartmuseum target reference %q has no chart name", ref)
		}
	} else {
		if at := strings.LastIndex(raw, "@"); at >= 0 {
			version = raw[at+1:]
			namePart = raw[:at]
		}
		slash := strings.LastIndex(namePart, "/")
		if colon := strings.LastIndex(namePart, ":"); colon > slash {
			version = namePart[colon+1:]
			namePart = namePart[:colon]
		}
	}

	if slash := strings.LastIndex(namePart, "/"); slash >= 0 {
		namePart = namePart[slash+1:]
	}
	name := strings.TrimSpace(namePart)
	version = strings.TrimSpace(version)
	if version == "" {
		version = strings.TrimSpace(fallbackVersion)
	}
	if name == "" {
		return "", "", fmt.Errorf("chartmuseum target reference %q has no chart name", ref)
	}
	if version == "" {
		return "", "", fmt.Errorf("chartmuseum target reference %q has no chart version", ref)
	}
	return name, version, nil
}
