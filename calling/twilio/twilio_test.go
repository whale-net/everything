package twilio_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/whale-net/everything/calling/fakes"
	"github.com/whale-net/everything/calling/twilio"
)

const (
	twilioTestNumber = "+447700900123"
	twilioTestFrom   = "+15550001111"
)

func newTwilioTestClient(t *testing.T) (*twilio.Client, *fakes.Twilio) {
	t.Helper()
	srv := fakes.NewTwilio()
	t.Cleanup(srv.Close)
	return twilio.New(twilio.Config{
		BaseURL:    srv.URL(),
		AccountSID: "AC-test",
		AuthToken:  "token",
	}, nil), srv
}

func twilioTestInput() twilio.CreateCallInput {
	return twilio.CreateCallInput{
		To:                     twilioTestNumber,
		From:                   twilioTestFrom,
		URL:                    "https://calling.example/twiml?call_id=c1",
		StatusCallback:         "https://calling.example/callbacks/status?call_id=c1",
		TimeLimitSeconds:       600,
		TimeoutSeconds:         30,
		MachineDetection:       "Enable",
		AsyncAmdTimeoutSecs:    30,
		AsyncAmdStatusCallback: "https://calling.example/callbacks/amd?call_id=c1",
		Record:                 false,
	}
}

func TestTwilioCreateCallSendsEveryField(t *testing.T) {
	client, srv := newTwilioTestClient(t)

	call, err := client.CreateCall(context.Background(), twilioTestInput())
	if err != nil {
		t.Fatalf("CreateCall error = %v, want nil", err)
	}
	if call.SID == "" || call.Status != "queued" {
		t.Errorf("CreateCall = %+v, want a sid and queued status", call)
	}

	reqs := srv.Requests()
	if len(reqs) != 1 {
		t.Fatalf("requests = %d, want 1", len(reqs))
	}
	form := reqs[0].Form
	want := map[string]string{
		"To":                           twilioTestNumber,
		"From":                         twilioTestFrom,
		"Url":                          "https://calling.example/twiml?call_id=c1",
		"StatusCallback":               "https://calling.example/callbacks/status?call_id=c1",
		"Method":                       http.MethodPost,
		"StatusCallbackMethod":         http.MethodPost,
		"TimeLimit":                    "600",
		"Timeout":                      "30",
		"MachineDetection":             "Enable",
		"AsyncAmd":                     "true",
		"AsyncAmdStatusCallback":       "https://calling.example/callbacks/amd?call_id=c1",
		"AsyncAmdStatusCallbackMethod": http.MethodPost,
		"MachineDetectionTimeout":      "30",
		"Record":                       "false",
	}
	for field, wantValue := range want {
		if got := form.Get(field); got != wantValue {
			t.Errorf("form %s = %q, want %q", field, got, wantValue)
		}
	}
}

func TestTwilioCreateCallRefusalIsRejectedWithoutReplyText(t *testing.T) {
	client, srv := newTwilioTestClient(t)
	srv.SetCreateReply(http.StatusBadRequest,
		`{"code": 21211, "message": "the number `+twilioTestNumber+` is not valid"}`)

	_, err := client.CreateCall(context.Background(), twilioTestInput())
	if !errors.Is(err, twilio.ErrRejected) {
		t.Fatalf("error = %v, want %v", err, twilio.ErrRejected)
	}
	if strings.Contains(err.Error(), twilioTestNumber) {
		t.Errorf("error %q quotes the number from Twilio's reply", err.Error())
	}
	if err.Error() != twilio.ErrRejected.Error() {
		t.Errorf("error text = %q, want the fixed text %q", err.Error(), twilio.ErrRejected.Error())
	}
	if got := len(srv.Requests()); got != 1 {
		t.Errorf("requests = %d, want 1", got)
	}
}

func TestTwilioCreateCallNonCreatedIsUnclear(t *testing.T) {
	client, srv := newTwilioTestClient(t)
	srv.SetCreateReply(http.StatusInternalServerError, `{"message": "boom `+twilioTestNumber+`"}`)

	_, err := client.CreateCall(context.Background(), twilioTestInput())
	if !errors.Is(err, twilio.ErrUnclear) {
		t.Fatalf("error = %v, want %v", err, twilio.ErrUnclear)
	}
	if err.Error() != twilio.ErrUnclear.Error() {
		t.Errorf("error text = %q, want the fixed text %q", err.Error(), twilio.ErrUnclear.Error())
	}
}

func TestTwilioCreateCallLostReplyIsUnclear(t *testing.T) {
	client, srv := newTwilioTestClient(t)
	srv.LoseCreateReplies(true)

	_, err := client.CreateCall(context.Background(), twilioTestInput())
	if !errors.Is(err, twilio.ErrUnclear) {
		t.Fatalf("error = %v, want %v", err, twilio.ErrUnclear)
	}
	if got := len(srv.Requests()); got != 1 {
		t.Errorf("requests = %d, want 1: the dial reached Twilio", got)
	}
}

func TestTwilioEndCallAndFetchCall(t *testing.T) {
	client, _ := newTwilioTestClient(t)
	ctx := context.Background()

	created, err := client.CreateCall(ctx, twilioTestInput())
	if err != nil {
		t.Fatalf("CreateCall error = %v, want nil", err)
	}

	fetched, err := client.FetchCall(ctx, created.SID)
	if err != nil {
		t.Fatalf("FetchCall error = %v, want nil", err)
	}
	if fetched.SID != created.SID || fetched.Status != "queued" {
		t.Errorf("FetchCall = %+v, want sid %s and queued", fetched, created.SID)
	}

	if err := client.EndCall(ctx, created.SID); err != nil {
		t.Fatalf("EndCall error = %v, want nil", err)
	}
	ended, err := client.FetchCall(ctx, created.SID)
	if err != nil {
		t.Fatalf("FetchCall after end error = %v, want nil", err)
	}
	if ended.Status != "completed" {
		t.Errorf("status after end = %q, want %q", ended.Status, "completed")
	}
}

func TestTwilioEndAndFetchUnknownCallFail(t *testing.T) {
	client, _ := newTwilioTestClient(t)
	ctx := context.Background()

	if err := client.EndCall(ctx, "CA-does-not-exist"); !errors.Is(err, twilio.ErrRequestFailed) {
		t.Errorf("EndCall error = %v, want %v", err, twilio.ErrRequestFailed)
	}
	if _, err := client.FetchCall(ctx, "CA-does-not-exist"); !errors.Is(err, twilio.ErrRequestFailed) {
		t.Errorf("FetchCall error = %v, want %v", err, twilio.ErrRequestFailed)
	}
}

func TestTwilioBaseURLTrailingSlashIsKept(t *testing.T) {
	srv := fakes.NewTwilio()
	t.Cleanup(srv.Close)
	client := twilio.New(twilio.Config{
		BaseURL:    srv.URL() + "/",
		AccountSID: "AC-test",
		AuthToken:  "token",
	}, nil)

	if _, err := client.CreateCall(context.Background(), twilioTestInput()); err != nil {
		t.Fatalf("CreateCall error = %v, want nil", err)
	}
	if got := len(srv.Requests()); got != 1 {
		t.Errorf("requests = %d, want 1", got)
	}
}

func TestTwilioSignatureVerifyKnownVector(t *testing.T) {
	const token = "12345"
	signedURL := "https://mycompany.com/myapp.php?foo=1&bar=2"
	params := url.Values{
		"CallSid": {"CA1234567890ABCDE"},
		"Caller":  {"+14158675310"},
		"Digits":  {"1234"},
		"From":    {"+14158675310"},
		"To":      {"+18005551212"},
	}
	// Fixed HMAC-SHA1 of Twilio's documented signing payload.
	const wantSignature = "GvWf1cFY/Q7PnoempGyD5oXAezc="
	checker := twilio.NewSignatureChecker(token)

	if !checker.Verify(signedURL, params, wantSignature) {
		t.Error("Verify = false for the valid signature, want true")
	}
	if checker.Verify(signedURL, params, "wrong-signature") {
		t.Error("Verify = true for a wrong signature, want false")
	}

	tampered := url.Values{}
	for name, values := range params {
		tampered[name] = append([]string(nil), values...)
	}
	tampered.Set("Digits", "9999")
	if checker.Verify(signedURL, tampered, wantSignature) {
		t.Error("Verify = true after a parameter changed, want false")
	}
	if checker.Verify("https://mycompany.com/other.php?foo=1&bar=2", params, wantSignature) {
		t.Error("Verify = true after the address changed, want false")
	}

	if checker.Verify(signedURL, params, "") {
		t.Error("Verify = true for an empty signature, want false")
	}
	if checker.Verify("", params, wantSignature) {
		t.Error("Verify = true for an empty address, want false")
	}
	if twilio.NewSignatureChecker("").Verify(signedURL, params, wantSignature) {
		t.Error("Verify = true with no auth token, want false")
	}
	var nilChecker *twilio.SignatureChecker
	if nilChecker.Verify(signedURL, params, wantSignature) {
		t.Error("nil checker Verify = true, want false")
	}
}

func TestTwilioPublicURLBuildsFromConfiguredBase(t *testing.T) {
	cases := []struct {
		name  string
		base  string
		path  string
		query url.Values
		want  string
	}{
		{
			name:  "callback with query",
			base:  "https://calling.example",
			path:  "/callbacks/status",
			query: url.Values{"call_id": {"abc"}},
			want:  "https://calling.example/callbacks/status?call_id=abc",
		},
		{
			name: "trailing slash on base and missing slash on path",
			base: "https://calling.example/",
			path: "twiml",
			want: "https://calling.example/twiml",
		},
		{
			name:  "query parameters sorted",
			base:  "https://calling.example",
			path:  "/callbacks/amd",
			query: url.Values{"b": {"2"}, "a": {"1"}},
			want:  "https://calling.example/callbacks/amd?a=1&b=2",
		},
		{
			name: "no path and no query",
			base: "https://calling.example",
			want: "https://calling.example",
		},
	}
	for _, tc := range cases {
		if got := twilio.PublicURL(tc.base, tc.path, tc.query); got != tc.want {
			t.Errorf("%s: PublicURL = %q, want %q", tc.name, got, tc.want)
		}
	}
}
