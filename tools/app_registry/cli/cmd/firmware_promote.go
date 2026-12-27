package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// prodEnvKey is the environment whose promotion history defines the ratchet.
const prodEnvKey = "prod"

func notRecordedErr(app string, build int64) error {
	return fmt.Errorf("firmware build %d of %s is not recorded; run `app-registry firmware list %s` to see recorded builds", build, app, app)
}

// wrapNotRecorded turns a NotFound from a promote/rollback call into the
// "not recorded" guidance; other errors pass through so their message prints.
func wrapNotRecorded(err error, app string, build int64) error {
	if status.Code(err) == codes.NotFound {
		return fmt.Errorf("%w (%s)", notRecordedErr(app, build), status.Convert(err).Message())
	}
	return err
}

// wrapRollbackErr adds not-recorded and ratchet-acknowledge guidance to a Rollback error.
func wrapRollbackErr(err error, app string, ack bool) error {
	switch status.Code(err) {
	case codes.NotFound:
		return fmt.Errorf("%w (%s)", notRecordedErr(app, 0), status.Convert(err).Message())
	case codes.FailedPrecondition:
		if !ack {
			return fmt.Errorf("%s\nre-run with --acknowledge-anti-rollback to roll back below the ratchet", status.Convert(err).Message())
		}
	}
	return err
}

// firmwareFullName maps the "<domain>/<app>" firmware owner to the
// "<domain>-<app>" owner full name the promotion RPCs take.
func firmwareFullName(owner string) string {
	return strings.Replace(owner, "/", "-", 1)
}

func newFirmwarePromoteCmd() *cobra.Command {
	var env, reason string
	var build int64
	var dryRun bool
	c := &cobra.Command{
		Use:   "promote <app> --env <env> --build <N>",
		Short: "Promote a recorded firmware build to an environment",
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
				resp, err := rc.Promotion.Promote(cmd.Context(), &pb.PromoteRequest{
					EnvironmentKey: env,
					ArtifactId:     fw.GetFirmware().GetArtifact().GetArtifactId(),
					Reason:         reason,
					DryRun:         dryRun,
					IdempotencyKey: promoteIdempotencyKey(idempotencyKeyFlag),
				})
				if err != nil {
					return wrapNotRecorded(err, app, build)
				}
				if resp.GetDryRun() {
					fmt.Fprintln(os.Stderr, "dry run: no write performed")
				}
				if w := resp.GetBelowRatchetWarning(); w != "" {
					fmt.Fprintf(os.Stderr, "WARNING: %s\n", w)
				}
				return printResponse(resp)
			})
		},
	}
	f := c.Flags()
	f.StringVar(&env, "env", "", "Target environment key (dev|prod)")
	f.Int64Var(&build, "build", 0, "Firmware build number")
	f.StringVar(&reason, "reason", "", "Required above dev rank; recorded in the audit log")
	f.BoolVar(&dryRun, "dry-run", false, "Compute the resulting state without writing")
	f.StringVar(&idempotencyKeyFlag, "idempotency-key", "", "Client-generated; a UUID is generated if omitted")
	_ = c.MarkFlagRequired("env")
	_ = c.MarkFlagRequired("build")
	return c
}

func newFirmwareRollbackCmd() *cobra.Command {
	var env, reason string
	var ack, dryRun bool
	c := &cobra.Command{
		Use:   "rollback <app> --env <env> [--acknowledge-anti-rollback]",
		Short: "Re-promote the previously current firmware build in an environment",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			app := args[0]
			return withClient(cmd, func(rc *registryClient) error {
				resp, err := rc.Promotion.Rollback(cmd.Context(), &pb.RollbackRequest{
					EnvironmentKey:          env,
					OwnerFullName:           firmwareFullName(app),
					Kind:                    pb.ArtifactKind_ARTIFACT_KIND_FIRMWARE,
					Reason:                  reason,
					DryRun:                  dryRun,
					IdempotencyKey:          promoteIdempotencyKey(idempotencyKeyFlag),
					AcknowledgeAntiRollback: ack,
				})
				if err != nil {
					return wrapRollbackErr(err, app, ack)
				}
				if resp.GetDryRun() {
					fmt.Fprintln(os.Stderr, "dry run: no write performed")
				}
				return printResponse(resp)
			})
		},
	}
	f := c.Flags()
	f.StringVar(&env, "env", "", "Target environment key (dev|prod)")
	f.StringVar(&reason, "reason", "", "Required above dev rank; recorded in the audit log")
	f.BoolVar(&ack, "acknowledge-anti-rollback", false, "Allow rolling prod back below the anti-rollback ratchet")
	f.BoolVar(&dryRun, "dry-run", false, "Compute the resulting state without writing")
	f.StringVar(&idempotencyKeyFlag, "idempotency-key", "", "Client-generated; a UUID is generated if omitted")
	_ = c.MarkFlagRequired("env")
	return c
}

func newFirmwareListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list <app>",
		Short: "List recorded firmware builds with the environments they were promoted to",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withClient(cmd, func(rc *registryClient) error {
				rows, ratchet, err := fetchFirmwareRows(cmd.Context(), rc, args[0])
				if err != nil {
					return err
				}
				return renderFirmwareRows(os.Stdout, rows, ratchet)
			})
		},
	}
}

func fetchFirmwareRows(ctx context.Context, rc *registryClient, app string) ([]firmwareRow, int64, error) {
	var builds []*pb.FirmwareArtifact
	token := ""
	for {
		resp, err := rc.Artifact.ListFirmwareArtifacts(ctx, &pb.ListFirmwareArtifactsRequest{Owner: app, PageToken: token})
		if err != nil {
			return nil, 0, fmt.Errorf("listing firmware builds: %w", err)
		}
		builds = append(builds, resp.GetFirmware()...)
		if token = resp.GetNextPageToken(); token == "" {
			break
		}
	}
	var promos []*pb.Promotion
	var pageTok *pb.PageRequest
	for {
		resp, err := rc.Promotion.ListPromotions(ctx, &pb.ListPromotionsRequest{OwnerFullName: firmwareFullName(app), IncludeHistory: true, Page: pageTok})
		if err != nil {
			return nil, 0, fmt.Errorf("listing promotions: %w", err)
		}
		promos = append(promos, resp.GetPromotions()...)
		next := resp.GetPage().GetNextPageToken()
		if next == "" {
			break
		}
		pageTok = &pb.PageRequest{PageToken: next}
	}
	rows, ratchet := buildFirmwareRows(builds, promos)
	return rows, ratchet, nil
}

// firmwareRow is one recorded build with its promotion footprint.
type firmwareRow struct {
	Build        int64
	Version      string
	Envs         []string // every environment ever promoted to, sorted
	BelowRatchet bool     // below the prod ratchet
	AckedBy      []string // actors who acknowledged a below-ratchet rollback onto this build
}

// buildFirmwareRows joins builds with promotion history. The ratchet is the
// highest build ever promoted to prod (0 when none).
func buildFirmwareRows(builds []*pb.FirmwareArtifact, promos []*pb.Promotion) ([]firmwareRow, int64) {
	byArtifact := map[string]*firmwareRow{}
	rows := make([]*firmwareRow, 0, len(builds))
	for _, b := range builds {
		r := &firmwareRow{Build: b.GetBuildNumber(), Version: b.GetArtifact().GetVersion()}
		byArtifact[b.GetArtifact().GetArtifactId()] = r
		rows = append(rows, r)
	}
	var ratchet int64
	envSets := map[*firmwareRow]map[string]bool{}
	for _, p := range promos {
		r := byArtifact[p.GetArtifactId()]
		if r == nil {
			continue
		}
		if envSets[r] == nil {
			envSets[r] = map[string]bool{}
		}
		envSets[r][p.GetEnvironmentKey()] = true
		if p.GetEnvironmentKey() == prodEnvKey && r.Build > ratchet {
			ratchet = r.Build
		}
		if p.GetAntiRollbackAcknowledged() {
			r.AckedBy = append(r.AckedBy, p.GetAntiRollbackAcknowledgedBy())
		}
	}
	out := make([]firmwareRow, 0, len(rows))
	for _, r := range rows {
		for e := range envSets[r] {
			r.Envs = append(r.Envs, e)
		}
		sort.Strings(r.Envs)
		r.BelowRatchet = ratchet > 0 && r.Build < ratchet
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Build < out[j].Build })
	return out, ratchet
}

func renderFirmwareRows(w io.Writer, rows []firmwareRow, ratchet int64) error {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "BUILD\tVERSION\tPROMOTED TO\tNOTES")
	for _, r := range rows {
		envs := strings.Join(r.Envs, ",")
		var notes []string
		if len(r.Envs) == 0 {
			envs = "-"
			notes = append(notes, "built, not promoted")
		}
		if r.BelowRatchet {
			notes = append(notes, fmt.Sprintf("below prod ratchet (build %d)", ratchet))
		}
		if len(r.AckedBy) > 0 {
			notes = append(notes, "anti-rollback acknowledged by "+strings.Join(r.AckedBy, ","))
		}
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", r.Build, r.Version, envs, strings.Join(notes, "; "))
	}
	return tw.Flush()
}
