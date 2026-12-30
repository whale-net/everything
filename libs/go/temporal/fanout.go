package temporal

import (
	"errors"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/workflow"
)

// ChildWorkflowFanOutItem is one unit of work in a fan-out. Key is used to
// build a deterministic child workflow ID and to identify the outcome.
type ChildWorkflowFanOutItem struct {
	Key  string
	Args []interface{}
}

// ChildWorkflowFanOutOptions configures FanOutChildWorkflows.
type ChildWorkflowFanOutOptions struct {
	// Workflow is the child workflow function or registered workflow name.
	Workflow interface{}
	// WorkflowIDPrefix prefixes each child's Key to form its deterministic ID.
	WorkflowIDPrefix string
	// MaxConcurrency bounds simultaneously-running children. <= 0 means unbounded.
	MaxConcurrency int
	// WorkflowIDReusePolicy is applied to every child. Defaults to REJECT_DUPLICATE.
	WorkflowIDReusePolicy enumspb.WorkflowIdReusePolicy
	// ChildWorkflowOptions are used as the base options for each child.
	ChildWorkflowOptions workflow.ChildWorkflowOptions
}

// ChildWorkflowFanOutOutcome is the result for one fan-out item.
type ChildWorkflowFanOutOutcome struct {
	Key            string
	WorkflowID     string
	RunID          string
	Result         interface{}
	AlreadyStarted bool
	Err            error
}

// FanOutChildWorkflows launches one child workflow per item, bounded by
// MaxConcurrency, and returns one outcome per item.
func FanOutChildWorkflows(ctx workflow.Context, opts ChildWorkflowFanOutOptions, items []ChildWorkflowFanOutItem) ([]ChildWorkflowFanOutOutcome, error) {
	return nil, errors.New("not implemented")
}
