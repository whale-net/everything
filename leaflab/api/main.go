package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
	_ "time/tzdata"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/apitoken"
	"github.com/whale-net/everything/libs/go/db"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/rmq"
	"github.com/whale-net/everything/libs/go/s3"
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
)

func main() {
	if err := run(); err != nil {
		log.Fatalf("fatal: %v", err)
	}
}

func run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	logging.Configure(logging.Config{
		ServiceName:   "leaflab-api",
		Domain:        "leaflab",
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	defer logging.Shutdown(ctx) //nolint:errcheck

	logger := logging.Get("main")

	port := getEnv("PORT", "50051")
	rabbitmqURL := getEnv("RABBITMQ_URL", "amqp://guest:guest@localhost:5672/")
	databaseURL := getEnv("PG_DATABASE_URL", "")
	grpcAuthMode := getEnv("GRPC_AUTH_MODE", "none")
	grpcOIDCIssuer := getEnv("GRPC_OIDC_ISSUER", "")
	grpcOIDCClientID := getEnv("GRPC_OIDC_CLIENT_ID", "")
	writeClientIDs := parseWriteClientIDs(getEnv("GRPC_WRITE_CLIENT_IDS", ""))
	if grpcAuthMode == "none" {
		logger.Warn("GRPC_AUTH_MODE=none — leaflab-api is running without authentication (development only)")
	}
	if grpcAuthMode == string(grpcauth.AuthModeOIDC) && len(writeClientIDs) == 0 {
		return fmt.Errorf("GRPC_WRITE_CLIENT_IDS must be non-empty when GRPC_AUTH_MODE=oidc")
	}
	_ = writeClientIDs

	pool, err := db.NewPool(ctx, databaseURL)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()
	logger.Info("database connected")

	rmqConn, err := rmq.NewConnectionFromURL(rabbitmqURL)
	if err != nil {
		return fmt.Errorf("rabbitmq: %w", err)
	}
	defer rmqConn.Close()
	logger.Info("rabbitmq connected")

	publisher, err := rmq.NewPublisher(rmqConn)
	if err != nil {
		return fmt.Errorf("publisher: %w", err)
	}
	defer publisher.Close() //nolint:errcheck

	uploads, err := newDevUploadPresigner(ctx, logger)
	if err != nil {
		return err
	}

	repo := NewRepository(pool)
	apiServer := NewLeafLabAPIServer(repo, publisher, logging.Get("api")).WithDevUploads(uploads)

	// grpcauth's interceptor pair applies globally, so it is wrapped here to
	// authenticate only authenticatedMethods (leaflab/api/auth.go) -- as of
	// M2 that is every RPC (NFR1); PushDeviceConfig is additionally
	// authorized against board ownership inside its own handler.
	unaryAuth, streamAuth, err := grpcauth.NewServerInterceptors(ctx, grpcauth.ServerConfig{
		Mode:      grpcauth.AuthMode(grpcAuthMode),
		IssuerURL: grpcOIDCIssuer,
		ClientID:  grpcOIDCClientID,
	})
	if err != nil {
		return fmt.Errorf("grpcauth: %w", err)
	}

	// API tokens (leaflab/apitoken) are accepted alongside JWTs on the
	// methods in apiTokenMethods only.
	apiTokens, err := apitoken.NewStore(ctx, pool)
	if err != nil {
		return fmt.Errorf("api tokens: %w", err)
	}

	grpcServer := grpc.NewServer(
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
		grpc.ChainUnaryInterceptor(logging.NewUnaryServerLoggingInterceptor("grpc"), selectiveUnaryInterceptor(unaryAuth, apiTokens)),
		grpc.ChainStreamInterceptor(logging.NewStreamServerLoggingInterceptor("grpc"), selectiveStreamInterceptor(streamAuth, apiTokens)),
	)
	pb.RegisterLeafLabAPIServer(grpcServer, apiServer)
	reflection.Register(grpcServer)

	listener, err := net.Listen("tcp", fmt.Sprintf(":%s", port))
	if err != nil {
		return fmt.Errorf("listen :%s: %w", port, err)
	}
	logger.Info("leaflab-api listening", "port", port)

	done := make(chan error, 1)
	var once sync.Once
	sendDone := func(err error) { once.Do(func() { done <- err }) }

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		<-sig
		logger.Info("shutting down")
		grpcServer.GracefulStop()
		sendDone(nil)
	}()
	go func() {
		if err := grpcServer.Serve(listener); err != nil {
			if errors.Is(err, grpc.ErrServerStopped) {
				sendDone(nil)
				return
			}
			sendDone(fmt.Errorf("grpc serve: %w", err))
		}
	}()

	return <-done
}

// s3DevUploads presigns dev image PUTs against the firmware bucket.
type s3DevUploads struct {
	client *s3.Client
	public bool
}

func (u s3DevUploads) PresignPut(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if u.public {
		return u.client.PresignPublicPutURL(ctx, key, ttl)
	}
	return u.client.PresignPutURL(ctx, key, ttl)
}

// newDevUploadPresigner returns nil when FIRMWARE_S3_BUCKET is unset, which
// disables RequestDevUpload rather than failing startup.
func newDevUploadPresigner(ctx context.Context, logger *slog.Logger) (devUploadPresigner, error) {
	bucket := os.Getenv("FIRMWARE_S3_BUCKET")
	if bucket == "" {
		logger.Warn("FIRMWARE_S3_BUCKET unset: dev firmware uploads are disabled")
		return nil, nil
	}
	publicEndpoint := os.Getenv("FIRMWARE_S3_PUBLIC_ENDPOINT")
	c, err := s3.NewClient(ctx, s3.Config{
		Bucket:             bucket,
		Region:             getEnv("FIRMWARE_S3_REGION", "us-east-1"),
		Endpoint:           os.Getenv("FIRMWARE_S3_ENDPOINT"),
		PublicEndpoint:     publicEndpoint,
		PublicUsePathStyle: os.Getenv("FIRMWARE_S3_PUBLIC_PATH_STYLE") == "true",
		AccessKey:          os.Getenv("FIRMWARE_S3_ACCESS_KEY"),
		SecretKey:          os.Getenv("FIRMWARE_S3_SECRET_KEY"),
	})
	if err != nil {
		return nil, fmt.Errorf("s3: %w", err)
	}
	return s3DevUploads{client: c, public: publicEndpoint != ""}, nil
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
