package rmq

import "errors"

// PermanentError represents an error that should not be retried
// The consumer retries such a message only RetryPolicy.MaxPermanentAttempts
// times, then dead-letters it.
type PermanentError struct {
	Err error
}

func (e *PermanentError) Error() string {
	return e.Err.Error()
}

func (e *PermanentError) Unwrap() error {
	return e.Err
}

// IsPermanentError checks if an error is a permanent error.
// It uses errors.As to support wrapped errors.
func IsPermanentError(err error) bool {
	var target *PermanentError
	return errors.As(err, &target)
}
