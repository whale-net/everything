package browserflash

import (
	"errors"
	"fmt"
)

// ServerStatusError is a LeafLab answer that was not a success. Its text is for
// the browser console only; the page gets PlainFailureReason.
type ServerStatusError struct {
	Method   string
	Endpoint string
	Status   int
}

func (e ServerStatusError) Error() string {
	return fmt.Sprintf("%s %s failed with HTTP %d", e.Method, e.Endpoint, e.Status)
}

// ErrBadServerResponse marks a LeafLab response that could not be read. Its text
// never names the response body, which can carry an enrolment code.
var ErrBadServerResponse = errors.New("LeafLab sent a response that could not be read")

// PlainFailureReason words a LeafLab-side failure for the owner. subject is the
// sentence saying what failed; the result never carries paths, prefixes or codes.
func PlainFailureReason(subject string, err error) string {
	var status ServerStatusError
	switch {
	case errors.As(err, &status):
		return fmt.Sprintf("%s LeafLab's server could not send it (error %d). Wait a minute, then try again.", subject, status.Status)
	case errors.Is(err, ErrBadServerResponse):
		return subject + " LeafLab sent back something that could not be read. Try again later."
	case errors.Is(err, ErrPartCheck):
		return subject + " The firmware did not pass its check, so nothing was written to the board. Try again later."
	default:
		return subject + " Check the internet connection, then try again."
	}
}

// PlainBoardReason words a failed read from the connected board.
func PlainBoardReason(subject string) string {
	return subject + " Check the cable and that the board is switched on, then try again."
}

// PreWriteReason words a failure found before any erase or write. Nothing was written to the board.
func PreWriteReason(err error) string {
	if errors.Is(err, ErrNoSpace) {
		return "The board's settings storage is full, so nothing was written to the board."
	}
	return "The firmware or board data could not be prepared, so nothing was written to the board."
}

// PreWriteOutcome is the ending for a failure found before any erase or write. The board is unchanged.
func PreWriteOutcome(err error) OutcomeReport {
	report := OutcomeFor(OutcomeFailed, StepCheckBoard, PreWriteReason(err))
	if errors.Is(err, ErrNoSpace) {
		report.Retry = false
		report.WhatToTry = "Choose Re-enrol from scratch in the danger zone below, then flash again. That erases the whole board, including its sticker password and stored settings."
	} else {
		report.WhatToTry = "Press Flash board again. If it fails the same way, the browser console has the technical detail for LeafLab to check."
	}
	return report
}
