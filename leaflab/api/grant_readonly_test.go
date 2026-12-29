package main

import (
	"context"
	"sort"
	"testing"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// TestGrantClientReadOnly_EveryWriteRPCDenied derives every RPC from the
// LeafLabAPI protobuf descriptor and verifies that a valid token issued to the
// dedicated read-only grant client (even carrying admin realm roles) receives
// codes.PermissionDenied on every write RPC and is never blocked with
// PermissionDenied on read RPCs.
func TestGrantClientReadOnly_EveryWriteRPCDenied(t *testing.T) {
	const (
		apiAudience   = "leaflab-api"
		writeClientID = "leaflab-ui"
		grantClientID = "leaflab-mcp-grant"
	)

	services := pb.File_leaflab_api_proto_api_proto.Services()
	if services.Len() == 0 {
		t.Fatal("expected at least one service in api.proto descriptor")
	}

	var writeMethods, readMethods []string
	for i := 0; i < services.Len(); i++ {
		svc := services.Get(i)
		methods := svc.Methods()
		for j := 0; j < methods.Len(); j++ {
			m := methods.Get(j)
			full := "/" + string(svc.FullName()) + "/" + string(m.Name())
			kind, ok := methodAccess[full]
			if !ok || (kind != accessRead && kind != accessWrite) {
				t.Fatalf("%s lacks explicit accessRead or accessWrite classification in methodAccess (got %v, ok=%v)", full, kind, ok)
			}
			if kind == accessWrite {
				writeMethods = append(writeMethods, full)
			} else {
				readMethods = append(readMethods, full)
			}
		}
	}
	sort.Strings(writeMethods)
	sort.Strings(readMethods)

	if len(writeMethods) == 0 {
		t.Fatal("expected at least one write RPC in LeafLabAPI descriptor")
	}
	if len(readMethods) == 0 {
		t.Fatal("expected at least one read RPC in LeafLabAPI descriptor")
	}

	srv, priv := newFakeOIDCServer(t)
	unaryAuth, streamAuth, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: srv.URL,
		ClientID:  apiAudience,
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}
	unaryInterceptor := selectiveUnaryInterceptor(unaryAuth, nil, writeClientID)
	streamInterceptor := selectiveStreamInterceptor(streamAuth, nil, writeClientID)

	grantToken := signTokenWithAzp(t, priv, srv.URL, apiAudience, "grant-admin-user", grantClientID, []string{"admin", "leaflab-admin"})
	ctx := metadata.NewIncomingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+grantToken))

	for _, method := range writeMethods {
		t.Run("unary/write/"+method, func(t *testing.T) {
			handler, reached := reachedHandler()
			_, err := unaryInterceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			if status.Code(err) != codes.PermissionDenied {
				t.Fatalf("write RPC %s with grant client azp (including admin roles): want PermissionDenied, got %v", method, err)
			}
			if *reached {
				t.Fatalf("write handler %s must not be reached by grant client", method)
			}
		})

		t.Run("stream/write/"+method, func(t *testing.T) {
			reached := false
			err := streamInterceptor(nil, &fakeServerStream{ctx: ctx},
				&grpc.StreamServerInfo{FullMethod: method},
				func(srv interface{}, ss grpc.ServerStream) error {
					reached = true
					return nil
				})
			if status.Code(err) != codes.PermissionDenied {
				t.Fatalf("write stream RPC %s with grant client azp (including admin roles): want PermissionDenied, got %v", method, err)
			}
			if reached {
				t.Fatalf("write stream handler %s must not be reached by grant client", method)
			}
		})
	}

	for _, method := range readMethods {
		t.Run("unary/read/"+method, func(t *testing.T) {
			handler, reached := reachedHandler()
			_, err := unaryInterceptor(ctx, nil, &grpc.UnaryServerInfo{FullMethod: method}, handler)
			if err != nil {
				t.Fatalf("read RPC %s with grant client azp: unexpected error %v", method, err)
			}
			if !*reached {
				t.Fatalf("read handler %s should be reached by grant client", method)
			}
		})
	}
}
