package main

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
)

func TestSpeechCostInterval_DefaultsAndValidation(t *testing.T) {
	t.Run("unset defaults to 15m", func(t *testing.T) {
		t.Setenv("WHAGENT_SPEECH_COST_CHECK_INTERVAL", "")
		d, err := SpeechCostInterval()
		require.NoError(t, err)
		assert.Equal(t, 15*time.Minute, d)
		assert.Equal(t, DefaultSpeechCostCheckInterval, d)
	})

	t.Run("valid value honored", func(t *testing.T) {
		t.Setenv("WHAGENT_SPEECH_COST_CHECK_INTERVAL", "7m")
		d, err := SpeechCostInterval()
		require.NoError(t, err)
		assert.Equal(t, 7*time.Minute, d)
	})

	t.Run("45m maximum accepted", func(t *testing.T) {
		t.Setenv("WHAGENT_SPEECH_COST_CHECK_INTERVAL", "45m")
		d, err := SpeechCostInterval()
		require.NoError(t, err)
		assert.Equal(t, 45*time.Minute, d)
		assert.Equal(t, MaxSpeechCostCheckInterval, d)
	})

	t.Run("malformed fails startup with env name in message", func(t *testing.T) {
		t.Setenv("WHAGENT_SPEECH_COST_CHECK_INTERVAL", "not-a-duration")
		_, err := SpeechCostInterval()
		require.Error(t, err)
		assert.Contains(t, err.Error(), "WHAGENT_SPEECH_COST_CHECK_INTERVAL")
	})

	t.Run("zero and negative rejected", func(t *testing.T) {
		for _, raw := range []string{"0s", "-1m"} {
			t.Setenv("WHAGENT_SPEECH_COST_CHECK_INTERVAL", raw)
			_, err := SpeechCostInterval()
			require.Error(t, err, "interval %q must be rejected", raw)
			assert.Contains(t, err.Error(), "WHAGENT_SPEECH_COST_CHECK_INTERVAL")
		}
	})

	t.Run("over maximum fails startup with clear message", func(t *testing.T) {
		for _, raw := range []string{"46m", "1h"} {
			t.Setenv("WHAGENT_SPEECH_COST_CHECK_INTERVAL", raw)
			_, err := SpeechCostInterval()
			require.Error(t, err, "interval %q must be rejected", raw)
			assert.Contains(t, err.Error(), "WHAGENT_SPEECH_COST_CHECK_INTERVAL")
			assert.Contains(t, err.Error(), "exceeds maximum")
			assert.Contains(t, err.Error(), "45m")
		}
	})
}

func TestSpeechCostWorkflow_DispatchesRunSpeechCostCheck(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	var order []string
	env.RegisterActivityWithOptions(func(context.Context) (SpeechCostFillResult, error) {
		order = append(order, ActivityRunSpeechCostFill)
		return SpeechCostFillResult{Filled: 1}, nil
	}, activity.RegisterOptions{Name: ActivityRunSpeechCostFill})
	env.RegisterActivityWithOptions(func(context.Context) (SpeechCostCheckResult, error) {
		order = append(order, ActivityRunSpeechCostCheck)
		return SpeechCostCheckResult{Flagged: 2}, nil
	}, activity.RegisterOptions{Name: ActivityRunSpeechCostCheck})

	env.ExecuteWorkflow(SpeechCostWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())
	var result SpeechCostCheckResult
	require.NoError(t, env.GetWorkflowResult(&result))
	assert.Equal(t, 2, result.Flagged)
	assert.Equal(t, []string{ActivityRunSpeechCostFill, ActivityRunSpeechCostCheck}, order,
		"SpeechCostWorkflow must fill before it flags stale unknown costs")
}

type speechCostFakeScheduleHandle struct {
	client.ScheduleHandle
}

func (h *speechCostFakeScheduleHandle) Describe(context.Context) (*client.ScheduleDescription, error) {
	return nil, &serviceerror.NotFound{}
}

type speechCostFakeScheduleClient struct {
	client.ScheduleClient
	createCalls []client.ScheduleOptions
}

func (f *speechCostFakeScheduleClient) Create(_ context.Context, options client.ScheduleOptions) (client.ScheduleHandle, error) {
	f.createCalls = append(f.createCalls, options)
	return &speechCostFakeScheduleHandle{}, nil
}

func (f *speechCostFakeScheduleClient) GetHandle(context.Context, string) client.ScheduleHandle {
	return &speechCostFakeScheduleHandle{}
}

func TestEnsureSpeechCostSchedule_CreatedWithS3BucketUnset(t *testing.T) {
	t.Setenv("WHAGENT_S3_BUCKET", "")

	schedules := &speechCostFakeScheduleClient{}
	require.NoError(t, ensureSpeechCostSchedule(context.Background(), schedules, 7*time.Minute))

	require.Len(t, schedules.createCalls, 1, "the speech cost schedule must be created even with WHAGENT_S3_BUCKET unset")
	opts := schedules.createCalls[0]
	assert.Equal(t, "whagent-net-speech-cost", opts.ID)
	assert.Equal(t, SpeechCostScheduleID, opts.ID)
	require.Len(t, opts.Spec.Intervals, 1)
	assert.Equal(t, 7*time.Minute, opts.Spec.Intervals[0].Every)
	assert.Equal(t, enumspb.SCHEDULE_OVERLAP_POLICY_SKIP, opts.Overlap)

	action, ok := opts.Action.(*client.ScheduleWorkflowAction)
	require.True(t, ok)
	assert.Equal(t, TaskQueue, action.TaskQueue)
	assert.Empty(t, action.Args)
	assert.Equal(t,
		reflect.ValueOf(SpeechCostWorkflow).Pointer(),
		reflect.ValueOf(action.Workflow).Pointer(),
		"schedule action must fire SpeechCostWorkflow",
	)
}
