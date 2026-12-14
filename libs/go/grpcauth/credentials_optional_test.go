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
