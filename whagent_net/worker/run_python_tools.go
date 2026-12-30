package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/whale-net/everything/libs/go/monty"
	"github.com/whale-net/everything/whagent_net/llm"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/worker/tools"
)

const (
	// MontyListToolsFunc is the sandbox-visible host function that lists
	// the agent's allowlisted MCP tools.
	MontyListToolsFunc = "list_tools"
	// MontyDescribeToolFunc is the sandbox-visible host function that
	// returns one allowlisted MCP tool's description and parameter schema.
	MontyDescribeToolFunc = "describe_tool"
	// MontyCallToolFunc is the sandbox-visible host function that invokes
	// one allowlisted MCP tool through the worker's Dispatcher.
	MontyCallToolFunc = "call_tool"

	// DefaultMontyMaxSubcalls caps call_tool invocations per run when
	// WHAGENT_MONTY_MAX_SUBCALLS is omitted.
	DefaultMontyMaxSubcalls = 50

	// MaxRunPythonSubcallAuditRecords caps how many subcall audit records
	// are attached to run_python's committed tool_result payload so
	// Temporal workflow history stays bounded.
	MaxRunPythonSubcallAuditRecords = 100
)

// RunPythonSubcall is the bounded audit record one call_tool invocation
// contributes to the run's tool result metadata (FR6).
type RunPythonSubcall struct {
	Seq        int    `json:"seq"`
	ToolName   string `json:"tool_name"`
	IsError    bool   `json:"is_error"`
	DurationMS int64  `json:"duration_ms"`
	ArtifactID string `json:"artifact_id,omitempty"`
}

// RunPythonToolBridgeOptions configures the HostFunc adapter that exposes
// the agent's allowlisted MCP tools inside the Monty sandbox.
type RunPythonToolBridgeOptions struct {
	// Dispatcher routes call_tool invocations to the target MCP server,
	// reusing the session's scoped delegated-grant credential.
	Dispatcher *tools.Dispatcher
	// Session is the whagent-net session this run belongs to.
	Session *session.Session
	// AgentID is the current turn's agent definition ID.
	AgentID string
	// ToolSet is the agent definition's resolved tool_set.
	ToolSet []session.ToolServerRef
	// Mode and Unlocked are the search-mode gate inputs, matching the
	// turn's ListToolDefinitions/DispatchTool inputs.
	Mode     session.ToolLoadingMode
	Unlocked []string
	// Turn and CallIndex are the outer run_python call coordinates.
	Turn      int
	CallIndex int
	// MaxSubcalls caps call_tool invocations for this run. <= 0 uses
	// WHAGENT_MONTY_MAX_SUBCALLS or DefaultMontyMaxSubcalls.
	MaxSubcalls int
	// OffloadMode and OffloadBytes mirror the agent definition's tool
	// result offload configuration for oversized subcall results.
	OffloadMode  session.ToolResultOffloadMode
	OffloadBytes int
	// Artifacts persists oversized subcall results before they are mounted
	// read-only under /in/subcalls/<subcall_seq>.<ext>.
	Artifacts session.ArtifactStore
	// OnSubcall, when set, receives each executed subcall's audit record.
	OnSubcall func(RunPythonSubcall)
}

// RunPythonToolBridge exposes list_tools(), describe_tool(name), and
// call_tool(name, args) as Monty host functions. It is wired into
// VirtualFSOptions.Fallback so non-OS suspensions from the sandbox reach
// it while filesystem calls stay with VirtualFS.
type RunPythonToolBridge struct {
	opts RunPythonToolBridgeOptions
	vfs  *monty.VirtualFS

	mu       sync.Mutex
	seq      int
	subcalls int
	records  []RunPythonSubcall

	defsLoaded bool
	defs       []llm.ToolDefinition
}

// NewRunPythonToolBridge constructs a bridge with normalized subcall cap.
func NewRunPythonToolBridge(opts RunPythonToolBridgeOptions) *RunPythonToolBridge {
	if opts.MaxSubcalls <= 0 {
		opts.MaxSubcalls = DefaultMontyMaxSubcalls
	}
	return &RunPythonToolBridge{opts: opts}
}

// Host returns the HostFunc suitable for monty.VirtualFSOptions.Fallback.
func (b *RunPythonToolBridge) Host() monty.HostFunc {
	return b.HandleCall
}

// setVFS records the active VirtualFS so oversized subcall results can be
// mounted read-only under /in/subcalls/.
func (b *RunPythonToolBridge) setVFS(vfs *monty.VirtualFS) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.vfs = vfs
}

// HandleCall routes the sandbox's host-function suspension to the matching
// bridge operation. OS calls that VirtualFS rejected never reach this
// method; any other unresolved name falls through to Monty's default.
func (b *RunPythonToolBridge) HandleCall(ctx context.Context, call *monty.Call) (any, error) {
	switch call.Name {
	case MontyListToolsFunc:
		return b.listTools(ctx, call)
	case MontyDescribeToolFunc:
		return b.describeTool(ctx, call)
	case MontyCallToolFunc:
		return b.callTool(ctx, call)
	default:
		return nil, monty.ErrNotFound
	}
}

// Subcalls returns a snapshot of the run's bounded audit records.
func (b *RunPythonToolBridge) Subcalls() []RunPythonSubcall {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]RunPythonSubcall, len(b.records))
	copy(out, b.records)
	return out
}

// boundedSubcallAudit returns at most MaxRunPythonSubcallAuditRecords
// records, preserving seq order.
func boundedSubcallAudit(records []RunPythonSubcall) []RunPythonSubcall {
	if len(records) == 0 {
		return nil
	}
	limit := len(records)
	if limit > MaxRunPythonSubcallAuditRecords {
		limit = MaxRunPythonSubcallAuditRecords
	}
	out := make([]RunPythonSubcall, limit)
	copy(out, records[:limit])
	return out
}

func (b *RunPythonToolBridge) listTools(ctx context.Context, call *monty.Call) (any, error) {
	defs, err := b.resolveDefinitions(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]any, 0, len(defs))
	for _, def := range defs {
		if isReservedSubcallTool(def.Name) {
			continue
		}
		items = append(items, monty.NewDict(
			[]any{"name", "description"},
			[]any{def.Name, def.Description},
		))
	}
	return items, nil
}

func (b *RunPythonToolBridge) describeTool(ctx context.Context, call *monty.Call) (any, error) {
	name, err := toolNameArg(call, "name")
	if err != nil {
		return nil, err
	}
	if err := rejectReservedSubcallTool(name); err != nil {
		return nil, err
	}
	def, err := b.allowlistedDefinition(ctx, name)
	if err != nil {
		return nil, err
	}
	keys := []any{"name", "description"}
	values := []any{def.Name, def.Description}
	if def.Parameters != nil {
		keys = append(keys, "parameters")
		values = append(values, toMontyValue(def.Parameters))
	}
	return monty.NewDict(keys, values), nil
}

func (b *RunPythonToolBridge) callTool(ctx context.Context, call *monty.Call) (any, error) {
	name, err := toolNameArg(call, "name")
	if err != nil {
		return nil, err
	}
	if err := rejectReservedSubcallTool(name); err != nil {
		return nil, err
	}
	if _, err := b.allowlistedDefinition(ctx, name); err != nil {
		return nil, err
	}
	argsJSON, err := toolArgsJSON(call)
	if err != nil {
		return nil, err
	}

	seq, err := b.reserveSubcall()
	if err != nil {
		return nil, err
	}

	started := time.Now()
	result, dispatchErr := b.opts.Dispatcher.Dispatch(ctx, tools.DispatchInput{
		Session:   b.opts.Session,
		AgentID:   b.opts.AgentID,
		ToolSet:   b.opts.ToolSet,
		Turn:      b.opts.Turn,
		CallIndex: b.opts.CallIndex,
		// Each subcall gets its own deterministic key coordinate derived
		// from (session, turn, outer callIndex, seq) so repeated subcalls
		// in one run do not share the outer run_python key.
		SubcallSeq: seq,
		Call: llm.ToolCall{
			ID:        fmt.Sprintf("run_python:%d:%d:%d", b.opts.Turn, b.opts.CallIndex, seq),
			Name:      name,
			Arguments: argsJSON,
		},
		Mode:     b.opts.Mode,
		Unlocked: b.opts.Unlocked,
		// The bridge offloads oversized subcall results itself so the full
		// body can be mounted under /in/subcalls/ in the active VirtualFS.
		ToolResultOffloadMode: session.ToolResultOffloadModeOff,
	})
	durationMS := time.Since(started).Milliseconds()
	if dispatchErr != nil {
		b.recordSubcall(RunPythonSubcall{
			Seq:        seq,
			ToolName:   name,
			IsError:    true,
			DurationMS: durationMS,
		})
		return nil, fmt.Errorf("run_python: %s(%q): %w", MontyCallToolFunc, name, dispatchErr)
	}

	rec := RunPythonSubcall{
		Seq:        seq,
		ToolName:   name,
		IsError:    result.IsError,
		DurationMS: durationMS,
	}
	keys := []any{"content", "is_error"}
	values := []any{result.Content, result.IsError}
	if shouldOffloadSubcallResult(b.opts.OffloadMode, len(result.Content), b.opts.OffloadBytes) {
		artRef, err := b.offloadSubcallResult(ctx, seq, name, result.Content)
		if err != nil {
			rec.IsError = true
			b.recordSubcall(rec)
			return nil, err
		}
		if artRef != nil {
			preview := boundedSubcallPreview(result.Content, tools.ToolResultPreviewBytes)
			rec.ArtifactID = artRef.ArtifactID
			keys = []any{"content", "is_error", "artifact_id", "virtual_path", "preview", "size_bytes", "content_type"}
			values = []any{preview, result.IsError, artRef.ArtifactID, artRef.VirtualPath, preview, artRef.SizeBytes, artRef.ContentType}
		}
	}
	b.recordSubcall(rec)
	return monty.NewDict(keys, values), nil
}

func shouldOffloadSubcallResult(mode session.ToolResultOffloadMode, bodyLen, thresholdBytes int) bool {
	switch mode {
	case session.ToolResultOffloadModeOff:
		return false
	case session.ToolResultOffloadModeAlways:
		return true
	default: // "", session.ToolResultOffloadModeThreshold
		return thresholdBytes > 0 && bodyLen > thresholdBytes
	}
}

func boundedSubcallPreview(content string, maxBytes int) string {
	if maxBytes <= 0 || len(content) <= maxBytes {
		return content
	}
	end := maxBytes
	for end > 0 && !utf8.RuneStart(content[end]) {
		end--
	}
	return content[:end]
}

// subcallResultVirtualPath returns the read-only mount path an offloaded
// call_tool result is staged at.
func subcallResultVirtualPath(seq int, ext string) string {
	return fmt.Sprintf("%s/subcalls/%d%s", monty.DefaultInputMount, seq, ext)
}

// offloadSubcallResult persists an oversized call_tool result and mounts it
// read-only in the active VirtualFS for the sandbox to read.
func (b *RunPythonToolBridge) offloadSubcallResult(ctx context.Context, seq int, name, content string) (*tools.ToolResultArtifactRef, error) {
	if b.opts.Artifacts == nil || b.opts.Session == nil {
		return nil, nil
	}
	body := []byte(content)
	contentType := "text/plain; charset=utf-8"
	ext := ".txt"
	if json.Valid(body) {
		contentType = "application/json"
		ext = ".json"
	}
	virtualPath := subcallResultVirtualPath(seq, ext)
	ref, err := b.opts.Artifacts.PutArtifact(ctx, session.PutArtifactInput{
		SessionID:   b.opts.Session.SessionID,
		VirtualPath: virtualPath,
		ContentType: contentType,
		Data:        body,
	})
	if err != nil {
		if errors.Is(err, session.ErrArtifactStoreNotConfigured) {
			return nil, nil
		}
		return nil, fmt.Errorf("run_python: offload call_tool(%q) result: %w", name, err)
	}
	vfs := b.activeVFS()
	if vfs == nil {
		return nil, fmt.Errorf("run_python: offload call_tool(%q) result: no active virtual filesystem", name)
	}
	if err := vfs.AddInput(virtualPath, body); err != nil {
		return nil, fmt.Errorf("run_python: mount call_tool(%q) result at %s: %w", name, virtualPath, err)
	}
	return &tools.ToolResultArtifactRef{
		ArtifactID:  ref.ID.String(),
		VirtualPath: virtualPath,
		SizeBytes:   int64(len(body)),
		ContentType: contentType,
	}, nil
}

func (b *RunPythonToolBridge) activeVFS() *monty.VirtualFS {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.vfs
}

func (b *RunPythonToolBridge) reserveSubcall() (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subcalls >= b.opts.MaxSubcalls {
		return 0, fmt.Errorf("run_python: subcall limit exceeded (%d)", b.opts.MaxSubcalls)
	}
	b.subcalls++
	b.seq++
	return b.seq, nil
}

func (b *RunPythonToolBridge) resolveDefinitions(ctx context.Context) ([]llm.ToolDefinition, error) {
	b.mu.Lock()
	if b.defsLoaded {
		defs := b.defs
		b.mu.Unlock()
		return defs, nil
	}
	b.mu.Unlock()

	if b.opts.Dispatcher == nil {
		return nil, fmt.Errorf("run_python: tool bridge has no dispatcher")
	}
	defs, err := tools.ListToolDefinitions(ctx, b.opts.Dispatcher.Issuer, b.opts.Session, b.opts.AgentID, b.opts.ToolSet, b.opts.Mode, b.opts.Unlocked)
	if err != nil {
		return nil, err
	}

	b.mu.Lock()
	b.defs = defs
	b.defsLoaded = true
	b.mu.Unlock()
	return defs, nil
}

func (b *RunPythonToolBridge) allowlistedDefinition(ctx context.Context, name string) (llm.ToolDefinition, error) {
	defs, err := b.resolveDefinitions(ctx)
	if err != nil {
		return llm.ToolDefinition{}, err
	}
	for _, def := range defs {
		if def.Name == name {
			return def, nil
		}
	}
	return llm.ToolDefinition{}, fmt.Errorf("run_python: tool %q is not allowed in this session; call %s() to list available tools", name, MontyListToolsFunc)
}

func isReservedSubcallTool(name string) bool {
	return name == tools.RunPythonName || name == tools.SearchToolsName
}

func rejectReservedSubcallTool(name string) error {
	if isReservedSubcallTool(name) {
		return fmt.Errorf("run_python: tool %q cannot be called from inside run_python", name)
	}
	return nil
}

func toolNameArg(call *monty.Call, key string) (string, error) {
	if len(call.Args) > 0 {
		name, ok := call.Args[0].(string)
		if !ok || name == "" {
			return "", fmt.Errorf("run_python: %s requires a non-empty tool name string", call.Name)
		}
		return name, nil
	}
	if raw, ok := call.Kwargs[key]; ok {
		name, ok := raw.(string)
		if !ok || name == "" {
			return "", fmt.Errorf("run_python: %s requires a non-empty tool name string", call.Name)
		}
		return name, nil
	}
	return "", fmt.Errorf("run_python: %s requires a tool name argument", call.Name)
}

func toolArgsJSON(call *monty.Call) (string, error) {
	var raw any = monty.NewDict(nil, nil)
	if len(call.Args) > 1 {
		raw = call.Args[1]
	} else if v, ok := call.Kwargs["args"]; ok && v != nil {
		raw = v
	}
	if raw == nil {
		return "{}", nil
	}
	converted, ok := montyToJSONValue(raw)
	if !ok {
		return "", fmt.Errorf("run_python: %s arguments must be a dict or JSON-serializable value", MontyCallToolFunc)
	}
	encoded, err := json.Marshal(converted)
	if err != nil {
		return "", fmt.Errorf("run_python: %s arguments could not be encoded: %v", MontyCallToolFunc, err)
	}
	if len(encoded) == 0 || string(encoded) == "null" {
		return "{}", nil
	}
	if encoded[0] != '{' {
		return "", fmt.Errorf("run_python: %s arguments must be a dict", MontyCallToolFunc)
	}
	return string(encoded), nil
}

func montyToJSONValue(v any) (any, bool) {
	switch t := v.(type) {
	case nil, bool, string, int, int64, float64:
		return t, true
	case *monty.Dict:
		if t == nil {
			return map[string]any{}, true
		}
		out := make(map[string]any, len(t.Keys))
		for i, k := range t.Keys {
			s, ok := k.(string)
			if !ok {
				return nil, false
			}
			val, ok := montyToJSONValue(t.Values[i])
			if !ok {
				return nil, false
			}
			out[s] = val
		}
		return out, true
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			val, ok := montyToJSONValue(item)
			if !ok {
				return nil, false
			}
			out[i] = val
		}
		return out, true
	case monty.Tuple:
		return montyToJSONValue([]any(t))
	default:
		return nil, false
	}
}

func toMontyValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		keys := make([]any, 0, len(t))
		values := make([]any, 0, len(t))
		for k, val := range t {
			keys = append(keys, k)
			values = append(values, toMontyValue(val))
		}
		return monty.NewDict(keys, values)
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = toMontyValue(item)
		}
		return out
	default:
		return v
	}
}

func (b *RunPythonToolBridge) recordSubcall(rec RunPythonSubcall) {
	b.mu.Lock()
	b.records = append(b.records, rec)
	b.mu.Unlock()
	if b.opts.OnSubcall != nil {
		b.opts.OnSubcall(rec)
	}
}

func montyMaxSubcallsFromEnv() (int, error) {
	raw := os.Getenv("WHAGENT_MONTY_MAX_SUBCALLS")
	if raw == "" {
		return DefaultMontyMaxSubcalls, nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v <= 0 {
		return 0, fmt.Errorf("WHAGENT_MONTY_MAX_SUBCALLS must be a positive integer: got %q", raw)
	}
	return v, nil
}

// buildRunPythonToolBridge resolves the session's current agent definition
// and returns a configured bridge, or nil when no dispatcher/assignment is
// available (run_python falls back to filesystem-only execution).
func (a *Activities) buildRunPythonToolBridge(ctx context.Context, in RunPythonInput, maxSubcalls int) (*RunPythonToolBridge, error) {
	if a.Dispatcher == nil || a.Store == nil {
		return nil, nil
	}
	sess, err := a.Store.Sessions().GetByID(ctx, in.SessionID)
	if err != nil {
		return nil, fmt.Errorf("run_python: get session: %w", err)
	}
	if sess == nil {
		return nil, nil
	}
	assignment, err := a.Store.AgentDefinitions().CurrentAssignment(ctx, in.SessionID)
	if err != nil {
		return nil, fmt.Errorf("run_python: get agent assignment: %w", err)
	}
	if assignment == nil {
		return nil, nil
	}
	def, err := a.Store.AgentDefinitions().GetByID(ctx, assignment.AgentDefinitionID)
	if err != nil {
		return nil, fmt.Errorf("run_python: get agent definition: %w", err)
	}
	if def == nil {
		return nil, nil
	}
	var unlocked []string
	if def.ToolLoadingMode == session.ToolLoadingModeSearch {
		res, err := a.UnlockedTools(ctx, UnlockedToolsInput{SessionID: in.SessionID})
		if err != nil {
			return nil, fmt.Errorf("run_python: %w", err)
		}
		unlocked = res.ToolNames
	}
	return NewRunPythonToolBridge(RunPythonToolBridgeOptions{
		Dispatcher:   a.Dispatcher,
		Session:      sess,
		AgentID:      def.AgentID,
		ToolSet:      def.ToolSet,
		Mode:         def.ToolLoadingMode,
		Unlocked:     unlocked,
		Turn:         in.Turn,
		CallIndex:    in.CallIndex,
		MaxSubcalls:  maxSubcalls,
		OffloadMode:  def.ToolResultOffloadMode,
		OffloadBytes: a.Dispatcher.ToolResultOffloadBytes,
		Artifacts:    a.Dispatcher.Artifacts,
	}), nil
}
