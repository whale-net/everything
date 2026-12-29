package auth

import (
	"testing"

	"github.com/whale-net/everything/libs/go/auth/authtest"
)

// The authtest fakes run the hand-made contract, so this file belongs to the
// unit target only: newFakeSignInHarness lives in signin_test.go.

func TestHandMadeCredentialFake_Contract(t *testing.T) {
	store := authtest.NewBoundCredentialStore()
	testHandMadeCredentialContract(t, store, store.SetExpiry)
}

func TestHandMadeCredentialFake_PresentedAsRenewalIssuesNothing(t *testing.T) {
	testHandMadeTokenAsRenewal(t, newFakeSignInHarness())
}
