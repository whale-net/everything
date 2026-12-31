//go:build integration

package main

// Two-owner cases for the "current" access group: reads of the present
// ownership state. Expectations follow the access inventory (NFR fc47ddb6).

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func init() {
	twoOwnerCases["ListBoards"] = twoOwnerCurrentListBoards
	twoOwnerCases["ListBoardsWithState"] = twoOwnerCurrentListBoardsWithState
	twoOwnerCases["GetBoardDetail"] = twoOwnerCurrentGetBoardDetail
	twoOwnerCases["ListSensors"] = twoOwnerCurrentListSensors
	twoOwnerCases["ListSensorTypes"] = twoOwnerCurrentListSensorTypes
	twoOwnerCases["GetRegionTree"] = twoOwnerCurrentGetRegionTree
	twoOwnerCases["ListOwnedBoards"] = twoOwnerCurrentListOwnedBoards
	twoOwnerCases["ListUsers"] = twoOwnerCurrentListUsers
	twoOwnerCases["GetUserSettings"] = twoOwnerCurrentGetUserSettings
	twoOwnerCases["ListChipTypes"] = twoOwnerCurrentListChipTypes
	twoOwnerCases["GetBrowserFlashRelease"] = twoOwnerCurrentGetBrowserFlashRelease
	twoOwnerCases["GetBrowserFlashPart"] = twoOwnerCurrentGetBrowserFlashPart
}

// twoOwnerCurrentNamed is a caller with the label used in failure messages.
type twoOwnerCurrentNamed struct {
	name   string
	caller twoOwnerCaller
}

// twoOwnerCurrentSignIns are the signed-in callers, including a sign-in with no user row.
func twoOwnerCurrentSignIns(f *twoOwnerFixture) []twoOwnerCurrentNamed {
	return []twoOwnerCurrentNamed{
		{"ownerA", f.ownerA},
		{"grantA", f.grantA},
		{"ownerB", f.ownerB},
		{"admin", f.admin},
		{"noRow", f.noRow},
	}
}

// twoOwnerCurrentCredentials are the tokens-page and agent credentials of ownerA.
func twoOwnerCurrentCredentials(f *twoOwnerFixture) []twoOwnerCurrentNamed {
	return []twoOwnerCurrentNamed{
		{"tokenRead", f.tokenReadA},
		{"tokenChange", f.tokenChangeA},
		{"agent", f.agentA},
	}
}

// requireTwoOwnerCurrentRefused asserts a call was refused by the auth layer.
func requireTwoOwnerCurrentRefused(t *testing.T, who string, err error) {
	t.Helper()
	require.Error(t, err, "%s should be refused", who)
	require.Containsf(t, []codes.Code{codes.Unauthenticated, codes.PermissionDenied},
		status.Code(err), "%s refused with unexpected error: %v", who, err)
}

// twoOwnerCurrentSortedIDs returns a sorted copy of ids.
func twoOwnerCurrentSortedIDs(ids []int64) []int64 {
	out := append([]int64(nil), ids...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// twoOwnerCurrentPlaceAcrossOwners puts A's sensor and board under B's location,
// B's sensor in B's location, and an A-owned location under B's location.
func twoOwnerCurrentPlaceAcrossOwners(t *testing.T, f *twoOwnerFixture) {
	t.Helper()
	require.NoError(t, f.repo.PlaceSensor(f.ctx, f.sensorA, f.regionB))
	require.NoError(t, f.repo.PlaceSensor(f.ctx, f.sensorB, f.regionB))
	require.NoError(t, f.repo.SetBoardRegion(f.ctx, f.boardA, &f.regionB))
	_, err := f.repo.CreateRegion(f.ctx, "two-owner-a-under-b", &f.regionB, f.ownerAID)
	require.NoError(t, err)
}

// twoOwnerCurrentLeakFree asserts that none of the given strings appear in the rendered message.
func twoOwnerCurrentLeakFree(t *testing.T, who string, rendered string, forbidden ...string) {
	t.Helper()
	for _, s := range forbidden {
		require.NotContainsf(t, rendered, s, "%s sees a value it must not see", who)
	}
}

func twoOwnerCurrentListBoards(t *testing.T, f *twoOwnerFixture) {
	unowned := seedBoard(t, f.pool, "two-owner-current-unowned")
	want := map[string][]int64{
		"ownerA": {f.boardA}, "grantA": {f.boardA},
		"ownerB": {f.boardB, f.boardHanded}, "admin": nil, "noRow": nil,
		"tokenRead": {f.boardA}, "tokenChange": {f.boardA}, "agent": {f.boardA},
	}
	for _, c := range append(twoOwnerCurrentSignIns(f), twoOwnerCurrentCredentials(f)...) {
		resp, err := f.client.ListBoards(f.as(c.caller), &pb.ListBoardsRequest{})
		require.NoErrorf(t, err, "%s", c.name)
		var got []int64
		for _, b := range resp.GetBoards() {
			got = append(got, b.GetBoardId())
			require.NotEqual(t, unowned, b.GetBoardId(), "%s sees an unowned board", c.name)
		}
		require.Equal(t, twoOwnerCurrentSortedIDs(want[c.name]), twoOwnerCurrentSortedIDs(got), c.name)
	}
}

func twoOwnerCurrentListBoardsWithState(t *testing.T, f *twoOwnerFixture) {
	unowned := seedBoard(t, f.pool, "two-owner-current-unowned")
	twoOwnerCurrentPlaceAcrossOwners(t, f)
	want := map[string][]int64{
		"ownerA": {f.boardA}, "grantA": {f.boardA},
		"ownerB": {f.boardB, f.boardHanded}, "admin": nil, "noRow": nil,
		"tokenRead": {f.boardA}, "tokenChange": {f.boardA}, "agent": {f.boardA},
	}
	for _, c := range append(twoOwnerCurrentSignIns(f), twoOwnerCurrentCredentials(f)...) {
		resp, err := f.client.ListBoardsWithState(f.as(c.caller), &pb.ListBoardsWithStateRequest{})
		require.NoErrorf(t, err, "%s", c.name)
		var got []int64
		for _, b := range resp.GetBoards() {
			got = append(got, b.GetBoardId())
			require.NotEqual(t, unowned, b.GetBoardId(), "%s sees an unowned board", c.name)
			if c.name == "ownerA" || c.name == "tokenRead" || c.name == "agent" {
				require.True(t, b.GetOwnedByCaller(), "%s: owned_by_caller", c.name)
				require.Nil(t, b.RecordedRegionId, "%s sees a region under another owner", c.name)
				require.Empty(t, b.GetRecordedRegionName(), "%s sees a region name", c.name)
			}
		}
		require.Equal(t, twoOwnerCurrentSortedIDs(want[c.name]), twoOwnerCurrentSortedIDs(got), c.name)
	}

	resp, err := f.client.ListBoardsWithState(f.as(f.ownerA), &pb.ListBoardsWithStateRequest{})
	require.NoError(t, err)
	twoOwnerCurrentLeakFree(t, "ownerA", protojson.Format(resp), "two-owner-b", "two-owner-handed")
}

func twoOwnerCurrentGetBoardDetail(t *testing.T, f *twoOwnerFixture) {
	unowned := seedBoard(t, f.pool, "two-owner-current-unowned")
	twoOwnerCurrentPlaceAcrossOwners(t, f)

	const missingID = int64(987654321)
	_, missingErr := f.client.GetBoardDetail(f.as(f.ownerA), &pb.GetBoardDetailRequest{BoardId: missingID})
	require.Error(t, missingErr)
	unknownMsg := strings.ReplaceAll(status.Convert(missingErr).Message(), fmt.Sprint(missingID), "N")

	// The other owner's board and the handed-over board give the same NotFound shape as an unknown id.
	for _, hidden := range []int64{f.boardB, f.boardHanded} {
		_, err := f.client.GetBoardDetail(f.as(f.ownerA), &pb.GetBoardDetailRequest{BoardId: hidden})
		require.Equal(t, codes.NotFound, status.Code(err), "ownerA on board %d", hidden)
		require.Equal(t, unknownMsg, strings.ReplaceAll(status.Convert(err).Message(), fmt.Sprint(hidden), "N"))
	}

	// An unowned board is not found for anyone.
	for _, c := range append(twoOwnerCurrentSignIns(f), twoOwnerCurrentCredentials(f)...) {
		_, err := f.client.GetBoardDetail(f.as(c.caller), &pb.GetBoardDetailRequest{BoardId: unowned})
		require.Equalf(t, codes.NotFound, status.Code(err), "%s on unowned board", c.name)
	}

	// Owner-visible boards: ownerA, grantA and ownerA's credentials see boardA.
	for _, c := range []twoOwnerCurrentNamed{
		{"ownerA", f.ownerA}, {"grantA", f.grantA}, {"tokenRead", f.tokenReadA}, {"agent", f.agentA},
	} {
		resp, err := f.client.GetBoardDetail(f.as(c.caller), &pb.GetBoardDetailRequest{BoardId: f.boardA})
		require.NoErrorf(t, err, "%s on own board", c.name)
		require.Equal(t, []int64{f.sensorA}, twoOwnerCurrentSensorIDs(resp), c.name)
		require.Nil(t, resp.GetSensors()[0].RegionId, "%s sees a location under another owner", c.name)
		require.Empty(t, resp.GetSensors()[0].GetRegionName(), c.name)
		twoOwnerCurrentLeakFree(t, c.name, protojson.Format(resp), "two-owner-b")
	}

	// Non-owners of boardA are refused with the same NotFound.
	for _, c := range []twoOwnerCurrentNamed{{"ownerB", f.ownerB}, {"admin", f.admin}, {"noRow", f.noRow}} {
		_, err := f.client.GetBoardDetail(f.as(c.caller), &pb.GetBoardDetailRequest{BoardId: f.boardA})
		require.Equalf(t, codes.NotFound, status.Code(err), "%s on boardA", c.name)
	}

	// ownerB's view of the handed-over board withholds readings from before B's ownership.
	resp, err := f.client.GetBoardDetail(f.as(f.ownerB), &pb.GetBoardDetailRequest{BoardId: f.boardHanded})
	require.NoError(t, err)
	require.Equal(t, []int64{f.sensorHanded}, twoOwnerCurrentSensorIDs(resp))
	require.Nil(t, resp.GetSensors()[0].GetLatestReading(), "ownerB sees a reading from before its ownership")
}

func twoOwnerCurrentSensorIDs(resp *pb.GetBoardDetailResponse) []int64 {
	var ids []int64
	for _, s := range resp.GetSensors() {
		ids = append(ids, s.GetSensorId())
	}
	return ids
}

func twoOwnerCurrentListSensors(t *testing.T, f *twoOwnerFixture) {
	twoOwnerCurrentPlaceAcrossOwners(t, f)
	want := map[string][]int64{
		"ownerA": {f.sensorA}, "grantA": {f.sensorA},
		"ownerB": {f.sensorB, f.sensorHanded}, "admin": nil, "noRow": nil,
		"tokenRead": {f.sensorA}, "tokenChange": {f.sensorA}, "agent": {f.sensorA},
	}
	for _, c := range append(twoOwnerCurrentSignIns(f), twoOwnerCurrentCredentials(f)...) {
		resp, err := f.client.ListSensors(f.as(c.caller), &pb.ListSensorsRequest{})
		require.NoErrorf(t, err, "%s", c.name)
		var got []int64
		for _, s := range resp.GetSensors() {
			got = append(got, s.GetSensorId())
			if c.name == "ownerA" {
				require.Nil(t, s.RegionId, "ownerA sees a location under another owner")
			}
		}
		require.Equal(t, twoOwnerCurrentSortedIDs(want[c.name]), twoOwnerCurrentSortedIDs(got), c.name)
	}
	resp, err := f.client.ListSensors(f.as(f.ownerA), &pb.ListSensorsRequest{})
	require.NoError(t, err)
	twoOwnerCurrentLeakFree(t, "ownerA", protojson.Format(resp), "two-owner-b", "two-owner-handed")
}

func twoOwnerCurrentListSensorTypes(t *testing.T, f *twoOwnerFixture) {
	// Distinct types on B's board and on an unowned board show only where they belong.
	seedSensor(t, f.pool, f.boardB, seedSensorType(t, f.pool, "two-owner-current-b-only"), "b-extra")
	unownedBoard := seedBoard(t, f.pool, "two-owner-current-unowned")
	seedSensor(t, f.pool, unownedBoard, seedSensorType(t, f.pool, "two-owner-current-unowned-only"), "u-probe")

	want := map[string][]string{
		"ownerA": {"temperature"},
		"grantA": {"temperature"},
		"ownerB": {"temperature", "two-owner-current-b-only"},
		"admin":  nil,
		"noRow":  nil,
	}
	for _, c := range twoOwnerCurrentSignIns(f) {
		resp, err := f.client.ListSensorTypes(f.as(c.caller), &pb.ListSensorTypesRequest{})
		require.NoErrorf(t, err, "%s", c.name)
		require.Equal(t, want[c.name], resp.GetSensorTypes(), c.name)
	}
	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := f.client.ListSensorTypes(f.as(c.caller), &pb.ListSensorTypesRequest{})
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

func twoOwnerCurrentGetRegionTree(t *testing.T, f *twoOwnerFixture) {
	twoOwnerCurrentPlaceAcrossOwners(t, f)

	for _, c := range append(twoOwnerCurrentSignIns(f), twoOwnerCurrentCredentials(f)...) {
		resp, err := f.client.GetRegionTree(f.as(c.caller), &pb.GetRegionTreeRequest{})
		require.NoErrorf(t, err, "%s", c.name)
		text := protojson.Format(resp)
		// Another owner's location is never named, and its sensors are never counted.
		if c.name != "ownerB" {
			twoOwnerCurrentLeakFree(t, c.name, text, "two-owner-b-room")
		}
		if c.name == "admin" || c.name == "noRow" {
			require.Empty(t, resp.GetRegions(), c.name)
		}
	}

	resp, err := f.client.GetRegionTree(f.as(f.ownerB), &pb.GetRegionTreeRequest{})
	require.NoError(t, err)
	regionB := twoOwnerCurrentFindRegion(resp.GetRegions(), f.regionB)
	require.NotNil(t, regionB, "ownerB's own location is missing")
	require.Equal(t, int64(1), regionB.GetSensorCount(), "ownerB counts only its own sensors")
	twoOwnerCurrentLeakFree(t, "ownerB", protojson.Format(resp), "two-owner-a")

	resp, err = f.client.GetRegionTree(f.as(f.ownerA), &pb.GetRegionTreeRequest{})
	require.NoError(t, err)
	regionA := twoOwnerCurrentFindRegion(resp.GetRegions(), f.regionA)
	require.NotNil(t, regionA, "ownerA's own location is missing")
	require.Equal(t, int64(0), regionA.GetSensorCount(), "ownerA's location has no own sensors")
}

// twoOwnerCurrentFindRegion finds a region id anywhere in the tree.
func twoOwnerCurrentFindRegion(nodes []*pb.RegionTreeNode, id int64) *pb.RegionTreeNode {
	for _, n := range nodes {
		if n.GetRegionId() == id {
			return n
		}
		if found := twoOwnerCurrentFindRegion(n.GetChildren(), id); found != nil {
			return found
		}
	}
	return nil
}

func twoOwnerCurrentListOwnedBoards(t *testing.T, f *twoOwnerFixture) {
	unowned := seedBoard(t, f.pool, "two-owner-current-unowned")
	resp, err := f.client.ListOwnedBoards(f.as(f.admin), &pb.ListOwnedBoardsRequest{})
	require.NoError(t, err)
	owners := map[int64]int64{}
	for _, b := range resp.GetBoards() {
		owners[b.GetBoardId()] = b.GetOwner().GetLeaflabUserId()
	}
	require.Equal(t, map[int64]int64{
		f.boardA:      f.ownerAID,
		f.boardB:      f.ownerBID,
		f.boardHanded: f.ownerBID,
	}, owners)
	require.NotContains(t, owners, unowned)

	for _, c := range append([]twoOwnerCurrentNamed{{"ownerA", f.ownerA}, {"ownerB", f.ownerB}, {"grantA", f.grantA}, {"noRow", f.noRow}}, twoOwnerCurrentCredentials(f)...) {
		_, err := f.client.ListOwnedBoards(f.as(c.caller), &pb.ListOwnedBoardsRequest{})
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

func twoOwnerCurrentListUsers(t *testing.T, f *twoOwnerFixture) {
	resp, err := f.client.ListUsers(f.as(f.admin), &pb.ListUsersRequest{})
	require.NoError(t, err)
	ids := map[int64]bool{}
	for _, u := range resp.GetUsers() {
		ids[u.GetLeaflabUserId()] = true
	}
	require.True(t, ids[f.ownerAID], "admin misses ownerA")
	require.True(t, ids[f.ownerBID], "admin misses ownerB")

	for _, c := range append([]twoOwnerCurrentNamed{{"ownerA", f.ownerA}, {"ownerB", f.ownerB}, {"grantA", f.grantA}, {"noRow", f.noRow}}, twoOwnerCurrentCredentials(f)...) {
		_, err := f.client.ListUsers(f.as(c.caller), &pb.ListUsersRequest{})
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

func twoOwnerCurrentGetUserSettings(t *testing.T, f *twoOwnerFixture) {
	_, err := f.client.SetUserTimeZone(f.as(f.ownerA), &pb.SetUserTimeZoneRequest{TimeZone: "Europe/Paris"})
	require.NoError(t, err)

	resp, err := f.client.GetUserSettings(f.as(f.ownerA), &pb.GetUserSettingsRequest{})
	require.NoError(t, err)
	require.Equal(t, "Europe/Paris", resp.GetTimeZone(), "ownerA reads its own zone")

	resp, err = f.client.GetUserSettings(f.as(f.ownerB), &pb.GetUserSettingsRequest{})
	require.NoError(t, err)
	require.Empty(t, resp.GetTimeZone(), "ownerB must not see ownerA's zone")

	for _, c := range append([]twoOwnerCurrentNamed{{"grantA", f.grantA}, {"admin", f.admin}}, twoOwnerCurrentCredentials(f)...) {
		_, err := f.client.GetUserSettings(f.as(c.caller), &pb.GetUserSettingsRequest{})
		if strings.HasPrefix(c.name, "token") || c.name == "agent" {
			requireTwoOwnerCurrentRefused(t, c.name, err)
			continue
		}
		require.NoErrorf(t, err, "%s", c.name)
	}
}

func twoOwnerCurrentListChipTypes(t *testing.T, f *twoOwnerFixture) {
	// The chip catalog is empty in a fresh database; seed one chip with its type and address.
	twoOwnerCurrentSeedChip(t, f)
	base, err := f.client.ListChipTypes(f.as(f.ownerA), &pb.ListChipTypesRequest{})
	require.NoError(t, err)
	require.NotEmpty(t, base.GetChipTypes(), "chip catalog is empty")
	want := protojson.Format(base)

	for _, c := range append(twoOwnerCurrentSignIns(f), twoOwnerCurrentCredentials(f)...) {
		resp, err := f.client.ListChipTypes(f.as(c.caller), &pb.ListChipTypesRequest{})
		require.NoErrorf(t, err, "%s", c.name)
		require.Equal(t, want, protojson.Format(resp), "%s sees a different chip catalog", c.name)
	}
}

func twoOwnerCurrentGetBrowserFlashRelease(t *testing.T, f *twoOwnerFixture) {
	req := &pb.GetBrowserFlashReleaseRequest{ChipType: "esp32", FlashSize: "4MB"}
	base, baseErr := f.client.GetBrowserFlashRelease(f.as(f.ownerA), req)
	want := twoOwnerCurrentOutcome(base, baseErr)

	for _, c := range twoOwnerCurrentSignIns(f) {
		resp, err := f.client.GetBrowserFlashRelease(f.as(c.caller), req)
		require.Equal(t, want, twoOwnerCurrentOutcome(resp, err), "%s sees a different flash release", c.name)
	}
	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := f.client.GetBrowserFlashRelease(f.as(c.caller), req)
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

func twoOwnerCurrentGetBrowserFlashPart(t *testing.T, f *twoOwnerFixture) {
	req := &pb.GetBrowserFlashPartRequest{ReleaseId: 0, PartName: "bootloader"}
	base, baseErr := f.client.GetBrowserFlashPart(f.as(f.ownerA), req)
	want := twoOwnerCurrentOutcome(base, baseErr)

	for _, c := range twoOwnerCurrentSignIns(f) {
		resp, err := f.client.GetBrowserFlashPart(f.as(c.caller), req)
		require.Equal(t, want, twoOwnerCurrentOutcome(resp, err), "%s sees different part bytes", c.name)
	}
	for _, c := range twoOwnerCurrentCredentials(f) {
		_, err := f.client.GetBrowserFlashPart(f.as(c.caller), req)
		requireTwoOwnerCurrentRefused(t, c.name, err)
	}
}

// twoOwnerCurrentSeedChip adds one catalog chip (BH1750, illuminance, address 0x23).
func twoOwnerCurrentSeedChip(t *testing.T, f *twoOwnerFixture) {
	t.Helper()
	typeID := seedSensorType(t, f.pool, "illuminance")
	_, err := f.pool.Exec(f.ctx, `INSERT INTO sensor_chip (name) VALUES ('BH1750')`)
	require.NoError(t, err)
	_, err = f.pool.Exec(f.ctx, `INSERT INTO sensor_chip_type (sensor_chip_id, sensor_type_id)
		SELECT sensor_chip_id, $1 FROM sensor_chip WHERE name = 'BH1750'`, typeID)
	require.NoError(t, err)
	_, err = f.pool.Exec(f.ctx, `INSERT INTO sensor_chip_address (sensor_chip_id, i2c_address, is_default)
		SELECT sensor_chip_id, 35, TRUE FROM sensor_chip WHERE name = 'BH1750'`)
	require.NoError(t, err)
}

// twoOwnerCurrentOutcome renders a response or its error code for equality checks.
func twoOwnerCurrentOutcome(m interface{}, err error) string {
	if err != nil {
		return "error:" + status.Code(err).String() + ":" + status.Convert(err).Message()
	}
	if msg, ok := m.(interface{ String() string }); ok {
		return msg.String()
	}
	return fmt.Sprint(m)
}
