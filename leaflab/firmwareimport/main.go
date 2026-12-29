// Command firmwareimport asks one LeafLab environment to import an App
// Registry firmware build. The release workflow runs it after `firmware record`.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	pb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/libs/go/grpcclient"
)

// Environment variables naming the LeafLab endpoint and the release CI client.
const (
	envAPIAddress   = "LEAFLAB_API_ADDRESS"
	envTokenURL     = "GRPC_AUTH_TOKEN_URL"
	envClientID     = "GRPC_AUTH_CLIENT_ID"
	envClientSecret = "GRPC_AUTH_CLIENT_SECRET"
)

// importTimeout covers the server downloading the image and copying it.
const importTimeout = 5 * time.Minute

func run(ctx context.Context, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("firmwareimport", flag.ContinueOnError)
	build := fs.Int64("build-number", 0, "App Registry build number to import")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *build <= 0 {
		return errors.New("--build-number must be positive")
	}
	var missing []string
	for _, name := range []string{envAPIAddress, envTokenURL, envClientID, envClientSecret} {
		if os.Getenv(name) == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing environment variables: %s", strings.Join(missing, ", "))
	}

	authOpt, err := grpcauth.NewServiceAccountDialOption(grpcauth.ClientConfig{
		Mode:         grpcauth.AuthModeOIDC,
		TokenURL:     os.Getenv(envTokenURL),
		ClientID:     os.Getenv(envClientID),
		ClientSecret: os.Getenv(envClientSecret),
		// The call crosses the public internet: never send the token in plaintext.
		RequireTransportSecurity: true,
	})
	if err != nil {
		return fmt.Errorf("set up authentication: %w", err)
	}

	ctx, cancel := context.WithTimeout(ctx, importTimeout)
	defer cancel()
	address := os.Getenv(envAPIAddress)
	conn, err := grpcclient.NewClient(ctx, address, authOpt)
	if err != nil {
		return fmt.Errorf("connect to leaflab-api at %s: %w", address, err)
	}
	defer conn.Close() //nolint:errcheck

	resp, err := pb.NewLeafLabAPIClient(conn.GetConnection()).ImportFirmwareRelease(ctx,
		&pb.ImportFirmwareReleaseRequest{BuildNumber: *build})
	if err != nil {
		return fmt.Errorf("import build %d: %w", *build, err)
	}
	release := resp.GetRelease()
	if release.GetBuildNumber() != *build {
		return fmt.Errorf("import build %d: leaflab-api answered with build %d", *build, release.GetBuildNumber())
	}
	outcome := "imported"
	if resp.GetAlreadyImported() {
		outcome = "already imported"
	}
	if release.GetWithdrawnAt() != nil {
		outcome += " (withdrawn in LeafLab)"
	}
	fmt.Fprintf(out, "build %d %s as release %d\n", *build, outcome, release.GetReleaseId())
	return nil
}

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "firmwareimport:", err)
		os.Exit(1)
	}
}
