package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/whale-net/everything/libs/go/monty"
	"github.com/whale-net/everything/libs/go/whagent"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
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
	// DefaultRunPythonMaxStdoutBytes caps stdout/value returned across the
	// Temporal workflow boundary.
	DefaultRunPythonMaxStdoutBytes = 16 << 10

	runPythonServerURL = "builtin://monty"
)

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
	if a.Store == nil {
		return RunPythonResult{}, fmt.Errorf("worker: Activities.Store is nil")
	}
	if in.SessionID == uuid.Nil {
		return RunPythonResult{}, fmt.Errorf("run_python: session_id is required")
	}
	if a.Monty == nil {
		return RunPythonResult{
			IsError: true,
			Error:   "run_python is disabled: WHAGENT_MONTY_BIN not configured",
		}, nil
	}

	idempKey := in.IdempotencyKey
	if idempKey == "" {
		idempKey = whagent.DeriveIdempotencyKey(in.SessionID.String(), in.Turn, in.CallIndex)
	}

	ledger := a.Store.Idempotency()
	reservation, err := ledger.Reserve(ctx, idempKey, session.ToolCallReservation{
		IdempotencyKey: idempKey,
		SessionID:      in.SessionID,
		Turn:           in.Turn,
		CallIndex:      in.CallIndex,
		Tool:           tools.RunPythonName,
		ServerURL:      runPythonServerURL,
	})
	if err != nil {
		return RunPythonResult{}, fmt.Errorf("run_python: reserve idempotency key: %w", err)
	}
	if len(reservation.Outcome) > 0 {
		var cached RunPythonResult
		if err := json.Unmarshal(reservation.Outcome, &cached); err != nil {
			return RunPythonResult{}, fmt.Errorf("run_python: decode cached outcome: %w", err)
		}
		return cached, nil
	}

	// Stage referenced input artifacts from S3 into the read-only /in mount.
	inputs := make(map[string][]byte, len(in.InputArtifactIDs))
	seen := make(map[string]struct{}, len(in.InputArtifactIDs))
	artifacts := a.Store.Artifacts()
	for _, artifactID := range in.InputArtifactIDs {
		ref, data, err := artifacts.GetArtifact(ctx, in.SessionID, artifactID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				res := RunPythonResult{
					IsError: true,
					Error:   fmt.Sprintf("input artifact %s not found in session", artifactID),
				}
				return recordRunPythonOutcome(ctx, ledger, idempKey, res)
			}
			return RunPythonResult{}, fmt.Errorf("run_python: stage artifact %s: %w", artifactID, err)
		}
		vpath := inputVirtualPath(ref, seen)
		inputs[vpath] = data
	}

	res, err := executeInMonty(ctx, a.Monty, in.Code, inputs)
	if err != nil {
		return RunPythonResult{}, err
	}

	if !res.result.IsError && len(res.outputs) > 0 {
		outPaths := make([]string, 0, len(res.outputs))
		for p := range res.outputs {
			outPaths = append(outPaths, p)
		}
		sort.Strings(outPaths)

		refs := make([]RunPythonArtifactRef, 0, len(outPaths))
		for _, vpath := range outPaths {
			data := res.outputs[vpath]
			ref, err := artifacts.PutArtifact(ctx, session.PutArtifactInput{
				SessionID:   in.SessionID,
				VirtualPath: vpath,
				ContentType: detectArtifactContentType(vpath, data),
				Data:        data,
			})
			if err != nil {
				return RunPythonResult{}, fmt.Errorf("run_python: upload output artifact %s: %w", vpath, err)
			}
			refs = append(refs, RunPythonArtifactRef{
				ID:          ref.ID,
				VirtualPath: ref.VirtualPath,
				ContentType: ref.ContentType,
				SizeBytes:   ref.SizeBytes,
				SHA256:      ref.SHA256,
			})
		}
		res.result.Artifacts = refs
	}

	return recordRunPythonOutcome(ctx, ledger, idempKey, res.result)
}

type montyExecution struct {
	result  RunPythonResult
	outputs map[string][]byte
}

func executeInMonty(ctx context.Context, pool *monty.Pool, code string, inputs map[string][]byte) (montyExecution, error) {
	vfs := monty.NewVirtualFS(monty.VirtualFSOptions{Inputs: inputs})

	sess, err := pool.Checkout(ctx)
	if err != nil {
		return montyExecution{}, fmt.Errorf("run_python: checkout monty session: %w", err)
	}
	defer sess.Close()

	runRes, runErr := sess.Run(ctx, code, monty.RunOptions{Host: vfs.Host()})
	if ctx.Err() != nil {
		return montyExecution{}, ctx.Err()
	}

	var stdoutBuf strings.Builder
	if runRes != nil {
		for _, seg := range runRes.Prints {
			stdoutBuf.WriteString(seg.Text)
		}
	}
	stdout, stdoutTrunc := truncateToBytes(stdoutBuf.String(), DefaultRunPythonMaxStdoutBytes)

	if runErr != nil {
		errMsg, errTrunc := truncateToBytes(runErr.Error(), DefaultRunPythonMaxStdoutBytes)
		return montyExecution{
			result: RunPythonResult{
				Stdout:    stdout,
				Truncated: stdoutTrunc || errTrunc,
				IsError:   true,
				Error:     errMsg,
			},
		}, nil
	}

	var valStr string
	var valTrunc bool
	if runRes != nil && runRes.Value != nil {
		valStr, valTrunc = truncateToBytes(formatMontyValue(runRes.Value), DefaultRunPythonMaxStdoutBytes)
	}

	return montyExecution{
		result: RunPythonResult{
			Stdout:    stdout,
			Value:     valStr,
			Truncated: stdoutTrunc || valTrunc,
		},
		outputs: vfs.Outputs(),
	}, nil
}

func recordRunPythonOutcome(ctx context.Context, ledger session.IdempotencyLedger, key string, res RunPythonResult) (RunPythonResult, error) {
	raw, err := json.Marshal(res)
	if err != nil {
		return RunPythonResult{}, fmt.Errorf("run_python: marshal outcome: %w", err)
	}
	if err := ledger.RecordOutcome(ctx, key, raw); err != nil {
		return RunPythonResult{}, fmt.Errorf("run_python: record outcome: %w", err)
	}
	return res, nil
}

// inputVirtualPath maps an artifact's stored virtual_path onto the read-only
// /in mount, deduplicating collisions with the artifact UUID.
func inputVirtualPath(ref session.ArtifactRef, seen map[string]struct{}) string {
	rel := strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(ref.VirtualPath)), "/")
	rel = strings.TrimPrefix(rel, strings.TrimPrefix(monty.DefaultInputMount, "/")+"/")
	rel = strings.TrimPrefix(rel, strings.TrimPrefix(monty.DefaultOutputMount, "/")+"/")
	if rel == "" || rel == "." || rel == ".." || strings.HasPrefix(rel, "../") {
		rel = ref.ID.String()
	}

	candidate := path.Join(monty.DefaultInputMount, rel)
	if _, exists := seen[candidate]; exists {
		candidate = path.Join(monty.DefaultInputMount, ref.ID.String(), path.Base(rel))
	}
	seen[candidate] = struct{}{}
	return candidate
}

func formatMontyValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func truncateToBytes(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	return s[:maxBytes], true
}

func detectArtifactContentType(vpath string, data []byte) string {
	if ext := path.Ext(vpath); ext != "" {
		if ct := mime.TypeByExtension(ext); ct != "" {
			return ct
		}
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return "application/octet-stream"
}
