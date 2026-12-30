package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"sync"

	"github.com/whale-net/everything/libs/go/monty"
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

func (b *RunPythonToolBridge) listTools(ctx context.Context, call *monty.Call) (any, error) {
	return nil, fmt.Errorf("run_python: %s is not implemented", MontyListToolsFunc)
}

func (b *RunPythonToolBridge) describeTool(ctx context.Context, call *monty.Call) (any, error) {
	return nil, fmt.Errorf("run_python: %s is not implemented", MontyDescribeToolFunc)
}

func (b *RunPythonToolBridge) callTool(ctx context.Context, call *monty.Call) (any, error) {
	if err := b.reserveSubcall(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("run_python: %s is not implemented", MontyCallToolFunc)
}

func (b *RunPythonToolBridge) reserveSubcall() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subcalls >= b.opts.MaxSubcalls {
		return fmt.Errorf("run_python: subcall limit exceeded (%d)", b.opts.MaxSubcalls)
	}
	b.subcalls++
	b.seq++
	return nil
}

func (b *RunPythonToolBridge) nextSeq() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	seq := b.seq + 1
	return seq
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
	}), nil
}
