package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/worker"

	"github.com/whale-net/everything/libs/go/db"
	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/libs/go/rmq"
	"github.com/whale-net/everything/libs/go/s3"
	temporallib "github.com/whale-net/everything/libs/go/temporal"
	"github.com/whale-net/everything/whagent_net/api/persona"
	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

func main() {
	if err := run(); err != nil {
		logging.Get("main").Error("fatal", "error", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	logging.Configure(logging.Config{
		ServiceName:   "whagent-net-worker",
		Domain:        "whagent-net",
		JSONFormat:    true,
		EnableOTLP:    true,
		EnableTracing: true,
	})
	defer logging.Shutdown(ctx) //nolint:errcheck
	logger := logging.Get("main")

	// Postgres, shared with api (ARCHITECTURE.md "Service boundary vs.
	// package boundary": worker imports whagent_net/session directly, no
	// RPC hop).
	databaseURL := getEnv("PG_DATABASE_URL", "")
	pool, err := db.NewPool(ctx, databaseURL)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()
	logger.Info("database connected")

	// S3 client for transcript archival (archive.go's RunArchiveBatch) and
	// session artifact storage (tool-result offloading and RunPython).
	// Construction is non-fatal: WHAGENT_S3_BUCKET unset (or a construction
	// failure) leaves s3Client nil, disabling archival and offloading.
	s3Client := initializeS3Client(ctx, logger)

	pub := initializePublisher(ctx, logger)
	var storeOpts []session.Option
	if s3Client != nil {
		storeOpts = append(storeOpts, session.WithS3(s3Client))
	}
	store := session.New(pool, pub, storeOpts...)
	contextCacheCfg, err := session.LoadContextCacheConfigFromEnv()
	if err != nil {
		return fmt.Errorf("context cache config: %w", err)
	}
	contextStore := session.NewCachingContextStore(store.Context(), session.NewContextCache(contextCacheCfg))
	speechCostInterval, err := SpeechCostInterval()
	if err != nil {
		return fmt.Errorf("speech cost check interval: %w", err)
	}

	// OpenRouter client (issue #2112) -- CallModel (activities.go) calls
	// this on every turn. Constructed unconditionally: OPENROUTER_API_KEY
	// is documented required in ENV.md, but startup itself does not
	// validate it -- an empty/invalid key surfaces as a CallModel activity
	// failure on the first turn, not a startup error, matching this
	// worker's other soft-fail-at-startup dependencies (initializePublisher
	// below).
	llmClient := llm.NewClient(os.Getenv("OPENROUTER_API_KEY"), getEnv("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1"))

	// Price table (LB6, ENV.md's WHAGENT_PRICE_TABLE_PATH) -- CommitTurn's
	// resolveCost (activities.go) falls back to this only when the
	// provider omits cost in its response (uncommon with
	// usage.include=true, but not guaranteed for every model/provider
	// combination on OpenRouter); left nil when unset rather than failing
	// startup, since a process that only ever sees provider-reported cost
	// never dereferences it.
	var prices *llm.PriceTable
	if priceTablePath := os.Getenv("WHAGENT_PRICE_TABLE_PATH"); priceTablePath != "" {
		prices, err = llm.LoadPriceTable(priceTablePath)
		if err != nil {
			return fmt.Errorf("load price table: %w", err)
		}
	} else {
		logger.Warn("WHAGENT_PRICE_TABLE_PATH not set; cost estimation will be unavailable if the provider ever omits usage cost")
	}

	// Persona issuer + tool dispatcher (issue #2118/#2121; ARCHITECTURE.md
	// "Identity and auth chaining" § "Issuance mechanism"): worker mints
	// its own persona credentials in-process, from the identical signing-
	// key configuration api reads (ENV.md "Persona claim issuance") --
	// there is no RPC hop to api for this. Fails startup loudly the same
	// way api's own persona.LoadKeySet call does, never falling back to
	// an unsigned mode -- see persona.LoadKeySet's doc comment.
	keySet, err := persona.LoadKeySet(persona.KeySetEnvConfig{
		Issuer:              getEnv("WHAGENT_ISSUER", "whagent-net"),
		ActiveKeyID:         os.Getenv("WHAGENT_SIGNING_KEY_ID"),
		ActivePrivateKeyPEM: os.Getenv("WHAGENT_SIGNING_KEY"),
	})
	if err != nil {
		return fmt.Errorf("persona: %w", err)
	}
	offloadBytes, err := parseToolResultOffloadBytes(os.Getenv("WHAGENT_TOOL_RESULT_OFFLOAD_BYTES"))
	if err != nil {
		return err
	}
	var artifacts session.ArtifactStore
	if s3Client != nil {
		artifacts = store.Artifacts()
	} else {
		logger.Info("WHAGENT_S3_BUCKET not set; tool result offloading disabled")
	}

	issuer := persona.NewIssuer(keySet.ActiveSigner())
	dispatcher := &tools.Dispatcher{
		Issuer:                 issuer,
		Ledger:                 store.Idempotency(),
		Artifacts:              artifacts,
		ToolResultOffloadBytes: offloadBytes,
	}

	// Optional in-worker Monty subprocess pool (run_python.go). Leaving
	// WHAGENT_MONTY_BIN unset disables run_python non-fatally.
	montyPool := initializeMontyPool(logger)
	if montyPool != nil {
		defer montyPool.Close()
	}

	// Temporal client + worker, via libs/go/temporal (NewWorker bootstrap).
	temporalCfg := temporallib.ConfigFromEnv()
	if temporalCfg.TaskQueue == "" {
		temporalCfg.TaskQueue = TaskQueue
	}
	logger.Info("connecting to temporal", "host_port", temporalCfg.HostPort, "namespace", temporalCfg.Namespace, "task_queue", temporalCfg.TaskQueue)
	temporalClient, err := temporallib.NewClient(temporalCfg, temporallib.NewLogger("whagent-net-worker"))
	if err != nil {
		return fmt.Errorf("connect to temporal: %w", err)
	}
	defer temporalClient.Close()

	w := temporallib.NewWorker(temporalClient, temporalCfg.TaskQueue, worker.Options{})
	w.RegisterWorkflow(SessionWorkflow)

	defaultIdle, err := parseDefaultIdleTimeout(os.Getenv("WHAGENT_DEFAULT_IDLE_TIMEOUT"))
	if err != nil {
		return err
	}

	acts := &Activities{Store: store, LLM: llmClient, Prices: prices, Dispatcher: dispatcher, S3: s3Client, Monty: montyPool, ContextStore: contextStore, DefaultIdleTimeout: defaultIdle}
	w.RegisterActivityWithOptions(acts.ResolveAgentDefinition, activity.RegisterOptions{Name: ActivityResolveAgentDefinition})
	w.RegisterActivityWithOptions(acts.BuildContext, activity.RegisterOptions{Name: ActivityBuildContext})
	w.RegisterActivityWithOptions(acts.CallModel, activity.RegisterOptions{Name: ActivityCallModel})
	w.RegisterActivityWithOptions(acts.CommitTurn, activity.RegisterOptions{Name: ActivityCommitTurn})
	w.RegisterActivityWithOptions(acts.UpdateSessionStatus, activity.RegisterOptions{Name: ActivityUpdateSessionStatus})
	w.RegisterActivityWithOptions(acts.ResolveIdleTimeout, activity.RegisterOptions{Name: ActivityResolveIdleTimeout})
	// SumCost/CommitTerminalEvent (issue #2119): registered now so the
	// worker binary exposes them from Scaffold phase onward, even though
	// processTurn does not call either yet -- Implementation phase wires
	// the ExecuteActivity calls into workflow.go under this task's
	// workflow.GetVersion gate (caps.go/activities.go doc comments).
	w.RegisterActivityWithOptions(acts.SumCost, activity.RegisterOptions{Name: ActivitySumCost})
	w.RegisterActivityWithOptions(acts.CommitTerminalEvent, activity.RegisterOptions{Name: ActivityCommitTerminalEvent})
	// ListToolDefinitions/DispatchTool (issue #2121): same "registered now,
	// wired into processTurn in Implementation phase" shape as SumCost/
	// CommitTerminalEvent above -- see activities.go's doc comments on
	// both.
	w.RegisterActivityWithOptions(acts.ListToolDefinitions, activity.RegisterOptions{Name: ActivityListToolDefinitions})
	w.RegisterActivityWithOptions(acts.DispatchTool, activity.RegisterOptions{Name: ActivityDispatchTool})
	// UnlockedTools (issue #2668): FR6's read side -- nothing in
	// processTurn calls it yet (#2669 does), registered now the same as
	// the activities above so the worker binary exposes it from this
	// task onward.
	w.RegisterActivityWithOptions(acts.UnlockedTools, activity.RegisterOptions{Name: ActivityUnlockedTools})
	// SearchTools (issue #2671): search-mode tool loading's in-process
	// answer to a model-issued search_tools call -- processTurn
	// (workflow.go) executes this instead of DispatchTool for that one
	// call name in a search-mode turn.
	w.RegisterActivityWithOptions(acts.SearchTools, activity.RegisterOptions{Name: ActivitySearchTools})
	// CommitToolLoopIteration (issue #2616): processTurn's inner tool-call
	// loop calls this once per non-final iteration (workflow.go); must be
	// registered alongside CommitTurn or the workflow's ExecuteActivity
	// call fails non-retryable with "unable to find activityType".
	w.RegisterActivityWithOptions(acts.CommitToolLoopIteration, activity.RegisterOptions{Name: ActivityCommitToolLoopIteration})
	// RunPython (run_python.go): registered from Scaffold phase onward so the
	// worker binary exposes the activity type before workflow wiring lands.
	w.RegisterActivityWithOptions(acts.RunPython, activity.RegisterOptions{Name: ActivityRunPython})

	// Transcript archival (archive.go): only registered/scheduled when a
	// cold tier is actually configured. See archive.go's package doc
	// comment for why this runs as a Temporal schedule inside this
	// worker rather than as its own binary.
	if s3Client != nil {
		archiveCfg, err := ArchiveConfigFromEnv()
		if err != nil {
			return fmt.Errorf("archive config: %w", err)
		}
		archiveInterval, err := ArchiveInterval()
		if err != nil {
			return fmt.Errorf("archive interval: %w", err)
		}

		w.RegisterWorkflow(ArchiveWorkflow)
		w.RegisterActivityWithOptions(acts.RunArchiveBatch, activity.RegisterOptions{Name: ActivityRunArchiveBatch})

		// Non-fatal at startup, same as scheduleManager.Reconcile in
		// audience_score_system/worker/main.go: a reconcile hiccup (e.g.
		// Temporal transiently unreachable) should not prevent this
		// worker from starting and serving SessionWorkflow.
		if err := ensureArchiveSchedule(ctx, temporalClient.ScheduleClient(), archiveCfg, archiveInterval); err != nil {
			logger.Warn("failed to ensure archive schedule at startup", "error", err)
		} else {
			logger.Info("archive schedule ensured", "interval", archiveInterval)
		}
	} else {
		logger.Info("WHAGENT_S3_BUCKET not set; transcript archival schedule disabled")
	}

	// Speech cost follow-up (speech_cost.go) does not depend on S3, so it is
	// always registered and scheduled.
	w.RegisterWorkflow(SpeechCostWorkflow)
	w.RegisterActivityWithOptions(acts.RunSpeechCostFill, activity.RegisterOptions{Name: ActivityRunSpeechCostFill})
	w.RegisterActivityWithOptions(acts.RunSpeechCostCheck, activity.RegisterOptions{Name: ActivityRunSpeechCostCheck})
	if err := ensureSpeechCostSchedule(ctx, temporalClient.ScheduleClient(), speechCostInterval); err != nil {
		logger.Warn("failed to ensure speech cost schedule at startup", "error", err)
	} else {
		logger.Info("speech cost schedule ensured", "interval", speechCostInterval)
	}

	// Pre-deploy idle sweep (idle_sweep.go): signals every awaiting_input
	// session so runs started before the idle expiry change arm a clock.
	// Runs on every startup; repeats are no-ops for already-armed clocks.
	// Signals buffer in Temporal history, so running before the worker
	// polls is safe.
	go func() {
		if _, err := RunIdleSweep(ctx, store.Sessions(), acts, temporalClient, idleSweepPageSize); err != nil && ctx.Err() == nil {
			logger.Error("idle sweep aborted", "error", err)
		}
	}()

	done := make(chan error, 1)
	go func() {
		done <- w.Run(worker.InterruptCh())
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	select {
	case <-sigCh:
		logger.Info("shutting down gracefully")
		cancel()
	case err := <-done:
		cancel()
		return err
	}
	return <-done
}

// initializePublisher constructs the events.PublisherInterface
// session.New's Transcript().Append publishes committed events onto (NFR2,
// see whagent_net/session/transcript.go). Construction is non-fatal, same
// as tools/app_registry/worker's initializePublisher: with RABBITMQ_URL
// unset or the broker unreachable at startup, this returns nil and Append
// silently skips the publish step.
func initializePublisher(ctx context.Context, logger *slog.Logger) events.PublisherInterface {
	brokerURL := getEnv("RABBITMQ_URL", "")
	if brokerURL == "" {
		logger.Info("RABBITMQ_URL not set; transcript events will not be published")
		return nil
	}

	conn, err := rmq.NewConnectionFromURL(brokerURL)
	if err != nil {
		logger.Warn("failed to connect to RabbitMQ for event publishing; transcript events will not be published", "error", err)
		return nil
	}

	pub, err := events.NewPublisher(conn)
	if err != nil {
		logger.Warn("failed to create event publisher; transcript events will not be published", "error", err)
		return nil
	}
	return pub
}

// initializeS3Client builds the cold-tier S3 client archive.go's
// RunArchiveBatch writes through. Construction is non-fatal, mirroring
// whagent_net/api/main.go's identical initializeS3Client (api uses its
// client to hydrate archived transcripts on read; this worker uses one to
// write them): WHAGENT_S3_BUCKET unset returns nil (transcript archival
// stays disabled -- run's caller never registers ArchiveWorkflow/the
// archive schedule in that case), and a construction failure (bad
// credentials/endpoint) logs a warning and also returns nil rather than
// failing this worker's startup -- SessionWorkflow has nothing to do with
// archival and must keep running regardless.
func initializeS3Client(ctx context.Context, logger *slog.Logger) *s3.Client {
	bucket := getEnv("WHAGENT_S3_BUCKET", "")
	if bucket == "" {
		return nil
	}

	c, err := s3.NewClient(ctx, s3.Config{
		Bucket:    bucket,
		Region:    getEnv("S3_REGION", "us-east-1"),
		Endpoint:  getEnv("S3_ENDPOINT", ""),
		AccessKey: getEnv("S3_ACCESS_KEY", ""),
		SecretKey: getEnv("S3_SECRET_KEY", ""),
	})
	if err != nil {
		logger.Warn("failed to initialize S3 client; transcript archival will be unavailable", "error", err)
		return nil
	}
	return c
}

// ensureArchiveSchedule idempotently creates-or-updates the archive
// schedule (ArchiveScheduleID, archive.go): a ScheduleWorkflowAction
// targeting ArchiveWorkflow on TaskQueue, an interval ScheduleSpec of
// interval, and SCHEDULE_OVERLAP_POLICY_SKIP so a slow archive run never
// stacks concurrent runs. Mirrors
// audience_score_system/worker/sync.ScheduleManager.EnsureSchedule's
// shape, just as one global schedule rather than one per entity -- a
// single RunArchiveBatch pass already scans across every eligible
// session, so there is nothing to key a per-entity schedule on here.
// temporallib.UpsertSchedule (issue #1742) reconciles an already-exists
// response from Temporal into an update of the existing schedule's
// Spec/Action/Overlap, so a later change to WHAGENT_ARCHIVE_INTERVAL
// takes effect on the next worker restart instead of being pinned to
// whatever value first created the schedule.
func ensureArchiveSchedule(ctx context.Context, schedules client.ScheduleClient, cfg ArchiveConfig, interval time.Duration) error {
	return temporallib.UpsertSchedule(ctx, schedules, client.ScheduleOptions{
		ID: ArchiveScheduleID,
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{{Every: interval}},
		},
		Action: &client.ScheduleWorkflowAction{
			Workflow:  ArchiveWorkflow,
			Args:      []interface{}{cfg},
			TaskQueue: TaskQueue,
		},
		Overlap: enumspb.SCHEDULE_OVERLAP_POLICY_SKIP,
	})
}

// ensureSpeechCostSchedule idempotently creates-or-updates the speech cost
// schedule (SpeechCostScheduleID, speech_cost.go), following the archive
// schedule's shape.
func ensureSpeechCostSchedule(ctx context.Context, schedules client.ScheduleClient, interval time.Duration) error {
	return temporallib.UpsertSchedule(ctx, schedules, client.ScheduleOptions{
		ID: SpeechCostScheduleID,
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{{Every: interval}},
		},
		Action: &client.ScheduleWorkflowAction{
			Workflow:  SpeechCostWorkflow,
			TaskQueue: TaskQueue,
		},
		Overlap: enumspb.SCHEDULE_OVERLAP_POLICY_SKIP,
	})
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

// parseToolResultOffloadBytes reads WHAGENT_TOOL_RESULT_OFFLOAD_BYTES; unset
// means tools.DefaultToolResultOffloadBytes, 0 disables threshold offloading,
// and negative/invalid values fail startup.
func parseToolResultOffloadBytes(raw string) (int, error) {
	if raw == "" {
		return tools.DefaultToolResultOffloadBytes, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("parse WHAGENT_TOOL_RESULT_OFFLOAD_BYTES: must be a non-negative integer, got %q", raw)
	}
	return n, nil
}

// parseDefaultIdleTimeout reads WHAGENT_DEFAULT_IDLE_TIMEOUT; unset means
// session.DefaultIdleTimeout. An invalid value is a startup failure.
func parseDefaultIdleTimeout(raw string) (time.Duration, error) {
	if raw == "" {
		return session.DefaultIdleTimeout, nil
	}
	d, err := session.ParseIdleTimeout("WHAGENT_DEFAULT_IDLE_TIMEOUT", raw)
	if err != nil {
		return 0, fmt.Errorf("parse WHAGENT_DEFAULT_IDLE_TIMEOUT: %w", err)
	}
	return d, nil
}
