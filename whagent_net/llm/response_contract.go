package llm

// ResponseMode selects how a provider response is delivered for one request.
// Buffered generation returns one complete response with no incremental
// deltas, which is what response-contract enforcement requires: a candidate
// cannot be published until it has been validated locally.
type ResponseMode string

const (
	// ResponseModeDefault preserves the caller's existing behavior.
	ResponseModeDefault ResponseMode = ""
	// ResponseModeBuffered requests a complete, non-streaming response.
	ResponseModeBuffered ResponseMode = "buffered"
)

// Buffered reports whether the mode requires a complete response before any
// content is exposed.
func (m ResponseMode) Buffered() bool {
	return m == ResponseModeBuffered
}

// validateResponseMode rejects unknown modes so an enforcement caller cannot
// silently fall back to streaming behavior.
func validateResponseMode(m ResponseMode) error {
	switch m {
	case ResponseModeDefault, ResponseModeBuffered:
		return nil
	default:
		return &unsupportedResponseModeError{Mode: m}
	}
}

type unsupportedResponseModeError struct {
	Mode ResponseMode
}

func (e *unsupportedResponseModeError) Error() string {
	return "llm: unsupported response mode " + string(e.Mode)
}
