package browserflash

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestProvisioningChangesWiFiRequirements(t *testing.T) {
	cases := []struct {
		name     string
		board    Board
		mode     Mode
		input    ProvisioningInput
		wantErr  string
		wantKeys bool
	}{
		{
			name:    "routine without stored wifi needs network name",
			board:   Board{HasCredential: true},
			mode:    ModeRoutine,
			input:   ProvisioningInput{WiFiPassword: "pw"},
			wantErr: "network name",
		},
		{
			name:    "routine without stored wifi needs password",
			board:   Board{HasCredential: true},
			mode:    ModeRoutine,
			input:   ProvisioningInput{WiFiSSID: "Net"},
			wantErr: "password",
		},
		{
			name:    "routine rejects whitespace network name",
			board:   Board{},
			mode:    ModeRoutine,
			input:   ProvisioningInput{WiFiSSID: "   ", WiFiPassword: "pw"},
			wantErr: "network name",
		},
		{
			name:    "routine rejects whitespace password",
			board:   Board{},
			mode:    ModeRoutine,
			input:   ProvisioningInput{WiFiSSID: "Net", WiFiPassword: "  \t"},
			wantErr: "password",
		},
		{
			name:  "routine with stored wifi allows blank wifi",
			board: Board{HasStoredWifi: true},
			mode:  ModeRoutine,
		},
		{
			name:    "reenrol always requires wifi",
			board:   Board{HasStoredWifi: true, HasIdentity: true, HasCredential: true},
			mode:    ModeReenrol,
			input:   ProvisioningInput{},
			wantErr: "network name",
		},
		{
			name:  "reenrol accepts complete wifi",
			board: Board{HasStoredWifi: true, HasIdentity: true, HasCredential: true},
			mode:  ModeReenrol,
			input: ProvisioningInput{WiFiSSID: "FreshNet", WiFiPassword: "fresh-pw"},
			wantKeys: true,
		},
		{
			name:    "new board without stored wifi requires wifi",
			board:   Board{},
			mode:    ModeNewBoard,
			input:   ProvisioningInput{},
			wantErr: "network name",
		},
		{
			name:     "new board with complete wifi is accepted",
			board:    Board{},
			mode:     ModeNewBoard,
			input:    ProvisioningInput{WiFiSSID: "FreshNet", WiFiPassword: "fresh-pw"},
			wantKeys: true,
		},
		{
			name:    "unknown mode is rejected",
			board:   Board{HasStoredWifi: true},
			mode:    Mode("unknown"),
			input:   ProvisioningInput{},
			wantErr: "unknown mode",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ProvisioningChanges(tc.board, tc.mode, tc.input)
			if tc.wantErr != "" {
				if err == nil {
					t.Fatalf("ProvisioningChanges succeeded, want error containing %q", tc.wantErr)
				}
				if !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want it to mention %q", err, tc.wantErr)
				}
				if got != nil {
					t.Fatalf("changes on error = %v, want nil", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ProvisioningChanges: %v", err)
			}
			if tc.wantKeys {
				if _, ok := got[KeyWiFiSSID]; !ok {
					t.Errorf("wifi_ssid not set in %v", got)
				}
				if _, ok := got[KeyWiFiPassword]; !ok {
					t.Errorf("wifi_pass not set in %v", got)
				}
			}
		})
	}
}

func TestProvisioningChangesSetsAndClearsOverrides(t *testing.T) {
	got, err := ProvisioningChanges(Board{HasStoredWifi: true}, ModeRoutine, ProvisioningInput{
		WiFiSSID:     "  Greenhouse  ",
		WiFiPassword: "pass with spaces ",
		Overrides: ProvisioningOverrides{
			APIHost:  OptionalSetting{Value: " api.example "},
			MQTTHost: OptionalSetting{Clear: true},
			MQTTPort: OptionalSetting{Value: "8883"},
			MQTTTLS:  OptionalSetting{Value: "true"},
			DevOTA:   OptionalSetting{Clear: true},
		},
	})
	if err != nil {
		t.Fatalf("ProvisioningChanges: %v", err)
	}
	want := map[string]*string{
		KeyWiFiSSID:     strPtr("Greenhouse"),
		KeyWiFiPassword: strPtr("pass with spaces "),
		KeyAPIHost:      strPtr("api.example"),
		KeyMQTTHost:     nil,
		KeyMQTTPort:     strPtr("8883"),
		KeyMQTTTLS:      strPtr("true"),
		KeyDevOTA:       nil,
	}
	if len(got) != len(want) {
		t.Fatalf("changes = %v, want %d entries", got, len(want))
	}
	for key, wantVal := range want {
		val, ok := got[key]
		if !ok {
			t.Errorf("missing key %q", key)
			continue
		}
		if wantVal == nil {
			if val != nil {
				t.Errorf("%s = %q, want cleared", key, *val)
			}
			continue
		}
		if val == nil || *val != *wantVal {
			t.Errorf("%s = %v, want %q", key, val, *wantVal)
		}
	}
}

func TestProvisioningChangesBlankOverridesKeepStoredValues(t *testing.T) {
	got, err := ProvisioningChanges(Board{HasStoredWifi: true}, ModeRoutine, ProvisioningInput{
		Overrides: ProvisioningOverrides{
			APIHost:  OptionalSetting{Value: "   "},
			MQTTHost: OptionalSetting{},
			MQTTPort: OptionalSetting{},
			MQTTTLS:  OptionalSetting{},
			DevOTA:   OptionalSetting{},
		},
	})
	if err != nil {
		t.Fatalf("ProvisioningChanges: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("blank overrides produced changes %v, want none", got)
	}
}

func TestProvisioningChangesRejectsSetAndClearOverride(t *testing.T) {
	cases := []struct {
		key string
		set func(*ProvisioningOverrides)
	}{
		{KeyAPIHost, func(o *ProvisioningOverrides) { o.APIHost = OptionalSetting{Value: "x", Clear: true} }},
		{KeyMQTTHost, func(o *ProvisioningOverrides) { o.MQTTHost = OptionalSetting{Value: "x", Clear: true} }},
		{KeyMQTTPort, func(o *ProvisioningOverrides) { o.MQTTPort = OptionalSetting{Value: "x", Clear: true} }},
		{KeyMQTTTLS, func(o *ProvisioningOverrides) { o.MQTTTLS = OptionalSetting{Value: "x", Clear: true} }},
		{KeyDevOTA, func(o *ProvisioningOverrides) { o.DevOTA = OptionalSetting{Value: "x", Clear: true} }},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			var overrides ProvisioningOverrides
			tc.set(&overrides)
			_, err := ProvisioningChanges(Board{HasStoredWifi: true}, ModeRoutine, ProvisioningInput{Overrides: overrides})
			if err == nil {
				t.Fatalf("ProvisioningChanges accepted %s both set and cleared", tc.key)
			}
			if !strings.Contains(err.Error(), tc.key) {
				t.Errorf("error = %v, want it to name %s", err, tc.key)
			}
		})
	}
}

func TestProvisioningPayloadJSONMatchesAdapterShape(t *testing.T) {
	payload := `{
		"wifi_ssid": "Greenhouse",
		"wifi_password": "pw123",
		"overrides": {
			"api_host": {"value": "api.example", "clear": false},
			"mqtt_host": {"value": "", "clear": true},
			"mqtt_port": {"value": "8883", "clear": false},
			"mqtt_tls": {"value": "true", "clear": false},
			"dev_ota": {"value": "1", "clear": false}
		}
	}`
	var got ProvisioningInput
	if err := json.Unmarshal([]byte(payload), &got); err != nil {
		t.Fatalf("unmarshal adapter payload: %v", err)
	}
	if got.WiFiSSID != "Greenhouse" || got.WiFiPassword != "pw123" {
		t.Errorf("wi-fi = %q/%q", got.WiFiSSID, got.WiFiPassword)
	}
	if got.Overrides.APIHost.Value != "api.example" || got.Overrides.APIHost.Clear {
		t.Errorf("api_host = %+v", got.Overrides.APIHost)
	}
	if !got.Overrides.MQTTHost.Clear || got.Overrides.MQTTHost.Value != "" {
		t.Errorf("mqtt_host = %+v, want clear", got.Overrides.MQTTHost)
	}
	if got.Overrides.MQTTPort.Value != "8883" || got.Overrides.MQTTTLS.Value != "true" || got.Overrides.DevOTA.Value != "1" {
		t.Errorf("other overrides = %+v", got.Overrides)
	}
}

func TestKeepsCredentialAndNeedsEnrolmentCode(t *testing.T) {
	withCredential := Board{HasCredential: true}
	cases := []struct {
		name  string
		guard WriteGuard
		mode  Mode
		keeps bool
	}{
		{
			name:  "routine with stored credential and current owner keeps credential",
			guard: WriteGuard{Board: withCredential, HasCurrentOwnerAndValidCredential: true},
			mode:  ModeRoutine,
			keeps: true,
		},
		{
			name:  "routine without stored credential needs a code",
			guard: WriteGuard{HasCurrentOwnerAndValidCredential: true},
			mode:  ModeRoutine,
		},
		{
			name:  "routine without current owner and valid credential needs a code",
			guard: WriteGuard{Board: withCredential},
			mode:  ModeRoutine,
		},
		{
			name:  "reenrol needs a code even with stored credential",
			guard: WriteGuard{Board: withCredential, HasCurrentOwnerAndValidCredential: true},
			mode:  ModeReenrol,
		},
		{
			name:  "new board needs a code even with stored credential",
			guard: WriteGuard{Board: withCredential, HasCurrentOwnerAndValidCredential: true},
			mode:  ModeNewBoard,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := KeepsCredential(tc.guard, tc.mode); got != tc.keeps {
				t.Errorf("KeepsCredential = %v, want %v", got, tc.keeps)
			}
			if got := NeedsEnrolmentCode(tc.guard, tc.mode); got == tc.keeps {
				t.Errorf("NeedsEnrolmentCode = %v, want %v", got, !tc.keeps)
			}
		})
	}
}

func TestWithEnrolmentCode(t *testing.T) {
	got := WithEnrolmentCode(Changes{KeyWiFiSSID: strPtr("Net")}, "  CODE-123  ")
	if val := got[KeyEnrolCode]; val == nil || *val != "CODE-123" {
		t.Fatalf("enrol_code = %v, want CODE-123", val)
	}
	if val := got[KeyWiFiSSID]; val == nil || *val != "Net" {
		t.Fatalf("wifi_ssid = %v, want existing change preserved", val)
	}

	if got := WithEnrolmentCode(nil, "   "); len(got) != 0 {
		t.Fatalf("blank enrolment code produced changes %v, want none", got)
	}

	got = WithEnrolmentCode(Changes{KeyEnrolCode: strPtr("OLD-CODE")}, "NEW-CODE")
	if val := got[KeyEnrolCode]; val == nil || *val != "NEW-CODE" {
		t.Fatalf("retry enrol_code = %v, want NEW-CODE", val)
	}
}

func TestProvisioningChangesApplyToBoardNVS(t *testing.T) {
	boardNVS := fixture(t, "board_nvs.bin")
	blankIdentity := bytes.Repeat([]byte{0xFF}, IdentityPartitionSize)
	board, err := ParseBoard(boardNVS, blankIdentity)
	if err != nil {
		t.Fatalf("ParseBoard: %v", err)
	}
	if !board.HasStoredWifi {
		t.Fatalf("fixture board has no stored wifi: %+v", board)
	}

	changes, err := ProvisioningChanges(board, ModeRoutine, ProvisioningInput{
		Overrides: ProvisioningOverrides{
			APIHost:  OptionalSetting{Clear: true},
			MQTTHost: OptionalSetting{Value: "mqtt.example"},
			MQTTPort: OptionalSetting{Value: "8883"},
			DevOTA:   OptionalSetting{Clear: true},
		},
	})
	if err != nil {
		t.Fatalf("ProvisioningChanges: %v", err)
	}
	changes = WithEnrolmentCode(changes, "FRESH-ENROL-1")

	plan, err := Plan(ModeRoutine, testFlashSet(), PlanOptions{NVS: boardNVS, Settings: changes})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	updated := append([]byte(nil), boardNVS...)
	for _, seg := range plan.Segments {
		if seg.Offset >= NVSPartitionOffset && seg.Offset < NVSPartitionOffset+NVSPartitionSize {
			copy(updated[int(seg.Offset-NVSPartitionOffset):], seg.Data)
		}
	}
	st, err := parseNVS(updated)
	if err != nil {
		t.Fatalf("parse updated NVS: %v", err)
	}
	if _, ok := st.lookup("creds", KeyAPIHost); ok {
		t.Errorf("api_host was not cleared")
	}
	if _, ok := st.lookup("update", KeyDevOTA); ok {
		t.Errorf("dev_ota was not cleared")
	}
	if v, ok := st.strValue("creds", KeyMQTTHost); !ok || v != "mqtt.example" {
		t.Errorf("creds/mqtt_host = %q, %v; want mqtt.example", v, ok)
	}
	if v, ok := st.strValue("creds", KeyMQTTPort); !ok || v != "8883" {
		t.Errorf("creds/mqtt_port = %q, %v; want 8883", v, ok)
	}
	if v, ok := st.strValue("creds", KeyWiFiSSID); !ok || v != "OldNet" {
		t.Errorf("creds/wifi_ssid = %q, %v; want stored OldNet kept", v, ok)
	}
	if v, ok := st.strValue("creds", KeyWiFiPassword); !ok || v != "secret" {
		t.Errorf("creds/wifi_pass = %q, %v; want stored secret kept", v, ok)
	}
	if v, ok := st.strValue("creds", KeyEnrolCode); !ok || v != "FRESH-ENROL-1" {
		t.Errorf("creds/enrol_code = %q, %v; want FRESH-ENROL-1", v, ok)
	}
	if _, ok := st.lookup("config", "device_cfg"); !ok {
		t.Errorf("routine flash dropped stored sensor config")
	}
}

// TestSettingsErrorOutcomeWording checks each flash-form settings error is a SettingsError
// whose reason names the field as the form labels it, with an outcome that asks for a
// correction and no cable advice or internal prefix.
func TestSettingsErrorOutcomeWording(t *testing.T) {
	cases := []struct {
		name  string
		board Board
		mode  Mode
		input ProvisioningInput
		want  string
	}{
		{
			name:  "missing network name",
			board: Board{},
			mode:  ModeNewBoard,
			input: ProvisioningInput{WiFiPassword: "pw"},
			want:  "Enter the Wi-Fi network name (SSID).",
		},
		{
			name:  "missing password",
			board: Board{},
			mode:  ModeNewBoard,
			input: ProvisioningInput{WiFiSSID: "Net"},
			want:  "Enter the Wi-Fi password.",
		},
		{
			name:  "set and cleared api_host",
			board: Board{HasStoredWifi: true},
			mode:  ModeRoutine,
			input: ProvisioningInput{Overrides: ProvisioningOverrides{APIHost: OptionalSetting{Value: "x", Clear: true}}},
			want:  "api_host has a value and Clear stored api_host is ticked.",
		},
		{
			name:  "set and cleared mqtt_port",
			board: Board{HasStoredWifi: true},
			mode:  ModeRoutine,
			input: ProvisioningInput{Overrides: ProvisioningOverrides{MQTTPort: OptionalSetting{Value: "1883", Clear: true}}},
			want:  "mqtt_port has a value and Clear stored mqtt_port is ticked.",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ProvisioningChanges(tc.board, tc.mode, tc.input)
			var settingsErr *SettingsError
			if !errors.As(err, &settingsErr) {
				t.Fatalf("error = %v (%T), want *SettingsError", err, err)
			}
			if !strings.Contains(settingsErr.Message, tc.want) {
				t.Errorf("message = %q, want it to contain %q", settingsErr.Message, tc.want)
			}
			if strings.Contains(settingsErr.Message, "browserflash:") {
				t.Errorf("message %q carries the internal prefix", settingsErr.Message)
			}

			out := SettingsOutcome(settingsErr.Message)
			if out.Outcome != OutcomeRefused || out.Retry {
				t.Errorf("outcome = %q retry=%v, want refused with no retry", out.Outcome, out.Retry)
			}
			if out.Reason != settingsErr.Message {
				t.Errorf("reason = %q, want %q", out.Reason, settingsErr.Message)
			}
			if !strings.Contains(out.WhatToTry, "click Flash board again") {
				t.Errorf("what_to_try = %q, want a Flash board again instruction", out.WhatToTry)
			}
			for _, banned := range []string{"cable", "Try again", "Retry", "browserflash:"} {
				if strings.Contains(out.WhatToTry+out.Reason, banned) {
					t.Errorf("outcome carries %q: %+v", banned, out)
				}
			}
		})
	}
}

// TestProvisioningChangesRejectsOverLongValueAsSettingsError checks an over-long Wi-Fi password is a named settings error before any enrolment code is requested.
func TestProvisioningChangesRejectsOverLongValueAsSettingsError(t *testing.T) {
	board := Board{HasStoredWifi: true}
	_, err := ProvisioningChanges(board, ModeRoutine, ProvisioningInput{
		WiFiPassword: strings.Repeat("p", 5000),
	})
	var settingsErr *SettingsError
	if !errors.As(err, &settingsErr) {
		t.Fatalf("err = %v, want a SettingsError", err)
	}
	if !strings.Contains(settingsErr.Message, "Wi-Fi password") || !strings.Contains(settingsErr.Message, "too long") {
		t.Fatalf("message = %q, want it to name the Wi-Fi password and say it is too long", settingsErr.Message)
	}

	_, err = ProvisioningChanges(board, ModeRoutine, ProvisioningInput{
		Overrides: ProvisioningOverrides{APIHost: OptionalSetting{Value: strings.Repeat("h", 5000)}},
	})
	if !errors.As(err, &settingsErr) || !strings.Contains(settingsErr.Message, "api_host") {
		t.Fatalf("override err = %v, want a SettingsError naming api_host", err)
	}

	changes, err := ProvisioningChanges(board, ModeRoutine, ProvisioningInput{
		WiFiPassword: strings.Repeat("p", 63),
	})
	if err != nil || changes[KeyWiFiPassword] == nil {
		t.Fatalf("63-character password: changes=%v err=%v, want accepted", changes, err)
	}
}
