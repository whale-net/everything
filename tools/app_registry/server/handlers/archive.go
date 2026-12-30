package handlers

import (
	"context"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// ArchiveArtifact marks an artifact archived after its backing object has
// been removed. Preserved artifacts must be rejected (FR-12).
func (s *ArtifactServer) ArchiveArtifact(ctx context.Context, req *pb.ArchiveArtifactRequest) (*pb.ArchiveArtifactResponse, error) {
	return nil, status.Error(codes.Unimplemented, "ArchiveArtifact is not implemented")
}

// PreserveArtifact marks one artifact exempt from archival (FR-12).
func (s *ArtifactServer) PreserveArtifact(ctx context.Context, req *pb.PreserveArtifactRequest) (*pb.PreserveArtifactResponse, error) {
	return nil, status.Error(codes.Unimplemented, "PreserveArtifact is not implemented")
}

// PreserveArtifacts marks several artifacts exempt from archival (FR-12).
func (s *ArtifactServer) PreserveArtifacts(ctx context.Context, req *pb.PreserveArtifactsRequest) (*pb.PreserveArtifactsResponse, error) {
	return nil, status.Error(codes.Unimplemented, "PreserveArtifacts is not implemented")
}

// UnpreserveArtifact lifts a preservation marker (danger zone, FR-12).
func (s *ArtifactServer) UnpreserveArtifact(ctx context.Context, req *pb.UnpreserveArtifactRequest) (*pb.UnpreserveArtifactResponse, error) {
	return nil, status.Error(codes.Unimplemented, "UnpreserveArtifact is not implemented")
}

// ListArtifactPreservations returns current preservation markers.
func (s *ArtifactServer) ListArtifactPreservations(ctx context.Context, req *pb.ListArtifactPreservationsRequest) (*pb.ListArtifactPreservationsResponse, error) {
	return nil, status.Error(codes.Unimplemented, "ListArtifactPreservations is not implemented")
}

// ListPreservationEvents returns the preserve/unpreserve audit trail.
func (s *ArtifactServer) ListPreservationEvents(ctx context.Context, req *pb.ListPreservationEventsRequest) (*pb.ListPreservationEventsResponse, error) {
	return nil, status.Error(codes.Unimplemented, "ListPreservationEvents is not implemented")
}

// ListArchivePlans lists accumulated candidate plans (FR-4).
func (s *ArtifactServer) ListArchivePlans(ctx context.Context, req *pb.ListArchivePlansRequest) (*pb.ListArchivePlansResponse, error) {
	return nil, status.Error(codes.Unimplemented, "ListArchivePlans is not implemented")
}

// GetArchivePlan returns one plan and its candidates (FR-4).
func (s *ArtifactServer) GetArchivePlan(ctx context.Context, req *pb.GetArchivePlanRequest) (*pb.GetArchivePlanResponse, error) {
	return nil, status.Error(codes.Unimplemented, "GetArchivePlan is not implemented")
}

// GetArchivePlanSummary returns aggregate plan and candidate counts (FR-4).
func (s *ArtifactServer) GetArchivePlanSummary(ctx context.Context, req *pb.GetArchivePlanSummaryRequest) (*pb.GetArchivePlanSummaryResponse, error) {
	return nil, status.Error(codes.Unimplemented, "GetArchivePlanSummary is not implemented")
}
