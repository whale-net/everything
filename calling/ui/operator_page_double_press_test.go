package ui

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/whale-net/everything/calling/agentsession"
	"github.com/whale-net/everything/calling/dial"
	"github.com/whale-net/everything/calling/fakes"
	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/calling/twilio"
)

const operatorPageTestTesterNumber = "+447700900123"

// TestOperatorPageDoublePressDialsOnce posts the same start form twice through
// the real dial service, fake Twilio and fake whagent-net, and checks Twilio
// sees one dial and one call is stored.
func TestOperatorPageDoublePressDialsOnce(t *testing.T) {
	st := newOperatorPageStore()
	tester := store.Identity{Iss: operatorPageTestIssuer, Sub: "tester-double"}
	entry := st.seedEntry(store.TesterEntry{
		Tester:         tester,
		AgreedAt:       operatorPageTestNow.Add(-24 * time.Hour),
		WordingVersion: "v1",
		AddedBy:        operatorPageTestOperator,
	})

	whagent, err := fakes.NewWhagentNet()
	if err != nil {
		t.Fatalf("start fake whagent-net: %v", err)
	}
	t.Cleanup(whagent.Close)
	conn, err := grpc.NewClient(whagent.Addr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc client: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	twilioSrv := fakes.NewTwilio()
	t.Cleanup(twilioSrv.Close)
	numbers := fakes.NewTesterNumbers(operatorPageTestTesterNumber)
	svc := dial.New(
		st,
		agentsession.New(conn),
		twilio.New(twilio.Config{BaseURL: twilioSrv.URL(), AccountSID: "AC-test", AuthToken: "token"}, nil),
		numbers,
		dial.Config{
			AgentID:         "agent-double-press",
			FromNumber:      "+15550001111",
			CallbackBaseURL: "https://calling.example",
			TwimlURL:        "https://calling.example/twiml",
			RingSeconds:     30,
			MaxSeconds:      600,
			Limits:          store.DailyLimits{MaxCalls: 10, MaxReservedSeconds: 3600},
		},
		func() time.Time { return operatorPageTestNow },
	)

	auth := newOperatorPageAuth()
	app := New(Config{Issuer: operatorPageTestIssuer, OperatorRole: DefaultOperatorRole}, Deps{
		Auth:   auth,
		Store:  st,
		Dialer: svc,
		Ender:  &operatorPageEnder{},
		Now:    func() time.Time { return operatorPageTestNow },
	})
	mux := http.NewServeMux()
	app.Register(mux)
	rig := &operatorPageRig{auth: auth, store: st, dialer: &operatorPageDialer{}, ender: &operatorPageEnder{}, mux: mux}

	// The page carries the start key the form will submit.
	getRec := rig.do(t, http.MethodGet, "/", "operator", nil)
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", getRec.Code)
	}
	page := getRec.Body.String()
	keyMatch := regexp.MustCompile(`name="start_key" value="([^"]+)"`).FindStringSubmatch(page)
	if len(keyMatch) != 2 {
		t.Fatalf("page has no start_key field: %q", page)
	}
	startKey := keyMatch[1]
	if _, err := uuid.Parse(startKey); err != nil {
		t.Fatalf("start_key = %q, want a uuid: %v", startKey, err)
	}

	form := url.Values{
		"start_key":  {startKey},
		"tester_id":  {entry.ID.String()},
		"round_name": {"round-double"},
	}
	for i := 0; i < 2; i++ {
		rec := rig.do(t, http.MethodPost, "/calls/start", "operator", form)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /calls/start #%d status = %d, want 200", i+1, rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "The call has started.") {
			t.Errorf("POST /calls/start #%d body = %q", i+1, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), operatorPageTestTesterNumber) {
			t.Errorf("POST /calls/start #%d page shows the tester's number", i+1)
		}
	}

	creates := 0
	for _, req := range twilioSrv.Requests() {
		if req.Method == http.MethodPost && strings.HasSuffix(req.Path, "/Calls.json") {
			creates++
		}
	}
	if creates != 1 {
		t.Fatalf("Twilio dials = %d, want 1", creates)
	}
	if n := st.callCount(); n != 1 {
		t.Fatalf("stored calls = %d, want 1", n)
	}
	if n := len(whagent.Started()); n != 1 {
		t.Fatalf("whagent-net sessions started = %d, want 1", n)
	}
	if n := len(numbers.Asked()); n != 1 {
		t.Fatalf("number reads = %d, want 1", n)
	}

	// A fresh key while the first call is still live is refused as already live
	// and dials nobody.
	rec := rig.do(t, http.MethodPost, "/calls/start", "operator", url.Values{
		"start_key":  {uuid.NewString()},
		"tester_id":  {entry.ID.String()},
		"round_name": {"round-double-again"},
	})
	if !strings.Contains(rec.Body.String(), "Nobody was rung: tester already has a live call.") {
		t.Errorf("second start body = %q", rec.Body.String())
	}
	creates = 0
	for _, req := range twilioSrv.Requests() {
		if req.Method == http.MethodPost && strings.HasSuffix(req.Path, "/Calls.json") {
			creates++
		}
	}
	if creates != 1 {
		t.Fatalf("Twilio dials after fresh key = %d, want 1", creates)
	}
}
