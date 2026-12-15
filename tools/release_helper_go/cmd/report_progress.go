package cmd

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// ExecuteReportProgress reports one firmware target's state
// (awaiting_approval, building, pushed) through ReportTargetProgress.
// An empty releaseRunID is a no-op: manual dispatches have no run to report to.
func ExecuteReportProgress(ctx context.Context, releaseRunID string, githubRunID int64, owner, state string, client pb.ReleaseRegistryClient) error {
	if releaseRunID == "" {
		fmt.Println("no release run to report progress to (empty --release-run-id); skipping")
		return nil
	}
	if owner == "" {
		return fmt.Errorf("missing required flag: --owner")
	}
	switch state {
	case "awaiting_approval", "building", "pushed":
	default:
		return fmt.Errorf("--state must be one of awaiting_approval|building|pushed, got %q", state)
	}
	client, cleanup, err := releaseClientOrDefault(ctx, client)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer func() { _ = cleanup() }()
	}
	targetProgressReporter(ctx, releaseRunID, githubRunID, client, pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE, owner)(state)
	return nil
}

func newReportProgressCmd() *cobra.Command {
	var (
		releaseRunID string
		runID        int64
		owner        string
		state        string
	)
	cmd := &cobra.Command{
		Use:          "report-progress",
		Short:        "Report a firmware target's progress (awaiting_approval|building|pushed) to the release run",
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			return ExecuteReportProgress(ctx, releaseRunID, runID, owner, state, nil)
		},
	}
	cmd.Flags().StringVar(&releaseRunID, "release-run-id", "", "Release run id (empty: skip)")
	cmd.Flags().Int64Var(&runID, "run-id", 0, "GitHub Actions run id of the reporting run")
	cmd.Flags().StringVar(&owner, "owner", "", "Target owner full name as the release run knows it (<domain>-<app>)")
	cmd.Flags().StringVar(&state, "state", "", "awaiting_approval|building|pushed")
	return cmd
}
