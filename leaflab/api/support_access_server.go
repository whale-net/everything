package main

// Admin support-access RPCs: starting, ending, reading the admin's active
// access, and finding one user to help without exposing their content.
// Implementation lands in this task; these stubs keep the proto surface
// compiled while the scaffold is in place.

import (
	"context"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// StartSupportAccess starts a 60-minute view-only support access for an
// admin targeting one user.
func (s *LeafLabAPIServer) StartSupportAccess(ctx context.Context, req *pb.StartSupportAccessRequest) (*pb.StartSupportAccessResponse, error) {
	return nil, status.Error(codes.Unimplemented, "StartSupportAccess not implemented")
}

// EndSupportAccess ends the admin's active support access early.
func (s *LeafLabAPIServer) EndSupportAccess(ctx context.Context, req *pb.EndSupportAccessRequest) (*pb.EndSupportAccessResponse, error) {
	return nil, status.Error(codes.Unimplemented, "EndSupportAccess not implemented")
}

// GetActiveSupportAccess returns the admin's active support access, if any.
func (s *LeafLabAPIServer) GetActiveSupportAccess(ctx context.Context, req *pb.GetActiveSupportAccessRequest) (*pb.GetActiveSupportAccessResponse, error) {
	return nil, status.Error(codes.Unimplemented, "GetActiveSupportAccess not implemented")
}

// FindSupportUsers offers matching users by name, email, board name or
// device id without revealing board names or user content.
func (s *LeafLabAPIServer) FindSupportUsers(ctx context.Context, req *pb.FindSupportUsersRequest) (*pb.FindSupportUsersResponse, error) {
	return nil, status.Error(codes.Unimplemented, "FindSupportUsers not implemented")
}
