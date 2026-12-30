package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/libs/go/monty"
)

// ActivityRunPython is the activity name for sandboxed Python execution
// against session artifacts via libs/go/monty.
const ActivityRunPython = "RunPython"

const (
	// DefaultMontyMaxMemoryBytes caps sandbox heap memory when WHAGENT_MONTY_BIN
	// is set and WHAGENT_MONTY_MAX_MEMORY_BYTES is omitted (128 MiB).
	DefaultMontyMaxMemoryBytes uint64 = 128 << 20
	// DefaultMontyMaxFeedDuration caps one snippet execution when
	// WHAGENT_MONTY_MAX_FEED_DURATION is omitted.
	DefaultMontyMaxFeedDuration = 10 * time.Second
	// DefaultMontyMaxSuspensions caps host/VFS OS call suspensions per run when
	// WHAGENT_MONTY_MAX_SUSPENSIONS is omitted.
	DefaultMontyMaxSuspensions = 500
	// DefaultRunPythonMaxStdoutBytes caps stdout returned across the Temporal
	// workflow boundary.
	DefaultRunPythonMaxStdoutBytes = 16 << 10
)

// ErrRunPythonNotImplemented is returned by the RunPython scaffold stub until
// the Implementation phase fills in artifact staging, execution, and upload.
var ErrRunPythonNotImplemented = errors.New("run_python: not implemented")

// RunPythonInput carries reference-only inputs across the Temporal workflow
// boundary so raw artifact bytes never enter workflow history.
type RunPythonInput struct {
	SessionID        uuid.UUID
	Turn             int
	CallIndex        int
	Code             string
	InputArtifactIDs []uuid.UUID
	// IdempotencyKey is the deterministic LB4 key derived from
	// (session_id, turn, call_index) so activity retries are safe.
	IdempotencyKey string
}

// RunPythonArtifactRef is the small metadata reference returned for each file
// written under /out/... and persisted to session_artifacts.
type RunPythonArtifactRef struct {
	ID          uuid.UUID `json:"artifact_id"`
	VirtualPath string    `json:"virtual_path"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	SHA256      string    `json:"sha256"`
}

// RunPythonResult carries capped execution output and references to any newly
// created session artifacts.
type RunPythonResult struct {
	Stdout    string                 `json:"stdout,omitempty"`
	Value     string                 `json:"value,omitempty"`
	Truncated bool                   `json:"truncated,omitempty"`
	Artifacts []RunPythonArtifactRef `json:"artifacts,omitempty"`
	IsError   bool                   `json:"is_error,omitempty"`
	Error     string                 `json:"error,omitempty"`
}

// MontyConfigFromEnv builds a local subprocess monty.Config from worker env
// vars. When WHAGENT_MONTY_BIN is unset, it returns (nil, nil) so run_python
// stays disabled non-fatally.
func MontyConfigFromEnv() (*monty.Config, error) {
	bin := os.Getenv("WHAGENT_MONTY_BIN")
	if bin == "" {
		return nil, nil
	}

	maxMem := DefaultMontyMaxMemoryBytes
	if raw := os.Getenv("WHAGENT_MONTY_MAX_MEMORY_BYTES"); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || v == 0 {
			return nil, fmt.Errorf("WHAGENT_MONTY_MAX_MEMORY_BYTES must be a positive integer: got %q", raw)
		}
		maxMem = v
	}

	maxFeed := DefaultMontyMaxFeedDuration
	if raw := os.Getenv("WHAGENT_MONTY_MAX_FEED_DURATION"); raw != "" {
		d, err := time.ParseDuration(raw)
		if err != nil || d <= 0 {
			return nil, fmt.Errorf("WHAGENT_MONTY_MAX_FEED_DURATION must be a positive duration: got %q", raw)
		}
		maxFeed = d
	}

	maxSusp := DefaultMontyMaxSuspensions
	if raw := os.Getenv("WHAGENT_MONTY_MAX_SUSPENSIONS"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			return nil, fmt.Errorf("WHAGENT_MONTY_MAX_SUSPENSIONS must be a positive integer: got %q", raw)
		}
		maxSusp = v
	}

	return &monty.Config{
		Binary: bin,
		Limits: monty.Limits{
			MaxMemoryBytes:  maxMem,
			MaxFeedDuration: maxFeed,
			MaxSuspensions:  maxSusp,
		},
	}, nil
}

// initializeMontyPool constructs the optional in-worker Monty subprocess pool.
// Leaving WHAGENT_MONTY_BIN unset disables run_python non-fatally.
func initializeMontyPool(logger *slog.Logger) *monty.Pool {
	cfg, err := MontyConfigFromEnv()
	if err != nil {
		logger.Warn("invalid Monty configuration; run_python disabled", "error", err)
		return nil
	}
	if cfg == nil {
		logger.Info("WHAGENT_MONTY_BIN not set; run_python code execution disabled")
		return nil
	}

	pool, err := monty.NewPool(*cfg)
	if err != nil {
		logger.Warn("failed to initialize Monty pool; run_python disabled", "error", err)
		return nil
	}
	return pool
}

// RunPython executes Python code inside a pooled Monty subprocess against
// session artifacts staged from S3 under /in/..., uploading files written under
// /out/... back to S3 as new session_artifacts.
func (a *Activities) RunPython(ctx context.Context, in RunPythonInput) (RunPythonResult, error) {
	return RunPythonResult{}, ErrRunPythonNotImplemented
}
