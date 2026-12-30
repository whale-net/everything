package archivedelete

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// ErrNotImplemented marks scaffold placeholders.
var ErrNotImplemented = errors.New("not implemented")

const (
	defaultGHCRAPIBaseURL = "https://api.github.com"
	ghcrRequestTimeout    = 30 * time.Second
)

// GHCRConfig holds worker-held GHCR delete credentials. The token needs the
// delete:packages scope and must never be passed to server or UI handlers
// (NFR-1).
type GHCRConfig struct {
	Token string
	// APIBaseURL defaults to https://api.github.com when empty.
	APIBaseURL string
}

// GHCRAdapter deletes container image package versions from GHCR (FR-7).
type GHCRAdapter struct {
	cfg    GHCRConfig
	base   string
	client *http.Client
}

// NewGHCRAdapter validates cfg and returns a GHCR adapter.
func NewGHCRAdapter(cfg GHCRConfig) (*GHCRAdapter, error) {
	if cfg.Token == "" {
		return nil, errors.New("ghcr deletion token is required")
	}
	base := strings.TrimSpace(cfg.APIBaseURL)
	if base == "" {
		base = defaultGHCRAPIBaseURL
	}
	base = strings.TrimRight(base, "/")
	if _, err := url.ParseRequestURI(base); err != nil {
		return nil, fmt.Errorf("invalid ghcr API base URL: %w", err)
	}
	return &GHCRAdapter{
		cfg:    cfg,
		base:   base,
		client: &http.Client{Timeout: ghcrRequestTimeout},
	}, nil
}

// Backend implements Adapter.
func (a *GHCRAdapter) Backend() repository.StorageBackend {
	return repository.StorageBackendGHCR
}

type ghcrPackageRef struct {
	Owner   string
	Package string
	Tag     string
}

type ghcrPackageVersion struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Metadata struct {
		Container struct {
			Tags []string `json:"tags"`
		} `json:"container"`
	} `json:"metadata"`
}

// Delete implements Adapter. A package version that is already absent (404 or
// no matching tag) is an idempotent success (FR-11).
func (a *GHCRAdapter) Delete(ctx context.Context, candidate repository.ArchiveCandidate) (DeleteResult, error) {
	op := "ghcr:" + candidate.ArtifactID
	ref, err := parseGHCRReference(candidate.TargetReference, candidate.Version)
	if err != nil {
		return DeleteResult{}, permanentError(op, err)
	}

	versionID, scope, err := a.findVersionID(ctx, op, ref)
	if err != nil {
		return DeleteResult{}, err
	}
	if versionID == 0 {
		slog.InfoContext(ctx, "ghcr package version already absent",
			"artifact_id", candidate.ArtifactID,
			"owner", ref.Owner,
			"package", ref.Package,
			"tag", ref.Tag,
		)
		return DeleteResult{Status: OutcomeDeleted}, nil
	}

	delURL := fmt.Sprintf("%s/%s/%s/packages/container/%s/versions/%d",
		a.base, scope.kind, url.PathEscape(ref.Owner), url.PathEscape(ref.Package), versionID)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, delURL, nil)
	if err != nil {
		return DeleteResult{}, transientError(op, err)
	}
	a.authorize(req)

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

	slog.InfoContext(ctx, "ghcr package version deleted",
		"artifact_id", candidate.ArtifactID,
		"owner", ref.Owner,
		"package", ref.Package,
		"tag", ref.Tag,
		"version_id", versionID,
	)
	return DeleteResult{Status: OutcomeDeleted}, nil
}

type ghcrPackageScope struct {
	kind string // "orgs" or "users"
}

// findVersionID resolves the package version id for ref.Tag. It returns 0 when
// the package or tag is already absent.
func (a *GHCRAdapter) findVersionID(ctx context.Context, op string, ref ghcrPackageRef) (int64, ghcrPackageScope, error) {
	scopes := []ghcrPackageScope{{kind: "orgs"}, {kind: "users"}}
	for i, scope := range scopes {
		id, found, notFoundPath, err := a.listAndMatchVersion(ctx, op, scope, ref)
		if err != nil {
			return 0, ghcrPackageScope{}, err
		}
		if notFoundPath {
			if i == len(scopes)-1 {
				return 0, scope, nil
			}
			continue
		}
		if !found {
			return 0, scope, nil
		}
		return id, scope, nil
	}
	return 0, ghcrPackageScope{}, nil
}

func (a *GHCRAdapter) listAndMatchVersion(ctx context.Context, op string, scope ghcrPackageScope, ref ghcrPackageRef) (int64, bool, bool, error) {
	next := fmt.Sprintf("%s/%s/%s/packages/container/%s/versions?per_page=100",
		a.base, scope.kind, url.PathEscape(ref.Owner), url.PathEscape(ref.Package))
	for next != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, next, nil)
		if err != nil {
			return 0, false, false, transientError(op, err)
		}
		a.authorize(req)

		resp, err := a.client.Do(req)
		if err != nil {
			return 0, false, false, transientError(op, err)
		}
		if resp.StatusCode == http.StatusNotFound {
			readResponseBody(resp)
			return 0, false, true, nil
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			body := readResponseBody(resp)
			return 0, false, false, classifyHTTPFailure(op, resp.StatusCode, body)
		}

		var versions []ghcrPackageVersion
		decodeErr := json.NewDecoder(resp.Body).Decode(&versions)
		next = nextLink(resp.Header.Get("Link"))
		resp.Body.Close()
		if decodeErr != nil {
			return 0, false, false, transientError(op, fmt.Errorf("decode ghcr package versions: %w", decodeErr))
		}

		for _, v := range versions {
			for _, tag := range v.Metadata.Container.Tags {
				if tag == ref.Tag {
					return v.ID, true, false, nil
				}
			}
			if v.Name != "" && v.Name == ref.Tag {
				return v.ID, true, false, nil
			}
		}
		next = resolveNextLink(a.base, next)
	}
	return 0, false, false, nil
}

func (a *GHCRAdapter) authorize(req *http.Request) {
	req.Header.Set("Authorization", "Bearer "+a.cfg.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
}

// parseGHCRReference parses refs like ghcr.io/<owner>/<package>:<tag>,
// <owner>/<package>@<tag>, or <owner>/<package> with fallbackTag supplying
// the tag. Registry host prefixes other than ghcr.io are stripped when the
// first path segment looks like a host.
func parseGHCRReference(ref, fallbackTag string) (ghcrPackageRef, error) {
	raw := strings.TrimSpace(ref)
	if raw == "" {
		return ghcrPackageRef{}, errors.New("ghcr target reference is empty")
	}
	raw = strings.TrimPrefix(raw, "https://")
	raw = strings.TrimPrefix(raw, "http://")

	if slash := strings.Index(raw, "/"); slash > 0 {
		first := raw[:slash]
		if strings.Contains(first, ".") || strings.Contains(first, ":") || first == "localhost" {
			raw = raw[slash+1:]
		}
	}

	tag := ""
	if at := strings.LastIndex(raw, "@"); at >= 0 {
		tag = raw[at+1:]
		raw = raw[:at]
	}
	slash := strings.LastIndex(raw, "/")
	if colon := strings.LastIndex(raw, ":"); colon > slash {
		tag = raw[colon+1:]
		raw = raw[:colon]
	}
	if tag == "" {
		tag = strings.TrimSpace(fallbackTag)
	}
	raw = strings.Trim(raw, "/")
	segments := strings.SplitN(raw, "/", 2)
	if len(segments) < 2 || segments[0] == "" || segments[1] == "" {
		return ghcrPackageRef{}, fmt.Errorf("ghcr target reference %q must identify <owner>/<package>", ref)
	}
	if tag == "" {
		return ghcrPackageRef{}, fmt.Errorf("ghcr target reference %q has no tag or version", ref)
	}
	return ghcrPackageRef{Owner: segments[0], Package: strings.Trim(segments[1], "/"), Tag: tag}, nil
}

// nextLink extracts the rel="next" URL from a Link response header.
func nextLink(header string) string {
	for _, part := range strings.Split(header, ",") {
		sections := strings.Split(part, ";")
		if len(sections) < 2 {
			continue
		}
		target := strings.TrimSpace(sections[0])
		if !strings.HasPrefix(target, "<") || !strings.HasSuffix(target, ">") {
			continue
		}
		for _, section := range sections[1:] {
			if strings.TrimSpace(section) == `rel="next"` {
				return strings.TrimSuffix(strings.TrimPrefix(target, "<"), ">")
			}
		}
	}
	return ""
}

// resolveNextLink keeps pagination on the configured API base so responses
// from a test or proxy endpoint never redirect credential-bearing requests to
// another host.
func resolveNextLink(base, next string) string {
	if next == "" {
		return ""
	}
	baseURL, err := url.Parse(base)
	if err != nil {
		return ""
	}
	nextURL, err := url.Parse(next)
	if err != nil {
		return ""
	}
	if nextURL.Host != "" && baseURL.Host != "" && !strings.EqualFold(nextURL.Host, baseURL.Host) {
		return ""
	}
	return nextURL.String()
}
