package main

import (
	"context"
	"net"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/types/known/emptypb"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

// A real server chained as in run(): the grant client is refused on every write
// RPC even as an admin whose azp is (wrongly) in the write allow list.
func TestGrantClientChain_RefusesWritesEvenWhenAllowListed(t *testing.T) {
	const audience, uiClient, grantClient = "leaflab-api", "leaflab-ui", "leaflab-agent"

	issuer, priv := newFakeOIDCServer(t)
	unaryAuth, _, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{
		Mode:      grpcauth.AuthModeOIDC,
		IssuerURL: issuer.URL,
		ClientID:  audience,
	})
	if err != nil {
		t.Fatalf("constructing interceptors: %v", err)
	}

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer(grpc.ChainUnaryInterceptor(
		selectiveUnaryInterceptor(unaryAuth, nil, uiClient, grantClient),
		grantClientUnaryInterceptor(grantClient),
	))
	pb.RegisterLeafLabAPIServer(server, &pb.UnimplementedLeafLabAPIServer{})
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	call := func(method, azp string) error {
		token := signTokenWithAzp(t, priv, issuer.URL, audience, "admin-user", azp, []string{"admin", "leaflab-admin"})
		ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+token)
		return conn.Invoke(ctx, method, &emptypb.Empty{}, &emptypb.Empty{})
	}

	var writes, reads int
	service := pb.File_leaflab_api_proto_api_proto.Services().ByName("LeafLabAPI")
	for i := 0; i < service.Methods().Len(); i++ {
		m := service.Methods().Get(i)
		if m.IsStreamingClient() || m.IsStreamingServer() {
			continue
		}
		method := "/" + string(service.FullName()) + "/" + string(m.Name())
		if !isWriteMethod(method) {
			reads++
			// Unimplemented means the call got past every interceptor.
			if err := call(method, grantClient); status.Code(err) != codes.Unimplemented {
				t.Errorf("%s: grant client read = %v, want it to reach the handler", method, err)
			}
			continue
		}
		writes++
		err := call(method, grantClient)
		if status.Code(err) != codes.PermissionDenied || !strings.Contains(status.Convert(err).Message(), "grants cannot write") {
			t.Errorf("%s: grant client write = %v, want the grant refusal", method, err)
		}
		if err := call(method, uiClient); status.Code(err) != codes.Unimplemented {
			t.Errorf("%s: UI client write = %v, want it to reach the handler", method, err)
		}
	}
	if writes == 0 || reads == 0 {
		t.Fatalf("inspected %d writes and %d reads, want both", writes, reads)
	}
}

// Startup fails before touching any backend when the grant client may write.
func TestRun_GrantClientInWriteClientsFailsStartup(t *testing.T) {
	for _, mode := range []string{"oidc", "none"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("OTEL_SDK_DISABLED", "true")
			t.Setenv("GRPC_AUTH_MODE", mode)
			t.Setenv("GRPC_WRITE_CLIENT_IDS", "leaflab-ui, leaflab-agent")
			t.Setenv("GRPC_GRANT_CLIENT_ID", " leaflab-agent ")
			t.Setenv("PG_DATABASE_URL", "postgres://nobody@127.0.0.1:1/none")

			err := run()
			if err == nil || !strings.Contains(err.Error(), "must not be listed in GRPC_WRITE_CLIENT_IDS") {
				t.Fatalf("run() = %v, want the grant client startup refusal", err)
			}
		})
	}
}

func TestValidateGrantClient_Accepted(t *testing.T) {
	for _, grant := range []string{"", "leaflab-agent"} {
		if err := validateGrantClient(grant, []string{"leaflab-ui"}); err != nil {
			t.Errorf("validateGrantClient(%q) = %v, want nil", grant, err)
		}
	}
}
