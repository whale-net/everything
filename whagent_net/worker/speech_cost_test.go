package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"

	"github.com/whale-net/everything/whagent_net/llm"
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

func TestSpeechCostWorkflow_FillFailureStillRunsSpeechCostCheck(t *testing.T) {
	ts := testsuite.WorkflowTestSuite{}
	env := ts.NewTestWorkflowEnvironment()

	var order []string
	env.RegisterActivityWithOptions(func(context.Context) (SpeechCostFillResult, error) {
		order = append(order, ActivityRunSpeechCostFill)
		return SpeechCostFillResult{}, errors.New("provider unavailable")
	}, activity.RegisterOptions{Name: ActivityRunSpeechCostFill})
	env.RegisterActivityWithOptions(func(context.Context) (SpeechCostCheckResult, error) {
		order = append(order, ActivityRunSpeechCostCheck)
		return SpeechCostCheckResult{Flagged: 3}, nil
	}, activity.RegisterOptions{Name: ActivityRunSpeechCostCheck})

	env.ExecuteWorkflow(SpeechCostWorkflow)

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError(), "a failed fill step must not fail the workflow or skip flagging")
	var result SpeechCostCheckResult
	require.NoError(t, env.GetWorkflowResult(&result))
	assert.Equal(t, 3, result.Flagged)
	assert.Equal(t, []string{ActivityRunSpeechCostFill, ActivityRunSpeechCostCheck}, order)
}

func TestSpeechCostWorkflow_ReplayPreFillHistory_NoNonDeterminismError(t *testing.T) {
	// A run started before the fill step existed recorded only RunSpeechCostCheck.
	b := newHistoryFixtureBuilder()
	b.started("SpeechCostWorkflow", TaskQueue, nil)
	b.decision()
	b.activity(ActivityRunSpeechCostCheck, SpeechCostCheckResult{Flagged: 2})
	b.workflowCompleted()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SpeechCostWorkflow)
	require.NoError(t, replayer.ReplayWorkflowHistory(nil, b.build()),
		"a run started by pre-fill code must replay under the workflow.GetVersion guard without non-determinism")
}

func TestSpeechCostWorkflow_ReplayFillHistory_NoNonDeterminismError(t *testing.T) {
	// A run started after the fill step records the marker, then fills, then checks.
	b := newHistoryFixtureBuilder()
	b.started("SpeechCostWorkflow", TaskQueue, nil)
	c := b.decision()
	b.marker(SpeechCostFillChangeID, 1, c)
	b.activity(ActivityRunSpeechCostFill, SpeechCostFillResult{Filled: 1})
	b.decision()
	b.activity(ActivityRunSpeechCostCheck, SpeechCostCheckResult{Flagged: 2})
	b.workflowCompleted()

	replayer := worker.NewWorkflowReplayer()
	replayer.RegisterWorkflow(SpeechCostWorkflow)
	require.NoError(t, replayer.ReplayWorkflowHistory(nil, b.build()),
		"a run whose history carries the fill marker must replay without non-determinism")
}

func speechCostClientFor(t *testing.T, handler http.HandlerFunc) *llm.Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return llm.NewClient("test-key", srv.URL)
}

func TestLookupSpeechCost_RateLimitWaitsAndRetries(t *testing.T) {
	origSleep := speechCostSleep
	t.Cleanup(func() { speechCostSleep = origSleep })

	t.Run("waits out each rate limit then returns the cost", func(t *testing.T) {
		var attempts int32
		client := speechCostClientFor(t, func(w http.ResponseWriter, r *http.Request) {
			n := atomic.AddInt32(&attempts, 1)
			if n <= 2 {
				w.Header().Set("Retry-After", "5")
				w.WriteHeader(http.StatusTooManyRequests)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.Write([]byte(`{"data":{"total_cost":0.02}}`))
		})
		var sleeps []time.Duration
		speechCostSleep = func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		}

		cost, err := (&Activities{LLM: client}).lookupSpeechCost(context.Background(), "gen-retry")
		require.NoError(t, err)
		require.NotNil(t, cost)
		assert.InDelta(t, 0.02, *cost, 1e-12)
		assert.Equal(t, []time.Duration{5 * time.Second, 5 * time.Second}, sleeps)
		assert.Equal(t, int32(3), atomic.LoadInt32(&attempts))
	})

	t.Run("missing and long Retry-After use default and cap", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			header string
			want   time.Duration
		}{
			{"missing header", "", DefaultSpeechCostRetryWait},
			{"over the cap", "120", MaxSpeechCostRetryWait},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var attempts int32
				client := speechCostClientFor(t, func(w http.ResponseWriter, r *http.Request) {
					if atomic.AddInt32(&attempts, 1) == 1 {
						if tc.header != "" {
							w.Header().Set("Retry-After", tc.header)
						}
						w.WriteHeader(http.StatusTooManyRequests)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					w.Write([]byte(`{"data":{"total_cost":0.01}}`))
				})
				var sleeps []time.Duration
				speechCostSleep = func(_ context.Context, d time.Duration) error {
					sleeps = append(sleeps, d)
					return nil
				}

				cost, err := (&Activities{LLM: client}).lookupSpeechCost(context.Background(), "gen-wait")
				require.NoError(t, err)
				require.NotNil(t, cost)
				assert.Equal(t, []time.Duration{tc.want}, sleeps)
				assert.Equal(t, int32(2), atomic.LoadInt32(&attempts))
			})
		}
	})

	t.Run("gives up after the maximum number of waits", func(t *testing.T) {
		var attempts int32
		client := speechCostClientFor(t, func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&attempts, 1)
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		var sleeps []time.Duration
		speechCostSleep = func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		}

		cost, err := (&Activities{LLM: client}).lookupSpeechCost(context.Background(), "gen-always-limited")
		require.Error(t, err)
		var rateErr *llm.RateLimitError
		require.True(t, errors.As(err, &rateErr), "error must stay recognisable as a rate limit, got %v", err)
		assert.Nil(t, cost)
		assert.Len(t, sleeps, SpeechCostMaxRateLimitWaits)
		assert.Equal(t, int32(SpeechCostMaxRateLimitWaits+1), atomic.LoadInt32(&attempts))
	})

	t.Run("non-rate-limit failure is returned immediately", func(t *testing.T) {
		var attempts int32
		client := speechCostClientFor(t, func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&attempts, 1)
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"error":{"message":"boom"}}`))
		})
		var sleeps []time.Duration
		speechCostSleep = func(_ context.Context, d time.Duration) error {
			sleeps = append(sleeps, d)
			return nil
		}

		cost, err := (&Activities{LLM: client}).lookupSpeechCost(context.Background(), "gen-error")
		require.Error(t, err)
		var rateErr *llm.RateLimitError
		assert.False(t, errors.As(err, &rateErr))
		assert.Nil(t, cost)
		assert.Empty(t, sleeps)
		assert.Equal(t, int32(1), atomic.LoadInt32(&attempts))
	})

	t.Run("cancellation while waiting stops the lookup", func(t *testing.T) {
		var attempts int32
		client := speechCostClientFor(t, func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&attempts, 1)
			w.Header().Set("Retry-After", "5")
			w.WriteHeader(http.StatusTooManyRequests)
		})
		speechCostSleep = func(context.Context, time.Duration) error { return context.Canceled }

		cost, err := (&Activities{LLM: client}).lookupSpeechCost(context.Background(), "gen-canceled")
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, cost)
		assert.Equal(t, int32(1), atomic.LoadInt32(&attempts))
	})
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
