package server

import (
	"fmt"
	"net/url"
	"strings"
)

// RefKind names which web UI page a pasted URL must point at.
type RefKind int

const (
	// RefReleaseRun is the release run page, /releases/{id}.
	RefReleaseRun RefKind = iota
	// RefPromotion is the promotion detail page, /promotions/{id}.
	RefPromotion
)

// pathPrefix is the UI route segment for each page (ui/main.go setupRoutes).
func (k RefKind) pathPrefix() string {
	if k == RefPromotion {
		return "promotions"
	}
	return "releases"
}

// Shape is the accepted URL form for k, as named in error messages.
func (k RefKind) Shape() string {
	if k == RefPromotion {
		return "<ui-base>/promotions/{promotion_id}"
	}
	return "<ui-base>/releases/{release_run_id}"
}

// reservedReleaseSegments are sibling routes under /releases/ that are not run ids.
var reservedReleaseSegments = map[string]bool{"trigger": true}

// ResolveRef turns a tool's id-or-URL input into a bare id. Input without a
// scheme is taken as an id; a URL must be exactly kind's page, with any host,
// trailing slash, query or fragment ignored.
func ResolveRef(input string, kind RefKind) (string, error) {
	in := strings.TrimSpace(input)
	if in == "" {
		return "", fmt.Errorf("an id or a web UI URL (%s) is required", kind.Shape())
	}
	if !strings.Contains(in, "://") {
		if strings.ContainsAny(in, "/?#") {
			return "", unrecognizedURL(in, kind)
		}
		return in, nil
	}
	u, err := url.Parse(in)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", unrecognizedURL(in, kind)
	}
	segs := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(segs) != 2 || segs[0] != kind.pathPrefix() || segs[1] == "" {
		return "", unrecognizedURL(in, kind)
	}
	if kind == RefReleaseRun && reservedReleaseSegments[segs[1]] {
		return "", unrecognizedURL(in, kind)
	}
	id, err := url.PathUnescape(segs[1])
	if err != nil {
		return "", unrecognizedURL(in, kind)
	}
	return id, nil
}

func unrecognizedURL(in string, kind RefKind) error {
	return fmt.Errorf("unrecognized web UI URL %q: accepted URL shape is %s, or pass the bare id", in, kind.Shape())
}

// PageURL builds kind's web UI URL for id under uiBaseURL; empty when no
// base URL is configured.
func PageURL(uiBaseURL string, kind RefKind, id string) string {
	base := strings.TrimRight(uiBaseURL, "/")
	if base == "" || id == "" {
		return ""
	}
	return base + "/" + kind.pathPrefix() + "/" + url.PathEscape(id)
}
