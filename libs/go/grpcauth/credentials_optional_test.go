package grpcauth

import (
	"context"
	"testing"
)

func TestUserTokenCredsMissingToken(t *testing.T) {
	ctx := context.Background()
	if _, err := (&userTokenCreds{mode: AuthModeOIDC}).GetRequestMetadata(ctx); err == nil {
		t.Fatal("required creds must error without a token")
	}
	md, err := (&userTokenCreds{mode: AuthModeOIDC, optional: true}).GetRequestMetadata(ctx)
	if err != nil || len(md) != 0 {
		t.Fatalf("optional creds: md=%v err=%v", md, err)
	}
	md, err = (&userTokenCreds{mode: AuthModeOIDC, optional: true}).GetRequestMetadata(WithUserToken(ctx, "tok"))
	if err != nil || md["authorization"] != "Bearer tok" {
		t.Fatalf("optional creds with token: md=%v err=%v", md, err)
	}
}

// AuthModeNone must still forward a token present in the context: leaflab-mcp
// runs locally in this mode while leaflab-api verifies the forwarded claim.
func TestUserTokenCredsForwardsTokenInAuthModeNone(t *testing.T) {
	ctx := WithUserToken(context.Background(), "claim-token")
	for _, mode := range []AuthMode{AuthModeNone, AuthModeOIDC} {
		md, err := (&userTokenCreds{mode: mode}).GetRequestMetadata(ctx)
		if err != nil {
			t.Fatalf("mode %s with token: unexpected error: %v", mode, err)
		}
		if md["authorization"] != "Bearer claim-token" {
			t.Fatalf("mode %s with token: md=%v, want forwarded authorization", mode, md)
		}
	}
}

func TestUserTokenCredsAuthModeNoneWithoutTokenSendsNoMetadata(t *testing.T) {
	md, err := (&userTokenCreds{mode: AuthModeNone}).GetRequestMetadata(context.Background())
	if err != nil || len(md) != 0 {
		t.Fatalf("none mode without token: md=%v err=%v, want empty metadata and no error", md, err)
	}
}
