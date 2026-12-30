// Command app-registry-api is the App Registry's gRPC server. AppRegistry and
// ArtifactRegistry are real as of AR-2a; EnvironmentRegistry is real as of
// AR-3b; PromotionRegistry is real as of AR-3c. See ../ARCHITECTURE.md and
// ../README.md.
package main

import (
	"context"
	"fmt"
	"log"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/whale-net/everything/libs/go/db"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/rmq"
	temporallib "github.com/whale-net/everything/libs/go/temporal"
	"github.com/whale-net/everything/tools/app_registry/events"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	registryauth "github.com/whale-net/everything/tools/app_registry/server/auth"
	"github.com/whale-net/everything/tools/app_registry/server/githubactions"
	"github.com/whale-net/everything/tools/app_registry/server/handlers"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
	"github.com/whale-net/everything/tools/app_registry/server/repository/postgres"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"go.temporal.io/sdk/client"
	"google.golang.org/grpc"
	"google.golang.org/grpc/health"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/reflection"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("Fatal error: %v", err)
	}
}

func run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	logging.Configure(logging.Config{
		ServiceName:   "app-registry-api",
		Domain:        "app-registry",
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	defer logging.Shutdown(ctx) //nolint:errcheck
	logger := logging.Get("app-registry-api")

	port := getEnv("PORT", "50051")
	grpcAuthMode := getEnv("GRPC_AUTH_MODE", "none")
	grpcOIDCIssuer := getEnv("GRPC_OIDC_ISSUER", "")
	grpcOIDCClientID := getEnv("GRPC_OIDC_CLIENT_ID", "")

	// Issue #979/#983/#1101: ArtifactServer.ResolveBinaryURL's release-tools
	// S3 bucket. Credentials are read here (unlike the original NFR2 design)
	// because the bucket was never actually configured for anonymous/public
	// reads -- ResolveBinaryURL presigns with these instead. See ENV.md's
	// "CLI binary S3" section.
	releaseToolsS3Bucket := getEnv("RELEASE_TOOLS_S3_BUCKET", "")
	releaseToolsS3Endpoint := getEnv("RELEASE_TOOLS_S3_ENDPOINT", "")
	releaseToolsS3PublicEndpoint := getEnv("RELEASE_TOOLS_S3_PUBLIC_ENDPOINT", "")
	releaseToolsS3Region := getEnv("RELEASE_TOOLS_S3_REGION", "")
	releaseToolsS3AccessKey := getEnv("RELEASE_TOOLS_S3_ACCESS_KEY", "")
	releaseToolsS3SecretKey := getEnv("RELEASE_TOOLS_S3_SECRET_KEY", "")

	// Read-only GitHub Actions credential for the failure-log read. Never
	// required: startup, readiness and recording RPCs ignore it.
	githubActionsCfg := loadGitHubActionsConfig()
	if githubActionsCfg.Configured() {
		logger.Info("github actions read credential configured", "owner", githubActionsCfg.Owner, "repo", githubActionsCfg.Repo)
	} else {
		logger.Warn("SERVER_GITHUB_ACTIONS_APP_ID not set; failure-log reads will report the credential as missing")
	}
	githubActionsClient := githubactions.New(githubActionsCfg)

	// Initialize database pool (reads PG_DATABASE_URL)
	logger.Info("connecting to database")
	pool, err := db.NewPool(ctx, "")
	if err != nil {
		return fmt.Errorf("failed to connect to database: %w", err)
	}
	defer pool.Close()
	repo := postgres.NewRepository(pool)
	logger.Info("database connection established")

	// Temporal client, so ReleaseServer.TriggerRelease (issue #889) can
	// start ReleaseWorkflow executions directly from this process -- see
	// worker/main.go's identical NewClient construction (the worker
	// process this client's workflow starts on; see release.TaskQueue).
	temporalCfg := temporallib.ConfigFromEnv()
	logger.Info("connecting to temporal", "host_port", temporalCfg.HostPort, "namespace", temporalCfg.Namespace)
	temporalClient, err := temporallib.NewClient(temporalCfg, temporallib.NewLogger("app-registry-api"))
	if err != nil {
		return fmt.Errorf("failed to connect to temporal: %w", err)
	}
	defer temporalClient.Close()

	// Create auth interceptors. DevRoles matters only in AuthModeNone: it
	// makes the injected dev Claims carry every app-registry role, not
	// grpcauth's generic default of ["admin"] (which satisfies none of our
	// service-prefixed role checks — see server/auth). Without this, local
	// Tilt and any CI path running with GRPC_AUTH_MODE=none would fail every
	// write RPC's role check. See ENV.md.
	unaryInt, streamInt, err := grpcauth.NewServerInterceptors(ctx, grpcauth.ServerConfig{
		Mode:      grpcauth.AuthMode(grpcAuthMode),
		IssuerURL: grpcOIDCIssuer,
		ClientID:  grpcOIDCClientID,
		DevRoles:  registryauth.AllRoles(),
	})
	if err != nil {
		return fmt.Errorf("failed to create auth interceptors: %w", err)
	}
	// AuthModeNone (every write RPC's role check trivially satisfied via
	// DevRoles above) is only appropriate for local Tilt/CI -- worth an
	// explicit Warn so it's obvious in logs if it's ever set somewhere it
	// shouldn't be, rather than silently accepting unauthenticated writes.
	if grpcauth.AuthMode(grpcAuthMode) == grpcauth.AuthModeNone {
		logger.Warn("GRPC_AUTH_MODE=none: every RPC is authenticated as a dev principal holding every role -- do not use outside local dev/CI")
	} else {
		logger.Info("grpc auth configured", "mode", grpcAuthMode, "oidc_issuer", grpcOIDCIssuer)
	}

	// Create gRPC server
	grpcServer := grpc.NewServer(
		grpc.MaxRecvMsgSize(10*1024*1024), // 10 MB
		grpc.MaxSendMsgSize(10*1024*1024), // 10 MB
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
		grpc.ChainUnaryInterceptor(logging.NewUnaryServerLoggingInterceptor("grpc"), unaryInt),
		grpc.ChainStreamInterceptor(logging.NewStreamServerLoggingInterceptor("grpc"), streamInt),
	)

	publisher := initializePublisher(ctx, logger)

	healthServer := registerServices(grpcServer, repo, temporalClient, publisher, githubActionsClient, releaseToolsS3Bucket, releaseToolsS3Endpoint, releaseToolsS3PublicEndpoint, releaseToolsS3Region, releaseToolsS3AccessKey, releaseToolsS3SecretKey)

	if releaseToolsS3Bucket != "" && releaseToolsS3PublicEndpoint != "" {
		sweeper, err := handlers.NewS3BlobSweeper(ctx, repo, releaseToolsS3Bucket, releaseToolsS3Endpoint, releaseToolsS3PublicEndpoint, releaseToolsS3Region, releaseToolsS3AccessKey, releaseToolsS3SecretKey)
		if err != nil {
			return fmt.Errorf("failed to construct blob sweeper: %w", err)
		}
		go sweeper.Run(ctx, 15*time.Minute)
	}

	// Start listening
	listener, err := net.Listen("tcp", fmt.Sprintf(":%s", port))
	if err != nil {
		return fmt.Errorf("failed to listen on port %s: %w", port, err)
	}

	logger.Info("app registry api listening", "port", port)

	// Handle graceful shutdown
	done := make(chan error, 1)
	go func() {
		sigCh := make(chan os.Signal, 1)
		signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
		<-sigCh

		logger.Info("shutting down gracefully")
		healthServer.SetServingStatus("", grpc_health_v1.HealthCheckResponse_NOT_SERVING)
		grpcServer.GracefulStop()
		done <- nil
	}()

	// Start serving
	go func() {
		if err := grpcServer.Serve(listener); err != nil {
			done <- fmt.Errorf("grpc server error: %w", err)
		}
	}()

	return <-done
}

// registerServices registers all four App Registry services plus the health
// and reflection services on grpcServer, and returns the health server so
// the caller can flip it to NOT_SERVING on shutdown. Split out from run() so
// it can be exercised directly against a bufconn listener in tests, with no
// real database or gRPC auth setup required — see main_test.go, which passes
// a fake repository.Registry (and a nil temporalClient -- see
// handlers.ReleaseServer's temporal field doc comment).
func registerServices(grpcServer *grpc.Server, repo repository.Registry, temporalClient client.Client, publisher events.PublisherInterface, githubActionsClient handlers.GitHubActionsReader, releaseToolsS3Bucket, releaseToolsS3Endpoint, releaseToolsS3PublicEndpoint, releaseToolsS3Region, releaseToolsS3AccessKey, releaseToolsS3SecretKey string) *health.Server {
	// AppRegistry and ArtifactRegistry are real as of AR-2a (AllocateVersion
	// stays Unimplemented — that's AR-5). EnvironmentRegistry is real as of
	// AR-3b. PromotionRegistry is real as of AR-3c. ReleaseRegistry is real
	// as of issue #889 (TriggerRelease starts ReleaseWorkflow via
	// temporalClient; #888 landed TriggerRelease/GetRelease's repository
	// half first).
	pb.RegisterAppRegistryServer(grpcServer, handlers.NewAppServer(repo))
	pb.RegisterArtifactRegistryServer(grpcServer, handlers.NewArtifactServer(repo, handlers.WithReleaseToolsS3(releaseToolsS3Bucket, releaseToolsS3PublicEndpoint, releaseToolsS3Region, releaseToolsS3AccessKey, releaseToolsS3SecretKey), handlers.WithReleaseToolsS3Endpoint(releaseToolsS3Endpoint), handlers.WithTemporalClient(temporalClient)))
	pb.RegisterPromotionRegistryServer(grpcServer, handlers.NewPromotionServer(repo, temporalClient, publisher))
	pb.RegisterEnvironmentRegistryServer(grpcServer, handlers.NewEnvironmentServer(repo))
	pb.RegisterReleaseRegistryServer(grpcServer, handlers.NewReleaseServer(repo, temporalClient, publisher, handlers.WithGitHubActions(githubActionsClient)))

	// Health check — reports SERVING once the process is up. AR-1 has no
	// downstream dependency to gate on beyond the DB pool, which is already
	// required to reach this point in run().
	healthServer := health.NewServer()
	healthServer.SetServingStatus("", grpc_health_v1.HealthCheckResponse_SERVING)
	grpc_health_v1.RegisterHealthServer(grpcServer, healthServer)

	// Register reflection service (for grpcurl, debugging)
	reflection.Register(grpcServer)

	return healthServer
}

// initializePublisher constructs the FR7b event-publisher component (#1130)
// for the three FR7 publish points (Promote/Rollback here; ArgoSyncActivities
// and Recorder in the worker binary have their own identical construction).
// Construction is non-fatal (NFR7): with RABBITMQ_URL unset or the broker
// unreachable at startup, this returns nil and every publish point silently
// no-ops (each is nil-checked) -- the server still serves every RPC
// normally, it just never announces those transitions over SSE. Once
// connected, the Publisher's own background goroutine self-heals broker-side
// channel/exchange failures; a connection that never dialed successfully at
// startup is not retried by this process (matches *rmq.Connection's own
// dial-once-then-self-heal contract) -- restart once the broker is back.
func initializePublisher(ctx context.Context, logger *slog.Logger) events.PublisherInterface {
	brokerURL := getEnv("RABBITMQ_URL", "")
	if brokerURL == "" {
		logger.Info("RABBITMQ_URL not set; promotion events will not be published")
		return nil
	}

	conn, err := rmq.NewConnectionFromURL(brokerURL)
	if err != nil {
		logger.Warn("failed to connect to RabbitMQ for event publishing, promotion events will not be published", "error", err)
		return nil
	}

	return events.NewPublisher(ctx, conn, logger, 100, rmq.NewPublisherWithExchange)
}

// loadGitHubActionsConfig reads the server's actions:read GitHub App,
// separate from the worker's RELEASE_GITHUB_APP_* and WRITEBACK_GITHUB_APP_*.
func loadGitHubActionsConfig() githubactions.Config {
	return githubactions.Config{
		AppID:          os.Getenv("SERVER_GITHUB_ACTIONS_APP_ID"),
		InstallationID: os.Getenv("SERVER_GITHUB_ACTIONS_APP_INSTALLATION_ID"),
		PrivateKeyPEM:  os.Getenv("SERVER_GITHUB_ACTIONS_APP_PRIVATE_KEY"),
		Owner:          getEnv("RELEASE_GITHUB_REPO_OWNER", "whale-net"),
		Repo:           getEnv("RELEASE_GITHUB_REPO_NAME", "everything"),
	}
}

func getEnv(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}
