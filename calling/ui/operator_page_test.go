package ui

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/calling/callend"
	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/libs/go/htmxauth"
)

func TestOperatorPageIsOperatorRoleCheck(t *testing.T) {
	cases := []struct {
		name string
		user *htmxauth.UserInfo
		role string
		want bool
	}{
		{"no user", nil, DefaultOperatorRole, false},
		{"roles absent", &htmxauth.UserInfo{Sub: "a", Roles: nil}, DefaultOperatorRole, false},
		{"roles empty", &htmxauth.UserInfo{Sub: "a", Roles: []string{}}, DefaultOperatorRole, false},
		{"other role", &htmxauth.UserInfo{Sub: "a", Roles: []string{"viewer"}}, DefaultOperatorRole, false},
		{"role suffix only", &htmxauth.UserInfo{Sub: "a", Roles: []string{"calling-operator-extra"}}, DefaultOperatorRole, false},
		{"default role", &htmxauth.UserInfo{Sub: "a", Roles: []string{DefaultOperatorRole}}, DefaultOperatorRole, true},
		{"custom role", &htmxauth.UserInfo{Sub: "a", Roles: []string{"custom-op"}}, "custom-op", true},
		{"all roles sentinel", &htmxauth.UserInfo{Sub: "a", Roles: []string{"*"}}, "custom-op", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsOperator(c.user, c.role); got != c.want {
				t.Fatalf("IsOperator(%+v, %q) = %v, want %v", c.user, c.role, got, c.want)
			}
		})
	}
}

func TestOperatorPageEveryRouteRefusesWithoutOperator(t *testing.T) {
	if len(routeTable) == 0 {
		t.Fatal("routeTable is empty")
	}
	cases := []struct {
		name       string
		session    string
		wantStatus int
	}{
		{"no sign-in", "", http.StatusSeeOther},
		{"viewer role", "viewer", http.StatusForbidden},
		{"admin role", "admin", http.StatusForbidden},
		{"roles absent", "noroles", http.StatusForbidden},
		{"roles empty", "empty", http.StatusForbidden},
	}
	for _, rt := range routeTable {
		for _, c := range cases {
			t.Run(rt.Method+" "+rt.Path+" "+c.name, func(t *testing.T) {
				rig := newOperatorPageRig(t)
				rec := rig.do(t, rt.Method, operatorPagePathFor(rt), c.session, nil)
				if rec.Code != c.wantStatus {
					t.Fatalf("status = %d, want %d (body %q)", rec.Code, c.wantStatus, rec.Body.String())
				}
				if c.wantStatus == http.StatusSeeOther {
					if loc := rec.Header().Get("Location"); !strings.HasPrefix(loc, "/auth/login") {
						t.Errorf("Location = %q, want sign-in redirect", loc)
					}
				}
				operatorPageAssertQuiet(t, rig)
			})
		}
	}
}

func TestOperatorPageOperatorReachesEveryRoute(t *testing.T) {
	if len(routeTable) == 0 {
		t.Fatal("routeTable is empty")
	}
	for _, rt := range routeTable {
		t.Run(rt.Method+" "+rt.Path, func(t *testing.T) {
			rig := newOperatorPageRig(t)
			rec := rig.do(t, rt.Method, operatorPagePathFor(rt), "operator", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
				t.Errorf("Content-Type = %q, want text/html", ct)
			}
		})
	}
}

func TestOperatorPageAllRolesSentinelReachesPage(t *testing.T) {
	rig := newOperatorPageRig(t)
	rec := rig.do(t, http.MethodGet, "/", "star", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / as all-roles user status = %d, want 200", rec.Code)
	}
}

func TestOperatorPageConfigurableRoleRefusesDefaultRole(t *testing.T) {
	rig := newOperatorPageRigWithConfig(t, Config{
		Issuer:       operatorPageTestIssuer,
		OperatorRole: "calling-custom-operator",
	})
	rig.auth.add("custom", &htmxauth.UserInfo{Sub: "custom-sub", Roles: []string{"calling-custom-operator"}})

	rec := rig.do(t, http.MethodGet, "/", "operator", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("default role under custom config status = %d, want 403", rec.Code)
	}
	operatorPageAssertQuiet(t, rig)

	rec = rig.do(t, http.MethodGet, "/", "custom", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("custom role status = %d, want 200", rec.Code)
	}
}

func TestOperatorPageShowsTestersCallsAndUnknowns(t *testing.T) {
	rig := newOperatorPageRig(t)
	testerCurrent := store.Identity{Iss: operatorPageTestIssuer, Sub: "tester-current"}
	testerEnded := store.Identity{Iss: operatorPageTestIssuer, Sub: "tester-ended"}
	agreedAt := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	endedAt := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
	rig.store.seedEntry(store.TesterEntry{
		Tester: testerCurrent, AgreedAt: agreedAt, WordingVersion: "v1",
		AddedBy: store.Identity{Iss: operatorPageTestIssuer, Sub: "added-by-op"},
	})
	rig.store.seedEntry(store.TesterEntry{
		Tester: testerEnded, AgreedAt: agreedAt, WordingVersion: "v1",
		AddedBy: store.Identity{Iss: operatorPageTestIssuer, Sub: "added-by-op"}, EndedAt: &endedAt,
	})

	requestedAt := time.Date(2027, 1, 2, 8, 0, 0, 0, time.UTC)
	callEndedAt := time.Date(2027, 1, 2, 8, 1, 0, 0, time.UTC)
	unknownOutcome := store.OutcomeUnknown
	silenceReason := store.ReasonSilence
	twilioSID := "CA123"
	twilioStatus := "completed"
	maybeLiveID := uuid.New()
	endedUnknownID := uuid.New()
	rig.store.seedCall(store.TestCall{
		ID: maybeLiveID, ActedFor: testerCurrent, RoundName: "round-maybe",
		State: store.CallStateMayStillBeLive, RequestedAt: requestedAt,
	})
	rig.store.seedCall(store.TestCall{
		ID: endedUnknownID, ActedFor: testerEnded, RoundName: "round-ended",
		State: store.CallStateEnded, RequestedAt: requestedAt, EndedAt: &callEndedAt,
		Outcome: &unknownOutcome, Reason: &silenceReason,
		SessionClosed: true, TwilioCallSID: &twilioSID, TwilioStatus: &twilioStatus,
	})

	rec := rig.do(t, http.MethodGet, "/", "operator", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()

	for _, want := range []string{
		"tester-current", "tester-ended", "added-by-op", "v1",
		"round-maybe", "round-ended", "silence", "CA123", "completed",
		"2027-01-02 08:01:00 UTC", "closed", "open",
		"may still be live", "ended", "unknown",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	if !strings.Contains(body, `badge-warning`) {
		t.Error("may-still-be-live row has no warning badge")
	}
	if !strings.Contains(body, `<span class="badge badge-warning badge-sm">may still be live</span>`) {
		t.Error("may still be live does not render with its own warning badge label")
	}
	if !strings.Contains(body, `<span class="badge badge-neutral badge-sm">ended</span>`) {
		t.Error("ended does not render with its own neutral badge label")
	}
	if strings.Contains(body, `<span class="badge badge-warning badge-sm">ended</span>`) {
		t.Error("ended looks the same as may still be live")
	}
	if n := strings.Count(body, ">unknown<"); n < 7 {
		t.Errorf("unknown cells = %d, want at least 7 for the blank call fields (body %s)", n, body)
	}

	// The page must never ask for a phone number.
	allowedInputNames := map[string]bool{
		"identity": true, "agreed_at": true, "wording_version": true,
		"start_key": true, "tester_id": true, "round_name": true,
	}
	nameRe := regexp.MustCompile(`<(?:input|select|textarea)[^>]*\bname="([^"]*)"`)
	for _, m := range nameRe.FindAllStringSubmatch(body, -1) {
		if !allowedInputNames[m[1]] {
			t.Errorf("unexpected form input name=%q", m[1])
		}
	}
	for _, banned := range []string{`type="tel"`, `href="tel:`, `name="phone`, `name="number`} {
		if strings.Contains(strings.ToLower(body), banned) {
			t.Errorf("page contains phone-number prompt %q", banned)
		}
	}
}

func TestOperatorPageReadFailureFailsClosed(t *testing.T) {
	rig := newOperatorPageRig(t)
	rig.store.stopErr = errors.New("database down")
	rec := rig.do(t, http.MethodGet, "/", "operator", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "shown as stopped") {
		t.Error("failed stop-switch read does not say calling is shown as stopped")
	}
	if !strings.Contains(body, "Calling stopped") {
		t.Error("failed stop-switch read does not show calling as stopped")
	}
}

func TestOperatorPageFragmentForHTMXRequest(t *testing.T) {
	rig := newOperatorPageRig(t)
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: operatorPageSessionCookie, Value: "operator"})
	rec := httptest.NewRecorder()
	rig.mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "<!DOCTYPE html>") {
		t.Error("HX-Request got the full document instead of a fragment")
	}
	if !strings.Contains(rec.Body.String(), "Test calls") {
		t.Error("HX-Request fragment is missing the page content")
	}
}

func TestOperatorPageAddTester(t *testing.T) {
	t.Run("records entry with operator as adder", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		form := url.Values{
			"identity":        {" tester-new "},
			"agreed_at":       {"2027-01-01T10:00"},
			"wording_version": {"v1"},
		}
		rec := rig.do(t, http.MethodPost, "/testers", "operator", form)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Tester added") {
			t.Errorf("notice missing; body %q", rec.Body.String())
		}
		entries := rig.store.entriesSnapshot()
		if len(entries) != 1 {
			t.Fatalf("entries = %d, want 1", len(entries))
		}
		got := entries[0]
		if got.Tester != (store.Identity{Iss: operatorPageTestIssuer, Sub: "tester-new"}) {
			t.Errorf("tester = %+v", got.Tester)
		}
		if got.AddedBy != operatorPageTestOperator {
			t.Errorf("added by = %+v, want %+v", got.AddedBy, operatorPageTestOperator)
		}
		if got.WordingVersion != "v1" {
			t.Errorf("wording version = %q, want v1", got.WordingVersion)
		}
		wantAgreed := time.Date(2027, 1, 1, 10, 0, 0, 0, time.Local)
		if !got.AgreedAt.Equal(wantAgreed) {
			t.Errorf("agreed at = %v, want %v", got.AgreedAt, wantAgreed)
		}
	})

	t.Run("refuses bad input and changes nothing", func(t *testing.T) {
		cases := []struct {
			name    string
			form    url.Values
			wantMsg string
		}{
			{
				"missing identity",
				url.Values{"identity": {""}, "agreed_at": {"2027-01-01T10:00"}, "wording_version": {"v1"}},
				"Enter the tester",
			},
			{
				"identity with space",
				url.Values{"identity": {"tester new"}, "agreed_at": {"2027-01-01T10:00"}, "wording_version": {"v1"}},
				"no spaces in it",
			},
			{
				"future agreed at",
				url.Values{"identity": {"tester-new"}, "agreed_at": {"2027-01-03T10:00"}, "wording_version": {"v1"}},
				"Enter when the tester agreed, in the past",
			},
			{
				"bad wording version",
				url.Values{"identity": {"tester-new"}, "agreed_at": {"2027-01-01T10:00"}, "wording_version": {"v9"}},
				"Choose the wording version",
			},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				rig := newOperatorPageRig(t)
				rec := rig.do(t, http.MethodPost, "/testers", "operator", c.form)
				if !strings.Contains(rec.Body.String(), c.wantMsg) {
					t.Errorf("body missing %q; got %q", c.wantMsg, rec.Body.String())
				}
				if n := rig.store.entryCount(); n != 0 {
					t.Errorf("entries = %d, want 0", n)
				}
			})
		}
	})

	t.Run("refuses duplicate current entry", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		rig.store.seedEntry(store.TesterEntry{
			Tester:   store.Identity{Iss: operatorPageTestIssuer, Sub: "tester-dup"},
			AgreedAt: time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC), WordingVersion: "v1",
			AddedBy: operatorPageTestOperator,
		})
		form := url.Values{
			"identity": {"tester-dup"}, "agreed_at": {"2027-01-01T10:00"}, "wording_version": {"v1"},
		}
		rec := rig.do(t, http.MethodPost, "/testers", "operator", form)
		if !strings.Contains(rec.Body.String(), "already has a current entry") {
			t.Errorf("body = %q", rec.Body.String())
		}
		if n := rig.store.entryCount(); n != 1 {
			t.Errorf("entries = %d, want 1", n)
		}
	})

	t.Run("refuses when sign-in realm is unset", func(t *testing.T) {
		rig := newOperatorPageRigWithConfig(t, Config{OperatorRole: DefaultOperatorRole})
		form := url.Values{
			"identity": {"tester-new"}, "agreed_at": {"2027-01-01T10:00"}, "wording_version": {"v1"},
		}
		rec := rig.do(t, http.MethodPost, "/testers", "operator", form)
		if !strings.Contains(rec.Body.String(), "sign-in realm is not set") {
			t.Errorf("body = %q", rec.Body.String())
		}
		if n := rig.store.entryCount(); n != 0 {
			t.Errorf("entries = %d, want 0", n)
		}
	})

	t.Run("refuses when operator subject is missing", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		form := url.Values{
			"identity": {"tester-new"}, "agreed_at": {"2027-01-01T10:00"}, "wording_version": {"v1"},
		}
		rec := rig.do(t, http.MethodPost, "/testers", "nosub", form)
		if !strings.Contains(rec.Body.String(), "signed-in identity could not be read") {
			t.Errorf("body = %q", rec.Body.String())
		}
		if n := rig.store.entryCount(); n != 0 {
			t.Errorf("entries = %d, want 0", n)
		}
	})

	t.Run("shows store failure", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		rig.store.addEntryErr = errors.New("insert failed")
		form := url.Values{
			"identity": {"tester-new"}, "agreed_at": {"2027-01-01T10:00"}, "wording_version": {"v1"},
		}
		rec := rig.do(t, http.MethodPost, "/testers", "operator", form)
		if !strings.Contains(rec.Body.String(), "tester could not be added") {
			t.Errorf("body = %q", rec.Body.String())
		}
	})
}

func TestOperatorPageEndTester(t *testing.T) {
	tester := store.Identity{Iss: operatorPageTestIssuer, Sub: "tester-end"}
	agreedAt := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

	t.Run("ends through the ender", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		entry := rig.store.seedEntry(store.TesterEntry{
			Tester: tester, AgreedAt: agreedAt, WordingVersion: "v1", AddedBy: operatorPageTestOperator,
		})
		rec := rig.do(t, http.MethodPost, "/testers/"+entry.ID.String()+"/end", "operator", url.Values{})
		if !strings.Contains(rec.Body.String(), "Tester ended") {
			t.Errorf("body = %q", rec.Body.String())
		}
		if n := rig.ender.endCount(); n != 1 {
			t.Fatalf("EndTester calls = %d, want 1", n)
		}
		got, _ := rig.ender.lastEnded()
		if got != tester {
			t.Errorf("EndTester tester = %+v, want %+v", got, tester)
		}
	})

	t.Run("already ended entry is not ended again", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		endedAt := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
		entry := rig.store.seedEntry(store.TesterEntry{
			Tester: tester, AgreedAt: agreedAt, WordingVersion: "v1",
			AddedBy: operatorPageTestOperator, EndedAt: &endedAt,
		})
		rec := rig.do(t, http.MethodPost, "/testers/"+entry.ID.String()+"/end", "operator", url.Values{})
		if !strings.Contains(rec.Body.String(), "already ended") {
			t.Errorf("body = %q", rec.Body.String())
		}
		if n := rig.ender.endCount(); n != 0 {
			t.Errorf("EndTester calls = %d, want 0", n)
		}
	})

	t.Run("unknown and invalid ids change nothing", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		for _, id := range []string{uuid.NewString(), "not-an-id"} {
			rec := rig.do(t, http.MethodPost, "/testers/"+id+"/end", "operator", url.Values{})
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			if n := rig.ender.endCount(); n != 0 {
				t.Errorf("EndTester calls = %d for id %q, want 0", n, id)
			}
		}
	})

	t.Run("ender failure is shown", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		entry := rig.store.seedEntry(store.TesterEntry{
			Tester: tester, AgreedAt: agreedAt, WordingVersion: "v1", AddedBy: operatorPageTestOperator,
		})
		rig.ender.endErr = errors.New("twilio down")
		rec := rig.do(t, http.MethodPost, "/testers/"+entry.ID.String()+"/end", "operator", url.Values{})
		if !strings.Contains(rec.Body.String(), "could not be ended") {
			t.Errorf("body = %q", rec.Body.String())
		}
	})
}

func TestOperatorPageStartCall(t *testing.T) {
	tester := store.Identity{Iss: operatorPageTestIssuer, Sub: "tester-start"}
	agreedAt := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	silenceReason := store.ReasonSilence

	seedCurrent := func(t *testing.T, rig *operatorPageRig) store.TesterEntry {
		t.Helper()
		return rig.store.seedEntry(store.TesterEntry{
			Tester: tester, AgreedAt: agreedAt, WordingVersion: "v1", AddedBy: operatorPageTestOperator,
		})
	}
	startForm := func(entryID, key string) url.Values {
		return url.Values{"start_key": {key}, "tester_id": {entryID}, "round_name": {" round-1 "}}
	}

	t.Run("passes the form key to dial and starts", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		entry := seedCurrent(t, rig)
		rig.dialer.result = store.TestCall{State: store.CallStateDialling}
		key := uuid.NewString()
		rec := rig.do(t, http.MethodPost, "/calls/start", "operator", startForm(entry.ID.String(), key))
		if !strings.Contains(rec.Body.String(), "The call has started.") {
			t.Errorf("body = %q", rec.Body.String())
		}
		if n := rig.dialer.count(); n != 1 {
			t.Fatalf("dialer calls = %d, want 1", n)
		}
		in, _ := rig.dialer.lastInput()
		if in.StartKey != key || in.RoundName != "round-1" || in.StartedBy != operatorPageTestOperator || in.Tester != tester {
			t.Errorf("dial input = %+v", in)
		}
	})

	t.Run("each refusal shows its fixed reason", func(t *testing.T) {
		cases := []struct {
			name string
			err  error
			want string
		}{
			{"daily call limit", &dial.Refusal{Reason: store.ReasonDailyCallLimit}, "Nobody was rung: daily call limit reached."},
			{"daily reserved-minute limit", &dial.Refusal{Reason: store.ReasonDailyMinuteLimit}, "Nobody was rung: daily reserved-minute limit reached."},
			{"limits not set", &dial.Refusal{Reason: store.ReasonLimitsNotSet}, "Nobody was rung: daily limits not set."},
			{"sessions not private", &dial.Refusal{Reason: store.ReasonSessionsNotPrivate}, "Nobody was rung: sessions not private."},
			{"calling stopped", &dial.Refusal{Reason: store.ReasonCallingStopped}, "Nobody was rung: calling stopped."},
			{"start key already used", &dial.Refusal{Reason: store.ReasonStartKeyUsed}, "Nobody was rung: start key already used."},
			{"number could not be read", &dial.Refusal{Reason: store.ReasonNumberNotRead}, "Nobody was rung: number could not be read."},
			{"no usable number", &dial.Refusal{Reason: store.ReasonNoUsableNumber}, "Nobody was rung: no usable number."},
			{"not configured", dial.ErrNotConfigured, "Calling is not set up to dial, so nobody was rung."},
			{"unexpected error", errors.New("boom"), "The call could not be started. Check the call list before trying again."},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				rig := newOperatorPageRig(t)
				entry := seedCurrent(t, rig)
				rig.dialer.err = c.err
				rec := rig.do(t, http.MethodPost, "/calls/start", "operator", startForm(entry.ID.String(), uuid.NewString()))
				if !strings.Contains(rec.Body.String(), c.want) {
					t.Errorf("body missing %q; got %q", c.want, rec.Body.String())
				}
			})
		}
	})

	t.Run("unclear dial result reads as may still be live", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		entry := seedCurrent(t, rig)
		rig.dialer.result = store.TestCall{State: store.CallStateMayStillBeLive}
		rec := rig.do(t, http.MethodPost, "/calls/start", "operator", startForm(entry.ID.String(), uuid.NewString()))
		body := rec.Body.String()
		if !strings.Contains(body, "may still be live") || !strings.Contains(body, "does not dial it again") {
			t.Errorf("body = %q", body)
		}
	})

	t.Run("ended dial result shows its reason", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		entry := seedCurrent(t, rig)
		rig.dialer.result = store.TestCall{State: store.CallStateEnded, Reason: &silenceReason}
		rec := rig.do(t, http.MethodPost, "/calls/start", "operator", startForm(entry.ID.String(), uuid.NewString()))
		if !strings.Contains(rec.Body.String(), "The call ended: silence.") {
			t.Errorf("body = %q", rec.Body.String())
		}
	})

	t.Run("ended tester entry is refused before dialing", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		endedAt := time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)
		entry := rig.store.seedEntry(store.TesterEntry{
			Tester: tester, AgreedAt: agreedAt, WordingVersion: "v1",
			AddedBy: operatorPageTestOperator, EndedAt: &endedAt,
		})
		rec := rig.do(t, http.MethodPost, "/calls/start", "operator", startForm(entry.ID.String(), uuid.NewString()))
		if !strings.Contains(rec.Body.String(), "Nobody was rung: not on the tester list.") {
			t.Errorf("body = %q", rec.Body.String())
		}
		if n := rig.dialer.count(); n != 0 {
			t.Errorf("dialer calls = %d, want 0", n)
		}
	})

	t.Run("bad form is refused before dialing", func(t *testing.T) {
		cases := []struct {
			name string
			form url.Values
			want string
		}{
			{
				"missing start key",
				url.Values{"tester_id": {uuid.NewString()}, "round_name": {"round-1"}},
				"key is missing or not valid",
			},
			{
				"invalid start key",
				url.Values{"start_key": {"not-a-key"}, "tester_id": {uuid.NewString()}, "round_name": {"round-1"}},
				"key is missing or not valid",
			},
			{
				"missing round name",
				url.Values{"start_key": {uuid.NewString()}, "tester_id": {uuid.NewString()}},
				"Enter a round name",
			},
			{
				"unknown tester id",
				url.Values{"start_key": {uuid.NewString()}, "tester_id": {uuid.NewString()}, "round_name": {"round-1"}},
				"no longer exists",
			},
			{
				"invalid tester id",
				url.Values{"start_key": {uuid.NewString()}, "tester_id": {"bogus"}, "round_name": {"round-1"}},
				"Choose a tester from the list",
			},
		}
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				rig := newOperatorPageRig(t)
				rec := rig.do(t, http.MethodPost, "/calls/start", "operator", c.form)
				if !strings.Contains(rec.Body.String(), c.want) {
					t.Errorf("body missing %q; got %q", c.want, rec.Body.String())
				}
				if n := rig.dialer.count(); n != 0 {
					t.Errorf("dialer calls = %d, want 0", n)
				}
			})
		}
	})
}

func TestOperatorPageStopAllAndResume(t *testing.T) {
	unclearA := uuid.New()
	unclearB := uuid.New()

	t.Run("lists calls it could not confirm as ended", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		rig.store.stopped = true // StopAll turns the stop switch on before returning.
		rig.ender.stopRes = callend.StopAllResult{Unconfirmed: []uuid.UUID{unclearA, unclearB}}
		rec := rig.do(t, http.MethodPost, "/calling/stop-all", "operator", url.Values{})
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{
			"Calling stopped.",
			"These calls could not be confirmed as ended:",
			unclearA.String(),
			unclearB.String(),
			`/calling/resume`,
			"Turn calling back on",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
		if n := rig.ender.stopCount(); n != 1 {
			t.Fatalf("StopAll calls = %d, want 1", n)
		}
		if got := rig.ender.stopBys[0]; got != operatorPageTestOperator {
			t.Errorf("StopAll by = %+v, want %+v", got, operatorPageTestOperator)
		}
	})

	t.Run("no unclear calls shows none", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		rig.store.stopped = true
		rec := rig.do(t, http.MethodPost, "/calling/stop-all", "operator", url.Values{})
		body := rec.Body.String()
		if !strings.Contains(body, "Calling stopped.") {
			t.Errorf("body = %q", body)
		}
		if strings.Contains(body, "could not be confirmed as ended") {
			t.Error("unexpected unclear-calls warning")
		}
	})

	t.Run("stop failure is shown", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		rig.ender.stopErr = errors.New("twilio down")
		rec := rig.do(t, http.MethodPost, "/calling/stop-all", "operator", url.Values{})
		if !strings.Contains(rec.Body.String(), "Calling could not be stopped") {
			t.Errorf("body = %q", rec.Body.String())
		}
	})

	t.Run("stop without operator subject changes nothing", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		rec := rig.do(t, http.MethodPost, "/calling/stop-all", "nosub", url.Values{})
		if !strings.Contains(rec.Body.String(), "signed-in identity could not be read") {
			t.Errorf("body = %q", rec.Body.String())
		}
		if n := rig.ender.stopCount(); n != 0 {
			t.Errorf("StopAll calls = %d, want 0", n)
		}
	})

	t.Run("resume turns calling back on", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		rig.store.stopped = true
		rec := rig.do(t, http.MethodPost, "/calling/resume", "operator", url.Values{})
		if !strings.Contains(rec.Body.String(), "Calling is on again") {
			t.Errorf("body = %q", rec.Body.String())
		}
		stopped, by := rig.store.stopState()
		if stopped {
			t.Error("stop switch still on after resume")
		}
		if by == nil || *by != operatorPageTestOperator {
			t.Errorf("stop switch changed by = %v, want %+v", by, operatorPageTestOperator)
		}
	})

	t.Run("resume failure is shown", func(t *testing.T) {
		rig := newOperatorPageRig(t)
		rig.store.setStopErr = errors.New("database down")
		rec := rig.do(t, http.MethodPost, "/calling/resume", "operator", url.Values{})
		if !strings.Contains(rec.Body.String(), "could not be turned back on") {
			t.Errorf("body = %q", rec.Body.String())
		}
	})
}
