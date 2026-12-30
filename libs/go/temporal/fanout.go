package temporal

import (
	"errors"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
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

// ChildWorkflowID builds a deterministic child workflow ID from an optional
// prefix and an item key.
func ChildWorkflowID(prefix, key string) string {
	switch {
	case prefix == "":
		return key
	case key == "":
		return prefix
	default:
		return prefix + "-" + key
	}
}

func childWorkflowFanOutOptions(opts ChildWorkflowFanOutOptions, key string) workflow.ChildWorkflowOptions {
	reusePolicy := opts.WorkflowIDReusePolicy
	if reusePolicy == enumspb.WORKFLOW_ID_REUSE_POLICY_UNSPECIFIED {
		reusePolicy = enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE
	}
	childOpts := opts.ChildWorkflowOptions
	childOpts.WorkflowID = ChildWorkflowID(opts.WorkflowIDPrefix, key)
	childOpts.WorkflowIDReusePolicy = reusePolicy
	return childOpts
}

func isAlreadyStartedErr(err error) bool {
	var alreadyStarted *serviceerror.WorkflowExecutionAlreadyStarted
	return errors.As(err, &alreadyStarted)
}

// FanOutChildWorkflows launches one child workflow per item and returns one
// outcome per item in input order. Items are processed in batches no larger
// than MaxConcurrency, so at most MaxConcurrency child workflows are started
// before the previous batch settles. Per-item launch failures are recorded in
// the outcome rather than aborting the fan-out; duplicate workflow IDs under
// the default REJECT_DUPLICATE policy are reported as AlreadyStarted.
func FanOutChildWorkflows(ctx workflow.Context, opts ChildWorkflowFanOutOptions, items []ChildWorkflowFanOutItem) ([]ChildWorkflowFanOutOutcome, error) {
	if len(items) == 0 {
		return []ChildWorkflowFanOutOutcome{}, nil
	}
	if opts.Workflow == nil {
		return nil, errors.New("temporal: FanOutChildWorkflows requires a child Workflow")
	}

	maxConcurrency := opts.MaxConcurrency
	if maxConcurrency <= 0 || maxConcurrency > len(items) {
		maxConcurrency = len(items)
	}

	outcomes := make([]ChildWorkflowFanOutOutcome, len(items))
	for start := 0; start < len(items); start += maxConcurrency {
		end := start + maxConcurrency
		if end > len(items) {
			end = len(items)
		}

		batch := make([]workflow.ChildWorkflowFuture, 0, end-start)
		for i := start; i < end; i++ {
			item := items[i]
			childOpts := childWorkflowFanOutOptions(opts, item.Key)

			childCtx := workflow.WithChildOptions(ctx, childOpts)
			future := workflow.ExecuteChildWorkflow(childCtx, opts.Workflow, item.Args...)
			batch = append(batch, future)
			outcomes[i] = ChildWorkflowFanOutOutcome{
				Key:        item.Key,
				WorkflowID: childOpts.WorkflowID,
			}
		}

		for offset, future := range batch {
			outcome := &outcomes[start+offset]
			var childExec workflow.Execution
			if err := future.GetChildWorkflowExecution().Get(ctx, &childExec); err != nil {
				if isAlreadyStartedErr(err) {
					outcome.AlreadyStarted = true
					continue
				}
				outcome.Err = err
				continue
			}
			outcome.RunID = childExec.RunID

			var result interface{}
			if err := future.Get(ctx, &result); err != nil {
				outcome.Err = err
				continue
			}
			outcome.Result = result
		}
	}

	return outcomes, nil
}
