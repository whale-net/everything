package main

import (
	"context"
	"fmt"
	"slices"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/libs/go/grpcauth"
)

// The agent and export login client may never write, whatever the user's roles
// and even if GRPC_WRITE_CLIENT_IDS names it. These interceptors run after the
// selective auth interceptors, which put the claims on the context.

// validateGrantClient rejects a grant client that is also a write client, which
// is how the web UI's client shows up here.
func validateGrantClient(grantClientID string, writeClientIDs []string) error {
	if grantClientID != "" && slices.Contains(writeClientIDs, grantClientID) {
		return fmt.Errorf("GRPC_GRANT_CLIENT_ID %q must not be listed in GRPC_WRITE_CLIENT_IDS", grantClientID)
	}
	return nil
}

func refuseGrantClientWrite(ctx context.Context, fullMethod, grantClientID string) error {
	claims, ok := grpcauth.ClaimsFromContext(ctx)
	if ok && grantClientID != "" && claims.ClientID == grantClientID && isWriteMethod(fullMethod) {
		return status.Error(codes.PermissionDenied, "agent and export grants cannot write")
	}
	return nil
}

func grantClientUnaryInterceptor(grantClientID string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if err := refuseGrantClientWrite(ctx, info.FullMethod, grantClientID); err != nil {
			return nil, err
		}
		return handler(ctx, req)
	}
}

func grantClientStreamInterceptor(grantClientID string) grpc.StreamServerInterceptor {
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		if err := refuseGrantClientWrite(ss.Context(), info.FullMethod, grantClientID); err != nil {
			return err
		}
		return handler(srv, ss)
	}
}
