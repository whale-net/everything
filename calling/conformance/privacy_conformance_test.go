package conformance

import (
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"encoding/xml"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/fakes"
	"github.com/whale-net/everything/calling/live"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
	"github.com/whale-net/everything/calling/ui"
)

func TestCallingNumberPrivacyConformance(t *testing.T) {
	f := newPrivacyFixture(t)
	body := f.postOperator(t, "/testers", url.Values{
		"identity": {privacyTester}, "wording_version": {"v1"},
		"agreed_at": {time.Now().Add(-time.Hour).Format(time.RFC3339)},
	})
	require.Contains(t, body, "Tester added.")
	entry, err := f.store.CurrentTesterEntry(t.Context(), store.Identity{Iss: f.issuer, Sub: privacyTester})
	require.NoError(t, err)
	f.postOperator(t, "/calling/resume", nil)
	code, _ := f.request(t, http.MethodGet, f.base+"/", "operator", "", "")
	require.Equal(t, http.StatusOK, code)
	require.Zero(t, f.keycloak.tokens.Load(), "number reader signed in before dial")
	require.Zero(t, f.keycloak.reads.Load(), "number read before dial")

	t.Run("completed call", func(t *testing.T) {
		call, _ := f.start(t, entry.ID, 1, 1)
		require.NotNil(t, call.TwilioCallSID)
		sid := *call.TwilioCallSID
		create := f.twilio.Requests()[0].Form
		require.Equal(t, privacyNumber, create.Get("To"))
		require.Equal(t, "false", create.Get("Record"))
		statusAddr, amdAddr, twimlAddr := create.Get("StatusCallback"), create.Get("AsyncAmdStatusCallback"), create.Get("Url")
		for _, endpoint := range []struct{ address, path string }{
			{statusAddr, dial.StatusCallbackPath}, {amdAddr, dial.AmdStatusCallbackPath}, {twimlAddr, live.TwimlPath},
		} {
			u, err := url.Parse(endpoint.address)
			require.NoError(t, err)
			require.Equal(t, endpoint.path, u.Path)
			require.Equal(t, call.ID.String(), u.Query().Get(dial.CallIDQueryParam))
		}
		fields := privacyCallback(sid, "in-progress")
		f.signedPost(t, statusAddr, fields, http.StatusNoContent)
		f.signedPost(t, amdAddr, fields, http.StatusNoContent)
		twiml := f.signedPost(t, twimlAddr, fields, http.StatusOK)
		require.NotContains(t, strings.ToLower(twiml), "transcript")
		require.NotContains(t, strings.ToLower(twiml), "record")
		var response struct {
			Relay struct {
				URL string `xml:"url,attr"`
			} `xml:"Connect>ConversationRelay"`
		}
		require.NoError(t, xml.Unmarshal([]byte(twiml), &response))
		relayAddr := response.Relay.URL
		require.NotEmpty(t, relayAddr)

		t.Run("authorization refusals", func(t *testing.T) {
			f.checkRefusals(t, entry.ID, sid, statusAddr, amdAddr, twimlAddr, relayAddr)
		})
		t.Run("unreadable callback", func(t *testing.T) {
			before := f.dbRows(t)
			fields := privacyCallback(sid, "completed")
			code, _ := f.request(t, http.MethodPost, statusAddr, "", fields.Encode()+"&unreadable=%ZZ", privacySignature(statusAddr, fields))
			require.Equal(t, http.StatusBadRequest, code)
			require.True(t, samePrivacyRows(before, f.dbRows(t)), "unreadable callback changed the database")
		})

		f.exerciseRelay(t, relayAddr, call.ID, sid)
		f.capturePrivacyDatabase(t)
		f.signedPost(t, statusAddr, privacyCallback(sid, "completed"), http.StatusNoContent)
		ended, err := f.store.GetTestCall(t.Context(), call.ID)
		require.NoError(t, err)
		require.Equal(t, store.CallStateEnded, ended.State)
		require.NotNil(t, ended.Outcome)
		require.Equal(t, store.OutcomeCompleted, *ended.Outcome)
		code, _ := f.request(t, http.MethodGet, f.base+"/", "operator", "", "")
		require.Equal(t, http.StatusOK, code)
	})

	t.Run("Twilio refused dial", func(t *testing.T) {
		f.twilio.SetCreateReply(http.StatusBadRequest, privacyDialError())
		call, page := f.start(t, entry.ID, 1, 1)
		assertPrivacyRefusal(t, call, page, store.ReasonDialRefused)
	})

	for _, tc := range []struct {
		name   string
		mode   int32
		reason string
	}{
		{"Keycloak read failed", privacyReadFailure, store.ReasonNumberNotRead},
		{"missing number", privacyNumberMissing, store.ReasonNoUsableNumber},
		{"malformed number", privacyNumberMalformed, store.ReasonNoUsableNumber},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.keycloak.mode.Store(tc.mode)
			call, page := f.start(t, entry.ID, 1, 0)
			assertPrivacyRefusal(t, call, page, tc.reason)
		})
	}

	t.Run("Twilio dial result failed", func(t *testing.T) {
		f.keycloak.mode.Store(privacyNumberPresent)
		f.twilio.SetCreateReply(http.StatusBadGateway, privacyDialError())
		call, _ := f.start(t, entry.ID, 1, 1)
		require.Equal(t, store.CallStateMayStillBeLive, call.State)
		require.Nil(t, call.TwilioCallSID)
	})

	// SIGTERM drains telemetry before the search, including spans from refusals.
	require.NoError(t, f.stop())
	require.Positive(t, f.spans.Load(), "no traces captured")
	require.Positive(t, f.logs.Load(), "no OTLP logs captured")
	require.NotZero(t, f.output.Len(), "no process logs captured")
	require.NotEmpty(t, f.whagent.Started(), "no whagent-net starts captured")
	require.NotEmpty(t, f.whagent.Stopped(), "no whagent-net stops captured")
	f.scanPrivacySurfaces(t)
}

func (f *privacyFixture) start(t *testing.T, entry uuid.UUID, reads, creates int) (store.TestCall, string) {
	t.Helper()
	beforeReads, beforeTokens := f.keycloak.reads.Load(), f.keycloak.tokens.Load()
	beforeCreates := privacyCreates(f.twilio.Requests())
	key := uuid.NewString()
	page := f.postOperator(t, "/calls/start", privacyStartForm(entry, key))
	f.capturePrivacyDatabase(t)
	calls, err := f.store.ListTestCalls(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, reads, f.keycloak.reads.Load()-beforeReads, "expected one user-by-id read per admitted dial")
	require.EqualValues(t, reads, f.keycloak.tokens.Load()-beforeTokens, "expected calling service-account sign-in")
	require.Equal(t, creates, privacyCreates(f.twilio.Requests())-beforeCreates)
	for _, call := range calls {
		if call.StartKey == key {
			return call, page
		}
	}
	t.Fatal("start did not create a call record")
	return store.TestCall{}, ""
}

func assertPrivacyRefusal(t *testing.T, call store.TestCall, page, reason string) {
	t.Helper()
	require.Equal(t, store.CallStateEnded, call.State)
	require.NotNil(t, call.Reason)
	require.Equal(t, reason, *call.Reason)
	require.Contains(t, page, "Nobody was rung: "+reason)
}

func privacyStartForm(entry uuid.UUID, key string) url.Values {
	return url.Values{"tester_id": {entry.String()}, "start_key": {key}, "round_name": {"privacy round"}}
}

func privacyCreates(requests []fakes.TwilioRequest) int {
	n := 0
	for _, req := range requests {
		if req.Method == http.MethodPost && strings.HasSuffix(req.Path, "/Calls.json") {
			n++
		}
	}
	return n
}

func privacyCallback(sid, status string) url.Values {
	return url.Values{
		"CallSid": {sid}, "CallStatus": {status}, "AnsweredBy": {"human"},
		"To": {privacyNumber}, "Called": {privacyNumber}, "ToCity": {privacyLocation}, "CalledCity": {privacyLocation},
	}
}

func privacyDialError() string {
	return `{"code":21211,"message":"could not dial ` + privacyNumber + ` in ` + privacyLocation + `"}`
}

func privacySignature(address string, fields url.Values) string {
	mac := hmac.New(sha1.New, []byte(privacyTwilioKey))
	_, _ = mac.Write([]byte(address))
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		for _, v := range fields[k] {
			_, _ = mac.Write([]byte(k + v))
		}
	}
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (f *privacyFixture) signedPost(t *testing.T, address string, fields url.Values, want int) string {
	t.Helper()
	code, body := f.request(t, http.MethodPost, address, "", fields.Encode(), privacySignature(address, fields))
	require.Equal(t, want, code)
	return body
}

func (f *privacyFixture) exerciseRelay(t *testing.T, address string, callID uuid.UUID, sid string) {
	t.Helper()
	f.surfaces.add("relay upgrade address", address)
	signedURL := "http:" + strings.TrimPrefix(address, "ws:")
	h := http.Header{twilio.SignatureHeader: {privacySignature(signedURL, nil)}}
	relay, err := fakes.DialConversationRelay(t.Context(), address, h)
	require.NoError(t, err)
	defer relay.Close()
	require.NoError(t, relay.Send(fakes.ConversationRelayMessage{
		Type: "setup", SessionID: "relay-conformance", CallSID: sid, To: privacyNumber,
		Raw: map[string]any{"toCity": privacyLocation},
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	opening, err := relay.Receive(ctx)
	require.NoError(t, err)
	require.Equal(t, live.OpeningStatement, opening.Token)
	require.NoError(t, relay.Send(fakes.ConversationRelayMessage{
		Type: "error", Description: privacyDialError(),
	}))
	// Wait for the following message to be handled before closing the socket.
	require.NoError(t, relay.Send(fakes.ConversationRelayMessage{Type: "info", Name: "agentspeaking", Value: "off"}))
	require.Eventually(t, func() bool {
		state, err := f.store.GetLiveState(ctx, callID)
		return err == nil && state.OpeningDone
	}, 4*time.Second, 20*time.Millisecond)
}

var privacyRouteID = regexp.MustCompile(`\{[^/]+\}`)

func (f *privacyFixture) checkRefusals(t *testing.T, entry uuid.UUID, sid, statusAddr, amdAddr, twimlAddr, relayAddr string) {
	t.Helper()
	before := f.dbRows(t)
	reads, tokens := f.keycloak.reads.Load(), f.keycloak.tokens.Load()
	starts, stops, requests := len(f.whagent.Started()), len(f.whagent.Stopped()), len(f.twilio.Requests())
	for _, r := range ui.Routes() {
		path := privacyRouteID.ReplaceAllString(r.Path, entry.String())
		if r.Path == "/{$}" {
			path = "/"
		}
		address := f.base + path
		form := url.Values{}
		switch r.Path {
		case "/calls/start":
			form = privacyStartForm(entry, uuid.NewString())
		case "/testers":
			form = url.Values{"identity": {uuid.NewString()}, "wording_version": {"v1"}, "agreed_at": {time.Now().Add(-time.Hour).Format(time.RFC3339)}}
		}
		validSig := privacySignature(address, form)
		for _, tc := range []struct {
			cookie, signature string
			want              int
		}{
			{"", "", http.StatusSeeOther}, {"viewer", "", http.StatusForbidden}, {"", "wrong", http.StatusSeeOther},
			{"", validSig, http.StatusSeeOther}, {"viewer", validSig, http.StatusForbidden},
		} {
			code, _ := f.request(t, r.Method, address, tc.cookie, form.Encode(), tc.signature)
			require.Equal(t, tc.want, code, "%s %s", r.Method, path)
		}
	}
	fields := privacyCallback(sid, "completed")
	fields.Set("AnsweredBy", "machine_start") // AMD must not end the call either.
	for _, tc := range []struct{ cookie, signature string }{
		{"", ""}, {"viewer", ""}, {"operator", ""}, {"", "wrong"},
	} {
		for _, address := range []string{statusAddr, amdAddr, twimlAddr} {
			code, _ := f.request(t, http.MethodPost, address, tc.cookie, fields.Encode(), tc.signature)
			require.Equal(t, http.StatusForbidden, code)
		}
		h := http.Header{}
		if tc.signature != "" {
			h.Set(twilio.SignatureHeader, tc.signature)
		}
		if tc.cookie != "" {
			h.Set("Cookie", "calling_operator_session="+tc.cookie)
		}
		f.surfaces.add("relay upgrade address", relayAddr)
		ws, resp, err := websocket.DefaultDialer.DialContext(t.Context(), relayAddr, h)
		if ws != nil {
			_ = ws.Close()
		}
		require.Error(t, err, "unexpected relay upgrade")
		require.NotNil(t, resp)
		_, _ = f.captureHTTP(resp)
		require.Equal(t, http.StatusForbidden, resp.StatusCode)
	}
	require.True(t, samePrivacyRows(before, f.dbRows(t)), "refusal changed the database")
	require.Equal(t, reads, f.keycloak.reads.Load())
	require.Equal(t, tokens, f.keycloak.tokens.Load())
	require.Len(t, f.whagent.Started(), starts)
	require.Len(t, f.whagent.Stopped(), stops)
	require.Len(t, f.twilio.Requests(), requests)
}
