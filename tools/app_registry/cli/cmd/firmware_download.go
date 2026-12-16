package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// fetchVerified streams url into a temp file beside out, checks its SHA-256
// against wantSHA, and renames it into place. A mismatch or failure leaves no
// file at out and no partial temp file.
func fetchVerified(ctx context.Context, hc *http.Client, url, wantSHA, out string) (err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("fetching firmware: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetching firmware: unexpected HTTP status %s", resp.Status)
	}
	tmp, err := os.CreateTemp(filepath.Dir(out), ".firmware-download-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()
	h := sha256.New()
	if _, err = io.Copy(io.MultiWriter(tmp, h), resp.Body); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("fetching firmware: %w", err)
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, wantSHA) {
		err = fmt.Errorf("sha256 mismatch: downloaded %s, recorded %s; file discarded", got, wantSHA)
		return err
	}
	if err = os.Chmod(tmp.Name(), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), out)
}

func newFirmwareDownloadCmd() *cobra.Command {
	var build int64
	var out string
	c := &cobra.Command{
		Use:   "download <app> --build <N> [-o file]",
		Short: "Download a recorded firmware build and verify its SHA-256",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if build <= 0 {
				return fmt.Errorf("--build must be a positive build number")
			}
			app := args[0]
			return withClient(cmd, func(rc *registryClient) error {
				fw, err := rc.Artifact.GetFirmwareArtifact(cmd.Context(), &pb.GetFirmwareArtifactRequest{
					Key: &pb.GetFirmwareArtifactRequest_Build{Build: &pb.FirmwareBuildKey{Owner: app, BuildNumber: build}},
				})
				if err != nil {
					return wrapNotRecorded(err, app, build)
				}
				dl, err := rc.Artifact.DownloadFirmware(cmd.Context(), &pb.DownloadFirmwareRequest{
					ArtifactId: fw.GetFirmware().GetArtifact().GetArtifactId(),
				})
				if err != nil {
					return wrapNotRecorded(err, app, build)
				}
				dest := out
				if dest == "" {
					dest = fmt.Sprintf("%s-%d.bin", filepath.Base(app), build)
				}
				if err := fetchVerified(cmd.Context(), http.DefaultClient, dl.GetUrl(), dl.GetSha256(), dest); err != nil {
					return err
				}
				fmt.Fprintf(os.Stderr, "wrote %s (sha256 %s verified)\n", dest, dl.GetSha256())
				return nil
			})
		},
	}
	c.Flags().Int64Var(&build, "build", 0, "Firmware build number")
	c.Flags().StringVarP(&out, "output", "o", "", "Output file (default <app>-<build>.bin)")
	_ = c.MarkFlagRequired("build")
	return c
}

func newFirmwareLatestCmd() *cobra.Command {
	var env string
	c := &cobra.Command{
		Use:   "latest <domain/name> [--env <dev|prod>]",
		Short: "Print the build promoted to an environment (default prod)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			domain, name, ok := strings.Cut(args[0], "/")
			if !ok || domain == "" || name == "" || strings.Contains(name, "/") {
				return fmt.Errorf("app must be <domain>/<name>, got %q", args[0])
			}
			return withClient(cmd, func(rc *registryClient) error {
				resp, err := rc.Artifact.ResolvePromotedFirmware(cmd.Context(), &pb.ResolvePromotedFirmwareRequest{
					Domain: domain, Name: name, Environment: env,
				})
				if err != nil {
					if status.Code(err) == codes.NotFound {
						return fmt.Errorf("no firmware promoted to %s for %s: %s", env, args[0], status.Convert(err).Message())
					}
					return err
				}
				fmt.Printf("build:   %d\nversion: %s\nsha256:  %s\n", resp.GetBuildNumber(), resp.GetVersion(), resp.GetSha256())
				return nil
			})
		},
	}
	c.Flags().StringVar(&env, "env", "prod", "Environment (dev|prod)")
	return c
}
