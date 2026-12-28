package mcpurl

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// endpointPath is the filtered endpoint's path under the public base URL. The
// original mounts are this path plus "/" and a persona slug.
const endpointPath = "/mcp"

// Kind classifies the resource a sign-in names.
type Kind int

const (
	// KindInvalid is any address this deployment does not serve over MCP.
	KindInvalid Kind = iota
	// KindUnbound is an empty resource, the server's base address, or one of
	// the original mounts.
	KindUnbound
	// KindBound is /mcp with a valid filter.
	KindBound
)

// Target is a classified sign-in resource.
type Target struct {
	Kind Kind
	// Filter and URL (the canonical URL) are set only for KindBound.
	Filter Filter
	URL    string
}

// Resolver canonicalises and classifies MCP URLs under one public base URL.
type Resolver struct {
	origin string // normalised scheme://host[:port]
	path   string // decoded base path, without a trailing slash
	base   string // origin plus the escaped base path
}

// New returns the Resolver for the MCP server's public base URL, which must
// be an absolute http(s) URL with no userinfo, query or fragment.
func New(publicBaseURL string) (*Resolver, error) {
	u, origin, err := parseAddress(publicBaseURL)
	if err != nil {
		return nil, fmt.Errorf("public base URL: %w", err)
	}
	if u.RawQuery != "" || u.ForceQuery {
		return nil, errors.New("public base URL: must not have a query")
	}
	path := strings.TrimSuffix(u.Path, "/")
	return &Resolver{origin: origin, path: path, base: origin + (&url.URL{Path: path}).EscapedPath()}, nil
}

// Canonical returns the one spelling of f's URL that tokens are bound to.
func (r *Resolver) Canonical(f Filter) string {
	canonical := r.base + endpointPath
	if q := f.Query(); q != "" {
		canonical += "?" + q
	}
	return canonical
}

// Resolve classifies a sign-in resource. The error is non-nil exactly when
// the Kind is KindInvalid, and says why.
func (r *Resolver) Resolve(resource string) (Target, error) {
	if resource == "" {
		return Target{Kind: KindUnbound}, nil
	}
	u, origin, err := parseAddress(resource)
	if err != nil {
		return Target{}, err
	}
	path, underBase := strings.CutPrefix(u.Path, r.path)
	if origin != r.origin || !underBase {
		return Target{}, errors.New("not an address this server serves")
	}

	if path == endpointPath {
		f, err := ParseFilter(u.RawQuery)
		if err != nil {
			return Target{}, err
		}
		return Target{Kind: KindBound, Filter: f, URL: r.Canonical(f)}, nil
	}
	if !isUnboundPath(path) {
		return Target{}, errors.New("not an address this server serves")
	}
	if u.RawQuery != "" || u.ForceQuery {
		return Target{}, errors.New("this address takes no query")
	}
	return Target{Kind: KindUnbound}, nil
}

func isUnboundPath(path string) bool {
	if path == "" || path == "/" {
		return true
	}
	for _, slug := range slugs {
		if path == endpointPath+"/"+slug {
			return true
		}
	}
	return false
}

// parseAddress parses an absolute http(s) URL and returns it with its
// normalised origin: lower-case scheme and host, default port dropped.
func parseAddress(raw string) (*url.URL, string, error) {
	// url.Parse does not report an empty fragment.
	if strings.Contains(raw, "#") {
		return nil, "", errors.New("must not have a fragment")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, "", errors.New("not a valid URL")
	}
	defaultPort := map[string]string{"http": ":80", "https": ":443"}[u.Scheme]
	if defaultPort == "" || u.Hostname() == "" {
		return nil, "", errors.New("must be an absolute http or https URL")
	}
	if u.User != nil {
		return nil, "", errors.New("must not have userinfo")
	}
	// An encoded slash is not a path separator, but u.Path decodes it to one.
	if strings.Contains(strings.ToLower(u.EscapedPath()), "%2f") {
		return nil, "", errors.New("must not have an encoded slash in its path")
	}
	host := strings.TrimSuffix(strings.TrimSuffix(asciiLower(u.Host), defaultPort), ":")
	return u, u.Scheme + "://" + host, nil
}

// asciiLower lower-cases only A-Z. strings.ToLower also folds some non-ASCII
// letters onto ASCII ones, which would make two different hosts look equal.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, s)
}
