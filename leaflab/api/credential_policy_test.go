package main

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/leaflab/apitoken"
)

const credentialPolicyPrefix = "/leaflab.api.v1.LeafLabAPI/"

// credentialPolicyNames returns the sorted RPC names of full method names.
func credentialPolicyNames(methods []string) []string {
	out := make([]string, 0, len(methods))
	for _, m := range methods {
		out = append(out, strings.TrimPrefix(m, credentialPolicyPrefix))
	}
	slices.Sort(out)
	return out
}

// Every write RPC is credential-callable, denied to every credential, or one of
// the remaining writes credentials do not reach. A new write RPC must be placed.
func TestCredentialPolicy_EveryWriteRPCIsPlaced(t *testing.T) {
	callable := []string{
		"AddSensorChip", "CreateEnrolmentCode", "CreateRegion", "CreateRepairCode", "PlaceSensor", "PushDeviceConfig", "QueueDevOffer", "RenameBoard",
		"RenameRegion", "RenameSensor", "ReparentRegion", "RequestDevUpload", "RetireSensor", "RewireChip", "SetBoardRegion",
	}
	denied := []string{
		"ApproveRelease", "ClearBoardOwner", "ImportFirmwareRelease",
		"ReassignBoardOwner", "ReleaseBoard", "WithdrawFirmwareRelease",
		"ShareBoard", "EndBoardShare", "ShareWithHousehold", "EndHouseholdShare",
		"StartSupportAccess", "EndSupportAccess", "MarkSupportTrailOpened",
		"CreateHousehold", "InviteToHousehold", "RespondToInvitation", "RemoveMember",
		"CancelInvitation", "LeaveHousehold",
	}
	unreachable := []string{"SetUserTimeZone", "SetSetupAgentChanges", "ProposeSetupChange", "ApproveSetupChange", "DeclineSetupChange"}

	assertNames := func(label string, got, want []string) {
		t.Helper()
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("%s = %v, want %v", label, got, want)
		}
	}
	assertNames("CredentialWrites", credentialPolicyNames(slices.Collect(maps.Keys(apitoken.CredentialWrites))), callable)
	assertNames("CredentialDenied", credentialPolicyNames(slices.Collect(maps.Keys(apitoken.CredentialDenied))), denied)

	var writes []string
	for method, kind := range methodAccess {
		if kind == accessWrite {
			writes = append(writes, method)
		}
	}
	assertNames("write RPCs", credentialPolicyNames(writes), slices.Concat(callable, denied, unreachable))
}

// A denied RPC is refused with the reason, before the credential is looked at.
func TestCredentialPolicy_DeniedRPCsStateWhy(t *testing.T) {
	store := &apiTokenFakeStore{origin: apitoken.OriginTokensPage}
	interceptor := selectiveUnaryInterceptor(jwtFailingAuth(t), store)
	for method, action := range apitoken.CredentialDenied {
		handler, reached := reachedHandler()
		_, err := interceptor(apiTokenCtx(apiTokenTestRaw), nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
		if status.Code(err) != codes.PermissionDenied || !strings.Contains(status.Convert(err).Message(), action) || *reached {
			t.Errorf("%s: want PermissionDenied naming %q, got %v (reached %v)", method, action, err, *reached)
		}
	}
	if n := store.Verified(); n != 0 {
		t.Errorf("credential verified %d times on denied RPCs", n)
	}
}
