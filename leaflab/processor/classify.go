package main

import (
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/whale-net/everything/libs/go/rmq"
)

// handleTimeout bounds one message so a hung dependency cannot hold the
// consumer's only in-flight slot; the timeout is retryable.
const handleTimeout = 30 * time.Second

// processorRetryPolicy gives a never-succeeding message a few spaced attempts
// before it is dead-lettered; everything else is retried until it succeeds.
var processorRetryPolicy = rmq.RetryPolicy{
	MaxPermanentAttempts: 5,
	MinDelay:             time.Second,
	MaxDelay:             30 * time.Second,
}

// errUnknownConfigVersion is an ack for a config version that was never recorded.
var errUnknownConfigVersion = errors.New("no matching row")

// classifyErr marks errors that redelivery cannot fix as permanent. Anything
// not recognised stays retryable, so it is never discarded.
func classifyErr(err error) error {
	if err == nil || rmq.IsPermanentError(err) {
		return err
	}
	var pgErr *pgconn.PgError
	// SQLSTATE class 23 is an integrity constraint violation.
	constraint := errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "23")
	if constraint || errors.Is(err, errUnknownConfigVersion) {
		return &rmq.PermanentError{Err: err}
	}
	return err
}

// preferRetryable picks which of a message's failures to report, so that one
// permanent failure never gets a retryable one discarded with it.
func preferRetryable(kept, next error) error {
	if kept == nil || (rmq.IsPermanentError(classifyErr(kept)) && !rmq.IsPermanentError(classifyErr(next))) {
		return next
	}
	return kept
}
