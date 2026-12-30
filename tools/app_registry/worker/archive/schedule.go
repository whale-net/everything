package archive

import (
	"context"
	"errors"
	"fmt"
	"time"

	enumspb "go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/client"

	temporallib "github.com/whale-net/everything/libs/go/temporal"
	"github.com/whale-net/everything/tools/app_registry/retention"
	"github.com/whale-net/everything/tools/app_registry/server/repository"
)

// EvaluationScheduleConfig configures the daily accumulate-only evaluation
// schedule registered through libs/go/temporal UpsertSchedule (FR-9).
type EvaluationScheduleConfig struct {
	ScheduleID string
	TaskQueue  string
	Interval   time.Duration
}

// DefaultEvaluationScheduleConfig returns the daily schedule defaults.
func DefaultEvaluationScheduleConfig() EvaluationScheduleConfig {
	return EvaluationScheduleConfig{
		ScheduleID: EvaluationScheduleID,
		TaskQueue:  TaskQueue,
		Interval:   DefaultScheduleInterval,
	}
}

func (c EvaluationScheduleConfig) normalized() (EvaluationScheduleConfig, error) {
	if c.ScheduleID == "" {
		c.ScheduleID = EvaluationScheduleID
	}
	if c.TaskQueue == "" {
		c.TaskQueue = TaskQueue
	}
	if c.Interval < 0 {
		return EvaluationScheduleConfig{}, errors.New("archive evaluation schedule: interval must not be negative")
	}
	if c.Interval == 0 {
		c.Interval = DefaultScheduleInterval
	}
	return c, nil
}

// RegisterEvaluationSchedule idempotently creates or updates the daily
// evaluation schedule with overlap prevention. Scheduled runs only accumulate
// candidates; they never delete backing storage (FR-9).
func RegisterEvaluationSchedule(ctx context.Context, schedules client.ScheduleClient, in EvaluationWorkflowInput, cfg EvaluationScheduleConfig) error {
	cfg, err := cfg.normalized()
	if err != nil {
		return err
	}
	if schedules == nil {
		return errors.New("archive evaluation schedule: schedule client is required")
	}
	if in.TriggerKind == "" {
		in.TriggerKind = repository.ArchivePlanTriggerSchedule
	}
	if in.RetentionConfig.LookbackWeeks == 0 && in.RetentionConfig.NonLatestMinorGraceDays == 0 && in.RetentionConfig.LatestMinorGraceDays == 0 && len(in.RetentionConfig.ExcludedKinds) == 0 && len(in.RetentionConfig.ExcludedApps) == 0 {
		in.RetentionConfig = retention.DefaultConfig()
	}
	if in.TriggeredBy == "" {
		in.TriggeredBy = "temporal-schedule"
	}

	err = temporallib.UpsertSchedule(ctx, schedules, client.ScheduleOptions{
		ID: cfg.ScheduleID,
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{{Every: cfg.Interval}},
		},
		Action: &client.ScheduleWorkflowAction{
			Workflow:  ArchiveEvaluationWorkflow,
			Args:      []interface{}{in},
			TaskQueue: cfg.TaskQueue,
		},
		Overlap: enumspb.SCHEDULE_OVERLAP_POLICY_SKIP,
	})
	if err != nil {
		return fmt.Errorf("register archive evaluation schedule %q: %w", cfg.ScheduleID, err)
	}
	return nil
}
