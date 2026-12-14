package main

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/secretscheck"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/logging"
)

// TestPlantedSecretsNeverLeak drives code issuance and offer queuing through
// a real gRPC server wired like main.go (otelgrpc + logging interceptor) and
// checks the planted download location and issued codes never reach logs or
// spans, on success and refusal paths alike.
func TestPlantedSecretsNeverLeak(t *testing.T) {
	capt := secretscheck.Install(t)
	repo, _ := firmwareFixture()
	const location = "firmware/PLANTEDLOC-9f3a1c.bin?X-Amz-Signature=PLANTEDSIG-77d2e0"
	var caller = "owner"
	srv := NewLeafLabAPIServer(repo, &fakePublisher{}, logging.Get("api"))
	gs := grpc.NewServer(
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
		grpc.ChainUnaryInterceptor(logging.NewUnaryServerLoggingInterceptor("grpc"),
			func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, h grpc.UnaryHandler) (any, error) {
				return h(grpcauth.ContextWithClaims(ctx, &grpcauth.Claims{Subject: caller}), req)
			}),
	)
	pb.RegisterLeafLabAPIServer(gs, srv)
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go gs.Serve(lis) //nolint:errcheck
	t.Cleanup(gs.Stop)
	conn, err := grpc.NewClient(lis.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	c := pb.NewLeafLabAPIClient(conn)
	ctx := context.Background()

	enrol, err := c.CreateEnrolmentCode(ctx, &pb.CreateEnrolmentCodeRequest{})
	require.NoError(t, err)
	repair, err := c.CreateRepairCode(ctx, &pb.CreateRepairCodeRequest{BoardId: 100})
	require.NoError(t, err)
	_, err = c.QueueDevOffer(ctx, &pb.QueueDevOfferRequest{BoardId: 100, Build: 3, Sha256: goodSHA, Size: 10, Location: location})
	require.NoError(t, err)

	// Refusals: a non-owner's offer and re-pair request, and an invalid offer.
	caller = "other"
	_, err = c.QueueDevOffer(ctx, &pb.QueueDevOfferRequest{BoardId: 100, Build: 4, Sha256: goodSHA, Size: 10, Location: location})
	require.Error(t, err)
	_, err = c.CreateRepairCode(ctx, &pb.CreateRepairCodeRequest{BoardId: 100})
	require.Error(t, err)
	caller = "owner"
	_, err = c.QueueDevOffer(ctx, &pb.QueueDevOfferRequest{BoardId: 100, Build: 0, Sha256: "bad", Size: 10, Location: location})
	require.Error(t, err)

	require.NotEmpty(t, enrol.GetCode())
	require.NotEmpty(t, repair.GetCode())
	capt.AssertNoLeaks(t,
		secretscheck.Secret{Kind: "enrolment code", Value: enrol.GetCode()},
		secretscheck.Secret{Kind: "re-pair code", Value: repair.GetCode()},
		secretscheck.Secret{Kind: "firmware download URL", Value: location},
		secretscheck.Secret{Kind: "firmware URL signature", Value: "PLANTEDSIG-77d2e0"},
	)
	assert.Positive(t, capt.SpanCount())
}
