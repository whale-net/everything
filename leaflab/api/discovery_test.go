package main

import (
	"log/slog"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestRegionTreeNode_NeverExposesEmailOrOIDCSub(t *testing.T) {
	msg := (&pb.RegionTreeNode{}).ProtoReflect().Descriptor()
	fields := msg.Fields()
	for i := 0; i < fields.Len(); i++ {
		name := strings.ToLower(string(fields.Get(i).Name()))
		assert.NotContains(t, name, "email", "RegionTreeNode must not expose email")
		assert.NotContains(t, name, "oidc", "RegionTreeNode must not expose oidc_sub")
		assert.NotContains(t, name, "sub", "RegionTreeNode must not expose sub claim")
	}
}

func TestFilterRegionTreeByName_MultiMatchCaseInsensitiveAndDeterministic(t *testing.T) {
	nodes := map[int64]*pb.RegionTreeNode{
		1: {RegionId: 1, Name: "Greenhouse", FullPath: "Greenhouse", OwnerDisplayName: "Alice", SensorCount: 1, InclusiveSensorCount: 5},
		2: {RegionId: 2, Name: "Shelf A", FullPath: "Greenhouse / Shelf A", OwnerDisplayName: "Alice", SensorCount: 2, InclusiveSensorCount: 2},
		3: {RegionId: 3, Name: "shelf b", FullPath: "Greenhouse / shelf b", OwnerDisplayName: "Bob", SensorCount: 2, InclusiveSensorCount: 2},
		4: {RegionId: 4, Name: "Shed", FullPath: "Shed", OwnerDisplayName: "Carol", SensorCount: 0, InclusiveSensorCount: 0},
	}

	got := filterRegionTreeByName(nodes, "  SHELF ")
	require.Len(t, got, 2)
	assert.Equal(t, int64(2), got[0].RegionId)
	assert.Equal(t, "Greenhouse / Shelf A", got[0].FullPath)
	assert.Equal(t, "Alice", got[0].OwnerDisplayName)
	assert.Equal(t, int64(2), got[0].InclusiveSensorCount)
	assert.Empty(t, got[0].Children)

	assert.Equal(t, int64(3), got[1].RegionId)
	assert.Equal(t, "Greenhouse / shelf b", got[1].FullPath)
	assert.Equal(t, "Bob", got[1].OwnerDisplayName)
}

func TestFilterRegionTreeByName_NoMatchAndBlankQuery(t *testing.T) {
	nodes := map[int64]*pb.RegionTreeNode{
		1: {RegionId: 1, Name: "Greenhouse", FullPath: "Greenhouse"},
	}

	noMatch := filterRegionTreeByName(nodes, "rooftop")
	assert.NotNil(t, noMatch)
	assert.Empty(t, noMatch)

	blank := filterRegionTreeByName(nodes, "   ")
	assert.NotNil(t, blank)
	assert.Empty(t, blank)
}

func TestGetRegionTree_PopulatesOwnerDisplayNameAndFullPath(t *testing.T) {
	repo := newFakeRepository()
	parentID := int64(1)
	repo.regionTreeRows[0] = []RegionTreeRow{
		{RegionID: 1, ParentRegionID: nil, Name: "Greenhouse", SensorCount: 1, OwnerDisplayName: "Alice", FullPath: "Greenhouse"},
		{RegionID: 2, ParentRegionID: &parentID, Name: "Bench", SensorCount: 3, OwnerDisplayName: "Bob", FullPath: "Greenhouse / Bench"},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	resp, err := srv.GetRegionTree(claimsCtx("viewer-sub"), &pb.GetRegionTreeRequest{RootRegionId: 0})
	require.NoError(t, err)
	require.Len(t, resp.Regions, 1)

	root := resp.Regions[0]
	assert.Equal(t, "Alice", root.OwnerDisplayName)
	assert.Equal(t, "Greenhouse", root.FullPath)
	assert.Equal(t, int64(4), root.InclusiveSensorCount)
	require.Len(t, root.Children, 1)
	assert.Equal(t, "Bob", root.Children[0].OwnerDisplayName)
	assert.Equal(t, "Greenhouse / Bench", root.Children[0].FullPath)
}

func TestGetRegionTree_NameQuery_MultiMatchAndNoMatch(t *testing.T) {
	repo := newFakeRepository()
	gh := int64(1)
	repo.regionTreeRows[0] = []RegionTreeRow{
		{RegionID: 1, ParentRegionID: nil, Name: "Greenhouse", SensorCount: 0, OwnerDisplayName: "Alice", FullPath: "Greenhouse"},
		{RegionID: 2, ParentRegionID: &gh, Name: "Bench North", SensorCount: 2, OwnerDisplayName: "Alice", FullPath: "Greenhouse / Bench North"},
		{RegionID: 3, ParentRegionID: &gh, Name: "bench south", SensorCount: 1, OwnerDisplayName: "Bob", FullPath: "Greenhouse / bench south"},
		{RegionID: 4, ParentRegionID: nil, Name: "Shed", SensorCount: 1, OwnerDisplayName: "Carol", FullPath: "Shed"},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())

	// Multi-match returns both matches flat, neither preferred.
	resp, err := srv.GetRegionTree(claimsCtx("viewer-sub"), &pb.GetRegionTreeRequest{
		RootRegionId: 0,
		NameQuery:    "BENCH",
	})
	require.NoError(t, err)
	require.Len(t, resp.Regions, 2)
	assert.Equal(t, "Greenhouse / Bench North", resp.Regions[0].FullPath)
	assert.Equal(t, "Alice", resp.Regions[0].OwnerDisplayName)
	assert.Equal(t, int64(2), resp.Regions[0].InclusiveSensorCount)
	assert.Equal(t, "Greenhouse / bench south", resp.Regions[1].FullPath)
	assert.Equal(t, "Bob", resp.Regions[1].OwnerDisplayName)
	assert.Equal(t, int64(1), resp.Regions[1].InclusiveSensorCount)

	// No match returns empty non-nil list.
	emptyResp, err := srv.GetRegionTree(claimsCtx("viewer-sub"), &pb.GetRegionTreeRequest{
		RootRegionId: 0,
		NameQuery:    "nonexistent",
	})
	require.NoError(t, err)
	assert.NotNil(t, emptyResp.Regions)
	assert.Empty(t, emptyResp.Regions)
}

func TestListSensors_ForwardsNameQueryAndMapsRegionID(t *testing.T) {
	repo := newMembershipFakeRepo()
	repo.users["sub-alice"] = 1
	placedRegion := int64(42)
	repo.sensors = []SensorSummaryRow{
		{
			SensorID:            10,
			SensorName:          "North Temp",
			BoardID:             3,
			BoardName:           "Board A",
			SensorType:          "temperature",
			Unit:                "degC",
			CurrentLocationPath: "Greenhouse / North",
			RegionID:            &placedRegion,
		},
		{
			SensorID:            11,
			SensorName:          "North Loose",
			BoardID:             3,
			BoardName:           "Board A",
			SensorType:          "temperature",
			Unit:                "degC",
			CurrentLocationPath: "",
			RegionID:            nil,
		},
	}
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, slog.Default())
	q := "north"
	resp, err := srv.ListSensors(claimsCtx("sub-alice"), &pb.ListSensorsRequest{
		NameQuery: &q,
	})
	require.NoError(t, err)
	require.NotNil(t, repo.lastFilter.NameQuery)
	assert.Equal(t, "north", *repo.lastFilter.NameQuery)

	require.Len(t, resp.Sensors, 2)
	require.NotNil(t, resp.Sensors[0].RegionId)
	assert.Equal(t, int64(42), *resp.Sensors[0].RegionId)
	assert.Nil(t, resp.Sensors[1].RegionId)
}
