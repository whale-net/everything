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
	"strconv"
	"strings"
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
	grantClientID := strings.TrimSpace(getEnv("GRPC_GRANT_CLIENT_ID", ""))
	webClientID := strings.TrimSpace(getEnv("GRPC_WEB_CLIENT_ID", ""))
	devWebClientID := strings.TrimSpace(getEnv(devWebClientEnv, ""))
	if grpcAuthMode == "none" {
		logger.Warn("GRPC_AUTH_MODE=none — leaflab-api is running without authentication (development only)")
	}
	if grpcAuthMode == string(grpcauth.AuthModeOIDC) && len(writeClientIDs) == 0 {
		return fmt.Errorf("GRPC_WRITE_CLIENT_IDS must be non-empty when GRPC_AUTH_MODE=oidc")
	}
	if err := validateGrantClient(grantClientID, writeClientIDs); err != nil {
		return err
	}
	if err := validateSupportWebClient(webClientID, grantClientID, writeClientIDs); err != nil {
		return err
	}
	if err := validateDevWebClient(devWebClientID, grantClientID, writeClientIDs); err != nil {
		return err
	}
	if webClientID != "" {
		logger.Info("admin support access enabled for the web login client", "web_client_id", webClientID)
	} else if grpcAuthMode == string(grpcauth.AuthModeOIDC) {
		logger.Warn("GRPC_WEB_CLIENT_ID unset: admin support access is off")
	}
	if devWebClientID != "" && grpcAuthMode == string(grpcauth.AuthModeNone) {
		logger.Info("local dev web login client declared for AuthModeNone claims", "dev_web_client_id", devWebClientID)
	} else if devWebClientID != "" {
		logger.Warn("LEAFLAB_DEV_WEB_CLIENT_ID ignored outside GRPC_AUTH_MODE=none", "dev_web_client_id", devWebClientID)
	}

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

	firmwareBucket, err := newFirmwareBucket(ctx, logger)
	if err != nil {
		return err
	}
	prodKeys, err := parseProdKeys(firmwareProdKeysBlob)
	if err != nil {
		return fmt.Errorf("firmware signing keys: %w", err)
	}

	repo := NewRepository(pool)
	registry := newFirmwareRegistry(logger)
	releases := &firmwareReleaseDeps{store: repo, prodKeys: prodKeys}
	if registry != nil {
		releases.registry = registry
	}
	if err := startPromotionSync(ctx, registry, repo, logger); err != nil {
		return err
	}
	apiServer := NewLeafLabAPIServer(repo, publisher, logging.Get("api")).
		WithFirmwareReleases(releases).
		WithGrantClientID(grantClientID)
	// Assigned only when present, so the interfaces stay nil rather than holding nil.
	if firmwareBucket != nil {
		apiServer.WithDevUploads(*firmwareBucket)
		apiServer.WithBrowserFlashImages(*firmwareBucket)
		releases.images = *firmwareBucket
	}

	// grpcauth's interceptor pair is wrapped here to enforce closed-by-default
	// authentication and read/write client (azp) authorization (leaflab/api/auth.go).
	// Only publicMethods (gRPC reflection) bypass authentication.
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

	// whagent-net claims (leaflab/api/whagent_auth.go); unset settings refuse claims.
	whagentClaims, err := newWhagentAuth(ctx, whagentAuthConfigFromEnv(), logger)
	if err != nil {
		return fmt.Errorf("whagent auth: %w", err)
	}
	if whagentClaims == nil {
		logger.Warn("LEAFLAB_API_WHAGENT_* or GRPC_OIDC_ISSUER unset: whagent-net claims are refused")
	}

	grpcServer := newGRPCServerWithClaims(apiServer, unaryAuth, streamAuth, apiTokens, whagentClaims, grpcauth.AuthMode(grpcAuthMode), grantClientID, writeClientIDs)

	listener, err := net.Listen("tcp", fmt.Sprintf(":%s", port))
	if err != nil {
		return fmt.Errorf("listen :%s: %w", port, err)
	}
	if addr, ok := listener.Addr().(*net.TCPAddr); ok {
		port = strconv.Itoa(addr.Port)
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

// newGRPCServer builds the server with its tracing, logging and auth chain.
func newGRPCServer(api pb.LeafLabAPIServer, unaryAuth grpc.UnaryServerInterceptor, streamAuth grpc.StreamServerInterceptor, tokens apiTokenStore, grantClientID string, writeClientIDs []string) *grpc.Server {
	return newGRPCServerWithClaims(api, unaryAuth, streamAuth, tokens, nil, "", grantClientID, writeClientIDs)
}

// newGRPCServerWithClaims is newGRPCServer with the whagent-net claim path and
// GRPC_AUTH_MODE; a nil claims refuses every claim.
func newGRPCServerWithClaims(api pb.LeafLabAPIServer, unaryAuth grpc.UnaryServerInterceptor, streamAuth grpc.StreamServerInterceptor, tokens apiTokenStore, claims *whagentAuth, mode grpcauth.AuthMode, grantClientID string, writeClientIDs []string) *grpc.Server {
	server := grpc.NewServer(
		grpc.StatsHandler(otelgrpc.NewServerHandler()),
		grpc.ChainUnaryInterceptor(logging.NewUnaryServerLoggingInterceptor("grpc"), selectiveUnaryInterceptorWithClaims(unaryAuth, tokens, claims, mode, writeClientIDs...), grantClientUnaryInterceptor(grantClientID), supportAccessUnaryInterceptor(api)),
		grpc.ChainStreamInterceptor(logging.NewStreamServerLoggingInterceptor("grpc"), selectiveStreamInterceptorWithClaims(streamAuth, tokens, claims, mode, writeClientIDs...), grantClientStreamInterceptor(grantClientID), supportAccessStreamInterceptor(api)),
	)
	pb.RegisterLeafLabAPIServer(server, api)
	reflection.Register(server)
	return server
}

// s3Firmware is the firmware bucket: dev image PUTs are presigned against it and
// imported release images are copied into it.
type s3Firmware struct {
	client *s3.Client
	public bool
}

func (u s3Firmware) PresignPut(ctx context.Context, key string, ttl time.Duration) (string, error) {
	if u.public {
		return u.client.PresignPublicPutURL(ctx, key, ttl)
	}
	return u.client.PresignPutURL(ctx, key, ttl)
}

func (u s3Firmware) PutReleaseImage(ctx context.Context, key string, image []byte) error {
	_, err := u.client.Upload(ctx, key, image, &s3.UploadOptions{ContentType: "application/octet-stream"})
	return err
}

func (u s3Firmware) ReadReleaseObject(ctx context.Context, key string) ([]byte, error) {
	return u.client.Download(ctx, key)
}

// startPromotionSync follows this environment's promotions in App Registry.
// Unconfigured, the stored history is left as it is.
func startPromotionSync(ctx context.Context, registry *appRegistryFirmware, store promotionStore, logger *slog.Logger) error {
	environment := os.Getenv("APP_REGISTRY_ENVIRONMENT")
	if registry == nil || environment == "" {
		logger.Warn("APP_REGISTRY_ADDRESS or APP_REGISTRY_ENVIRONMENT unset: promotions are not read, so only boards with dev updates on are offered new releases")
		return nil
	}
	interval, err := time.ParseDuration(getEnv("APP_REGISTRY_SYNC_INTERVAL", "10m"))
	if err != nil || interval <= 0 {
		return fmt.Errorf("APP_REGISTRY_SYNC_INTERVAL must be a positive duration")
	}
	syncer := newPromotionSync(registry, store, environment, interval, logging.Get("promotions"))
	go syncer.Run(ctx)
	url := os.Getenv("APP_REGISTRY_EVENTS_URL")
	if url == "" {
		logger.Warn("APP_REGISTRY_EVENTS_URL unset: promotions are picked up by the periodic re-read only")
		return nil
	}
	go listenForPromotions(ctx, url, getEnv("APP_REGISTRY_EVENTS_QUEUE", "leaflab-api.promotions"), syncer.Trigger, logging.Get("promotions"))
	return nil
}

// newFirmwareRegistry returns nil, disabling release import, when the registry
// is not configured or its auth settings are incomplete.
func newFirmwareRegistry(logger *slog.Logger) *appRegistryFirmware {
	address := os.Getenv("APP_REGISTRY_ADDRESS")
	if address == "" {
		logger.Warn("APP_REGISTRY_ADDRESS unset: firmware release import is disabled")
		return nil
	}
	auth, err := grpcauth.NewServiceAccountDialOption(grpcauth.ClientConfig{
		Mode:         grpcauth.AuthMode(getEnv("APP_REGISTRY_AUTH_MODE", "none")),
		TokenURL:     os.Getenv("APP_REGISTRY_OIDC_TOKEN_URL"),
		ClientID:     os.Getenv("APP_REGISTRY_CLIENT_ID"),
		ClientSecret: os.Getenv("APP_REGISTRY_CLIENT_SECRET"),
	})
	if err != nil {
		logger.Error("App Registry auth is misconfigured: firmware release import is disabled", "error", err)
		return nil
	}
	return newAppRegistryFirmware(address, getEnv("FIRMWARE_REGISTRY_OWNER", "leaflab/sensorboard"), auth)
}

// newFirmwareBucket returns nil when FIRMWARE_S3_BUCKET is unset, which
// disables RequestDevUpload and release import rather than failing startup.
func newFirmwareBucket(ctx context.Context, logger *slog.Logger) (*s3Firmware, error) {
	bucket := os.Getenv("FIRMWARE_S3_BUCKET")
	if bucket == "" {
		logger.Warn("FIRMWARE_S3_BUCKET unset: dev firmware uploads and release import are disabled")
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
	return &s3Firmware{client: c, public: publicEndpoint != ""}, nil
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
