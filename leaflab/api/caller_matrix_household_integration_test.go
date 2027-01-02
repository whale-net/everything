//go:build integration

package main

// Household caller matrix (M17-10): every LeafLabAPI method is exercised as
// the owner, a household member (or location viewer), a friend, a former
// member, a former grantee and an unrelated user under an open household
// board share and an open household location share. The method's declared
// apiSharedRule drives the assertions, and a declared method with no probe
// fails the test.

import (
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/callermatrix"
)

// matrixHouseholdContentMarkers identify ownerA's board, sensor and location
// content, leaving out the owner display name a household member legitimately
// sees as a co-member.
var matrixHouseholdContentMarkers = []string{
	"two-owner-a-board", "a-probe", "two-owner-a-room",
	"Matrix Owner A Board", "matrix-shared-type", "matrix-shared-sensor",
	"matrix-change", "Matrix Proposal",
}

func matrixContentLeakCheck(t *testing.T, who, text string) {
	t.Helper()
	for _, m := range matrixHouseholdContentMarkers {
		assert.NotContainsf(t, text, m, "%s sees ownerA content", who)
	}
}

// matrixHouseholdShareOwnerOnly are the methods whose owner-only refusal still
// names the owner when the household reaches the location but not the board.
var matrixHouseholdShareOwnerOnly = map[string]bool{
	"EndHouseholdShare": true,
	"CreateRegion":      true,
	"RenameRegion":      true,
	"ReparentRegion":    true,
}

func matrixHouseholdKind(share callermatrix.ShareKind) callermatrix.CallerKind {
	switch share {
	case callermatrix.BoardHousehold:
		return callermatrix.HouseholdMember
	case callermatrix.LocationHousehold:
		return callermatrix.LocationViewer
	}
	panic("unknown household share kind " + string(share))
}

// matrixHouseholdSharedContent reports whether a default own-only read leaves
// content out under this share kind. The board-only list reads have nothing
// shared when only a location is shared.
func matrixHouseholdSharedContent(method string, share callermatrix.ShareKind) bool {
	if share == callermatrix.LocationHousehold {
		switch method {
		case "ListBoards", "ListBoardsWithState":
			return false
		}
	}
	return true
}

type matrixHouseholdSeed struct {
	householdID   int64
	boardShareID  int64
	regionShareID int64
}

// matrixSeedHouseholdScenario builds ownerA's household with one current
// member and one former member, shares one owner location with it and places
// the board's sensors there. A board share is added for the board-household
// scenario.
func matrixSeedHouseholdScenario(t *testing.T, f *twoOwnerFixture, share callermatrix.ShareKind) matrixHouseholdSeed {
	t.Helper()
	householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
	twoOwnerHouseholdSeedMember(t, f, householdID, f.memberID, f.ownerAID)
	formerMembershipID := twoOwnerHouseholdSeedMember(t, f, householdID, f.formerMemberID, f.ownerAID)
	_, err := f.pool.Exec(f.ctx, `
		UPDATE household_membership SET valid_to = NOW(), ended_by_leaflab_user_id = $2
		WHERE household_membership_id = $1`, formerMembershipID, f.ownerAID)
	require.NoError(t, err)

	// Both scenarios share a location: a member helping run the board may
	// place its sensors only in shared locations, and a location viewer
	// reaches the owner's sensors placed there. The share starts before the
	// placed readings so the location window discloses them.
	seed := matrixHouseholdSeed{householdID: householdID}
	require.NoError(t, f.pool.QueryRow(f.ctx, `
		INSERT INTO household_share (household_id, region_id, created_by_leaflab_user_id)
		VALUES ($1, $2, $3) RETURNING household_share_id`,
		householdID, f.regionA, f.ownerAID).Scan(&seed.regionShareID))
	if share == callermatrix.BoardHousehold {
		seed.boardShareID = twoOwnerHouseholdShareSeedBoardShare(t, f, householdID, f.boardA, f.ownerAID)
	}

	require.NoError(t, f.repo.PlaceSensor(f.ctx, f.sensorA, f.regionA))
	var sharedSensorID int64
	require.NoError(t, f.pool.QueryRow(f.ctx,
		`SELECT sensor_id FROM sensor WHERE board_id = $1 AND name = 'matrix-shared-sensor'`, f.boardA).Scan(&sharedSensorID))
	require.NoError(t, f.repo.PlaceSensor(f.ctx, sharedSensorID, f.regionA))
	// Readings recorded while placed in the shared location are the ones a
	// location share may disclose.
	require.NoError(t, insertReadingAtCurrentPlacement(f.ctx, f.pool, f.sensorA, 2.0, time.Now()))
	require.NoError(t, insertReadingAtCurrentPlacement(f.ctx, f.pool, sharedSensorID, 2.5, time.Now()))
	return seed
}

// matrixHouseholdProbe returns the probe for name and whether its own setup
// runs. Probes whose setup seeds a household for ownerA would collide with the
// seeded family, so they use the seeded household instead.
func matrixHouseholdProbe(t *testing.T, f *twoOwnerFixture, name string, seed matrixHouseholdSeed) (apiMatrixProbe, bool) {
	t.Helper()
	probe, ok := apiSharedMatrixProbes[name]
	if !ok {
		t.Fatalf("API method %s has no shared-content caller-matrix probe", name)
	}
	switch name {
	case "ShareWithHousehold":
		return probe, false
	case "EndHouseholdShare":
		return apiMatrixProbe{call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.EndHouseholdShare(f.as(c), &pb.EndHouseholdShareRequest{HouseholdShareId: seed.regionShareID})
			return matrixUnary(m, err)
		}}, false
	case "InviteToHousehold":
		twoOwnerHouseholdSeedEmail(t, f, f.ownerBID, "two-owner-b@example.com", true)
		return probe, false
	case "RemoveMember":
		return apiMatrixProbe{call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.RemoveMember(f.as(c), &pb.RemoveMemberRequest{LeaflabUserId: f.memberID})
			return matrixUnary(m, err)
		}}, false
	case "CancelInvitation":
		invitationID := twoOwnerHouseholdSeedInvitation(t, f, seed.householdID, f.ownerBID, f.ownerAID)
		return apiMatrixProbe{call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.CancelInvitation(f.as(c), &pb.CancelInvitationRequest{HouseholdInvitationId: invitationID})
			return matrixUnary(m, err)
		}}, false
	case "LeaveHousehold":
		return apiMatrixProbe{call: func(t *testing.T, f *twoOwnerFixture, c twoOwnerCaller, shared bool) matrixObservation {
			m, err := f.client.LeaveHousehold(f.as(c), &pb.LeaveHouseholdRequest{})
			return matrixUnary(m, err)
		}}, false
	}
	return probe, true
}

// TestTwoOwner_HouseholdNothingSharedUntilOwnerChooses re-verifies that
// joining a household and adding a board share nothing by itself; only the
// owner's chosen item becomes visible.
func TestTwoOwner_HouseholdNothingSharedUntilOwnerChooses(t *testing.T) {
	f := newTwoOwnerFixture(t)
	matrixSeedFixture(t, f)
	householdID := twoOwnerHouseholdSeedHousehold(t, f, f.ownerAID)
	twoOwnerHouseholdSeedMember(t, f, householdID, f.memberID, f.ownerAID)

	boards, err := f.client.ListBoardsWithState(f.as(f.member), &pb.ListBoardsWithStateRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.Empty(t, boards.GetBoards(), "joining a household shares nothing")
	assert.False(t, boards.GetSharedLeftOut(), "nothing is shared yet")
	_, err = f.client.GetBoardDetail(f.as(f.member), &pb.GetBoardDetailRequest{BoardId: f.boardA})
	assert.Equal(t, codes.NotFound, status.Code(err))
	tree, err := f.client.GetRegionTree(f.as(f.member), &pb.GetRegionTreeRequest{IncludeShared: true})
	require.NoError(t, err)
	assert.Empty(t, tree.GetRegions())

	newBoard := seedBoard(t, f.pool, "two-owner-household-new-board")
	openBoardOwnerHistory(t, f.pool, newBoard, f.ownerAID)
	_, err = f.client.GetBoardDetail(f.as(f.member), &pb.GetBoardDetailRequest{BoardId: newBoard})
	assert.Equal(t, codes.NotFound, status.Code(err), "a new board is not shared by itself")

	// Only the owner's chosen board becomes visible; the later board stays out.
	twoOwnerHouseholdShareSeedBoardShare(t, f, householdID, f.boardA, f.ownerAID)
	boards, err = f.client.ListBoardsWithState(f.as(f.member), &pb.ListBoardsWithStateRequest{IncludeShared: true})
	require.NoError(t, err)
	require.Len(t, boards.GetBoards(), 1)
	assert.Equal(t, f.boardA, boards.GetBoards()[0].GetBoardId())
	assert.Equal(t, "Two Owner A", boards.GetBoards()[0].GetOwnerDisplayName())
	_, err = f.client.GetBoardDetail(f.as(f.member), &pb.GetBoardDetailRequest{BoardId: newBoard})
	assert.Equal(t, codes.NotFound, status.Code(err), "the new board stays unshared")
}

// TestTwoOwner_HouseholdCallerMatrix runs every API method as each caller kind
// under both household share kinds and checks the declared shared-content rule.
func TestTwoOwner_HouseholdCallerMatrix(t *testing.T) {
	names := make([]string, 0, len(apiAccessRules))
	for name := range apiAccessRules {
		if _, ok := apiSharedMatrixProbes[name]; !ok {
			t.Errorf("API method %s has no shared-content caller-matrix probe", name)
		}
		names = append(names, name)
	}
	sort.Strings(names)

	for _, share := range callermatrix.HouseholdShareKinds() {
		memberKind := matrixHouseholdKind(share)
		t.Run(string(share), func(t *testing.T) {
			for _, name := range names {
				t.Run(name, func(t *testing.T) {
					f := newTwoOwnerFixture(t)
					matrixSeedFixture(t, f)
					seed := matrixSeedHouseholdScenario(t, f, share)
					probe, runSetup := matrixHouseholdProbe(t, f, name, seed)
					if runSetup && probe.setup != nil {
						probe.setup(t, f)
					}
					if name == "ProposeSetupChange" && share == callermatrix.BoardHousehold {
						// The setup-agent change setting is per user: the member's own
						// setting must allow their proposal on a shared board.
						twoOwnerSetupProposalsEnable(t, f, f.member)
					}
					rule := apiAccessRules[name].Shared
					kinds := []callermatrix.CallerKind{
						memberKind, callermatrix.Friend, callermatrix.FormerMember,
						callermatrix.FormerGrantee, callermatrix.Unrelated, callermatrix.Owner,
					}
					results := map[callermatrix.CallerKind]matrixObservation{}
					sharedResults := map[callermatrix.CallerKind]matrixObservation{}
					// Non-owners run before the owner so an owner write cannot
					// hide what a former or unrelated caller sees on the
					// pristine fixture.
					for _, kind := range kinds {
						c := matrixCaller(f, kind)
						obs := probe.call(t, f, c, false)
						results[kind] = obs
						if rule == apiSharedOptInRead {
							sharedResults[kind] = probe.call(t, f, c, true)
						}
						matrixAssertHouseholdCaller(t, name, rule, share, kind, obs, sharedResults[kind])
					}
					switch rule {
					case apiSharedPublic:
						want := results[callermatrix.Owner].key()
						for _, kind := range kinds {
							assert.Equalf(t, want, results[kind].key(), "%s: every caller sees the same public shared catalog", kind)
						}
					case apiSharedRoleOnly:
						want := results[callermatrix.Owner].code()
						for _, kind := range kinds {
							assert.Equalf(t, want, results[kind].code(), "%s: only the caller's own role decides", kind)
						}
					case apiSharedMemberRead:
						if share == callermatrix.BoardHousehold {
							ownerObs, memberObs := results[callermatrix.Owner], results[memberKind]
							require.NoError(t, ownerObs.err)
							require.NoError(t, memberObs.err)
							if matrixContainsMarker(ownerObs.text) {
								matrixHasMarker(t, string(memberKind), memberObs.text)
							}
						}
					}
				})
			}
		})
	}
}

// TestTwoOwner_HouseholdCallerMatrix_CredentialReads runs every credential
// transport through the household reads: API tokens, notebook and agent
// credentials, and the agent-grant sign-in, for a household member, a location
// viewer and a former member.
func TestTwoOwner_HouseholdCallerMatrix_CredentialReads(t *testing.T) {
	methods := []string{
		"ListBoards", "ListBoardsWithState", "GetBoardDetail", "ListSensors", "ListShares",
	}
	for _, share := range callermatrix.HouseholdShareKinds() {
		memberKind := matrixHouseholdKind(share)
		for _, name := range methods {
			t.Run(string(share)+"/"+name, func(t *testing.T) {
				probe, ok := apiSharedMatrixProbes[name]
				require.Truef(t, ok, "no probe for %s", name)
				rule := apiAccessRules[name].Shared
				f := newTwoOwnerFixture(t)
				matrixSeedFixture(t, f)
				matrixSeedHouseholdScenario(t, f, share)
				for _, kind := range []callermatrix.CallerKind{memberKind, callermatrix.FormerMember} {
					for _, tc := range matrixCredentialCallers(f, kind) {
						obs := probe.call(t, f, tc.caller, false)
						var shared matrixObservation
						if rule == apiSharedOptInRead {
							shared = probe.call(t, f, tc.caller, true)
						}
						t.Run(string(kind)+"/"+tc.name, func(t *testing.T) {
							matrixAssertHouseholdCaller(t, name, rule, share, kind, obs, shared)
						})
					}
				}
			})
		}
	}
}

func matrixAssertHouseholdCaller(t *testing.T, method string, rule apiSharedRule, share callermatrix.ShareKind, kind callermatrix.CallerKind, obs, shared matrixObservation) {
	t.Helper()
	who := string(kind)
	memberKind := matrixHouseholdKind(share)
	isOwner := kind == callermatrix.Owner
	isMember := kind == memberKind

	switch rule {
	case apiSharedOptInRead:
		switch {
		case isOwner:
			require.NoErrorf(t, obs.err, "owner %s failed", method)
			matrixHasMarker(t, "owner", obs.text)
		case isMember:
			require.NoErrorf(t, obs.err, "%s default %s failed", who, method)
			matrixLeakCheck(t, who+" default", obs.text)
			if matrixHouseholdSharedContent(method, share) {
				assert.Contains(t, obs.text, `"shared_left_out":true`, "%s default announces shared content left out", who)
			} else {
				assert.NotContains(t, obs.text, `"shared_left_out":true`, "%s has no shared content to leave out", who)
			}
			require.NoErrorf(t, shared.err, "%s include_shared %s failed", who, method)
			if matrixHouseholdSharedContent(method, share) {
				matrixHasMarker(t, who+" include_shared", shared.text)
				if method != "ListSensorTypes" {
					assert.Contains(t, shared.text, "Two Owner A", "%s include_shared names the owner", who)
				}
				assert.NotContains(t, shared.text, `"shared_left_out":true`, "%s include_shared leaves nothing out", who)
			} else {
				matrixLeakCheck(t, who+" include_shared", shared.text)
				assert.NotContains(t, shared.text, `"shared_left_out":true`, "%s include_shared has nothing to leave out", who)
			}
		case kind == callermatrix.Friend:
			require.NoErrorf(t, obs.err, "friend default %s failed", method)
			matrixLeakCheck(t, "friend default", obs.text)
			require.NoErrorf(t, shared.err, "friend include_shared %s failed", method)
			if method == "GetRegionTree" {
				// A friend holds no location share, so the region tree has
				// nothing shared to leave out or add.
				assert.NotContains(t, obs.text, `"shared_left_out":true`, "a friend has no shared locations")
				matrixLeakCheck(t, "friend include_shared", shared.text)
				return
			}
			assert.Contains(t, obs.text, `"shared_left_out":true`, "friend default announces shared content left out")
			matrixHasMarker(t, "friend include_shared", shared.text)
			assert.NotContains(t, shared.text, "two-owner-a-room", "a friend never sees the owner's location")
			if method != "ListSensorTypes" {
				assert.Contains(t, shared.text, "Two Owner A", "friend include_shared names the owner")
			}
		default: // former member, former grantee, unrelated
			if obs.err == nil {
				matrixLeakCheck(t, who, obs.text)
				assert.NotContains(t, obs.text, `"shared_left_out":true`, "%s has no share to leave out", who)
			} else {
				assert.Containsf(t, []codes.Code{codes.NotFound, codes.PermissionDenied}, obs.code(), "%s refusal code: %v", who, obs.err)
			}
			if shared.err == nil {
				matrixLeakCheck(t, who+" include_shared", shared.text)
				assert.NotContains(t, shared.text, `"shared_left_out":true`, "%s has no share to leave out", who)
			} else {
				assert.Containsf(t, []codes.Code{codes.NotFound, codes.PermissionDenied}, shared.code(), "%s refusal code: %v", who, shared.err)
			}
		}

	case apiSharedNamedRead:
		switch {
		case isOwner:
			require.NoErrorf(t, obs.err, "owner %s failed", method)
			matrixHasMarker(t, "owner", obs.text)
			assert.Contains(t, obs.text, "Two Owner A", "owner naming")
		case isMember && share == callermatrix.BoardHousehold:
			require.NoErrorf(t, obs.err, "%s named %s failed", who, method)
			matrixHasMarker(t, who+" named", obs.text)
			assert.Contains(t, obs.text, "Two Owner A", "%s names the owner", who)
		case isMember:
			if method == "GetSensorReadingHistory" {
				require.NoErrorf(t, obs.err, "location viewer %s failed", method)
				matrixHasMarker(t, who+" named", obs.text)
				assert.Contains(t, obs.text, "Two Owner A", "%s names the owner", who)
			} else {
				assert.Equalf(t, codes.NotFound, obs.code(), "location viewer %s: a board that is not shared is nonexistent", method)
				matrixLeakCheck(t, who, obs.text)
			}
		case kind == callermatrix.Friend:
			require.NoErrorf(t, obs.err, "friend named %s failed", method)
			matrixHasMarker(t, "friend named", obs.text)
			assert.Contains(t, obs.text, "Two Owner A", "friend named item names the owner")
			assert.NotContains(t, obs.text, "two-owner-a-room", "a friend never sees the owner's location")
		default:
			assert.Equalf(t, codes.NotFound, obs.code(), "%s named shared item is nonexistent", who)
			matrixLeakCheck(t, who, obs.text)
		}

	case apiSharedMemberRead:
		switch {
		case isOwner:
			require.NoErrorf(t, obs.err, "owner %s failed", method)
		case isMember && share == callermatrix.BoardHousehold:
			require.NoErrorf(t, obs.err, "%s %s failed", who, method)
			if method == "GetDeviceConfig" {
				assert.Contains(t, obs.text, "found=true", "%s reads the board's configuration as its owner does", who)
			}
		case isMember:
			if method == "GetDeviceConfig" {
				require.NoError(t, obs.err)
				assert.Contains(t, obs.text, "found=false", "a location viewer does not reach the board's configuration")
			} else {
				assert.Containsf(t, []codes.Code{codes.NotFound, codes.PermissionDenied}, obs.code(), "location viewer %s refusal: %v", method, obs.err)
			}
			matrixLeakCheck(t, who, obs.text)
		default:
			if obs.err == nil {
				matrixLeakCheck(t, who, obs.text)
				if method == "GetDeviceConfig" {
					assert.NotContains(t, obs.text, "found=true", "%s must not read the owner's configuration", who)
				}
			} else {
				assert.Containsf(t, []codes.Code{codes.NotFound, codes.PermissionDenied, codes.FailedPrecondition}, obs.code(), "%s refusal code: %v", who, obs.err)
			}
		}

	case apiSharedShares:
		switch {
		case isOwner:
			require.NoError(t, obs.err)
			assert.Contains(t, obs.text, "Two Owner Friend", "owner sees its friend share recipient")
		case isMember:
			require.NoErrorf(t, obs.err, "%s %s failed", who, method)
			assert.Contains(t, obs.text, "Two Owner A", "%s sees the household share owner", who)
			assert.NotContains(t, obs.text, "Two Owner Friend", "%s sees only its own share records", who)
		case kind == callermatrix.Friend:
			require.NoError(t, obs.err)
			assert.Contains(t, obs.text, "Two Owner A", "friend sees the share owner")
		default:
			require.NoError(t, obs.err)
			matrixLeakCheck(t, who, obs.text)
			assert.NotContains(t, obs.text, "Two Owner Friend", "%s sees no share", who)
		}

	case apiSharedMemberWrite:
		switch {
		case isOwner:
			if share == callermatrix.BoardHousehold && obs.err != nil {
				// The member ran the same change first; the owner's repeat may
				// be refused as already recorded or waiting on the board.
				assert.Containsf(t, []codes.Code{codes.FailedPrecondition, codes.AlreadyExists}, obs.code(),
					"owner repeat %s: %v", method, obs.err)
				return
			}
			require.NoErrorf(t, obs.err, "owner %s failed", method)
		case isMember && share == callermatrix.BoardHousehold:
			if method == "ApproveSetupChange" {
				// The proposal belongs to its proposer (the owner here).
				assert.Containsf(t, []codes.Code{codes.NotFound, codes.PermissionDenied}, obs.code(), "%s cannot approve another user's proposal: %v", who, obs.err)
			} else {
				require.NoErrorf(t, obs.err, "%s help-run %s failed", who, method)
			}
		default:
			require.Errorf(t, obs.err, "%s must be refused %s on a shared or foreign board", who, method)
			if obs.err != nil {
				assert.Containsf(t, []codes.Code{codes.NotFound, codes.PermissionDenied}, obs.code(), "%s refusal code: %v", who, obs.err)
			}
			matrixLeakCheck(t, who, obs.text)
		}

	case apiSharedOwnerOnlyRefusal:
		if isOwner {
			if method == "ShareWithHousehold" && obs.code() == codes.AlreadyExists {
				return
			}
			require.NoErrorf(t, obs.err, "owner %s failed", method)
			return
		}
		if obs.err == nil {
			matrixLeakCheck(t, who, obs.text)
			assert.NotContains(t, obs.text, "BROWSER_FLASH_BOARD_OWNERSHIP_CALLER", "%s must not be shown as the board's owner", who)
			assert.Falsef(t, isMember && share == callermatrix.BoardHousehold, "a household member must be refused %s", method)
			return
		}
		assert.Containsf(t, []codes.Code{codes.PermissionDenied, codes.NotFound}, obs.code(), "%s refusal code: %v", who, obs.err)
		if isMember && (share == callermatrix.BoardHousehold || matrixHouseholdShareOwnerOnly[method]) {
			assert.Contains(t, status.Convert(obs.err).Message(), "belongs to the owner", "%s gets the owner-only message for %s", who, method)
		}
		matrixLeakCheck(t, who, obs.text)

	case apiSharedOwnerOnly:
		if isOwner {
			require.NoErrorf(t, obs.err, "owner %s failed", method)
			return
		}
		if obs.err == nil {
			matrixLeakCheck(t, who, obs.text)
			assert.NotContains(t, obs.text, "found=true", "%s must not read the owner's item", who)
		} else {
			assert.Containsf(t, []codes.Code{codes.NotFound, codes.PermissionDenied, codes.FailedPrecondition}, obs.code(), "%s refusal code: %v", who, obs.err)
		}

	case apiSharedCallerOwn:
		require.NoErrorf(t, obs.err, "%s %s failed", who, method)
		if !isOwner {
			matrixLeakCheck(t, who, obs.text)
		}

	case apiSharedHouseholdOwn:
		matrixContentLeakCheck(t, who, obs.text)
		if method == "GetHousehold" && (isOwner || isMember) {
			require.NoErrorf(t, obs.err, "%s %s failed", who, method)
			assert.Contains(t, obs.text, "Two Owner A", "%s sees its household member by name", who)
			return
		}
		if obs.err != nil {
			assert.Containsf(t, []codes.Code{codes.PermissionDenied, codes.NotFound, codes.FailedPrecondition, codes.AlreadyExists},
				obs.code(), "%s %s refusal code: %v", who, method, obs.err)
		}
		if !isOwner && !isMember {
			assert.NotContains(t, obs.text, "Two Owner A", "%s sees nothing of the owner's household", who)
		}
	}
}
