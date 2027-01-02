package agentsession_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/whale-net/everything/calling/agentsession"
	"github.com/whale-net/everything/calling/fakes"
	"github.com/whale-net/everything/libs/go/grpcauth"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

const (
	agentsessionTestAgentID = "agent-phone-test"
	agentsessionTestIssuer  = "https://sso.example/realms/whale"
)

var agentsessionTestTester = agentsession.Identity{Iss: agentsessionTestIssuer, Sub: "tester-01"}

func newAgentsessionTestClient(t *testing.T) (*agentsession.Client, *fakes.WhagentNet) {
	t.Helper()
	fake, err := fakes.NewWhagentNet()
	if err != nil {
		t.Fatalf("start fake whagent-net: %v", err)
	}
	t.Cleanup(fake.Close)
	conn, err := grpc.NewClient(fake.Addr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("grpc client: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return agentsession.New(conn), fake
}

func TestAgentsessionSessionsPrivateReadsTheAgent(t *testing.T) {
	client, fake := newAgentsessionTestClient(t)
	ctx := context.Background()

	private, err := client.SessionsPrivate(ctx, agentsessionTestAgentID)
	if err != nil || !private {
		t.Fatalf("SessionsPrivate = %v, %v, want true, nil", private, err)
	}
	fake.SetSessionsPrivate(false)
	private, err = client.SessionsPrivate(ctx, agentsessionTestAgentID)
	if err != nil || private {
		t.Fatalf("SessionsPrivate after change = %v, %v, want false, nil", private, err)
	}
}

func TestAgentsessionStartTestSessionActsForTheTester(t *testing.T) {
	client, fake := newAgentsessionTestClient(t)

	sessionID, err := client.StartTestSession(context.Background(), agentsessionTestAgentID, agentsessionTestTester)
	if err != nil {
		t.Fatalf("StartTestSession error = %v, want nil", err)
	}
	if sessionID == "" {
		t.Fatal("StartTestSession returned no session id")
	}

	starts := fake.Started()
	if len(starts) != 1 {
		t.Fatalf("whagent-net starts = %d, want 1", len(starts))
	}
	if got := starts[0].GetAgentId(); got != agentsessionTestAgentID {
		t.Errorf("start agent id = %q, want %q", got, agentsessionTestAgentID)
	}
	obo := starts[0].GetOnBehalfOf()
	if obo == nil || obo.GetIss() != agentsessionTestTester.Iss ||
		obo.GetSub() != agentsessionTestTester.Sub ||
		obo.GetKind() != whagentpb.SubjectKind_SUBJECT_KIND_HUMAN {
		t.Errorf("start on_behalf_of = %v, want the tester as human", obo)
	}
}

func TestAgentsessionStartTestSessionRefusedIsFixedError(t *testing.T) {
	client, fake := newAgentsessionTestClient(t)
	fake.RefuseStarts(true)

	_, err := client.StartTestSession(context.Background(), agentsessionTestAgentID, agentsessionTestTester)
	if !errors.Is(err, agentsession.ErrRefused) {
		t.Fatalf("error = %v, want %v", err, agentsession.ErrRefused)
	}
	if err.Error() != agentsession.ErrRefused.Error() {
		t.Errorf("error text = %q, want the fixed text %q", err.Error(), agentsession.ErrRefused.Error())
	}
}

func TestAgentsessionStopSessionSendsTheStop(t *testing.T) {
	client, fake := newAgentsessionTestClient(t)
	ctx := context.Background()

	sessionID, err := client.StartTestSession(ctx, agentsessionTestAgentID, agentsessionTestTester)
	if err != nil {
		t.Fatalf("StartTestSession error = %v, want nil", err)
	}
	if err := client.StopSession(ctx, sessionID); err != nil {
		t.Fatalf("StopSession error = %v, want nil", err)
	}
	stops := fake.Stopped()
	if len(stops) != 1 || stops[0].GetSessionId() != sessionID {
		t.Errorf("whagent-net stops = %v, want one stop for %s", stops, sessionID)
	}
}

func TestAgentsessionDialNeedsConfiguration(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, err := agentsession.Dial(ctx, agentsession.DialConfig{}); !errors.Is(err, agentsession.ErrNotConfigured) {
		t.Errorf("Dial with no address error = %v, want %v", err, agentsession.ErrNotConfigured)
	}
	// OIDC service-account auth with a missing client id cannot be set up.
	if _, err := agentsession.Dial(ctx, agentsession.DialConfig{
		Address:  "127.0.0.1:1",
		AuthMode: grpcauth.AuthModeOIDC,
		TokenURL: "https://sso.example/token",
	}); !errors.Is(err, agentsession.ErrNotConfigured) {
		t.Errorf("Dial with incomplete auth error = %v, want %v", err, agentsession.ErrNotConfigured)
	}
}

func TestAgentsessionDialConnectsWithNoAuth(t *testing.T) {
	fake, err := fakes.NewWhagentNet()
	if err != nil {
		t.Fatalf("start fake whagent-net: %v", err)
	}
	t.Cleanup(fake.Close)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	client, err := agentsession.Dial(ctx, agentsession.DialConfig{Address: fake.Addr()})
	if err != nil {
		t.Fatalf("Dial error = %v, want nil", err)
	}
	defer func() { _ = client.Close() }()

	private, err := client.SessionsPrivate(ctx, agentsessionTestAgentID)
	if err != nil || !private {
		t.Fatalf("SessionsPrivate = %v, %v, want true, nil", private, err)
	}
}
