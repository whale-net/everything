package mcpurl

import "errors"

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
	base string
}

// New returns the Resolver for the MCP server's public base URL.
func New(publicBaseURL string) (*Resolver, error) {
	return nil, errors.New("not implemented")
}

// Canonical returns the one spelling of f's URL that tokens are bound to.
func (r *Resolver) Canonical(f Filter) string { return "" }

// Resolve classifies a sign-in resource. The error is non-nil exactly when
// the Kind is KindInvalid, and says why.
func (r *Resolver) Resolve(resource string) (Target, error) {
	return Target{}, errors.New("not implemented")
}
