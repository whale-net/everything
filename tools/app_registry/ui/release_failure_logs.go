package main

import (
	"context"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// fetchReleaseFailureLogs is the release run page's single call to the
// registry's failure-logs read; the MCP failure-logs tool reads the same RPC,
// so the page and the tool always show the same values.
func fetchReleaseFailureLogs(ctx context.Context, registry *RegistryClient, releaseRunID string) (*pb.GetReleaseFailureLogsResponse, error) {
	return registry.Release.GetReleaseFailureLogs(ctx, &pb.GetReleaseFailureLogsRequest{ReleaseRunId: releaseRunID})
}
