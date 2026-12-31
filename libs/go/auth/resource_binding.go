package auth

import (
	"errors"
	"net/url"
	"time"
)

// ResourceKind says how a sign-in for a requested resource is handled.
type ResourceKind int

const (
	// ResourceInvalid is an address this deployment does not serve. It is the
	// zero value, so an unset result is refused.
	ResourceInvalid ResourceKind = iota
	// ResourceUnbound gets a credential that is not tied to a URL, minted by
	// ProviderConfig.Credentials.
	ResourceUnbound
	// ResourceBound gets a credential that works only for one URL.
	ResourceBound
)

// ResourceBinding makes Provider bind a token to the resource the client asks
// for (RFC 8707). Every field except RequireBound, SignIns and HandMadeLifetime
// is required.
//
// Turn it on only once every server that accepts the bound URLs verifies
// tokens with BoundCredentialStore.Verify.
type ResourceBinding struct {
	// Classify says how to handle a requested resource. For ResourceBound,
	// canonical is the one spelling of the URL that the token is bound to; two
	// spellings of the same URL must return the same canonical. It is ignored
	// for the other kinds. Classify is not called for an absent or empty
	// resource, which is ResourceUnbound.
	Classify func(resource string) (kind ResourceKind, canonical string)

	// Credentials mints, lists and revokes bound credentials. It refuses to
	// mint without a persona, so a caller whose Resolver supplies none (see
	// PersonaCaller) cannot sign in to a bound resource.
	Credentials BoundCredentialStore

	// AuthCodes holds pending codes for bound sign-ins. A multi-replica
	// deployment needs NewPostgresBoundAuthCodeStore.
	AuthCodes BoundAuthCodeStore

	// RequireBound stops this Provider from issuing unbound credentials: a
	// sign-in whose resource is absent, empty or ResourceUnbound gets
	// invalid_target, and so does an exchange of an unbound code issued
	// earlier. Self-serve minting is refused too, unless HandMadeLifetime makes
	// it bound.
	RequireBound bool

	// SignIns makes a bound sign-in renewable: one-hour access tokens, a
	// renewal token, and grant_type=refresh_token at /token. Optional: nil
	// issues a bound token with no expiry and no renewal.
	SignIns SignInStore

	// HandMadeLifetime, when set, makes self-serve POST /credentials mint a
	// credential bound to one URL that expires this long after creation. Zero
	// keeps self-serve creation unbound. Such a credential has no renewal.
	HandMadeLifetime time.Duration
}

// refusesUnbound reports whether unbound credentials may not be issued.
func (b *ResourceBinding) refusesUnbound() bool { return b != nil && b.RequireBound }

func (b *ResourceBinding) validate() error {
	switch {
	case b.Classify == nil:
		return errors.New("auth: ResourceBinding.Classify is required")
	case b.Credentials == nil:
		return errors.New("auth: ResourceBinding.Credentials is required")
	case b.AuthCodes == nil:
		return errors.New("auth: ResourceBinding.AuthCodes is required")
	case b.HandMadeLifetime < 0:
		return errors.New("auth: ResourceBinding.HandMadeLifetime must not be negative")
	}
	return nil
}

// resolve classifies a request's resource parameters. More than one is
// invalid: a token is bound to a single URL.
func (b *ResourceBinding) resolve(values []string) (kind ResourceKind, canonical string) {
	if len(values) > 1 {
		return ResourceInvalid, ""
	}
	if len(values) == 0 || values[0] == "" {
		return ResourceUnbound, ""
	}
	switch kind, canonical = b.Classify(values[0]); {
	case kind == ResourceBound && canonical != "":
		return ResourceBound, canonical
	case kind == ResourceUnbound:
		return ResourceUnbound, ""
	}
	return ResourceInvalid, ""
}

// postQueryNamesResource reports whether a POST's URL query names a resource,
// even an empty one, or cannot be parsed and so might. Resources are read only
// from the body, so such a request must be refused, not treated as unbound.
// A nil b reports false: without Binding the parameter is ignored.
func (b *ResourceBinding) postQueryNamesResource(rawQuery string) bool {
	if b == nil {
		return false
	}
	q, err := url.ParseQuery(rawQuery)
	return err != nil || q.Has("resource")
}

// allowsExchange reports whether a code granted for granted ("" is unbound)
// may be exchanged by a token request with these resource parameters.
func (b *ResourceBinding) allowsExchange(granted string, values []string) bool {
	kind, canonical := b.resolve(values)
	if granted == "" {
		return kind == ResourceUnbound && !b.RequireBound
	}
	namesNone := kind == ResourceUnbound && (len(values) == 0 || values[0] == "")
	return namesNone || (kind == ResourceBound && canonical == granted)
}
