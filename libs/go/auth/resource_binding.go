package auth

import "errors"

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
// for (RFC 8707). Every field is required.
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
}

func (b *ResourceBinding) validate() error {
	switch {
	case b.Classify == nil:
		return errors.New("auth: ResourceBinding.Classify is required")
	case b.Credentials == nil:
		return errors.New("auth: ResourceBinding.Credentials is required")
	case b.AuthCodes == nil:
		return errors.New("auth: ResourceBinding.AuthCodes is required")
	}
	return nil
}
