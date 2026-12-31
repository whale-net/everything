package events

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Response contract transcript event kinds. Response progress is committed
// once per correction attempt under a type carrying the attempt number
// (ResponseProgressEventType) so AppendIfAbsent's (session, turn, type)
// identity dedupes retries of the same attempt without collapsing distinct
// attempts. The terminal outcome is committed once per turn as either a
// single accepted assistant_message event (with the outcome embedded in its
// payload) or a response_outcome event holding only the sanitized failure.
const (
	// EventTypeResponseProgress is the prefix for per-attempt correction
	// progress events. Never committed bare -- use
	// ResponseProgressEventType.
	EventTypeResponseProgress = "response_progress"

	// EventTypeResponseOutcome is the terminal sanitized failure event for
	// a turn that exhausted its response contract attempts. Successful
	// enforced turns are represented by one accepted assistant answer
	// instead, never a second response_outcome answer event.
	EventTypeResponseOutcome = "response_outcome"

	// ResponseValidationExhaustedCode is the stable failure code for a turn
	// that exhausted response-contract validation attempts, distinct from
	// configuration and runtime error categories.
	ResponseValidationExhaustedCode = "response_validation_exhausted"

	// responseOutcomePayloadField is the additive JSON key an accepted
	// assistant_message payload carries its structured outcome under. It is
	// ignored by message decoders, so the accepted answer stays a normal
	// transcript message for future model context.
	responseOutcomePayloadField = "response_outcome"

	maxResponseAttemptLimit = 10
)

// ResponseProgress is the transcript payload for a correction attempt. It
// deliberately carries no candidate content or failure detail.
type ResponseProgress struct {
	Attempt      int32 `json:"attempt"`
	AttemptLimit int32 `json:"attempt_limit"`
}

// ResponseFailure is the sanitized exhaustion diagnostic. It never carries
// rejected candidate content or offending values.
type ResponseFailure struct {
	Code         string `json:"code"`
	AttemptsUsed int32  `json:"attempts_used"`
	AttemptLimit int32  `json:"attempt_limit"`
	Path         string `json:"path"`
	Reason       string `json:"reason"`
}

// ResponseOutcome is either the first validated JSON value or a structured
// failure; candidates are never stored in an outcome.
type ResponseOutcome struct {
	AcceptedJSON *string          `json:"accepted_json,omitempty"`
	Failure      *ResponseFailure `json:"failure,omitempty"`
}

// ResponseProgressEventType returns the committed type for one correction
// attempt's progress event.
func ResponseProgressEventType(attempt int32) string {
	return fmt.Sprintf("%s:%d", EventTypeResponseProgress, attempt)
}

// ParseResponseProgressEventType returns the attempt encoded in a
// response_progress:<attempt> event type. ok is false for any other type,
// including the bare prefix and non-positive attempts.
func ParseResponseProgressEventType(eventType string) (attempt int32, ok bool) {
	rest, found := strings.CutPrefix(eventType, EventTypeResponseProgress+":")
	if !found || rest == "" {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 1 {
		return 0, false
	}
	return int32(n), true
}

// IsResponseProgressEventType reports whether eventType is a response
// progress event. The bare prefix is accepted for forward compatibility.
func IsResponseProgressEventType(eventType string) bool {
	if eventType == EventTypeResponseProgress {
		return true
	}
	_, ok := ParseResponseProgressEventType(eventType)
	return ok
}

// AcceptedResponseOutcome builds a successful outcome for validated JSON.
func AcceptedResponseOutcome(acceptedJSON string) ResponseOutcome {
	return ResponseOutcome{AcceptedJSON: &acceptedJSON}
}

// ExhaustedResponseOutcome builds the stable exhaustion failure outcome.
func ExhaustedResponseOutcome(attemptsUsed, attemptLimit int32, path, reason string) ResponseOutcome {
	return ResponseOutcome{Failure: &ResponseFailure{
		Code:         ResponseValidationExhaustedCode,
		AttemptsUsed: attemptsUsed,
		AttemptLimit: attemptLimit,
		Path:         path,
		Reason:       reason,
	}}
}

// IsAccepted reports whether o is a valid successful outcome.
func (o ResponseOutcome) IsAccepted() bool {
	return o.AcceptedJSON != nil && o.Failure == nil && *o.AcceptedJSON != ""
}

// Validate checks the outcome shape without echoing any rejected content.
func (o ResponseOutcome) Validate() error {
	if (o.AcceptedJSON == nil) == (o.Failure == nil) {
		return fmt.Errorf("response outcome must carry exactly one of accepted_json or failure")
	}
	if o.AcceptedJSON != nil {
		if *o.AcceptedJSON == "" {
			return fmt.Errorf("response outcome accepted_json is empty")
		}
		return nil
	}
	f := o.Failure
	if f.Code == "" {
		return fmt.Errorf("response failure code is empty")
	}
	if f.AttemptsUsed < 1 || f.AttemptLimit < 1 || f.AttemptLimit > maxResponseAttemptLimit || f.AttemptsUsed > f.AttemptLimit {
		return fmt.Errorf("response failure attempt counts are invalid")
	}
	if f.Path == "" {
		return fmt.Errorf("response failure path is empty")
	}
	if f.Reason == "" {
		return fmt.Errorf("response failure reason is empty")
	}
	return nil
}

// MarshalPayload returns the event payload for p.
func (p ResponseProgress) MarshalPayload() (json.RawMessage, error) {
	if p.Attempt < 1 || p.AttemptLimit < 1 || p.AttemptLimit > maxResponseAttemptLimit || p.Attempt > p.AttemptLimit {
		return nil, fmt.Errorf("response progress attempt counts are invalid")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("marshal response progress: %w", err)
	}
	return raw, nil
}

// MarshalPayload returns the event payload for o.
func (o ResponseOutcome) MarshalPayload() (json.RawMessage, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	raw, err := json.Marshal(o)
	if err != nil {
		return nil, fmt.Errorf("marshal response outcome: %w", err)
	}
	return raw, nil
}

// AttachResponseOutcome embeds o in an accepted assistant_message payload
// without disturbing its existing fields. The single message event remains
// the accepted answer; the outcome is additive typed metadata, never a
// duplicate answer event.
func AttachResponseOutcome(messagePayload json.RawMessage, o ResponseOutcome) (json.RawMessage, error) {
	if err := o.Validate(); err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(messagePayload, &fields); err != nil {
		return nil, fmt.Errorf("assistant message payload must be a JSON object: %w", err)
	}
	if fields == nil {
		return nil, fmt.Errorf("assistant message payload must be a JSON object")
	}
	rawOutcome, err := json.Marshal(o)
	if err != nil {
		return nil, fmt.Errorf("marshal response outcome: %w", err)
	}
	fields[responseOutcomePayloadField] = rawOutcome
	raw, err := json.Marshal(fields)
	if err != nil {
		return nil, fmt.Errorf("marshal assistant message with outcome: %w", err)
	}
	return raw, nil
}

// EmbeddedResponseOutcome extracts the outcome an accepted assistant_message
// payload carries, if any. malformed or absent metadata returns (zero, false).
func EmbeddedResponseOutcome(payload json.RawMessage) (ResponseOutcome, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return ResponseOutcome{}, false
	}
	raw, ok := fields[responseOutcomePayloadField]
	if !ok {
		return ResponseOutcome{}, false
	}
	var outcome ResponseOutcome
	if err := json.Unmarshal(raw, &outcome); err != nil {
		return ResponseOutcome{}, false
	}
	if err := outcome.Validate(); err != nil {
		return ResponseOutcome{}, false
	}
	return outcome, true
}

// ResponseEventPayload extracts the typed progress or outcome metadata an
// event carries. Exactly one of progress/outcome is ever non-nil. A malformed
// payload yields (zero, false) rather than leaking parser detail.
func ResponseEventPayload(eventType string, payload json.RawMessage) (progress *ResponseProgress, outcome *ResponseOutcome, ok bool) {
	switch {
	case IsResponseProgressEventType(eventType):
		var p ResponseProgress
		if err := json.Unmarshal(payload, &p); err != nil {
			return nil, nil, false
		}
		if attempt, parsed := ParseResponseProgressEventType(eventType); parsed && p.Attempt == 0 {
			p.Attempt = attempt
		}
		if p.Attempt < 1 || p.AttemptLimit < 1 || p.AttemptLimit > maxResponseAttemptLimit || p.Attempt > p.AttemptLimit {
			return nil, nil, false
		}
		return &p, nil, true
	case eventType == EventTypeResponseOutcome:
		var o ResponseOutcome
		if err := json.Unmarshal(payload, &o); err != nil {
			return nil, nil, false
		}
		if err := o.Validate(); err != nil {
			return nil, nil, false
		}
		return nil, &o, true
	case eventType == EventTypeAssistantMessage:
		o, found := EmbeddedResponseOutcome(payload)
		if !found {
			return nil, nil, false
		}
		return nil, &o, true
	default:
		return nil, nil, false
	}
}
