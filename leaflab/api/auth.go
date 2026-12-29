package main

import (
	"context"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// accessKind classifies an RPC as read or write. The zero value is
// unclassified and is treated as write by the interceptor.
type accessKind int

const (
	accessUnknown accessKind = iota
	accessRead
	accessWrite
)

// publicMethods declares RPCs that do not require authentication.
// LeafLabAPI RPCs are closed by default; gRPC reflection stays reachable.
var publicMethods = map[string]bool{}

// methodAccess classifies every LeafLabAPI RPC as accessRead or accessWrite.
// Any method absent from this map is treated as accessWrite.
var methodAccess = map[string]accessKind{}

// parseWriteClientIDs parses GRPC_WRITE_CLIENT_IDS (comma-separated OIDC azp
// client IDs) into a trimmed, non-empty slice.
func parseWriteClientIDs(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if id := strings.TrimSpace(p); id != "" {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// apiTokenMethods are the only RPCs that accept an opaque API token (a bearer
// minted in the LeafLab UI). A token on any other method is refused before
// it is verified, so the refusal does not reveal whether the token is valid.
var apiTokenMethods = map[string]bool{
	"/leaflab.api.v1.LeafLabAPI/ListBoards":             true,
	"/leaflab.api.v1.LeafLabAPI/RequestDevUpload":       true,
	"/leaflab.api.v1.LeafLabAPI/QueueDevOffer":          true,
	"/leaflab.api.v1.LeafLabAPI/GetBoardFirmwareStatus": true,
}

// authenticatedMethods is the explicit allowlist of RPCs that require a
// valid access token for this API's audience (NFR2). A method missing from
// this map is served unauthenticated, so TestAuthenticatedMethods_CoversEveryServiceRPC
// fails until every service RPC is listed here.
//
// M1 fenced only the three read RPCs it added and left PushDeviceConfig,
// GetDeviceConfig, and ListBoards unauthenticated (they predate M1). M2
// closes that gap (NFR1): every write RPC/handler is authenticated, and
// PushDeviceConfig is additionally authorized via authorizeBoardWrite (FR5,
// FR6, FR7) before it touches the DB or publishes. Full method strings are
// written out literally so a proto rename breaks this visibly rather than
// silently.
var authenticatedMethods = map[string]bool{
	"/leaflab.api.v1.LeafLabAPI/ListBoardsWithState":     true,
	"/leaflab.api.v1.LeafLabAPI/GetBoardDetail":          true,
	"/leaflab.api.v1.LeafLabAPI/GetSensorReadingHistory": true,
	"/leaflab.api.v1.LeafLabAPI/PushDeviceConfig":        true,
	"/leaflab.api.v1.LeafLabAPI/GetDeviceConfig":         true,
	"/leaflab.api.v1.LeafLabAPI/ListBoards":              true,
	"/leaflab.api.v1.LeafLabAPI/RenameBoard":             true,
	"/leaflab.api.v1.LeafLabAPI/QueueDevOffer":           true,
	"/leaflab.api.v1.LeafLabAPI/RequestDevUpload":        true,
	"/leaflab.api.v1.LeafLabAPI/GetBoardFirmwareStatus":  true,
	"/leaflab.api.v1.LeafLabAPI/CreateEnrolmentCode":     true,
	"/leaflab.api.v1.LeafLabAPI/CreateRepairCode":        true,
	"/leaflab.api.v1.LeafLabAPI/RenameSensor":            true,
	"/leaflab.api.v1.LeafLabAPI/ListOwnedBoards":         true,
	"/leaflab.api.v1.LeafLabAPI/ReassignBoardOwner":      true,
	"/leaflab.api.v1.LeafLabAPI/ClearBoardOwner":         true,
	"/leaflab.api.v1.LeafLabAPI/ListUsers":               true,
	// M3 region lifecycle (#2312): FR1-FR3, FR5. Authentication is NFR2's
	// floor (a signed-in user); per-write authorization (region owner or
	// admin bypass) is authorizeRegionWrite's job inside the handlers.
	"/leaflab.api.v1.LeafLabAPI/CreateRegion":   true,
	"/leaflab.api.v1.LeafLabAPI/RenameRegion":   true,
	"/leaflab.api.v1.LeafLabAPI/ReparentRegion": true,
	// M3 placement (#2312, fixed by #2403): FR7, FR9, FR10, FR11. These two
	// were left out of the original M3 allowlist change, so both RPCs skipped
	// this interceptor entirely and always returned Unauthenticated.
	"/leaflab.api.v1.LeafLabAPI/PlaceSensor":    true,
	"/leaflab.api.v1.LeafLabAPI/SetBoardRegion": true,
	// M3 region tree view: FR6. A read, but it still requires a signed-in user (NFR2).
	"/leaflab.api.v1.LeafLabAPI/GetRegionTree": true,
	// M8a reading query: a read, requires a signed-in user (NFR2).
	"/leaflab.api.v1.LeafLabAPI/QueryReadings": true,
	// M8b user settings: requires a signed-in user (NFR2).
	"/leaflab.api.v1.LeafLabAPI/GetUserSettings": true,
	"/leaflab.api.v1.LeafLabAPI/SetUserTimeZone": true,
	// M9 dashboard membership reads: require a signed-in user (NFR2).
	"/leaflab.api.v1.LeafLabAPI/ListSensorTypes": true,
	"/leaflab.api.v1.LeafLabAPI/ListSensors":     true,
}

// selectiveUnaryInterceptor routes calls to authenticatedMethods through
// auth, and passes every other method straight to its handler unauthenticated.
//
// grpcauth's OIDC interceptor lets a call with no bearer token proceed
// anonymously (no error, no claims in context) -- it has no notion of which
// methods require auth, since that policy is per-service. requireClaims
// closes that gap for the methods this map does require it: it rejects with
// codes.Unauthenticated iff auth ran and produced no claims, which happens
// when GRPC_AUTH_MODE=oidc and the caller sent no (or an invalid) token.
// grpcauth's oidcVerifier itself rejects an invalid or wrong-audience token
// before returning, so that case never reaches requireClaims at all.
//
// A call bearing an opaque API token never reaches auth: tokens are verified
// by tokens and accepted only on apiTokenMethods (see apiTokenContext).
func selectiveUnaryInterceptor(auth grpc.UnaryServerInterceptor, tokens auth.CredentialStore) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		if raw, ok := bearerFromContext(ctx); ok && apitoken.IsAPIToken(raw) {
			tokenCtx, err := apiTokenContext(ctx, tokens, raw, info.FullMethod)
			if err != nil {
				return nil, err
			}
			return requireClaims(handler)(tokenCtx, req)
		}
		if !authenticatedMethods[info.FullMethod] {
			return handler(ctx, req)
		}
		return auth(ctx, req, info, requireClaims(handler))
	}
}

// selectiveStreamInterceptor is the stream analog of selectiveUnaryInterceptor.
// None of the M1 RPCs are streaming today, but wiring both keeps this
// wrapper a drop-in replacement for grpcauth's interceptor pair if a
// streaming RPC is added to authenticatedMethods later.
//
// No streaming RPC is in apiTokenMethods, so an API token on a stream is refused.
func selectiveStreamInterceptor(auth grpc.StreamServerInterceptor, tokens auth.CredentialStore) grpc.StreamServerInterceptor {
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if raw, ok := bearerFromContext(ss.Context()); ok && apitoken.IsAPIToken(raw) {
			return status.Error(codes.PermissionDenied, "API tokens are not accepted on streaming RPCs")
		}
		if !authenticatedMethods[info.FullMethod] {
			return handler(srv, ss)
		}
		return auth(srv, ss, info, requireClaimsStream(handler))
	}
}

// requireClaims wraps a unary handler so it rejects with
// codes.Unauthenticated when no grpcauth.Claims were placed in the context
// by the time it runs. In AuthModeNone, grpcauth always injects dev claims,
// so this never fires. In AuthModeOIDC, it is what turns "anonymous, no
// error" into the Unauthenticated response NFR2 requires for the three
// fenced RPCs.
func requireClaims(handler grpc.UnaryHandler) grpc.UnaryHandler {
	return func(ctx context.Context, req interface{}) (interface{}, error) {
		if _, ok := grpcauth.ClaimsFromContext(ctx); !ok {
			return nil, status.Error(codes.Unauthenticated, "authentication required")
		}
		return handler(ctx, req)
	}
}

// requireClaimsStream is requireClaims for a grpc.StreamHandler.
func requireClaimsStream(handler grpc.StreamHandler) grpc.StreamHandler {
	return func(srv interface{}, ss grpc.ServerStream) error {
		if _, ok := grpcauth.ClaimsFromContext(ss.Context()); !ok {
			return status.Error(codes.Unauthenticated, "authentication required")
		}
		return handler(srv, ss)
	}
}

// apiTokenContext verifies an API token for fullMethod and returns ctx with
// claims for the token's owner. The method check runs first, so a refused
// method learns nothing about the token.
func apiTokenContext(ctx context.Context, tokens auth.CredentialStore, raw, fullMethod string) (context.Context, error) {
	if !apiTokenMethods[fullMethod] {
		return nil, status.Error(codes.PermissionDenied, "this method does not accept API tokens")
	}
	if tokens == nil {
		return nil, status.Error(codes.Unauthenticated, "API tokens are not enabled")
	}
	identity, _, err := tokens.Verify(ctx, raw)
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, "invalid API token")
	}
	return grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Issuer: apitoken.Issuer, Subject: identity}), nil
}

// bearerFromContext returns the bearer token in the call's authorization
// metadata, if any. The token is never logged.
func bearerFromContext(ctx context.Context) (string, bool) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return "", false
	}
	values := md.Get("authorization")
	if len(values) == 0 {
		return "", false
	}
	token, ok := strings.CutPrefix(strings.TrimSpace(values[0]), "Bearer ")
	if !ok || token == "" {
		return "", false
	}
	return token, true
}
