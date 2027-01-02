//go:build integration

// Coverage for SendTurn's host_context cap (e254b2cc): 8192 bytes is
// signalled to the workflow, 8193 is refused with INVALID_ARGUMENT, no
// signal is sent and the transcript is untouched. Also checks that
// private_sessions reaches the wire on GetSession.
package handlers_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/whale-net/everything/whagent_net/api/handlers"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

// sendTurnHostContextOf reads HostContext off a recorded SendTurn signal by
// its JSON field name, the same way Temporal's converter serializes it.
func sendTurnHostContextOf(t *testing.T, sig signalCall) string {
	t.Helper()
	raw, err := json.Marshal(sig.Arg)
	require.NoError(t, err)
	var payload struct {
		HostContext string
	}
	require.NoError(t, json.Unmarshal(raw, &payload))
	return payload.HostContext
}

func TestSendTurnHostContext_LimitSignalAndPrivateSessionsOnWire(t *testing.T) {
	srv, store, temporal := newPrivateSessionsTestServer(t, fcmClientID)
	ctx := context.Background()
	private := createPrivateTestSession(t, ctx, store, false)
	plain := createSessionWith(t, ctx, store, func(s *session.Session) {
		s.Subject = fcmServiceSubject
		s.OnBehalfOf = delegatedUserSubject
	})
	caller := privateStarterCtx()
	plainID := plain.SessionID.String()

	transcriptCount := func() int {
		resp, err := srv.ReadTranscript(caller, &pb.ReadTranscriptRequest{SessionId: plainID})
		require.NoError(t, err)
		return len(resp.GetEvents())
	}

	// At the limit: accepted, and the exact context reaches the signal.
	atLimit := strings.Repeat("a", handlers.MaxHostContextBytes)
	resp, err := srv.SendTurn(caller, &pb.SendTurnRequest{SessionId: plainID, Input: "hi", HostContext: proto.String(atLimit)})
	require.NoError(t, err)
	assert.False(t, resp.GetSession().GetPrivateSessions(), "non-private session reports false")
	signals := temporal.signalsSnapshot()
	require.Len(t, signals, 1)
	assert.Equal(t, atLimit, sendTurnHostContextOf(t, signals[0]))

	// One byte over: refused before any signal, and the transcript is untouched.
	before := transcriptCount()
	_, err = srv.SendTurn(caller, &pb.SendTurnRequest{SessionId: plainID, Input: "hi", HostContext: proto.String(atLimit + "a")})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
	assert.Len(t, temporal.signalsSnapshot(), 1, "an oversized host_context must signal nothing")
	assert.Equal(t, before, transcriptCount(), "an oversized host_context must write nothing to the transcript")

	// Omitted host_context signals an empty context, as before this change.
	_, err = srv.SendTurn(caller, &pb.SendTurnRequest{SessionId: plainID, Input: "hi"})
	require.NoError(t, err)
	signals = temporal.signalsSnapshot()
	require.Len(t, signals, 2)
	assert.Empty(t, sendTurnHostContextOf(t, signals[1]))

	// private_sessions is filled from the start-time snapshot on GetSession.
	gotPrivate, err := srv.GetSession(privateOwnerCtx(), &pb.GetSessionRequest{SessionId: private.SessionID.String()})
	require.NoError(t, err)
	assert.True(t, gotPrivate.GetSession().GetPrivateSessions(), "private session reports true")

	gotPlain, err := srv.GetSession(caller, &pb.GetSessionRequest{SessionId: plainID})
	require.NoError(t, err)
	assert.False(t, gotPlain.GetSession().GetPrivateSessions(), "non-private session reports false")
}
