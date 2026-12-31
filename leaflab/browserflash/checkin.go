package browserflash

import (
	"fmt"
	"time"
)

// CheckInDeadline is how long after a verified write the page waits for the
// board to check in running the flashed build.
const CheckInDeadline = 5 * time.Minute

const (
	// CheckInConnectedMessageFormat is shown once the board checks in running
	// the flashed build.
	CheckInConnectedMessageFormat = "The board is connected running build %d."
	// CheckInDifferentBuildMessageFormat is shown while the board checks in
	// running a build other than the one just flashed.
	CheckInDifferentBuildMessageFormat = "The board connected to LeafLab running build %d, not the flashed build %d. Still waiting for build %d."
	// CheckInWaitingMessageFormat is shown while no check-in has arrived yet.
	CheckInWaitingMessageFormat = "Waiting for the board to connect to LeafLab running build %d."
	// CheckInTimeoutMessageFormat is shown after the deadline with no matching check-in.
	CheckInTimeoutMessageFormat = "The board has not connected to LeafLab running build %d within 5 minutes."
	// CheckInTimeoutDifferentBuildMessageFormat is shown after the deadline
	// when the board reported a build other than the flashed one.
	CheckInTimeoutDifferentBuildMessageFormat = "The board has not connected to LeafLab running build %d within 5 minutes; it last reported running build %d."
)

// CheckInTimeoutNextSteps are the remedies offered when the board has not
// come back on the flashed build in time. The hotspot-portal step is worded
// conditionally because not every firmware version provides the portal yet.
var CheckInTimeoutNextSteps = []string{
	"Check that the board is powered on and in range of the Wi-Fi network you entered. To correct the Wi-Fi settings, repeat the flash as a routine re-flash (choose Routine re-flash, not Re-enrol from scratch).",
	"If the board's firmware includes its hotspot portal, join the board's hotspot and use the portal to check its Wi-Fi settings.",
}

// CheckInState is the page's view of whether the board came back on the
// flashed build.
type CheckInState string

const (
	CheckInWaiting        CheckInState = "waiting"
	CheckInConnected      CheckInState = "connected"
	CheckInDifferentBuild CheckInState = "different_build"
	CheckInTimeout        CheckInState = "timeout"
)

// CheckInEvaluation is what the flash page shows for one check-in poll.
type CheckInEvaluation struct {
	State     CheckInState
	Message   string
	NextSteps []string
}

// EvaluateBrowserFlashCheckIn compares the board's reported build with the
// flashed build and applies the timeout measured from write completion.
func EvaluateBrowserFlashCheckIn(flashedBuild, reportedBuild int64, reported bool, since, now time.Time) CheckInEvaluation {
	switch {
	case reported && reportedBuild == flashedBuild:
		return CheckInEvaluation{
			State:   CheckInConnected,
			Message: fmt.Sprintf(CheckInConnectedMessageFormat, flashedBuild),
		}
	case now.Sub(since) >= CheckInDeadline:
		eval := CheckInEvaluation{
			State:     CheckInTimeout,
			Message:   fmt.Sprintf(CheckInTimeoutMessageFormat, flashedBuild),
			NextSteps: append([]string(nil), CheckInTimeoutNextSteps...),
		}
		if reported {
			eval.Message = fmt.Sprintf(CheckInTimeoutDifferentBuildMessageFormat, flashedBuild, reportedBuild)
		}
		return eval
	case reported:
		return CheckInEvaluation{
			State:   CheckInDifferentBuild,
			Message: fmt.Sprintf(CheckInDifferentBuildMessageFormat, reportedBuild, flashedBuild, flashedBuild),
		}
	default:
		return CheckInEvaluation{
			State:   CheckInWaiting,
			Message: fmt.Sprintf(CheckInWaitingMessageFormat, flashedBuild),
		}
	}
}
