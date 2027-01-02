package ui

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/libs/go/htmxauth"
	"github.com/whale-net/everything/libs/go/htmxui"
)

// TestOperatorPageCallStateLabels checks the three states the operator sees and
// that a never-set state reads as unknown, not as live or ended.
func TestOperatorPageCallStateLabels(t *testing.T) {
	cases := []struct {
		name      string
		state     store.CallState
		wantLabel string
		wantBadge htmxui.BadgeVariant
	}{
		{"requested", store.CallStateRequested, "live", htmxui.BadgeInfo},
		{"dialling", store.CallStateDialling, "live", htmxui.BadgeInfo},
		{"ringing", store.CallStateRinging, "live", htmxui.BadgeInfo},
		{"live", store.CallStateLive, "live", htmxui.BadgeInfo},
		{"may still be live", store.CallStateMayStillBeLive, "may still be live", htmxui.BadgeWarning},
		{"ended", store.CallStateEnded, "ended", htmxui.BadgeNeutral},
		{"empty", store.CallState(""), "unknown", htmxui.BadgeNeutral},
		{"unrecognised", store.CallState("something_new"), "unknown", htmxui.BadgeNeutral},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			label, badge := callStateView(c.state)
			if label != c.wantLabel || badge != c.wantBadge {
				t.Fatalf("callStateView(%q) = (%q, %q), want (%q, %q)", c.state, label, badge, c.wantLabel, c.wantBadge)
			}
		})
	}
}

// TestOperatorPageCallRowsKeepUnknowns checks every optional field the page
// shows reads as unknown when the store has nothing for it, and as its value
// when it does.
func TestOperatorPageCallRowsKeepUnknowns(t *testing.T) {
	tester := store.Identity{Iss: operatorPageTestIssuer, Sub: "tester-rows"}
	requested := time.Date(2027, 1, 2, 8, 0, 0, 0, time.UTC)
	ringing := requested.Add(5 * time.Second)
	pickedUp := requested.Add(20 * time.Second)
	ended := requested.Add(2 * time.Minute)
	sid := "CArows"
	status := "completed"
	reason := store.ReasonStopAll
	unknown := store.OutcomeUnknown
	completed := store.OutcomeCompleted

	bare := callRows([]store.TestCall{{
		ID: uuid.New(), ActedFor: tester, RoundName: "round-bare",
		State: store.CallStateMayStillBeLive, RequestedAt: requested,
	}})
	if len(bare) != 1 {
		t.Fatalf("bare rows = %d, want 1", len(bare))
	}
	got := bare[0]
	for _, f := range []struct {
		name string
		val  string
	}{
		{"ringing", got.RingingAt},
		{"picked up", got.PickedUpAt},
		{"ended", got.EndedAt},
		{"outcome", got.Outcome},
		{"reason", got.Reason},
		{"twilio id", got.TwilioSID},
		{"twilio status", got.TwilioStatus},
	} {
		if f.val != "" {
			t.Errorf("bare call %s = %q, want empty so the page reads unknown", f.name, f.val)
		}
	}
	if got.RequestedAt != "2027-01-02 08:00:00 UTC" {
		t.Errorf("bare call requested at = %q", got.RequestedAt)
	}

	full := callRows([]store.TestCall{{
		ID: uuid.New(), ActedFor: tester, RoundName: "round-full",
		State: store.CallStateEnded, RequestedAt: requested,
		RingingAt: &ringing, PickedUpAt: &pickedUp, EndedAt: &ended,
		Outcome: &completed, Reason: &reason, SessionClosed: true,
		TwilioCallSID: &sid, TwilioStatus: &status,
	}})
	if len(full) != 1 {
		t.Fatalf("full rows = %d, want 1", len(full))
	}
	got = full[0]
	if got.StateLabel != "ended" || got.StateBadge != htmxui.BadgeNeutral {
		t.Errorf("full call state = (%q, %q), want ended/neutral", got.StateLabel, got.StateBadge)
	}
	for _, f := range []struct{ name, got, want string }{
		{"ringing", got.RingingAt, "2027-01-02 08:00:05 UTC"},
		{"picked up", got.PickedUpAt, "2027-01-02 08:00:20 UTC"},
		{"ended", got.EndedAt, "2027-01-02 08:02:00 UTC"},
		{"outcome", got.Outcome, string(store.OutcomeCompleted)},
		{"reason", got.Reason, store.ReasonStopAll},
		{"twilio id", got.TwilioSID, sid},
		{"twilio status", got.TwilioStatus, status},
	} {
		if f.got != f.want {
			t.Errorf("full call %s = %q, want %q", f.name, f.got, f.want)
		}
	}
	if !got.SessionClosed {
		t.Error("full call session closed = false, want true")
	}

	// An unknown outcome is stored as its own value and must still read as
	// unknown on the page, never as the word "unknown" spelled a different way.
	unknownOutcome := callRows([]store.TestCall{{
		ID: uuid.New(), ActedFor: tester, State: store.CallStateEnded,
		RequestedAt: requested, EndedAt: &ended, Outcome: &unknown,
	}})
	if unknownOutcome[0].Outcome != "" {
		t.Errorf("unknown outcome = %q, want empty so the page reads unknown", unknownOutcome[0].Outcome)
	}
}

// TestOperatorPageCallListRendersStatesOutcomesAndUnknowns seeds one call per
// state and outcome and checks the rendered call list reads each one, with
// unknown cells spelled "unknown" and the two uncertain states looking apart.
func TestOperatorPageCallListRendersStatesOutcomesAndUnknowns(t *testing.T) {
	rig := newOperatorPageRig(t)
	tester := store.Identity{Iss: operatorPageTestIssuer, Sub: "tester-list"}
	requested := time.Date(2027, 1, 2, 8, 0, 0, 0, time.UTC)
	ringing := requested.Add(5 * time.Second)
	pickedUp := requested.Add(20 * time.Second)
	endedAt := requested.Add(2 * time.Minute)
	sid := "CAstates"
	status := "completed"

	liveID := uuid.New()
	rig.store.seedCall(store.TestCall{
		ID: liveID, ActedFor: tester, RoundName: "round-live",
		State: store.CallStateLive, RequestedAt: requested,
		RingingAt: &ringing, PickedUpAt: &pickedUp,
		TwilioCallSID: &sid, TwilioStatus: &status,
	})
	unclearID := uuid.New()
	rig.store.seedCall(store.TestCall{
		ID: unclearID, ActedFor: tester, RoundName: "round-unclear",
		State: store.CallStateMayStillBeLive, RequestedAt: requested,
	})

	var endedOutcomes []store.Outcome
	for _, o := range []store.Outcome{
		store.OutcomeCompleted, store.OutcomeNoAnswer, store.OutcomeVoicemail,
		store.OutcomeDeclined, store.OutcomeFailed, store.OutcomeCancelled,
	} {
		endedOutcomes = append(endedOutcomes, o)
		outcome := o
		rig.store.seedCall(store.TestCall{
			ID: uuid.New(), ActedFor: tester, RoundName: "round-" + string(o),
			State: store.CallStateEnded, RequestedAt: requested, EndedAt: &endedAt,
			Outcome: &outcome,
		})
	}
	unknownOutcome := store.OutcomeUnknown
	rig.store.seedCall(store.TestCall{
		ID: uuid.New(), ActedFor: tester, RoundName: "round-outcome-unknown",
		State: store.CallStateEnded, RequestedAt: requested, EndedAt: &endedAt,
		Outcome: &unknownOutcome,
	})

	rec := rig.do(t, http.MethodGet, "/", "operator", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	if !strings.Contains(body, `<span class="badge badge-info badge-sm">live</span>`) {
		t.Error("live call does not render with its own info badge label")
	}
	if !strings.Contains(body, `<span class="badge badge-warning badge-sm">may still be live</span>`) {
		t.Error("may still be live does not render with its own warning badge label")
	}
	if !strings.Contains(body, `<span class="badge badge-neutral badge-sm">ended</span>`) {
		t.Error("ended does not render with its own neutral badge label")
	}
	for _, want := range []string{
		"round-live", "round-unclear", "CAstates", "completed",
		"2027-01-02 08:00:05 UTC", "2027-01-02 08:00:20 UTC", "2027-01-02 08:02:00 UTC",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("call list missing %q", want)
		}
	}
	for _, o := range endedOutcomes {
		want := "round-" + string(o)
		if !strings.Contains(body, want) {
			t.Errorf("call list missing ended call %q", want)
		}
		if !strings.Contains(body, string(o)) {
			t.Errorf("call list missing outcome %q", string(o))
		}
	}
	if !strings.Contains(body, "round-outcome-unknown") {
		t.Error("call list missing the ended call whose outcome is unknown")
	}

	// The unclear call has no ringing, picked-up or ended time, no outcome, no
	// reason and no Twilio id or status: each of those cells must say unknown.
	unclearRow := operatorPageTableRow(t, body, "round-unclear")
	if n := strings.Count(unclearRow, ">unknown<"); n != 7 {
		t.Errorf("unclear call unknown cells = %d, want 7 (row %q)", n, unclearRow)
	}
	if strings.Contains(unclearRow, ">0<") || strings.Contains(unclearRow, ">0001-") {
		t.Errorf("unclear call renders a zero time instead of unknown (row %q)", unclearRow)
	}

	// A call that has no store state at all still reads unknown, never blank.
	zero := callRows([]store.TestCall{{ID: uuid.New()}})
	if zero[0].StateLabel != "unknown" {
		t.Errorf("call with no state = %q, want unknown", zero[0].StateLabel)
	}
}

// operatorPageTableRow returns the rendered table row that contains marker.
func operatorPageTableRow(t *testing.T, body, marker string) string {
	t.Helper()
	for _, row := range strings.Split(body, "<tr") {
		if strings.Contains(row, marker) {
			return row
		}
	}
	t.Fatalf("no table row contains %q", marker)
	return ""
}

// TestOperatorPageStopAllActionAlwaysVisible checks the stop-all action is on
// the page whether calling is on or already stopped, and the resume action is
// offered only while calling is stopped.
func TestOperatorPageStopAllActionAlwaysVisible(t *testing.T) {
	for _, stopped := range []bool{false, true} {
		name := "calling on"
		if stopped {
			name = "calling stopped"
		}
		t.Run(name, func(t *testing.T) {
			rig := newOperatorPageRig(t)
			rig.store.stopped = stopped
			rec := rig.do(t, http.MethodGet, "/", "operator", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			body := rec.Body.String()
			if !strings.Contains(body, `action="/calling/stop-all"`) {
				t.Error("stop-all action is not on the page")
			}
			hasResume := strings.Contains(body, `action="/calling/resume"`)
			if stopped && !hasResume {
				t.Error("calling is stopped but there is no way to turn it back on")
			}
			if !stopped && hasResume {
				t.Error("turn-calling-back-on action shown while calling is on")
			}
		})
	}
}

// TestOperatorPageShowsSignedInOperatorName checks the operator's readable
// name from their session is shown where it is available, without any extra
// lookup.
func TestOperatorPageShowsSignedInOperatorName(t *testing.T) {
	rig := newOperatorPageRig(t)
	rec := rig.do(t, http.MethodGet, "/", "operator", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "op-name") {
		t.Error("page does not show the signed-in operator's readable name")
	}
}

// TestOperatorPageIdentityLabelPrefersUsername checks the readable-name pick:
// preferred username, then name, then nothing.
func TestOperatorPageIdentityLabelPrefersUsername(t *testing.T) {
	cases := []struct {
		name string
		user *htmxauth.UserInfo
		want string
	}{
		{"nil user", nil, ""},
		{"preferred username", &htmxauth.UserInfo{PreferredUsername: "op-name", Name: "Op Name"}, "op-name"},
		{"name fallback", &htmxauth.UserInfo{Name: "Op Name"}, "Op Name"},
		{"neither", &htmxauth.UserInfo{}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := identityLabel(c.user); got != c.want {
				t.Fatalf("identityLabel = %q, want %q", got, c.want)
			}
		})
	}
}
