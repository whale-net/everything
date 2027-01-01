package browserflash

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Provisioning keys written into the board's default NVS partition. Every key
// lives in the creds namespace except dev_ota, which lives in update.
const (
	KeyWiFiSSID     = "wifi_ssid"
	KeyWiFiPassword = "wifi_pass"
	KeyAPIHost      = "api_host"
	KeyMQTTHost     = "mqtt_host"
	KeyMQTTPort     = "mqtt_port"
	KeyMQTTTLS      = "mqtt_tls"
	KeyDevOTA       = "dev_ota"
	KeyEnrolCode    = "enrol_code"
)

// OptionalSetting is one optional provisioning override from the flash form.
// An empty Value leaves the stored setting alone; Clear removes it.
type OptionalSetting struct {
	Value string `json:"value"`
	Clear bool   `json:"clear"`
}

// ProvisioningOverrides are the provisioning portal's optional overrides.
type ProvisioningOverrides struct {
	APIHost  OptionalSetting `json:"api_host"`
	MQTTHost OptionalSetting `json:"mqtt_host"`
	MQTTPort OptionalSetting `json:"mqtt_port"`
	MQTTTLS  OptionalSetting `json:"mqtt_tls"`
	DevOTA   OptionalSetting `json:"dev_ota"`
}

// SettingsOutcome is the ending for a flash form setting that needs correcting.
// Nothing is written, the board is safe to unplug, and the form stays usable.
func SettingsOutcome(reason string) OutcomeReport {
	return OutcomeReport{
		Outcome:      OutcomeRefused,
		Headline:     "Refused while checking the settings",
		Reason:       reason,
		SafeToUnplug: true,
		Safety:       safetyText(true),
		WhatToTry:    "Correct the setting above, then click Flash board again.",
	}
}

// SettingsError is a flash form setting the owner must correct before any write.
// Message names the field as the form labels it.
type SettingsError struct {
	Message string
}

func (e *SettingsError) Error() string {
	return e.Message
}

// ProvisioningInput is the Wi-Fi and override input from the flash form. It
// travels only into the wasm/serial path and is never sent to LeafLab.
type ProvisioningInput struct {
	WiFiSSID     string                `json:"wifi_ssid"`
	WiFiPassword string                `json:"wifi_password"`
	Overrides    ProvisioningOverrides `json:"overrides"`
}

// EnrolmentCode is a freshly issued one-time code for the flashing user.
type EnrolmentCode struct {
	Code      string
	ExpiresAt time.Time
}

// EnrolmentCodeIssuer requests a fresh one-time code from LeafLab immediately
// before a write.
type EnrolmentCodeIssuer interface {
	IssueEnrolmentCode(ctx context.Context) (EnrolmentCode, error)
}

// settingTooLong reports whether value cannot be stored as one NVS string in a single page.
func settingTooLong(key, value string) bool {
	entries, err := strEntries(1, key, value)
	return err != nil || len(entries)/NVSEntrySize+1 > NVSMaxEntries
}

// settingTooLongError names the form field whose value is too long for the board's settings storage.
func settingTooLongError(label string) error {
	return &SettingsError{Message: fmt.Sprintf("The %s is too long to store on the board. Shorten it, then click Flash board again.", label)}
}

// WiFiRequired reports whether the form must ask for Wi-Fi: the board has no
// stored network, or the flash re-enrols it from scratch.
func WiFiRequired(board Board, mode Mode) bool {
	return !board.HasStoredWifi || mode == ModeReenrol
}

// KeepsCredential reports whether this flash leaves the board's device
// credential in place while LeafLab holds a current owner and valid
// credential for it, so no enrolment code is needed.
func KeepsCredential(guard WriteGuard, mode Mode) bool {
	return mode == ModeRoutine && guard.Board.HasCredential && guard.HasCurrentOwnerAndValidCredential
}

// NeedsEnrolmentCode reports whether the flow must fetch a fresh enrolment
// code just before writing.
func NeedsEnrolmentCode(guard WriteGuard, mode Mode) bool {
	return !KeepsCredential(guard, mode)
}

// WithEnrolmentCode adds the one-time code to the NVS changes.
func WithEnrolmentCode(changes Changes, code string) Changes {
	if changes == nil {
		changes = Changes{}
	}
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return changes
	}
	changes[KeyEnrolCode] = &trimmed
	return changes
}

// ProvisioningChanges builds the NVS changes for the form input. Blank
// optional fields keep the stored value and Clear removes it; Wi-Fi is
// required when the board has no stored network or after re-enrolling.
func ProvisioningChanges(board Board, mode Mode, input ProvisioningInput) (Changes, error) {
	switch mode {
	case ModeRoutine, ModeNewBoard, ModeReenrol:
	default:
		return nil, fmt.Errorf("browserflash: unknown mode %q", mode)
	}

	changes := Changes{}
	ssid := strings.TrimSpace(input.WiFiSSID)
	password := input.WiFiPassword
	if WiFiRequired(board, mode) {
		if ssid == "" {
			return nil, &SettingsError{Message: "Enter the Wi-Fi network name (SSID)."}
		}
		if strings.TrimSpace(password) == "" {
			return nil, &SettingsError{Message: "Enter the Wi-Fi password."}
		}
	}
	if ssid != "" {
		if settingTooLong(KeyWiFiSSID, ssid) {
			return nil, settingTooLongError("Wi-Fi network name (SSID)")
		}
		changes[KeyWiFiSSID] = &ssid
	}
	if password != "" {
		if settingTooLong(KeyWiFiPassword, password) {
			return nil, settingTooLongError("Wi-Fi password")
		}
		changes[KeyWiFiPassword] = &password
	}

	overrides := []struct {
		key     string
		setting OptionalSetting
	}{
		{KeyAPIHost, input.Overrides.APIHost},
		{KeyMQTTHost, input.Overrides.MQTTHost},
		{KeyMQTTPort, input.Overrides.MQTTPort},
		{KeyMQTTTLS, input.Overrides.MQTTTLS},
		{KeyDevOTA, input.Overrides.DevOTA},
	}
	for _, override := range overrides {
		value := strings.TrimSpace(override.setting.Value)
		if override.setting.Clear {
			if value != "" {
				return nil, &SettingsError{Message: fmt.Sprintf("%s has a value and Clear stored %s is ticked. Empty the field or untick Clear.", override.key, override.key)}
			}
			changes[override.key] = nil
			continue
		}
		if value != "" {
			if settingTooLong(override.key, value) {
				return nil, settingTooLongError(override.key)
			}
			changes[override.key] = &value
		}
	}
	return changes, nil
}
