//go:build integration

package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	jose "github.com/go-jose/go-jose/v4"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
)

type fwrelRPC struct {
	pool   *pgxpool.Pool
	repo   *Repository
	key    *ecdsa.PrivateKey
	reg    *fwrelRegistry
	images *fwrelImages
	log    *fwrelLog
	srv    *LeafLabAPIServer
}

func newFwrelRPC(t *testing.T) *fwrelRPC {
	t.Helper()
	pool := newLeafLabTestPool(t)
	f := &fwrelRPC{pool: pool, repo: NewRepository(pool), key: fwrelKey(t),
		reg: &fwrelRegistry{builds: map[int64]registryFirmware{}}, images: &fwrelImages{}, log: &fwrelLog{}}
	f.srv = NewLeafLabAPIServer(f.repo, nil, f.log.logger()).WithFirmwareReleases(&firmwareReleaseDeps{
		store: f.repo, registry: f.reg, images: f.images, prodKeys: []*ecdsa.PublicKey{&f.key.PublicKey}})
	return f
}

func (f *fwrelRPC) importBuild(build int64) (*pb.ImportFirmwareReleaseResponse, error) {
	return f.srv.ImportFirmwareRelease(fwrelCI(), &pb.ImportFirmwareReleaseRequest{BuildNumber: build})
}

func (f *fwrelRPC) releases(t *testing.T) int {
	t.Helper()
	var n int
	require.NoError(t, f.pool.QueryRow(context.Background(), `SELECT count(*) FROM firmware_release`).Scan(&n))
	return n
}

func TestFirmwareRPC_RefusalsAndReimport_Integration(t *testing.T) {
	f := newFwrelRPC(t)
	for _, build := range []int64{4, 5, 6} {
		f.reg.builds[build] = fwrelImage(t, f.key, build)
	}
	forged := fwrelImage(t, fwrelKey(t), 6)
	f.reg.builds[6] = forged

	_, err := f.importBuild(6)
	assert.Equal(t, codes.FailedPrecondition, status.Code(err), "%v", err)
	assert.Zero(t, f.releases(t))
	assert.Empty(t, f.images.objects)

	first, err := f.importBuild(5)
	require.NoError(t, err)
	again, err := f.importBuild(5)
	require.NoError(t, err)
	assert.True(t, again.GetAlreadyImported())
	assert.Equal(t, first.GetRelease().GetReleaseId(), again.GetRelease().GetReleaseId())

	_, err = f.importBuild(4)
	assert.ErrorContains(t, err, "not newer")
	assert.Equal(t, 1, f.releases(t))
	assert.Len(t, f.images.objects, 1)
}

// Simultaneous imports of one build all succeed and record it once.
func TestFirmwareRPC_ConcurrentReimport_Integration(t *testing.T) {
	const callers = 8
	f := newFwrelRPC(t)
	f.reg.builds[1] = fwrelImage(t, f.key, 1)
	// Every caller passes the "not yet imported" checks before any inserts.
	f.reg.barrier = &sync.WaitGroup{}
	f.reg.barrier.Add(callers)

	var wg sync.WaitGroup
	responses := make([]*pb.ImportFirmwareReleaseResponse, callers)
	errs := make([]error, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			responses[i], errs[i] = f.importBuild(1)
		}()
	}
	wg.Wait()

	imported := 0
	for i := range callers {
		require.NoError(t, errs[i])
		assert.Equal(t, responses[0].GetRelease().GetReleaseId(), responses[i].GetRelease().GetReleaseId())
		if !responses[i].GetAlreadyImported() {
			imported++
		}
	}
	assert.Equal(t, 1, imported)
	assert.Equal(t, 1, f.releases(t))
	assert.Len(t, f.images.objects, 1)
}

func TestFirmwareRPC_WithdrawCancelsApprovals_Integration(t *testing.T) {
	ctx := context.Background()
	f := newFwrelRPC(t)
	f.reg.builds[1] = fwrelImage(t, f.key, 1)
	f.reg.builds[2] = fwrelImage(t, f.key, 2)
	owner := migration016SeedUser(t, f.pool, "fwrel-owner")
	admin := migration016SeedUser(t, f.pool, "fwrel-admin")
	_, err := f.pool.Exec(ctx, `INSERT INTO leaflab_user_role (leaflab_user_id, role) VALUES ($1, 'admin')`, admin)
	require.NoError(t, err)

	withdraw := func(ctx context.Context, id int64) error {
		_, err := f.srv.WithdrawFirmwareRelease(ctx, &pb.WithdrawFirmwareReleaseRequest{ReleaseId: id, Reason: "bad build"})
		return err
	}
	var ids []int64
	for _, build := range []int64{1, 2} {
		resp, err := f.importBuild(build)
		require.NoError(t, err)
		ids = append(ids, resp.GetRelease().GetReleaseId())
	}

	board := migration016SeedBoard(t, f.pool, "fwrel-board")
	approval, err := f.repo.InsertFirmwareApproval(ctx, board, ids[1], owner)
	require.NoError(t, err)

	// Neither a plain user, an unknown user nor a role-less service account may withdraw.
	for _, caller := range []context.Context{
		fwrelCtx(grpcauth.Claims{Subject: "fwrel-owner"}),
		fwrelCtx(grpcauth.Claims{Subject: "nobody"}),
		fwrelCtx(grpcauth.Claims{Subject: "svc", IsServiceAccount: true}),
	} {
		assert.Equal(t, codes.PermissionDenied, status.Code(withdraw(caller, ids[1])))
	}
	assert.Equal(t, "pending", releaseTestState(t, f.pool, approval.ApprovalID))

	require.NoError(t, withdraw(fwrelCtx(grpcauth.Claims{Subject: "fwrel-admin"}), ids[1]))
	assert.Equal(t, "cancelled", releaseTestState(t, f.pool, approval.ApprovalID))
	require.NoError(t, withdraw(fwrelCI(), ids[1]), "withdrawing again is harmless")
	assert.Equal(t, codes.NotFound, status.Code(withdraw(fwrelCI(), 999999)))

	require.NoError(t, withdraw(fwrelCI(), ids[0]), "the CI identity may withdraw")

	// A withdrawn build still counts, and re-importing it does not revive it.
	again, err := f.importBuild(2)
	require.NoError(t, err)
	assert.True(t, again.GetAlreadyImported())
	assert.NotNil(t, again.GetRelease().GetWithdrawnAt())
}

// fwrelOIDC is a minimal token issuer for a server started as a subprocess.
func fwrelOIDC(t *testing.T) (string, func(map[string]any) string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	var url string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/keys" {
			_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{
				{Algorithm: "ES256", Key: priv.Public(), Use: "sign"}}})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": url, "jwks_uri": url + "/keys",
			"id_token_signing_alg_values_supported": []string{"ES256"}})
	}))
	t.Cleanup(srv.Close)
	url = srv.URL
	return url, func(claims map[string]any) string {
		claims["iss"], claims["aud"] = url, "leaflab-api"
		claims["exp"] = time.Now().Add(time.Hour).Unix()
		payload, err := json.Marshal(claims)
		require.NoError(t, err)
		signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.ES256, Key: priv}, nil)
		require.NoError(t, err)
		jws, err := signer.Sign(payload)
		require.NoError(t, err)
		raw, err := jws.CompactSerialize()
		require.NoError(t, err)
		return raw
	}
}

// fwrelListenPort reads the port the subprocess bound, failing fast if it exits first.
func fwrelListenPort(t *testing.T, log *fwrelLog, exited <-chan error, timeout time.Duration) string {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		for _, line := range strings.Split(log.String(), "\n") {
			var entry struct {
				Message string `json:"message"`
				Port    string `json:"port"`
			}
			if json.Unmarshal([]byte(line), &entry) == nil && entry.Message == "leaflab-api listening" && entry.Port != "" {
				return entry.Port
			}
		}
		select {
		case err := <-exited:
			t.Fatalf("server exited before listening: %v\n%s", err, log)
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("server did not start listening within %s\n%s", timeout, log)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The real run() starts with no App Registry or firmware storage settings.
func TestFirmwareRPC_StartupWithoutRegistry_Integration(t *testing.T) {
	if os.Getenv("FWREL_RUN_SERVER") == "1" {
		require.NoError(t, run())
		return
	}
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	broker, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "rabbitmq:3-alpine",
			ExposedPorts: []string{"5672/tcp"},
			WaitingFor:   wait.ForLog("Server startup complete").WithStartupTimeout(2 * time.Minute),
		},
		Started: true,
	})
	testcontainers.CleanupContainer(t, broker)
	require.NoError(t, err)
	amqp, err := broker.PortEndpoint(ctx, "5672/tcp", "")
	require.NoError(t, err)

	issuer, sign := fwrelOIDC(t)
	log := &fwrelLog{}
	cmd := exec.Command(os.Args[0], "-test.run=^TestFirmwareRPC_StartupWithoutRegistry_Integration$")
	cmd.Env = []string{
		"FWREL_RUN_SERVER=1", "PORT=0",
		"PG_DATABASE_URL=" + pool.Config().ConnString(),
		"RABBITMQ_URL=amqp://guest:guest@" + amqp + "/",
		"GRPC_AUTH_MODE=oidc", "GRPC_OIDC_ISSUER=" + issuer, "GRPC_OIDC_CLIENT_ID=leaflab-api",
		"GRPC_WRITE_CLIENT_IDS=release-ci",
		"OTEL_SDK_DISABLED=true",
	}
	cmd.Stdout, cmd.Stderr = log, log
	require.NoError(t, cmd.Start())
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	defer func() { _ = cmd.Process.Kill() }()

	port := fwrelListenPort(t, log, exited, 2*time.Minute)
	conn, err := grpc.NewClient("127.0.0.1:"+port, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer conn.Close() //nolint:errcheck
	client := pb.NewLeafLabAPIClient(conn)
	call, cancel := context.WithTimeout(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+sign(map[string]any{
		"sub": "ci", "azp": "release-ci", "preferred_username": "service-account-release-ci",
		"realm_access": map[string]any{"roles": []string{firmwarePublisherRole}},
	})), 60*time.Second)
	defer cancel()

	_, err = client.ImportFirmwareRelease(call, &pb.ImportFirmwareReleaseRequest{BuildNumber: 1}, grpc.WaitForReady(true))
	require.Equal(t, codes.FailedPrecondition, status.Code(err), "%v\n%s", err, log)
	assert.ErrorContains(t, err, "APP_REGISTRY_ADDRESS")
	_, err = client.WithdrawFirmwareRelease(call, &pb.WithdrawFirmwareReleaseRequest{ReleaseId: 1, Reason: "r"})
	assert.Equal(t, codes.NotFound, status.Code(err), "withdraw needs no registry: %v", err)

	require.NoError(t, cmd.Process.Signal(os.Interrupt))
	select {
	case err := <-exited:
		require.NoError(t, err, "%s", log)
	case <-time.After(30 * time.Second):
		t.Fatalf("server did not stop\n%s", log)
	}
}
