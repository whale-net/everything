package browserflash

// FlowStep identifies one stage of a browser connect or flash, so the page can
// show what is happening. Step ids are stable strings the JS renderer keys on.
type FlowStep string

const (
	StepConnect         FlowStep = "connect"
	StepCheckBoard      FlowStep = "check_board"
	StepDownloadRelease FlowStep = "download_release"
	StepEnrolmentCode   FlowStep = "enrolment_code"
	StepErase           FlowStep = "erase"
	StepWrite           FlowStep = "write"
	StepVerify          FlowStep = "verify"
	StepRestart         FlowStep = "restart"
	StepCheckIn         FlowStep = "check_in"
)

// Progress is one update from a running flow. Done and Total count bytes
// within the current step; Total is zero when the step has no measurable size.
type Progress struct {
	Step  FlowStep
	Done  int64
	Total int64
}

// ProgressReporter receives flow updates. A nil reporter discards them.
type ProgressReporter func(Progress)

// report forwards p to r when a reporter is set.
func (r ProgressReporter) report(p Progress) {
	if r != nil {
		r(p)
	}
}

// StepLabel is the plain-words text shown while a step runs.
func StepLabel(step FlowStep) string {
	switch step {
	case StepConnect:
		return "Connecting to the board"
	case StepCheckBoard:
		return "Checking the board"
	case StepDownloadRelease:
		return "Downloading the firmware"
	case StepEnrolmentCode:
		return "Requesting the enrolment code"
	case StepErase:
		return "Erasing the board"
	case StepWrite:
		return "Writing the firmware"
	case StepVerify:
		return "Reading back and verifying the written parts"
	case StepRestart:
		return "Restarting the board"
	case StepCheckIn:
		return "Waiting for the board to check in"
	default:
		return "Working"
	}
}
