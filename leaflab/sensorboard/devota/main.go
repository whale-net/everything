package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcclient"
)

func getEnv(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

// environment holds the per-environment defaults for dev_ota. Flags and
// LEAFLAB_API_HOST / GRPC_AUTH_MODE override them.
type environment struct {
	apiHost  string
	authMode string
}

var environments = map[string]environment{
	// dev-api is reached over TLS (port 443), no port-forward. Calls carry the
	// API token from LEAFLAB_API_TOKEN, so the client sends it in oidc mode.
	"dev":   {apiHost: "dev-api.leaflab.whalenet.dev:443", authMode: "oidc"},
	"local": {apiHost: "localhost:50051", authMode: "none"},
}

// resolveEnvironment returns the defaults for name, or an error naming the
// valid environments.
func resolveEnvironment(name string) (environment, error) {
	env, ok := environments[name]
	if !ok {
		return environment{}, fmt.Errorf("unknown --env %q (want dev or local)", name)
	}
	return env, nil
}

func main() {
	var (
		deviceID = flag.String("board", "", "device_id of the board to update (required)")
		keyPath  = flag.String("key", getEnv("LEAFLAB_DEV_SIGNING_KEY", filepath.Join(os.Getenv("HOME"), ".config/leaflab/dev_signing_key.pem")), "dev signing private key (PEM)")
		envName  = flag.String("env", "dev", "environment whose API host and auth mode to use: dev or local")
		apiHost  = flag.String("api", "", "leaflab-api gRPC host:port (default: LEAFLAB_API_HOST, else the --env default)")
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
	env, err := resolveEnvironment(*envName)
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(2)
	}
	host := *apiHost
	if host == "" {
		host = getEnv("LEAFLAB_API_HOST", env.apiHost)
	}
	authMode := getEnv("GRPC_AUTH_MODE", env.authMode)
	if err := run(*deviceID, *keyPath, host, authMode, *target, *hwTarget, *build, *timeout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(deviceID, keyPath, apiHost, authMode, target, hwTarget string, build int64, timeout time.Duration) error {
	ctx := context.Background()
	token := os.Getenv("LEAFLAB_API_TOKEN")
	if authMode == "oidc" && token == "" {
		return fmt.Errorf("LEAFLAB_API_TOKEN is not set: mint an API token at the LeafLab UI's API tokens page and export it")
	}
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
	commit, err := gitCommit(ctx, ws)
	if err != nil {
		return err
	}

	client, err := grpcclient.NewClient(ctx, apiHost, grpcauth.NewUserTokenDialOption(grpcauth.AuthMode(authMode)))
	if err != nil {
		return fmt.Errorf("connect api: %w", err)
	}
	defer client.Close()
	api := pb.NewLeafLabAPIClient(client.GetConnection())
	callCtx := ctx
	if token != "" {
		callCtx = grpcauth.WithUserToken(ctx, token)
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

	steps := Steps{
		BuildAndSign: func(ctx context.Context, n int64) ([]byte, error) {
			return buildAndSign(ctx, ws, target, hwTarget, keyPath, n)
		},
		RequestUpload: func(_ context.Context, n, size int64) (string, error) {
			r, err := api.RequestDevUpload(callCtx, &pb.RequestDevUploadRequest{BoardId: boardID, Build: n, Size: size})
			if err != nil {
				return "", err
			}
			return r.UploadUrl, nil
		},
		PutImage: putImage,
		QueueOffer: func(_ context.Context, o Offer) error {
			_, err := api.QueueDevOffer(callCtx, &pb.QueueDevOfferRequest{BoardId: boardID, Build: o.Build, Sha256: o.SHA256, Size: o.Size, GitCommit: o.GitCommit})
			return err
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
	return Run(ctx, steps, Options{DeviceID: deviceID, Build: build, GitCommit: commit, PollInterval: 3 * time.Second, Timeout: timeout, Out: os.Stdout})
}

// gitCommit returns HEAD, suffixed -dirty when the tree has uncommitted changes.
func gitCommit(ctx context.Context, ws string) (string, error) {
	git := func(args ...string) (string, error) {
		c := exec.CommandContext(ctx, "git", args...)
		c.Dir = ws
		out, err := c.Output()
		return strings.TrimSpace(string(out)), err
	}
	head, err := git("rev-parse", "HEAD")
	if err != nil {
		return "", fmt.Errorf("git rev-parse HEAD: %w", err)
	}
	porcelain, err := git("status", "--porcelain")
	if err != nil {
		return "", fmt.Errorf("git status: %w", err)
	}
	if porcelain != "" {
		head += "-dirty"
	}
	return head, nil
}

// putImage uploads the image to a presigned URL. Errors omit the URL, which
// carries a signature.
func putImage(ctx context.Context, uploadURL string, image []byte) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, uploadURL, bytes.NewReader(image))
	if err != nil {
		return errors.New("build upload request")
	}
	req.Header.Set("Content-Type", uploadContentType)
	req.ContentLength = int64(len(image))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("put image: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("put image: HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return nil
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
