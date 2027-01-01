package setuphelp

import (
	"context"
	"errors"
	"testing"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

func newFakeClient(rpc *fakeWhagent) *WhagentClient {
	return &WhagentClient{rpc: rpc}
}

func TestSetupHelpClientDelegationCarriesUserIdentity(t *testing.T) {
	fake := newFakeWhagent()
	client := newFakeClient(fake)

	user := User{LeafLabUserID: 7, OIDCIssuer: "https://keycloak.example/realms/leaflab", OIDCSub: "user-sub-7"}
	sessionID, err := client.StartSession(context.Background(), "leaflab-setup-help", user)
	if err != nil {
		t.Fatalf("StartSession: %v", err)
	}
	if sessionID == "" {
		t.Fatalf("StartSession returned empty session id")
	}
	starts := fake.startsFor()
	if len(starts) != 1 {
		t.Fatalf("StartSession calls = %d, want 1", len(starts))
	}
	req := starts[0]
	if req.GetAgentId() != "leaflab-setup-help" {
		t.Fatalf("AgentId = %q, want leaflab-setup-help", req.GetAgentId())
	}
	obo := req.GetOnBehalfOf()
	if obo == nil {
		t.Fatalf("OnBehalfOf is nil")
	}
	if obo.GetIss() != user.OIDCIssuer || obo.GetSub() != user.OIDCSub {
		t.Fatalf("OnBehalfOf = (%q, %q), want (%q, %q)", obo.GetIss(), obo.GetSub(), user.OIDCIssuer, user.OIDCSub)
	}
	if obo.GetKind() != whagentpb.SubjectKind_SUBJECT_KIND_HUMAN {
		t.Fatalf("OnBehalfOf.Kind = %v, want human", obo.GetKind())
	}

	turn, err := client.SendTurn(context.Background(), sessionID, "hello board")
	if err != nil {
		t.Fatalf("SendTurn: %v", err)
	}
	if turn != 1 {
		t.Fatalf("SendTurn turn = %d, want 1", turn)
	}
	if got := fake.inputs(); len(got) != 1 || got[0] != "hello board" {
		t.Fatalf("SendTurn inputs = %v, want [hello board]", got)
	}

	sess, err := client.GetSession(context.Background(), sessionID)
	if err != nil {
		t.Fatalf("GetSession: %v", err)
	}
	if sess.GetSessionId() != sessionID {
		t.Fatalf("GetSession id = %q, want %q", sess.GetSessionId(), sessionID)
	}

	resp, err := client.ReadTranscript(context.Background(), sessionID, 0)
	if err != nil {
		t.Fatalf("ReadTranscript: %v", err)
	}
	if len(resp.GetEvents()) != 2 {
		t.Fatalf("ReadTranscript events = %d, want 2", len(resp.GetEvents()))
	}
}

func TestSetupHelpClientNoLinkedIdentityStartsNothing(t *testing.T) {
	cases := map[string]User{
		"missing sub":    {LeafLabUserID: 1, OIDCIssuer: "https://issuer"},
		"missing issuer": {LeafLabUserID: 1, OIDCSub: "sub-1"},
		"whitespace sub": {LeafLabUserID: 1, OIDCIssuer: "https://issuer", OIDCSub: "   "},
		"whitespace iss": {LeafLabUserID: 1, OIDCIssuer: "  ", OIDCSub: "sub-1"},
	}
	for name, user := range cases {
		t.Run(name, func(t *testing.T) {
			fake := newFakeWhagent()
			client := newFakeClient(fake)
			if _, err := client.StartSession(context.Background(), "leaflab-setup-help", user); !errors.Is(err, ErrMissingIdentity) {
				t.Fatalf("StartSession err = %v, want ErrMissingIdentity", err)
			}
			if calls := fake.callNames(); len(calls) != 0 {
				t.Fatalf("whagent calls = %v, want none", calls)
			}
		})
	}
}

func TestSetupHelpClientUnconfigured(t *testing.T) {
	ctx := context.Background()
	user := User{LeafLabUserID: 1, OIDCIssuer: "https://issuer", OIDCSub: "sub-1"}
	client := &WhagentClient{}
	if _, err := client.StartSession(ctx, "agent", user); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("StartSession err = %v, want ErrNotConfigured", err)
	}
	if _, err := client.SendTurn(ctx, "s1", "hi"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("SendTurn err = %v, want ErrNotConfigured", err)
	}
	if _, err := client.GetSession(ctx, "s1"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("GetSession err = %v, want ErrNotConfigured", err)
	}
	if _, err := client.ReadTranscript(ctx, "s1", 0); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("ReadTranscript err = %v, want ErrNotConfigured", err)
	}
	var nilClient *WhagentClient
	if _, err := nilClient.SendTurn(ctx, "s1", "hi"); !errors.Is(err, ErrNotConfigured) {
		t.Fatalf("nil client SendTurn err = %v, want ErrNotConfigured", err)
	}
}

func TestSetupHelpNewClientRequiresAddress(t *testing.T) {
	if _, err := NewWhagentClient(context.Background(), Config{}); err == nil {
		t.Fatalf("NewWhagentClient with empty address succeeded, want error")
	}
}

var _ whagentpb.SessionServiceClient = (*fakeWhagent)(nil)
