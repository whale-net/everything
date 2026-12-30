package main

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

const (
	apiTokenTestRaw = "9f2c0a4e7b1d3c5e8f0a2b4c6d8e0f1a2b3c4d5e6f708192a3b4c5d6e7f80910"
	apiTokenTestSub = "oidc-sub-owner"
)

// apiTokenFakeStore accepts exactly apiTokenTestRaw and counts Verify calls.
type apiTokenFakeStore struct {
	mu     sync.Mutex
	calls  int
	origin string
	// readOnly withholds change access.
	readOnly bool
}

func (f *apiTokenFakeStore) HasChangeAccess(context.Context, uuid.UUID) (bool, error) {
	return !f.readOnly, nil
}

func (f *apiTokenFakeStore) Verify(_ context.Context, raw string) (string, auth.Credential, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	if raw != apiTokenTestRaw {
		return "", auth.Credential{}, auth.ErrInvalidCredential
	}
	return apiTokenTestSub, auth.Credential{Origin: f.origin}, nil
}

func (f *apiTokenFakeStore) Verified() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *apiTokenFakeStore) Mint(context.Context, string) (string, auth.Credential, error) {
	return "", auth.Credential{}, nil
}

func (f *apiTokenFakeStore) Revoke(context.Context, uuid.UUID, string) error { return nil }

func (f *apiTokenFakeStore) List(context.Context, string) ([]auth.Credential, error) {
	return nil, nil
}

// apiTokenCtx builds an incoming context whose authorization metadata is bearer.
func apiTokenCtx(bearer string) context.Context {
	return metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+bearer))
}

// jwtFailingAuth fails the test if the JWT path runs for an API-token call.
func jwtFailingAuth(t *testing.T) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		t.Errorf("JWT path ran for an API-token call to %s", info.FullMethod)
		return nil, status.Error(codes.Internal, "unexpected JWT path")
	}
}

func TestAPIToken_AcceptedOnlyOnFourMethods(t *testing.T) {
	store := &apiTokenFakeStore{origin: apitoken.OriginTokensPage}
	interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t), store)

	for _, method := range allAuthenticatedMethods() {
		t.Run(method, func(t *testing.T) {
			handler, reached := reachedHandler()
			var seen *grpcauth.Claims
			wrapped := func(ctx context.Context, req interface{}) (interface{}, error) {
				seen, _ = grpcauth.ClaimsFromContext(ctx)
				return handler(ctx, req)
			}
			_, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil, &grpc.UnaryServerInfo{FullMethod: method}, wrapped)
			if apiTokenMethods[method] {
				if err != nil {
					t.Fatalf("token on allowed method refused: %v", err)
				}
				if !*reached || seen == nil || seen.Subject != apiTokenTestSub || seen.Issuer != apitoken.Issuer {
					t.Fatalf("expected handler reached with owner claims, got claims %+v", seen)
				}
				return
			}
			if status.Code(err) != codes.PermissionDenied {
				t.Fatalf("token on %s: want PermissionDenied, got %v", method, err)
			}
			if *reached {
				t.Fatalf("handler reached for %s with an API token", method)
			}
		})
	}
}

func TestAPIToken_RefusedMethodDoesNotVerifyToken(t *testing.T) {
	store := &apiTokenFakeStore{}
	interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t), store)
	_, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil,
		&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/CreateEnrolmentCode"}, func(ctx context.Context, req interface{}) (interface{}, error) {
			return nil, nil
		})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("want PermissionDenied, got %v", err)
	}
	if store.Verified() != 0 {
		t.Fatal("token verified on a method that refuses tokens")
	}
}

func TestAPIToken_InvalidTokenOnAllowedMethodUnauthenticated(t *testing.T) {
	const bogus = "0000000000000000000000000000000000000000000000000000000000000000"
	store := &apiTokenFakeStore{}
	interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t), store)
	handler, reached := reachedHandler()
	_, err := interceptor(apiTokenCtx(bogus), nil,
		&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListBoards"}, handler)
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("want Unauthenticated, got %v", err)
	}
	if *reached {
		t.Fatal("handler reached with an invalid token")
	}
	if strings.Contains(err.Error(), bogus) {
		t.Fatal("error message echoes the presented token")
	}
}

func TestAPIToken_NoStoreRefusesTokens(t *testing.T) {
	interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t), nil)
	_, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil,
		&grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListBoards"}, func(ctx context.Context, req interface{}) (interface{}, error) {
			return nil, nil
		})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("want Unauthenticated, got %v", err)
	}
}

func TestAPIToken_JWTShapedBearerStillTakesJWTPath(t *testing.T) {
	store := &apiTokenFakeStore{}
	var jwtRan bool
	jwt := func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		jwtRan = true
		return handler(ctx, req)
	}
	interceptor := selectiveUnaryInterceptor(jwt, store)
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer aaa.bbb.ccc"))
	handler, _ := reachedHandler()
	_, _ = interceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListBoards"}, handler)
	if !jwtRan {
		t.Fatal("JWT-shaped bearer did not reach the JWT path")
	}
	if store.Verified() != 0 {
		t.Fatal("JWT-shaped bearer was checked against API tokens")
	}
}

func TestAPIToken_StreamRefusesEveryToken(t *testing.T) {
	store := &apiTokenFakeStore{}
	streamAuth := func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		t.Errorf("JWT stream path ran for an API-token call")
		return nil
	}
	interceptor := selectiveStreamInterceptor(streamAuth, store)
	ss := &fakeServerStream{ctx: apiTokenCtx(apiTokenTestRaw)}
	err := interceptor(nil, ss, &grpc.StreamServerInfo{FullMethod: "/leaflab.api.v1.LeafLabAPI/ListBoards"},
		func(srv interface{}, ss grpc.ServerStream) error { return nil })
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("want PermissionDenied, got %v", err)
	}
}

// A changing method needs change access, and only a tokens-page or agent
// credential can hold it.
func TestAPIToken_ChangingMethodsNeedChangeAccess(t *testing.T) {
	for _, origin := range []string{"", apitoken.OriginSignIn, apitoken.OriginNamed, apitoken.OriginSelfServe, apitoken.OriginTokensPage} {
		for _, readOnly := range []bool{true, false} {
			interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t), &apiTokenFakeStore{origin: origin, readOnly: readOnly})
			for method := range apiTokenMethods {
				handler, reached := reachedHandler()
				_, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
				canHold := origin == apitoken.OriginSignIn || origin == apitoken.OriginTokensPage
				if !isWriteMethod(method) || (canHold && !readOnly) {
					if err != nil || !*reached {
						t.Errorf("origin %q readOnly %v on %s: want allowed, got %v", origin, readOnly, method, err)
					}
				} else if status.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "change access") || *reached {
					t.Errorf("origin %q readOnly %v on %s: want PermissionDenied, got %v", origin, readOnly, method, err)
				}
			}
		}
	}
}

// A method added to the proto but to neither map must refuse API tokens: the
// token check runs before the JWT allowlist, so the default is refusal.
func TestAPIToken_UnlistedNewUnaryMethodRefusedByDefault(t *testing.T) {
	const newRPC = "/leaflab.api.v1.LeafLabAPI/BrandNewUnaryRPC"
	if authenticatedMethods[newRPC] || apiTokenMethods[newRPC] {
		t.Fatalf("test method %s must be absent from both allowlists", newRPC)
	}
	store := &apiTokenFakeStore{}
	interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t), store)
	handler, reached := reachedHandler()
	_, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil, &grpc.UnaryServerInfo{FullMethod: newRPC}, handler)
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("want PermissionDenied for an unlisted method, got %v", err)
	}
	if *reached {
		t.Fatal("handler reached for an unlisted method with an API token")
	}
	if store.Verified() != 0 {
		t.Fatal("token verified for an unlisted method")
	}
}

// Every method that accepts API tokens must also be an authenticated method,
// so an allowed token call can never skip the JWT audience policy.
func TestAPIToken_AllowedMethodsAreAuthenticated(t *testing.T) {
	for method := range apiTokenMethods {
		if !authenticatedMethods[method] {
			t.Errorf("%s accepts API tokens but is not in authenticatedMethods", method)
		}
	}
}
