package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"strings"
	"syscall"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/whale-net/everything/libs/go/rmq"
)

func TestClassifyErr(t *testing.T) {
	pgErr := func(code string) error {
		return fmt.Errorf("board b: sensor %q: %w", "s", &pgconn.PgError{Code: code})
	}
	for _, tc := range []struct {
		name      string
		err       error
		permanent bool
	}{
		{"unique violation", pgErr("23505"), true},
		{"foreign key violation", pgErr("23503"), true},
		{"check violation", pgErr("23514"), true},
		{"not null violation", pgErr("23502"), true},
		{"ack for unrecorded version", fmt.Errorf("ack: %w", errUnknownConfigVersion), true},
		{"already permanent", &rmq.PermanentError{Err: errors.New("cannot decode")}, true},
		{"serialization failure", pgErr("40001"), false},
		{"deadlock", pgErr("40P01"), false},
		{"connection failure", pgErr("08006"), false},
		{"server shutting down", pgErr("57P01"), false},
		{"too many connections", pgErr("53300"), false},
		{"connection refused", &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}, false},
		{"timeout", fmt.Errorf("upsert: %w", context.DeadlineExceeded), false},
		{"unknown", errors.New("something else"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyErr(tc.err)
			if rmq.IsPermanentError(got) != tc.permanent {
				t.Errorf("classifyErr(%v) permanent = %v, want %v", tc.err, !tc.permanent, tc.permanent)
			}
			if !errors.Is(got, tc.err) {
				t.Errorf("classifyErr(%v) = %v, lost the cause", tc.err, got)
			}
		})
	}
	if classifyErr(nil) != nil {
		t.Error("classifyErr(nil) != nil")
	}
}

func TestPreferRetryableKeepsTheRetryableFailure(t *testing.T) {
	permanent := &pgconn.PgError{Code: "23505"}
	transient := errors.New("connection reset")
	if got := preferRetryable(permanent, transient); got != transient {
		t.Errorf("permanent then transient = %v, want the transient one", got)
	}
	if got := preferRetryable(transient, permanent); got != transient {
		t.Errorf("transient then permanent = %v, want the transient one", got)
	}
}

// Every board route rejects an undecodable payload permanently, naming the board.
func TestHandle_UndecodablePayloadIsPermanent(t *testing.T) {
	h := newTestHandler(&stubRepo{})
	h.logger = slog.New(slog.DiscardHandler)
	h.cache.Set("boardx", "lux", SensorInfo{SensorID: 1})

	for _, suffix := range []string{"manifest", "sensor.lux", "firmware.report", "config", "config.ack"} {
		err := h.Handle(context.Background(), rmq.Message{RoutingKey: "leaflab.boardx." + suffix, Body: []byte{0xff}})
		if !rmq.IsPermanentError(err) {
			t.Errorf("%s: err = %v, want a permanent error", suffix, err)
			continue
		}
		if !strings.Contains(err.Error(), "boardx") {
			t.Errorf("%s: err %q does not name the board", suffix, err)
		}
	}
}
