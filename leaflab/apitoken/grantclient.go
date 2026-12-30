package apitoken

import (
	"errors"

	"github.com/whale-net/everything/libs/go/grpcauth"
)

// Messages shown when no separate login client is configured for agent and
// export grants.
const (
	AgentAccessUnavailableMsg  = "agent access is unavailable: no separate agent login client is configured"
	ExportAccessUnavailableMsg = "export access is unavailable: no separate export login client is configured"
)

// Refusals for a user with no usable stored grant.
const (
	AgentConsentRequiredMsg  = "agent access needs your consent: " + consentReason
	ExportConsentRequiredMsg = "export access needs your consent: " + consentReason
	consentReason            = "none is current, and consents given before agent and export access got " +
		"their own login client were removed. Sign in to the LeafLab web UI and consent again " +
		"by connecting your agent, or by opening /authorize there."
)

// NeedsConsent reports whether err means only the user consenting again can
// restore access, as opposed to a transient failure.
func NeedsConsent(err error) bool {
	return errors.Is(err, grpcauth.ErrGrantNotFound) ||
		errors.Is(err, grpcauth.ErrGrantNeedsReauth) ||
		errors.Is(err, grpcauth.ErrGrantRevoked)
}

// SeparateGrantClient reports whether grantClientID names a login client of its
// own. An unset ID, or the web UI's client, does not.
func SeparateGrantClient(grantClientID, uiClientID string) bool {
	return grantClientID != "" && grantClientID != uiClientID
}
