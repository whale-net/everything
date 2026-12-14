package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcclient"
	"github.com/whale-net/everything/libs/go/rmq"
	"github.com/whale-net/everything/libs/go/s3"
)

func getEnv(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func main() {
	var (
		deviceID = flag.String("board", "", "device_id of the board to update (required)")
		keyPath  = flag.String("key", getEnv("LEAFLAB_DEV_SIGNING_KEY", filepath.Join(os.Getenv("HOME"), ".config/leaflab/dev_signing_key.pem")), "dev signing private key (PEM)")
		apiHost  = flag.String("api", getEnv("LEAFLAB_API_HOST", "localhost:50051"), "leaflab-api gRPC host:port")
		target   = flag.String("target", "//leaflab/sensorboard:sensorboard_bin", "firmware bin target")
		hwTarget = flag.String("hardware-target", "esp32-elegoo", "hardware target declared in the image")
		build    = flag.Int64("build", 0, "build number (default: current unix time)")
		timeout  = flag.Duration("timeout", 8*time.Minute, "how long to wait for the board's result")
	)
	flag.Parse()
	if *deviceID == "" {
		fmt.Fprintln(os.Stderr, "usage: dev_ota --board <device_id> [flags]")
		os.Exit(2)
	}
	if err := run(*deviceID, *keyPath, *apiHost, *target, *hwTarget, *build, *timeout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(deviceID, keyPath, apiHost, target, hwTarget string, build int64, timeout time.Duration) error {
	ctx := context.Background()
	if build == 0 {
		build = DefaultBuild(time.Now())
	}
	if _, err := os.Stat(keyPath); err != nil {
		return fmt.Errorf("dev signing key %s not found (create with: bazel run //tools/firmware:sign_image -- keygen %s)", keyPath, keyPath)
	}
	ws := os.Getenv("BUILD_WORKSPACE_DIRECTORY")
	if ws == "" {
		return fmt.Errorf("run via `bazel run //leaflab/sensorboard:dev_ota -- ...` (BUILD_WORKSPACE_DIRECTORY unset)")
	}

	client, err := grpcclient.NewClient(ctx, apiHost, grpcauth.NewUserTokenDialOption(grpcauth.AuthMode(getEnv("GRPC_AUTH_MODE", "none"))))
	if err != nil {
		return fmt.Errorf("connect api: %w", err)
	}
	defer client.Close()
	api := pb.NewLeafLabAPIClient(client.GetConnection())
	callCtx := ctx
	if tok := os.Getenv("LEAFLAB_API_TOKEN"); tok != "" {
		callCtx = grpcauth.WithUserToken(ctx, tok)
	}

	boards, err := api.ListBoards(callCtx, &pb.ListBoardsRequest{})
	if err != nil {
		return fmt.Errorf("list boards: %w", err)
	}
	var boardID int64
	for _, b := range boards.Boards {
		if b.DeviceId == deviceID {
			boardID = b.BoardId
		}
	}
	if boardID == 0 {
		return fmt.Errorf("board %q not found", deviceID)
	}

	bucket := os.Getenv("FIRMWARE_S3_BUCKET")
	if bucket == "" {
		return fmt.Errorf("FIRMWARE_S3_BUCKET is required (see leaflab/sensorboard/README.md)")
	}
	s3c, err := s3.NewClient(ctx, s3.Config{
		Bucket:         bucket,
		Region:         getEnv("FIRMWARE_S3_REGION", "us-east-1"),
		Endpoint:       os.Getenv("FIRMWARE_S3_ENDPOINT"),
		PublicEndpoint: os.Getenv("FIRMWARE_S3_PUBLIC_ENDPOINT"),
		AccessKey:      os.Getenv("FIRMWARE_S3_ACCESS_KEY"),
		SecretKey:      os.Getenv("FIRMWARE_S3_SECRET_KEY"),
	})
	if err != nil {
		return fmt.Errorf("s3: %w", err)
	}
	conn, err := rmq.NewConnectionFromURL(getEnv("RABBITMQ_URL", "amqp://guest:guest@localhost:5672/"))
	if err != nil {
		return fmt.Errorf("rabbitmq: %w", err)
	}
	defer conn.Close()
	pub, err := rmq.NewPublisher(conn)
	if err != nil {
		return fmt.Errorf("rabbitmq publisher: %w", err)
	}
	defer pub.Close()

	steps := Steps{
		BuildAndSign: func(ctx context.Context, n int64) ([]byte, error) {
			return buildAndSign(ctx, ws, target, hwTarget, keyPath, n)
		},
		Upload: func(ctx context.Context, key string, img []byte) error {
			_, err := s3c.Upload(ctx, key, img, &s3.UploadOptions{ContentType: "application/octet-stream"})
			return err
		},
		QueueOffer: func(_ context.Context, o Offer) error {
			_, err := api.QueueDevOffer(callCtx, &pb.QueueDevOfferRequest{BoardId: boardID, Build: o.Build, Sha256: o.SHA256, Size: o.Size, Location: o.Location})
			return err
		},
		Nudge: func(ctx context.Context) error {
			return pub.Publish(ctx, "amq.topic", NudgeRoutingKey(deviceID), []byte("ota_check"))
		},
		Status: func(context.Context) (Status, error) {
			r, err := api.GetBoardFirmwareStatus(callCtx, &pb.GetBoardFirmwareStatusRequest{BoardId: boardID})
			if err != nil {
				return Status{}, err
			}
			s := Status{Reported: r.Reported, RunningBuild: r.RunningBuild, DevOTA: r.DevOta, Result: r.LastUpdateResult, Reason: r.LastUpdateReason}
			if r.ReportedAt != nil {
				s.ReportedAt = r.ReportedAt.AsTime()
			}
			return s, nil
		},
		Now:   time.Now,
		Sleep: time.Sleep,
	}
	return Run(ctx, steps, Options{DeviceID: deviceID, Build: build, PollInterval: 3 * time.Second, Timeout: timeout, Out: os.Stdout})
}

// buildAndSign runs the nested bazel build with the build number compiled in,
// then wraps the resulting app image in a dev-signed envelope.
func buildAndSign(ctx context.Context, ws, target, hwTarget, keyPath string, build int64) ([]byte, error) {
	sh := func(args ...string) error {
		c := exec.CommandContext(ctx, "bazel", args...)
		c.Dir = ws
		c.Stdout, c.Stderr = os.Stderr, os.Stderr
		return c.Run()
	}
	if err := sh("build", target, "--config=esp32", "--copt=-UFIRMWARE_BUILD_NUMBER", "--copt=-DFIRMWARE_BUILD_NUMBER="+strconv.FormatInt(build, 10)); err != nil {
		return nil, fmt.Errorf("bazel build: %w", err)
	}
	// bazel-bin is a workspace symlink; the genrule names the file {name minus _bin}.bin.
	bin := filepath.Join(ws, "bazel-bin", "leaflab/sensorboard/sensorboard.bin")
	dir, err := os.MkdirTemp("", "devota")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	out := filepath.Join(dir, "image.ota")
	if err := sh("run", "//tools/firmware:sign_image", "--", "sign", "--key", keyPath, "--target", hwTarget, "--channel", "dev", "--build", strconv.FormatInt(build, 10), bin, out); err != nil {
		return nil, fmt.Errorf("sign: %w", err)
	}
	return os.ReadFile(out)
}
