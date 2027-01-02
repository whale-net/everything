package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"os"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/auth"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/logging"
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
var publicMethods = map[string]bool{
	"/grpc.reflection.v1alpha.ServerReflection/ServerReflectionInfo": true,
	"/grpc.reflection.v1.ServerReflection/ServerReflectionInfo":      true,
}

// methodAccess classifies every LeafLabAPI RPC as accessRead or accessWrite.
// Any method absent from this map is treated as accessWrite.
var methodAccess = map[string]accessKind{
	// Reads
	"/leaflab.api.v1.LeafLabAPI/GetDeviceConfig":          accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListBoards":               accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListBoardsWithState":      accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetBoardDetail":           accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListBoardChanges":         accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetSensorReadingHistory":  accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetBoardFirmwareStatus":   accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetBoardFirmwareHistory":  accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListOwnedBoards":          accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListUsers":                accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetRegionTree":            accessRead,
	"/leaflab.api.v1.LeafLabAPI/QueryReadings":            accessRead,
	"/leaflab.api.v1.LeafLabAPI/ExportReadings":           accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetUserSettings":          accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListShares":               accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetHousehold":             accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetSetupAgentSettings":    accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetSetupChangeProposal":   accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListSetupChangeProposals": accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListSensorTypes":          accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListSensors":              accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetSensorChange":          accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListSensorChanges":        accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListChipTypes":            accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetSensorWiringHistory":   accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetBoardSensorTimeline":   accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetEnrolmentCodeStatus":   accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetBrowserFlashRelease":   accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetBrowserFlashPart":      accessRead,
	"/leaflab.api.v1.LeafLabAPI/CheckBrowserFlashBoard":   accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetBrowserFlashCheckIn":   accessRead,
	// Writes
	"/leaflab.api.v1.LeafLabAPI/AddSensorChip":           accessWrite,
	"/leaflab.api.v1.LeafLabAPI/RewireChip":              accessWrite,
	"/leaflab.api.v1.LeafLabAPI/PushDeviceConfig":        accessWrite,
	"/leaflab.api.v1.LeafLabAPI/CreateEnrolmentCode":     accessWrite,
	"/leaflab.api.v1.LeafLabAPI/CreateRepairCode":        accessWrite,
	"/leaflab.api.v1.LeafLabAPI/QueueDevOffer":           accessWrite,
	"/leaflab.api.v1.LeafLabAPI/RequestDevUpload":        accessWrite,
	"/leaflab.api.v1.LeafLabAPI/RenameBoard":             accessWrite,
	"/leaflab.api.v1.LeafLabAPI/RenameSensor":            accessWrite,
	"/leaflab.api.v1.LeafLabAPI/RetireSensor":            accessWrite,
	"/leaflab.api.v1.LeafLabAPI/PlaceSensor":             accessWrite,
	"/leaflab.api.v1.LeafLabAPI/ReassignBoardOwner":      accessWrite,
	"/leaflab.api.v1.LeafLabAPI/ClearBoardOwner":         accessWrite,
	"/leaflab.api.v1.LeafLabAPI/ReleaseBoard":            accessWrite,
	"/leaflab.api.v1.LeafLabAPI/CreateRegion":            accessWrite,
	"/leaflab.api.v1.LeafLabAPI/RenameRegion":            accessWrite,
	"/leaflab.api.v1.LeafLabAPI/ReparentRegion":          accessWrite,
	"/leaflab.api.v1.LeafLabAPI/SetBoardRegion":          accessWrite,
	"/leaflab.api.v1.LeafLabAPI/SetUserTimeZone":         accessWrite,
	"/leaflab.api.v1.LeafLabAPI/SetSetupAgentChanges":    accessWrite,
	"/leaflab.api.v1.LeafLabAPI/ProposeSetupChange":      accessWrite,
	"/leaflab.api.v1.LeafLabAPI/ApproveSetupChange":      accessWrite,
	"/leaflab.api.v1.LeafLabAPI/DeclineSetupChange":      accessWrite,
	"/leaflab.api.v1.LeafLabAPI/ImportFirmwareRelease":   accessWrite,
	"/leaflab.api.v1.LeafLabAPI/WithdrawFirmwareRelease": accessWrite,
	"/leaflab.api.v1.LeafLabAPI/ApproveRelease":          accessWrite,
	"/leaflab.api.v1.LeafLabAPI/ShareBoard":              accessWrite,
	"/leaflab.api.v1.LeafLabAPI/EndBoardShare":           accessWrite,
	// Household shares (M17-04): web sign-in only writes.
	"/leaflab.api.v1.LeafLabAPI/ShareWithHousehold": accessWrite,
	"/leaflab.api.v1.LeafLabAPI/EndHouseholdShare":  accessWrite,
	// Households (M17-02)
	"/leaflab.api.v1.LeafLabAPI/CreateHousehold":     accessWrite,
	"/leaflab.api.v1.LeafLabAPI/InviteToHousehold":   accessWrite,
	"/leaflab.api.v1.LeafLabAPI/RespondToInvitation": accessWrite,
	"/leaflab.api.v1.LeafLabAPI/RemoveMember":        accessWrite,
	"/leaflab.api.v1.LeafLabAPI/CancelInvitation":    accessWrite,
	"/leaflab.api.v1.LeafLabAPI/LeaveHousehold":      accessWrite,
	// Support access
	"/leaflab.api.v1.LeafLabAPI/StartSupportAccess":     accessWrite,
	"/leaflab.api.v1.LeafLabAPI/EndSupportAccess":       accessWrite,
	"/leaflab.api.v1.LeafLabAPI/GetActiveSupportAccess": accessRead,
	"/leaflab.api.v1.LeafLabAPI/FindSupportUsers":       accessRead,
	"/leaflab.api.v1.LeafLabAPI/ListSupportTrail":       accessRead,
	"/leaflab.api.v1.LeafLabAPI/GetSupportNotice":       accessRead,
	"/leaflab.api.v1.LeafLabAPI/MarkSupportTrailOpened": accessWrite,
}

// isWriteMethod reports whether fullMethod requires a write-capable client.
// Any unclassified method defaults to write (closed-by-default).
func isWriteMethod(fullMethod string) bool {
	return methodAccess[fullMethod] != accessRead
}

// writeClientSet converts a slice of allowed OIDC client IDs (azp) to a lookup set.
func writeClientSet(ids []string) map[string]bool {
	if len(ids) == 0 {
		return nil
	}
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			set[trimmed] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

// allowWriteClient checks whether claims may invoke a write RPC.
// API tokens are scoped by apiTokenMethods instead of OIDC azp.
// When allowed is empty (AuthModeNone), writes are exempt.
// Otherwise Claims.ClientID (azp) must appear in allowed regardless of user roles.
func allowWriteClient(claims *grpcauth.Claims, allowed map[string]bool) bool {
	if claims == nil {
		return false
	}
	if claims.Issuer == apitoken.Issuer {
		return true
	}
	if len(allowed) == 0 {
		return true
	}
	return allowed[claims.ClientID]
}

// validateWebClient checks a declared web login client id env value: when set
// it must be allowed to write and must not be the agent/export grant client.
// Empty is off.
func validateWebClient(envName, clientID, grantClientID string, writeClientIDs []string) error {
	if clientID == "" {
		return nil
	}
	if grantClientID != "" && clientID == grantClientID {
		return fmt.Errorf("%s %q must not equal GRPC_GRANT_CLIENT_ID", envName, clientID)
	}
	for _, id := range writeClientIDs {
		if id == clientID {
			return nil
		}
	}
	return fmt.Errorf("%s %q must be listed in GRPC_WRITE_CLIENT_IDS", envName, clientID)
}

// validateSupportWebClient checks GRPC_WEB_CLIENT_ID when it is set: the web
// UI's login client must be allowed to write and must not be the agent/export
// grant client. Empty leaves support access off.
func validateSupportWebClient(webClientID, grantClientID string, writeClientIDs []string) error {
	return validateWebClient("GRPC_WEB_CLIENT_ID", webClientID, grantClientID, writeClientIDs)
}

// validateDevWebClient checks LEAFLAB_DEV_WEB_CLIENT_ID when it is set: the
// declared local dev web login client must be a permitted write client and
// must not be the agent/export grant client. Empty leaves dev claims without
// an azp.
func validateDevWebClient(devWebClientID, grantClientID string, writeClientIDs []string) error {
	return validateWebClient("LEAFLAB_DEV_WEB_CLIENT_ID", devWebClientID, grantClientID, writeClientIDs)
}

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
// minted in the LeafLab UI) or an agent credential. A credential on any other
// method is refused before it is verified, so the refusal does not reveal
// whether it is valid.
var apiTokenMethods = credentialMethods()

// credentialMethods is the credential-callable reads plus apitoken.CredentialWrites.
func credentialMethods() map[string]bool {
	methods := map[string]bool{
		"/leaflab.api.v1.LeafLabAPI/ListBoards":             true,
		"/leaflab.api.v1.LeafLabAPI/ListBoardsWithState":    true,
		"/leaflab.api.v1.LeafLabAPI/GetBoardDetail":         true,
		"/leaflab.api.v1.LeafLabAPI/ListBoardChanges":       true,
		"/leaflab.api.v1.LeafLabAPI/ListSensors":            true,
		"/leaflab.api.v1.LeafLabAPI/GetRegionTree":          true,
		"/leaflab.api.v1.LeafLabAPI/GetBoardFirmwareStatus": true,
		"/leaflab.api.v1.LeafLabAPI/GetSensorChange":        true,
		"/leaflab.api.v1.LeafLabAPI/ListSensorChanges":      true,
		"/leaflab.api.v1.LeafLabAPI/ListChipTypes":          true,
		"/leaflab.api.v1.LeafLabAPI/GetSensorWiringHistory": true,
		"/leaflab.api.v1.LeafLabAPI/GetEnrolmentCodeStatus": true,
		"/leaflab.api.v1.LeafLabAPI/ListShares":             true,
	}
	maps.Copy(methods, apitoken.CredentialWrites)
	return methods
}

// IsWebUISignIn reports whether claims come from a person signed in to the
// LeafLab web UI's own login client. API tokens, agent/export/notebook
// credentials, grant-client sign-ins and service accounts are all false.
func IsWebUISignIn(claims *grpcauth.Claims) bool {
	if claims == nil || claims.IsServiceAccount || claims.Issuer == apitoken.Issuer {
		return false
	}
	webClientID := strings.TrimSpace(os.Getenv("GRPC_WEB_CLIENT_ID"))
	grantClientID := strings.TrimSpace(os.Getenv("GRPC_GRANT_CLIENT_ID"))
	if webClientID == "" || webClientID == grantClientID {
		return false
	}
	return claims.ClientID == webClientID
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
	"/leaflab.api.v1.LeafLabAPI/ListBoardChanges":        true,
	"/leaflab.api.v1.LeafLabAPI/GetSensorReadingHistory": true,
	"/leaflab.api.v1.LeafLabAPI/PushDeviceConfig":        true,
	"/leaflab.api.v1.LeafLabAPI/GetDeviceConfig":         true,
	"/leaflab.api.v1.LeafLabAPI/ListBoards":              true,
	"/leaflab.api.v1.LeafLabAPI/RenameBoard":             true,
	"/leaflab.api.v1.LeafLabAPI/QueueDevOffer":           true,
	"/leaflab.api.v1.LeafLabAPI/RequestDevUpload":        true,
	"/leaflab.api.v1.LeafLabAPI/GetBoardFirmwareStatus":  true,
	"/leaflab.api.v1.LeafLabAPI/GetBoardFirmwareHistory": true,
	"/leaflab.api.v1.LeafLabAPI/CreateEnrolmentCode":     true,
	// M7a firmware releases: not accepted with API tokens (apiTokenMethods).
	"/leaflab.api.v1.LeafLabAPI/ImportFirmwareRelease":   true,
	"/leaflab.api.v1.LeafLabAPI/WithdrawFirmwareRelease": true,
	"/leaflab.api.v1.LeafLabAPI/ApproveRelease":          true,
	"/leaflab.api.v1.LeafLabAPI/CreateRepairCode":        true,
	"/leaflab.api.v1.LeafLabAPI/RenameSensor":            true,
	"/leaflab.api.v1.LeafLabAPI/RetireSensor":            true,
	"/leaflab.api.v1.LeafLabAPI/ListOwnedBoards":         true,
	"/leaflab.api.v1.LeafLabAPI/ReassignBoardOwner":      true,
	"/leaflab.api.v1.LeafLabAPI/ClearBoardOwner":         true,
	"/leaflab.api.v1.LeafLabAPI/ReleaseBoard":            true,
	"/leaflab.api.v1.LeafLabAPI/ListUsers":               true,
	// M3 region lifecycle (#2312): FR1-FR3, FR5. Authentication is NFR2's
	// floor (a signed-in user); per-write authorization (region owner only)
	// is authorizeRegionWrite's job inside the handlers.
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
	// M10b streaming export: a read, requires a signed-in OIDC user (API tokens rejected on streams).
	"/leaflab.api.v1.LeafLabAPI/ExportReadings": true,
	// M17-02 households: web sign-in only; no API token or agent credential
	// reaches these (apiTokenMethods omits them).
	"/leaflab.api.v1.LeafLabAPI/CreateHousehold":     true,
	"/leaflab.api.v1.LeafLabAPI/InviteToHousehold":   true,
	"/leaflab.api.v1.LeafLabAPI/RespondToInvitation": true,
	"/leaflab.api.v1.LeafLabAPI/RemoveMember":        true,
	"/leaflab.api.v1.LeafLabAPI/CancelInvitation":    true,
	"/leaflab.api.v1.LeafLabAPI/LeaveHousehold":      true,
	"/leaflab.api.v1.LeafLabAPI/GetHousehold":        true,
	// M8b user settings: requires a signed-in user (NFR2).
	"/leaflab.api.v1.LeafLabAPI/GetUserSettings":          true,
	"/leaflab.api.v1.LeafLabAPI/SetUserTimeZone":          true,
	"/leaflab.api.v1.LeafLabAPI/GetSetupAgentSettings":    true,
	"/leaflab.api.v1.LeafLabAPI/SetSetupAgentChanges":     true,
	"/leaflab.api.v1.LeafLabAPI/ProposeSetupChange":       true,
	"/leaflab.api.v1.LeafLabAPI/GetSetupChangeProposal":   true,
	"/leaflab.api.v1.LeafLabAPI/ListSetupChangeProposals": true,
	"/leaflab.api.v1.LeafLabAPI/ApproveSetupChange":       true,
	"/leaflab.api.v1.LeafLabAPI/DeclineSetupChange":       true,
	// M9 dashboard membership reads: require a signed-in user (NFR2).
	"/leaflab.api.v1.LeafLabAPI/ListSensorTypes": true,
	"/leaflab.api.v1.LeafLabAPI/ListSensors":     true,
	// Sensor changes, wiring and enrolment read-back.
	"/leaflab.api.v1.LeafLabAPI/AddSensorChip":          true,
	"/leaflab.api.v1.LeafLabAPI/RewireChip":             true,
	"/leaflab.api.v1.LeafLabAPI/GetSensorChange":        true,
	"/leaflab.api.v1.LeafLabAPI/ListSensorChanges":      true,
	"/leaflab.api.v1.LeafLabAPI/ListChipTypes":          true,
	"/leaflab.api.v1.LeafLabAPI/GetSensorWiringHistory": true,
	"/leaflab.api.v1.LeafLabAPI/GetBoardSensorTimeline": true,
	"/leaflab.api.v1.LeafLabAPI/GetEnrolmentCodeStatus": true,
	// Browser flash reads: signed-in users only, not API tokens.
	"/leaflab.api.v1.LeafLabAPI/GetBrowserFlashRelease": true,
	"/leaflab.api.v1.LeafLabAPI/GetBrowserFlashPart":    true,
	"/leaflab.api.v1.LeafLabAPI/CheckBrowserFlashBoard": true,
	"/leaflab.api.v1.LeafLabAPI/GetBrowserFlashCheckIn": true,
	// Board sharing (M15-04): web sign-in only writes, read open to credentials.
	"/leaflab.api.v1.LeafLabAPI/ShareBoard":    true,
	"/leaflab.api.v1.LeafLabAPI/EndBoardShare": true,
	"/leaflab.api.v1.LeafLabAPI/ListShares":    true,
	// Household shares (M17-04): web sign-in only; no API token or agent
	// credential reaches these (apiTokenMethods omits them).
	"/leaflab.api.v1.LeafLabAPI/ShareWithHousehold": true,
	"/leaflab.api.v1.LeafLabAPI/EndHouseholdShare":  true,
	// Support access
	"/leaflab.api.v1.LeafLabAPI/StartSupportAccess":     true,
	"/leaflab.api.v1.LeafLabAPI/EndSupportAccess":       true,
	"/leaflab.api.v1.LeafLabAPI/GetActiveSupportAccess": true,
	"/leaflab.api.v1.LeafLabAPI/FindSupportUsers":       true,
	"/leaflab.api.v1.LeafLabAPI/ListSupportTrail":       true,
	"/leaflab.api.v1.LeafLabAPI/GetSupportNotice":       true,
	"/leaflab.api.v1.LeafLabAPI/MarkSupportTrailOpened": true,
}

// selectiveUnaryInterceptor enforces closed-by-default authentication and
// read/write client authorization for every RPC except those explicitly listed
// in publicMethods (such as gRPC reflection).
//
// grpcauth's OIDC interceptor lets a call with no bearer token proceed
// anonymously (no error, no claims in context) -- requireClaimsAndAccess turns
// that into codes.Unauthenticated for every non-public method. For write RPCs
// (including any method absent from methodAccess), it also rejects with
// codes.PermissionDenied when Claims.ClientID (azp) is not in writeClientIDs,
// regardless of user roles.
//
// A call bearing an opaque API token never reaches auth: tokens are verified
// by tokens and accepted only on apiTokenMethods (see apiTokenContext).
func selectiveUnaryInterceptor(auth grpc.UnaryServerInterceptor, tokens apiTokenStore, writeClientIDs ...string) grpc.UnaryServerInterceptor {
	return selectiveUnaryInterceptorWithClaims(auth, tokens, nil, "", writeClientIDs...)
}

// selectiveUnaryInterceptorWithClaims is selectiveUnaryInterceptor plus the
// whagent-net claim path. A caller bearing a whagent claim is verified as a
// claim caller (read-only closed allowlist) instead of reaching the OIDC
// interceptor. A nil claims refuses every claim.
//
// Under mode AuthModeNone a htmxauth dev bearer is resolved to dev claims for
// its subject before the API-token branch; other modes treat it as before.
func selectiveUnaryInterceptorWithClaims(auth grpc.UnaryServerInterceptor, tokens apiTokenStore, claims *whagentAuth, mode grpcauth.AuthMode, writeClientIDs ...string) grpc.UnaryServerInterceptor {
	allowed := writeClientSet(writeClientIDs)
	allowDevBearer := mode == grpcauth.AuthModeNone
	return func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (interface{}, error) {
		raw, hasBearer := bearerFromContext(ctx)
		if hasBearer && allowDevBearer && strings.HasPrefix(raw, devBearerPrefix) {
			devClaims, ok := devBearerClaims(raw)
			if !ok {
				return nil, status.Error(codes.Unauthenticated, "invalid dev bearer")
			}
			devClaims = devWebClaims(devClaims)
			devCtx := grpcauth.ContextWithClaims(ctx, devClaims)
			if publicMethods[info.FullMethod] {
				return handler(devCtx, req)
			}
			return requireClaimsAndAccess(handler, info.FullMethod, allowed)(devCtx, req)
		}
		if hasBearer && apitoken.IsAPIToken(raw) {
			tokenCtx, err := apiTokenContext(ctx, tokens, raw, info.FullMethod)
			if err != nil {
				return nil, err
			}
			return requireClaimsAndAccess(handler, info.FullMethod, allowed)(tokenCtx, req)
		}
		if hasBearer && claims.isWhagentClaim(raw) {
			claimCtx, err := claims.verifyClaimContext(ctx, raw, info.FullMethod)
			if err != nil {
				return nil, err
			}
			allowClaimWrite := claims != nil && claims.setupAgentChanges
			return requireClaimsAndAccessWithClaimWrites(handler, info.FullMethod, allowed, allowClaimWrite)(claimCtx, req)
		}
		if publicMethods[info.FullMethod] {
			return handler(ctx, req)
		}
		inner := requireClaimsAndAccess(handler, info.FullMethod, allowed)
		if allowDevBearer && !hasBearer {
			inner = withDevWebClientUnary(inner)
		}
		return auth(ctx, req, info, inner)
	}
}

// selectiveStreamInterceptor is the stream analog of selectiveUnaryInterceptor.
// Every non-public streaming RPC requires authentication and enforces
// writeClientIDs for write/unclassified methods.
//
// No streaming RPC is in apiTokenMethods, so an API token on a stream is refused.
func selectiveStreamInterceptor(auth grpc.StreamServerInterceptor, tokens apiTokenStore, writeClientIDs ...string) grpc.StreamServerInterceptor {
	return selectiveStreamInterceptorWithClaims(auth, tokens, nil, "", writeClientIDs...)
}

// selectiveStreamInterceptorWithClaims is selectiveStreamInterceptor plus the
// whagent-net claim path. No streaming RPC is open to claim callers, so a
// claim bearer on a stream is refused.
//
// Under mode AuthModeNone a htmxauth dev bearer is resolved to dev claims for
// its subject before the API-token refusal.
func selectiveStreamInterceptorWithClaims(auth grpc.StreamServerInterceptor, tokens apiTokenStore, claims *whagentAuth, mode grpcauth.AuthMode, writeClientIDs ...string) grpc.StreamServerInterceptor {
	allowed := writeClientSet(writeClientIDs)
	allowDevBearer := mode == grpcauth.AuthModeNone
	return func(srv interface{}, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if raw, ok := bearerFromContext(ss.Context()); ok {
			if allowDevBearer && strings.HasPrefix(raw, devBearerPrefix) {
				devClaims, ok := devBearerClaims(raw)
				if !ok {
					return status.Error(codes.Unauthenticated, "invalid dev bearer")
				}
				devClaims = devWebClaims(devClaims)
				wrapped := &claimsServerStream{ServerStream: ss, ctx: grpcauth.ContextWithClaims(ss.Context(), devClaims)}
				if publicMethods[info.FullMethod] {
					return handler(srv, wrapped)
				}
				return requireClaimsAndAccessStream(handler, info.FullMethod, allowed)(srv, wrapped)
			}
			if apitoken.IsAPIToken(raw) {
				return status.Error(codes.PermissionDenied, "API tokens are not accepted on streaming RPCs")
			}
			if claims.isWhagentClaim(raw) {
				logClaimSignal(ss.Context(), "claim_stream_refused")
				return status.Error(codes.PermissionDenied, "whagent claims are not accepted on streaming RPCs")
			}
		}
		if publicMethods[info.FullMethod] {
			return handler(srv, ss)
		}
		inner := requireClaimsAndAccessStream(handler, info.FullMethod, allowed)
		_, hasBearer := bearerFromContext(ss.Context())
		if allowDevBearer && !hasBearer {
			inner = withDevWebClientStream(inner)
		}
		return auth(srv, ss, info, inner)
	}
}

// requireClaimsAndAccess wraps a unary handler so it rejects with
// codes.Unauthenticated when no grpcauth.Claims were placed in the context,
// and with codes.PermissionDenied when calling a write/unclassified method
// from an OIDC client (azp) not in allowed.
func requireClaimsAndAccess(handler grpc.UnaryHandler, fullMethod string, allowed map[string]bool) grpc.UnaryHandler {
	return requireClaimsAndAccessWithClaimWrites(handler, fullMethod, allowed, false)
}

func requireClaimsAndAccessWithClaimWrites(handler grpc.UnaryHandler, fullMethod string, allowed map[string]bool, allowClaimWrite bool) grpc.UnaryHandler {
	return func(ctx context.Context, req interface{}) (interface{}, error) {
		claims, ok := grpcauth.ClaimsFromContext(ctx)
		if !ok {
			return nil, status.Error(codes.Unauthenticated, "authentication required")
		}
		if isWriteMethod(fullMethod) {
			if _, isClaim := claimCallerFromContext(ctx); isClaim {
				if allowClaimWrite && claimSetupChangeMethods[fullMethod] {
					return handler(ctx, req)
				}
				return nil, status.Error(codes.PermissionDenied, "the setup agent is read-only; use LeafLab's pages instead")
			}
			if !allowWriteClient(claims, allowed) {
				return nil, status.Error(codes.PermissionDenied, "client is not authorized for write operations")
			}
		}
		return handler(ctx, req)
	}
}

// requireClaimsAndAccessStream is requireClaimsAndAccess for a grpc.StreamHandler.
func requireClaimsAndAccessStream(handler grpc.StreamHandler, fullMethod string, allowed map[string]bool) grpc.StreamHandler {
	return func(srv interface{}, ss grpc.ServerStream) error {
		claims, ok := grpcauth.ClaimsFromContext(ss.Context())
		if !ok {
			return status.Error(codes.Unauthenticated, "authentication required")
		}
		if isWriteMethod(fullMethod) {
			if _, isClaim := claimCallerFromContext(ss.Context()); isClaim {
				return status.Error(codes.PermissionDenied, "the setup agent is read-only; use LeafLab's pages instead")
			}
			if !allowWriteClient(claims, allowed) {
				return status.Error(codes.PermissionDenied, "client is not authorized for write operations")
			}
		}
		return handler(srv, ss)
	}
}

// apiTokenStore verifies opaque credentials and reads their change access
// (*apitoken.Store).
type apiTokenStore interface {
	auth.CredentialStore
	HasChangeAccess(ctx context.Context, id uuid.UUID) (bool, error)
}

// noChangeAccessMsg is the refusal for a write by a read-only credential.
const noChangeAccessMsg = "this credential does not have change access; " +
	"its owner can create a token with change access, or grant it to an agent, in the LeafLab web UI"

// apiTokenContext verifies an API token for fullMethod and returns ctx with
// claims for the token's owner. The method check runs first, so a refused
// method learns nothing about the token. Changing methods additionally need
// change access, which only tokens-page and agent credentials can hold.
func apiTokenContext(ctx context.Context, tokens apiTokenStore, raw, fullMethod string) (context.Context, error) {
	if action, denied := apitoken.CredentialDenied[fullMethod]; denied {
		return nil, status.Errorf(codes.PermissionDenied,
			"no API token or agent credential can %s, whatever its owner's roles", action)
	}
	if !apiTokenMethods[fullMethod] {
		return nil, status.Error(codes.PermissionDenied, "this method does not accept API tokens or agent credentials")
	}
	if tokens == nil {
		return nil, status.Error(codes.Unauthenticated, "API tokens are not enabled")
	}
	identity, cred, err := tokens.Verify(ctx, raw)
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, "invalid API token")
	}
	if isWriteMethod(fullMethod) {
		allowed, err := tokens.HasChangeAccess(ctx, cred.ID)
		if err != nil {
			logging.Get("auth").ErrorContext(ctx, "read change access failed", "credential_id", cred.ID.String(), "error", err)
			return nil, status.Error(codes.Internal, "could not check change access")
		}
		if !allowed || !apitoken.CanHoldChangeAccess(cred.Origin) {
			return nil, status.Error(codes.PermissionDenied, noChangeAccessMsg)
		}
	}
	ctx = context.WithValue(ctx, credentialIDKey{}, cred.ID)
	return grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Issuer: apitoken.Issuer, Subject: identity}), nil
}

type credentialIDKey struct{}

// credentialIDFromContext returns the API token or agent credential behind the
// call, for attributing what it submits.
func credentialIDFromContext(ctx context.Context) (uuid.UUID, bool) {
	id, ok := ctx.Value(credentialIDKey{}).(uuid.UUID)
	return id, ok
}

// devBearerPrefix matches htmxauth's AuthModeNone dev-identity bearer prefix.
const devBearerPrefix = "htmxauth-dev:"

// devBearerSubjects are the locally seeded dev identities a dev bearer may
// name; any other subject is refused.
var devBearerSubjects = map[string]bool{
	"dev-user":   true,
	"dev-friend": true,
}

// devBearerClaims resolves a htmxauth AuthModeNone dev bearer to the dev claims
// for the seeded subject it names.
func devBearerClaims(raw string) (*grpcauth.Claims, bool) {
	encoded, ok := strings.CutPrefix(raw, devBearerPrefix)
	if !ok || encoded == "" {
		return nil, false
	}
	sub, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil || !devBearerSubjects[string(sub)] {
		return nil, false
	}
	return &grpcauth.Claims{Subject: string(sub), Roles: []string{"admin"}}, true
}

// devWebClientEnv declares the local dev web login client id carried by
// AuthModeNone dev claims; empty keeps them without an azp.
const devWebClientEnv = "LEAFLAB_DEV_WEB_CLIENT_ID"

// devWebClientID returns the declared local dev web login client id.
func devWebClientID() string {
	return strings.TrimSpace(os.Getenv(devWebClientEnv))
}

// devWebClaims returns a copy of claims carrying the declared dev web client
// id when it is set. Only AuthModeNone dev claims (no issuer, not a service
// account, no azp yet) are widened so production identities stay unchanged.
func devWebClaims(claims *grpcauth.Claims) *grpcauth.Claims {
	if claims == nil {
		return nil
	}
	id := devWebClientID()
	if id == "" || claims.ClientID != "" || claims.Issuer != "" || claims.IsServiceAccount {
		return claims
	}
	copied := *claims
	copied.ClientID = id
	return &copied
}

// withDevWebClientUnary stamps the declared dev web client id onto the
// no-bearer AuthModeNone dev claims before access checks run.
func withDevWebClientUnary(next grpc.UnaryHandler) grpc.UnaryHandler {
	return func(ctx context.Context, req interface{}) (interface{}, error) {
		if claims, ok := grpcauth.ClaimsFromContext(ctx); ok {
			if stamped := devWebClaims(claims); stamped != claims {
				ctx = grpcauth.ContextWithClaims(ctx, stamped)
			}
		}
		return next(ctx, req)
	}
}

// withDevWebClientStream is withDevWebClientUnary for a stream handler.
func withDevWebClientStream(next grpc.StreamHandler) grpc.StreamHandler {
	return func(srv interface{}, ss grpc.ServerStream) error {
		if claims, ok := grpcauth.ClaimsFromContext(ss.Context()); ok {
			if stamped := devWebClaims(claims); stamped != claims {
				ss = &claimsServerStream{ServerStream: ss, ctx: grpcauth.ContextWithClaims(ss.Context(), stamped)}
			}
		}
		return next(srv, ss)
	}
}

// claimsServerStream carries a context with dev claims into a stream handler.
type claimsServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *claimsServerStream) Context() context.Context { return s.ctx }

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
