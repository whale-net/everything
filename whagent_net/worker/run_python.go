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
	"github.com/whale-net/everything/whagent_net/llm"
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
	// InputContextIDs names immutable context records mounted read-only
	// under /in/context/<id> when ContextRefsVersion >= 1.
	InputContextIDs []uuid.UUID
	// ContextRefsVersion gates resolving input_context_ids against
	// Activities.ContextStore (NFR1); zero and negative preserve the
	// pre-change behavior of ignoring context references.
	ContextRefsVersion int
	// IdempotencyKey is the deterministic LB4 key derived from
	// (session_id, turn, call_index) so activity retries are safe.
	IdempotencyKey string
	// CallID, when non-empty, commits paired tool_call:<CallIndex> and
	// tool_result:<CallIndex> transcript events (matching SearchTools and
	// DispatchTool) so the model receives the result and output artifact refs.
	CallID string
	// RawArguments is the verbatim JSON arguments string from llm.ToolCall,
	// used for the tool_call event payload and (when CallID is set and Code
	// is empty) error-tolerant argument decoding inside the activity.
	RawArguments string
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
	// Subcalls is the bounded audit summary of call_tool subcalls the run
	// executed, carried into the committed tool_result payload.
	Subcalls []RunPythonSubcall `json:"subcalls,omitempty"`
	IsError  bool               `json:"is_error,omitempty"`
	Error    string             `json:"error,omitempty"`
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

	if _, err := montyMaxSubcallsFromEnv(); err != nil {
		return nil, err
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
	if in.CallID != "" {
		callPayload, err := marshalToolCallPayload(llm.ToolCall{
			ID:        in.CallID,
			Name:      tools.RunPythonName,
			Arguments: in.RawArguments,
		})
		if err != nil {
			return RunPythonResult{}, fmt.Errorf("run_python: marshal tool call payload: %w", err)
		}
		if _, err := a.Store.Transcript().AppendIfAbsent(ctx, in.SessionID, in.Turn, toolCallEventType(in.CallIndex), callPayload); err != nil {
			return RunPythonResult{}, fmt.Errorf("run_python: commit tool call event: %w", err)
		}
	}

	commitResult := func(res RunPythonResult) (RunPythonResult, error) {
		if in.CallID == "" {
			return res, nil
		}
		if err := a.commitRunPythonToolResult(ctx, in, res); err != nil {
			return RunPythonResult{}, err
		}
		return res, nil
	}

	if a.Monty == nil {
		return commitResult(RunPythonResult{
			IsError: true,
			Error:   "run_python is disabled: WHAGENT_MONTY_BIN not configured",
		})
	}

	code := in.Code
	inputArtifactIDs := in.InputArtifactIDs
	inputContextIDs := in.InputContextIDs
	if in.CallID != "" && code == "" && in.RawArguments != "" {
		decoded, err := decodeRunPythonCallArgs(in.RawArguments)
		if err != nil {
			return commitResult(RunPythonResult{
				IsError: true,
				Error:   fmt.Sprintf("run_python: %s", err),
			})
		}
		code = decoded.Code
		inputArtifactIDs = decoded.ArtifactIDs
		inputContextIDs = decoded.ContextIDs
	} else if in.CallID != "" && code == "" {
		return commitResult(RunPythonResult{
			IsError: true,
			Error:   `run_python: missing required argument "code"`,
		})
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
		return commitResult(cached)
	}

	// Stage referenced input artifacts from S3 into the read-only /in mount.
	inputs := make(map[string][]byte, len(inputArtifactIDs))
	seen := make(map[string]struct{}, len(inputArtifactIDs))
	artifacts := a.Store.Artifacts()
	for _, artifactID := range inputArtifactIDs {
		ref, data, err := artifacts.GetArtifact(ctx, in.SessionID, artifactID)
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				res := RunPythonResult{
					IsError: true,
					Error:   fmt.Sprintf("input artifact %s not found in session", artifactID),
				}
				recorded, recErr := recordRunPythonOutcome(ctx, ledger, idempKey, res)
				if recErr != nil {
					return RunPythonResult{}, recErr
				}
				return commitResult(recorded)
			}
			return RunPythonResult{}, fmt.Errorf("run_python: stage artifact %s: %w", artifactID, err)
		}
		vpath := inputVirtualPath(ref, seen)
		inputs[vpath] = data
	}

	// Mount referenced immutable context record payloads read-only. Pre-v1
	// workflows never set ContextRefsVersion, so replay ignores the field.
	if in.ContextRefsVersion >= 1 && len(inputContextIDs) > 0 {
		if a.ContextStore == nil {
			return commitResult(RunPythonResult{
				IsError: true,
				Error:   "run_python: context store is not configured",
			})
		}
		records, err := a.ContextStore.GetRecordsByIDs(ctx, in.SessionID, inputContextIDs)
		if err != nil {
			var notFound *session.ErrContextNotFound
			if errors.As(err, &notFound) {
				missing := make([]string, len(notFound.MissingIDs))
				for i, id := range notFound.MissingIDs {
					missing[i] = id.String()
				}
				res := RunPythonResult{
					IsError: true,
					Error:   fmt.Sprintf("input context record(s) %s not found in session", strings.Join(missing, ", ")),
				}
				recorded, recErr := recordRunPythonOutcome(ctx, ledger, idempKey, res)
				if recErr != nil {
					return RunPythonResult{}, recErr
				}
				return commitResult(recorded)
			}
			return RunPythonResult{}, fmt.Errorf("run_python: load input context records: %w", err)
		}
		for _, rec := range records {
			vpath := contextRecordVirtualPath(rec.ID)
			seen[vpath] = struct{}{}
			inputs[vpath] = rec.Payload
		}
	}

	maxSubcalls, err := montyMaxSubcallsFromEnv()
	if err != nil {
		return commitResult(RunPythonResult{
			IsError: true,
			Error:   fmt.Sprintf("run_python: %s", err),
		})
	}
	bridge, err := a.buildRunPythonToolBridge(ctx, in, maxSubcalls)
	if err != nil {
		return RunPythonResult{}, err
	}

	res, err := executeInMonty(ctx, a.Monty, code, inputs, bridge)
	if err != nil {
		return RunPythonResult{}, err
	}
	if bridge != nil {
		res.result.Subcalls = boundedSubcallAudit(bridge.Subcalls())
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

	recorded, err := recordRunPythonOutcome(ctx, ledger, idempKey, res.result)
	if err != nil {
		return RunPythonResult{}, err
	}
	return commitResult(recorded)
}

func (a *Activities) commitRunPythonToolResult(ctx context.Context, in RunPythonInput, res RunPythonResult) error {
	payload := toolResultEventPayload{
		ToolCallID: in.CallID,
		Name:       tools.RunPythonName,
		Content:    formatRunPythonToolResult(res),
		IsError:    res.IsError,
		Subcalls:   res.Subcalls,
	}
	var artifactIDs []uuid.UUID
	if len(res.Artifacts) > 0 {
		payload.Artifacts = make([]tools.ToolResultArtifactRef, len(res.Artifacts))
		artifactIDs = make([]uuid.UUID, len(res.Artifacts))
		for i, ref := range res.Artifacts {
			payload.Artifacts[i] = tools.ToolResultArtifactRef{
				ArtifactID:  ref.ID.String(),
				VirtualPath: ref.VirtualPath,
				SizeBytes:   ref.SizeBytes,
				ContentType: ref.ContentType,
			}
			artifactIDs[i] = ref.ID
		}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("run_python: marshal tool result payload: %w", err)
	}
	ev, err := a.Store.Transcript().AppendIfAbsent(ctx, in.SessionID, in.Turn, toolResultEventType(in.CallIndex), raw)
	if err != nil {
		return fmt.Errorf("run_python: commit tool result event: %w", err)
	}
	if len(artifactIDs) > 0 {
		if err := a.Store.Artifacts().LinkArtifactsToEvent(ctx, in.SessionID, ev.EventID, artifactIDs); err != nil {
			return fmt.Errorf("run_python: link artifacts to event: %w", err)
		}
	}
	return nil
}

// runPythonCallArgs is the decoded compact-reference argument shape for a
// run_python tool call.
type runPythonCallArgs struct {
	Code        string
	ArtifactIDs []uuid.UUID
	ContextIDs  []uuid.UUID
}

func decodeRunPythonCallArgs(raw string) (runPythonCallArgs, error) {
	args, err := tools.DecodeArguments(raw)
	if err != nil {
		return runPythonCallArgs{}, fmt.Errorf("malformed arguments: %v", err)
	}
	keys := make([]string, 0, len(args))
	for key := range args {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		switch key {
		case "code", "input_artifact_ids", "input_context_ids":
		default:
			return runPythonCallArgs{}, fmt.Errorf("unknown argument %q: inline payload arguments are not accepted", key)
		}
	}
	rawCode, ok := args["code"]
	if !ok {
		return runPythonCallArgs{}, fmt.Errorf("missing required argument %q", "code")
	}
	code, ok := rawCode.(string)
	if !ok || code == "" {
		return runPythonCallArgs{}, fmt.Errorf("argument %q must be a non-empty string", "code")
	}
	artifactIDs, err := decodeRunPythonUUIDList(args, "input_artifact_ids", "artifact")
	if err != nil {
		return runPythonCallArgs{}, err
	}
	contextIDs, err := decodeRunPythonUUIDList(args, "input_context_ids", "context")
	if err != nil {
		return runPythonCallArgs{}, err
	}
	return runPythonCallArgs{
		Code:        code,
		ArtifactIDs: artifactIDs,
		ContextIDs:  contextIDs,
	}, nil
}

func decodeRunPythonUUIDList(args map[string]any, field, label string) ([]uuid.UUID, error) {
	rawIDs, present := args[field]
	if !present || rawIDs == nil {
		return nil, nil
	}
	list, ok := rawIDs.([]any)
	if !ok {
		return nil, fmt.Errorf("argument %q must be an array of UUID strings", field)
	}
	ids := make([]uuid.UUID, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("argument %q entries must be UUID strings", field)
		}
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, fmt.Errorf("invalid %s UUID %q: %v", label, s, err)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// contextRecordVirtualPath is the read-only sandbox path an input context
// record is mounted at.
func contextRecordVirtualPath(id uuid.UUID) string {
	return path.Join(monty.DefaultInputMount, "context", id.String())
}

func formatRunPythonToolResult(res RunPythonResult) string {
	var sections []string
	if res.Stdout != "" {
		sections = append(sections, "stdout:\n"+res.Stdout)
	}
	if res.IsError {
		errText := res.Error
		if errText == "" {
			errText = "run_python execution failed"
		}
		sections = append(sections, "error:\n"+errText)
	} else if res.Value != "" {
		sections = append(sections, "value:\n"+res.Value)
	}
	if res.Truncated {
		sections = append(sections, "[output truncated]")
	}
	if len(res.Artifacts) > 0 {
		var b strings.Builder
		b.WriteString("[output artifacts]\n")
		for i, ref := range res.Artifacts {
			if i > 0 {
				b.WriteByte('\n')
			}
			fmt.Fprintf(&b, "- artifact_id: %s | virtual_path: %s | size_bytes: %d | content_type: %s",
				ref.ID.String(), ref.VirtualPath, ref.SizeBytes, ref.ContentType)
		}
		sections = append(sections, b.String())
	}
	if len(sections) == 0 {
		return "(no output)"
	}
	return strings.Join(sections, "\n\n")
}

type montyExecution struct {
	result  RunPythonResult
	outputs map[string][]byte
}

func executeInMonty(ctx context.Context, pool *monty.Pool, code string, inputs map[string][]byte, bridge *RunPythonToolBridge) (montyExecution, error) {
	var fallback monty.HostFunc
	if bridge != nil {
		fallback = bridge.Host()
	}
	vfs := monty.NewVirtualFS(monty.VirtualFSOptions{Inputs: inputs, Fallback: fallback})
	if bridge != nil {
		bridge.setVFS(vfs)
	}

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

// formatMontyValue renders a snippet's return value for the model: strings
// verbatim, everything else as JSON. Monty dicts become JSON objects and
// tuples/sets become arrays, so a snippet can return ordinary structured data
// instead of Go struct fields.
func formatMontyValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	b, err := json.Marshal(montyJSONValue(v))
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func montyJSONValue(v any) any {
	switch t := v.(type) {
	case *monty.Dict:
		if t == nil {
			return nil
		}
		out := make(map[string]any, len(t.Keys))
		for i, k := range t.Keys {
			out[fmt.Sprint(k)] = montyJSONValue(t.Values[i])
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = montyJSONValue(item)
		}
		return out
	case monty.Tuple:
		return montyJSONValue([]any(t))
	case monty.Set:
		return montyJSONValue([]any(t))
	case monty.FrozenSet:
		return montyJSONValue([]any(t))
	default:
		return v
	}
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
