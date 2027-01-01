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
