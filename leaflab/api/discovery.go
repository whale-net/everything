package main

import (
	pb "github.com/whale-net/everything/leaflab/api/proto"
)

// filterRegionTreeByName returns every node in nodes whose name contains
// query (case-insensitive substring match), flattened without preference.
func filterRegionTreeByName(nodes map[int64]*pb.RegionTreeNode, query string) []*pb.RegionTreeNode {
	panic("not implemented")
}
