package temporal

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func fanOutEchoWorkflow(ctx workflow.Context, value int) (int, error) {
	if value < 0 {
		return 0, fmt.Errorf("echo failed for %d", value)
	}
	return value * 2, nil
}

type fanOutTestSummary struct {
	Key            string
	WorkflowID     string
	Result         interface{}
	HasErr         bool
	AlreadyStarted bool
}

func summarizeChildWorkflowFanOut(outcomes []ChildWorkflowFanOutOutcome) []fanOutTestSummary {
	summaries := make([]fanOutTestSummary, len(outcomes))
	for i, outcome := range outcomes {
		summaries[i] = fanOutTestSummary{
			Key:            outcome.Key,
			WorkflowID:     outcome.WorkflowID,
			Result:         outcome.Result,
			HasErr:         outcome.Err != nil,
			AlreadyStarted: outcome.AlreadyStarted,
		}
	}
	return summaries
}

func fanOutEchoParentWorkflow(ctx workflow.Context, items []ChildWorkflowFanOutItem, maxConcurrency int) ([]fanOutTestSummary, error) {
	outcomes, err := FanOutChildWorkflows(ctx, ChildWorkflowFanOutOptions{
		Workflow:         fanOutEchoWorkflow,
		WorkflowIDPrefix: "fanout-echo",
		MaxConcurrency:   maxConcurrency,
	}, items)
	if err != nil {
		return nil, err
	}
	return summarizeChildWorkflowFanOut(outcomes), nil
}

func TestChildWorkflowID_Deterministic(t *testing.T) {
	require.Equal(t, "prefix-key", ChildWorkflowID("prefix", "key"))
	require.Equal(t, "key", ChildWorkflowID("", "key"))
	require.Equal(t, "prefix", ChildWorkflowID("prefix", ""))
	require.Equal(t, ChildWorkflowID("prefix", "item-1"), ChildWorkflowID("prefix", "item-1"))
}

func TestChildWorkflowFanOutOptions_DefaultReusePolicy(t *testing.T) {
	opts := childWorkflowFanOutOptions(ChildWorkflowFanOutOptions{
		WorkflowIDPrefix: "prefix",
	}, "item")

	require.Equal(t, "prefix-item", opts.WorkflowID)
	require.Equal(t, enumspb.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE, opts.WorkflowIDReusePolicy)
}

func TestChildWorkflowFanOutOptions_ExplicitReusePolicyPreserved(t *testing.T) {
	opts := childWorkflowFanOutOptions(ChildWorkflowFanOutOptions{
		WorkflowIDPrefix:      "prefix",
		WorkflowIDReusePolicy: enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY,
	}, "item")

	require.Equal(t, enumspb.WORKFLOW_ID_REUSE_POLICY_ALLOW_DUPLICATE_FAILED_ONLY, opts.WorkflowIDReusePolicy)
}

func TestIsAlreadyStartedErr(t *testing.T) {
	require.True(t, isAlreadyStartedErr(serviceerror.NewWorkflowExecutionAlreadyStarted("already started", "", "")))
	require.False(t, isAlreadyStartedErr(errors.New("other")))
	require.False(t, isAlreadyStartedErr(nil))
}

func TestFanOutChildWorkflows_SuccessAndDeterministicIDs(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(fanOutEchoWorkflow)

	items := []ChildWorkflowFanOutItem{
		{Key: "a", Args: []interface{}{1}},
		{Key: "b", Args: []interface{}{2}},
		{Key: "c", Args: []interface{}{3}},
	}
	env.ExecuteWorkflow(fanOutEchoParentWorkflow, items, 0)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	var outcomes []fanOutTestSummary
	require.NoError(t, env.GetWorkflowResult(&outcomes))
	require.Len(t, outcomes, 3)

	for i, outcome := range outcomes {
		require.Equal(t, items[i].Key, outcome.Key)
		require.Equal(t, "fanout-echo-"+items[i].Key, outcome.WorkflowID)
		require.False(t, outcome.HasErr)
		require.False(t, outcome.AlreadyStarted)
		require.EqualValues(t, (i+1)*2, outcome.Result)
	}
}

func TestFanOutChildWorkflows_PartialFailure(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(fanOutEchoWorkflow)

	items := []ChildWorkflowFanOutItem{
		{Key: "ok", Args: []interface{}{4}},
		{Key: "bad", Args: []interface{}{-1}},
		{Key: "also-ok", Args: []interface{}{5}},
	}
	env.ExecuteWorkflow(fanOutEchoParentWorkflow, items, 0)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError(), "per-item failures must not fail the fan-out itself")

	var outcomes []fanOutTestSummary
	require.NoError(t, env.GetWorkflowResult(&outcomes))
	require.Len(t, outcomes, 3)

	require.False(t, outcomes[0].HasErr)
	require.EqualValues(t, 8, outcomes[0].Result)
	require.True(t, outcomes[1].HasErr)
	require.Nil(t, outcomes[1].Result)
	require.False(t, outcomes[2].HasErr)
	require.EqualValues(t, 10, outcomes[2].Result)
}

func fanOutGateRecordStartActivity(_ context.Context, key string) error {
	return nil
}

func fanOutGateChildWorkflow(ctx workflow.Context, key string) (string, error) {
	actCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: time.Minute,
	})
	if err := workflow.ExecuteActivity(actCtx, fanOutGateRecordStartActivity, key).Get(actCtx, nil); err != nil {
		return "", err
	}
	var release string
	workflow.GetSignalChannel(ctx, "release").Receive(ctx, &release)
	return key + ":" + release, nil
}

func fanOutGateParentWorkflow(ctx workflow.Context, items []ChildWorkflowFanOutItem, maxConcurrency int) ([]fanOutTestSummary, error) {
	outcomes, err := FanOutChildWorkflows(ctx, ChildWorkflowFanOutOptions{
		Workflow:         fanOutGateChildWorkflow,
		WorkflowIDPrefix: "gate",
		MaxConcurrency:   maxConcurrency,
	}, items)
	if err != nil {
		return nil, err
	}
	return summarizeChildWorkflowFanOut(outcomes), nil
}

func TestFanOutChildWorkflows_BoundedConcurrency(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()
	env.RegisterWorkflow(fanOutGateChildWorkflow)
	env.RegisterActivity(fanOutGateRecordStartActivity)

	var mu sync.Mutex
	var started []string
	var startedAtFirstRelease []string
	env.OnActivity(fanOutGateRecordStartActivity, mock.Anything, mock.Anything).Return(nil).Run(func(args mock.Arguments) {
		mu.Lock()
		for _, arg := range args {
			if key, ok := arg.(string); ok {
				started = append(started, key)
				break
			}
		}
		mu.Unlock()
	})

	env.RegisterDelayedCallback(func() {
		mu.Lock()
		startedAtFirstRelease = append([]string(nil), started...)
		mu.Unlock()
		require.NoError(t, env.SignalWorkflowByID("gate-1", "release", "ok"))
		require.NoError(t, env.SignalWorkflowByID("gate-2", "release", "ok"))
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		require.NoError(t, env.SignalWorkflowByID("gate-3", "release", "ok"))
		require.NoError(t, env.SignalWorkflowByID("gate-4", "release", "ok"))
	}, 2*time.Second)

	items := []ChildWorkflowFanOutItem{
		{Key: "1", Args: []interface{}{"1"}},
		{Key: "2", Args: []interface{}{"2"}},
		{Key: "3", Args: []interface{}{"3"}},
		{Key: "4", Args: []interface{}{"4"}},
	}
	env.ExecuteWorkflow(fanOutGateParentWorkflow, items, 2)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	require.Equal(t, []string{"1", "2"}, startedAtFirstRelease, "only the first batch may start while MaxConcurrency children are in flight")

	var outcomes []fanOutTestSummary
	require.NoError(t, env.GetWorkflowResult(&outcomes))
	require.Len(t, outcomes, 4)
	for i, outcome := range outcomes {
		require.False(t, outcome.HasErr)
		require.Equal(t, fmt.Sprintf("gate-%d", i+1), outcome.WorkflowID)
	}
}
