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

// ReplaceCredentialRequest is the body of POST /v1/credential/replace.
type ReplaceCredentialRequest struct {
	DeviceID      string `json:"device_id"`
	Credential    string `json:"credential"`     // the current credential
	NewCredential string `json:"new_credential"` // board-generated; only its hash is stored
}

// ErrorResponse carries a generic, non-revealing refusal reason.
type ErrorResponse struct {
	Error string `json:"error"`
}

// TokenRequest is the body of POST /v1/token.
type TokenRequest struct {
	DeviceID   string `json:"device_id"`
	Credential string `json:"credential"`
}

// TokenResponse carries the broker login. Offer is omitted unless a
// firmware offer is queued or a release is approved. The MQTT broker endpoint
// fields are omitted unless the service is configured to advertise one.
type TokenResponse struct {
	Username  string         `json:"username"`
	ClientID  string         `json:"client_id"`
	Password  string         `json:"password"` // the JWT
	ExpiresAt int64          `json:"expires_at"`
	Offer     *OfferResponse `json:"offer,omitempty"`
	MQTTHost  string         `json:"mqtt_host,omitempty"`
	MQTTPort  *int           `json:"mqtt_port,omitempty"`
	MQTTTLS   *bool          `json:"mqtt_tls,omitempty"`
}

// OfferResponse is a firmware offer. URL is short-lived and secret.
type OfferResponse struct {
	Build        int64  `json:"build"`
	SHA256       string `json:"sha256"`
	Size         int64  `json:"size"`
	URL          string `json:"url"`
	URLExpiresAt int64  `json:"url_expires_at"`
}
