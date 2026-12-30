package main

import (
	"sort"
	"strings"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// filterRegionTreeByName returns a flat slice of every node whose name
// contains query (case-insensitive substring match). Matches are ordered
// deterministically by full path then region id, with no match preferred over
// another. Returns an empty non-nil slice when nothing matches.
func filterRegionTreeByName(nodes map[int64]*pb.RegionTreeNode, query string) []*pb.RegionTreeNode {
	needle := strings.ToLower(strings.TrimSpace(query))
	matches := make([]*pb.RegionTreeNode, 0)
	if needle == "" {
		return matches
	}

	for _, n := range nodes {
		if !strings.Contains(strings.ToLower(n.Name), needle) {
			continue
		}
		matches = append(matches, &pb.RegionTreeNode{
			RegionId:             n.RegionId,
			Name:                 n.Name,
			SensorCount:          n.SensorCount,
			InclusiveSensorCount: n.InclusiveSensorCount,
			OwnerDisplayName:     n.OwnerDisplayName,
			FullPath:             n.FullPath,
		})
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].FullPath != matches[j].FullPath {
			return matches[i].FullPath < matches[j].FullPath
		}
		if matches[i].Name != matches[j].Name {
			return matches[i].Name < matches[j].Name
		}
		return matches[i].RegionId < matches[j].RegionId
	})
	return matches
}
