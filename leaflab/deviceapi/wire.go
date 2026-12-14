package main

// Wire shapes for the device-facing API. Versioned by URL prefix (/v1); a
// newer server may only add optional response fields, and unknown request
// fields are ignored, so older firmware keeps working.

// EnrolRequest is the body of POST /v1/enrol.
type EnrolRequest struct {
	DeviceID   string `json:"device_id"`
	Code       string `json:"code"`
	Credential string `json:"credential"` // board-generated; only its hash is stored
}

// EnrolResponse is returned on a successful enrolment.
type EnrolResponse struct {
	BoardID int64 `json:"board_id"`
}

// ErrorResponse carries a generic, non-revealing refusal reason.
type ErrorResponse struct {
	Error string `json:"error"`
}
