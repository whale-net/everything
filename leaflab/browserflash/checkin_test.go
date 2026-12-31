package browserflash

import (
	"strings"
	"testing"
	"time"
)

func TestEvaluateBrowserFlashCheckIn(t *testing.T) {
	since := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)

	t.Run("matching build is connected", func(t *testing.T) {
		eval := EvaluateBrowserFlashCheckIn(42, 42, true, since, since.Add(time.Minute))
		if eval.State != CheckInConnected {
			t.Fatalf("state = %q, want %q", eval.State, CheckInConnected)
		}
		if !strings.Contains(eval.Message, "connected running build 42") {
			t.Errorf("message = %q, want connected running build 42", eval.Message)
		}
		if len(eval.NextSteps) != 0 {
			t.Errorf("next steps = %v, want none", eval.NextSteps)
		}
	})

	t.Run("different build keeps waiting before the deadline", func(t *testing.T) {
		eval := EvaluateBrowserFlashCheckIn(42, 41, true, since, since.Add(time.Minute))
		if eval.State != CheckInDifferentBuild {
			t.Fatalf("state = %q, want %q", eval.State, CheckInDifferentBuild)
		}
		if !strings.Contains(eval.Message, "41") || !strings.Contains(eval.Message, "42") {
			t.Errorf("message = %q, want both reported and flashed builds", eval.Message)
		}
	})

	t.Run("no check-in just before the deadline still waits", func(t *testing.T) {
		eval := EvaluateBrowserFlashCheckIn(42, 0, false, since, since.Add(CheckInDeadline-time.Second))
		if eval.State != CheckInWaiting {
			t.Fatalf("state = %q, want %q", eval.State, CheckInWaiting)
		}
		if len(eval.NextSteps) != 0 {
			t.Errorf("next steps = %v, want none before timeout", eval.NextSteps)
		}
	})

	t.Run("no check-in times out with next steps", func(t *testing.T) {
		eval := EvaluateBrowserFlashCheckIn(42, 0, false, since, since.Add(CheckInDeadline))
		if eval.State != CheckInTimeout {
			t.Fatalf("state = %q, want %q", eval.State, CheckInTimeout)
		}
		if !strings.Contains(eval.Message, "5 minutes") {
			t.Errorf("message = %q, want 5 minutes", eval.Message)
		}
		steps := strings.Join(eval.NextSteps, " ")
		if !strings.Contains(steps, "routine re-flash") || !strings.Contains(strings.ToLower(steps), "not re-enrol") {
			t.Errorf("next steps = %v, want a routine re-flash explicitly not re-enrol", eval.NextSteps)
		}
		if !strings.Contains(steps, "hotspot portal") {
			t.Errorf("next steps = %v, want the board's hotspot portal", eval.NextSteps)
		}
	})

	t.Run("matching build still reports connected past the deadline", func(t *testing.T) {
		eval := EvaluateBrowserFlashCheckIn(42, 42, true, since, since.Add(CheckInDeadline+time.Minute))
		if eval.State != CheckInConnected {
			t.Fatalf("state = %q, want %q", eval.State, CheckInConnected)
		}
	})

	t.Run("different build times out with next steps", func(t *testing.T) {
		eval := EvaluateBrowserFlashCheckIn(42, 41, true, since, since.Add(CheckInDeadline+time.Second))
		if eval.State != CheckInTimeout {
			t.Fatalf("state = %q, want %q", eval.State, CheckInTimeout)
		}
		if !strings.Contains(eval.Message, "41") {
			t.Errorf("message = %q, want the last reported build", eval.Message)
		}
		if len(eval.NextSteps) == 0 {
			t.Error("timeout has no next steps")
		}
	})
}
