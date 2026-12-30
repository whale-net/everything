package main

import (
	"context"
	"net"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/test/bufconn"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/leaflab/enrolment"
	"github.com/whale-net/everything/leaflab/secretscheck"
	"github.com/whale-net/everything/libs/go/logging"
)

// A code requested with an API token reaches the caller and nothing else: not
// the server's logs, not its spans.
func TestEnrolmentCode_NeverInLogsOrTraces(t *testing.T) {
	capture := secretscheck.Install(t)

	repo := newFakeRepository()
	repo.users[apiTokenTestSub] = 1
	repo.owners[100] = 1
	repo.boardIdentity[100] = BoardIdentity{}

	server := newGRPCServer(NewLeafLabAPIServer(repo, &fakePublisher{}, logging.Get("api")),
		jwtFailingAuth(t), nil, &apiTokenFakeStore{origin: apitoken.OriginTokensPage}, "", nil)
	listener := bufconn.Listen(1 << 20)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	client := pb.NewLeafLabAPIClient(conn)
	ctx := metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer "+apiTokenTestRaw)

	enrol, err := client.CreateEnrolmentCode(ctx, &pb.CreateEnrolmentCodeRequest{})
	require.NoError(t, err)
	repair, err := client.CreateRepairCode(ctx, &pb.CreateRepairCodeRequest{BoardId: 100})
	require.NoError(t, err)
	assert.Equal(t, fakeEnrolmentCode, enrol.Code)
	assert.Equal(t, fakeEnrolmentCode, repair.Code)
	_, err = client.GetEnrolmentCodeStatus(ctx, &pb.GetEnrolmentCodeStatusRequest{CodeId: enrol.CodeId})
	require.NoError(t, err)
	server.GracefulStop() // ends every span

	require.Positive(t, capture.SpanCount(), "no spans captured")
	require.Contains(t, capture.Logs(), "CreateEnrolmentCode")
	for _, secret := range []string{fakeEnrolmentCode, enrolment.Normalize(fakeEnrolmentCode), apiTokenTestRaw} {
		assert.NotContains(t, capture.Logs(), secret)
		assert.NotContains(t, capture.Traces(), secret)
	}
}
