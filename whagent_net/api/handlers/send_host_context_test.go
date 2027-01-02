package handlers

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

// Host context is capped in UTF-8 bytes, not runes: "é" is two bytes.
func TestValidateSendTurnHostContext_ByteLimitAndUTF8(t *testing.T) {
	twoByteAtLimit := strings.Repeat("é", MaxHostContextBytes/2)
	cases := []struct {
		name string
		in   string
		code codes.Code
	}{
		{"empty behaves as today", "", codes.OK},
		{"ascii exactly at the limit", strings.Repeat("a", MaxHostContextBytes), codes.OK},
		{"ascii one byte over", strings.Repeat("a", MaxHostContextBytes+1), codes.InvalidArgument},
		{"two-byte runes exactly at the limit", twoByteAtLimit, codes.OK},
		{"two-byte runes then one byte over", twoByteAtLimit + "a", codes.InvalidArgument},
		{"invalid UTF-8", "\xff", codes.InvalidArgument},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateSendTurnHostContext(tc.in)
			if tc.code == codes.OK {
				assert.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Equal(t, tc.code, status.Code(err))
			assert.NotContains(t, err.Error(), tc.in, "the error must not echo host context")
		})
	}
}

// An oversized context must fail before authorization: a zero-value server
// has no store, so reaching authorizeTurn would panic instead of returning.
func TestSendTurn_OversizedHostContextRefusedBeforeLookup(t *testing.T) {
	srv := &SessionServer{}
	_, err := srv.SendTurn(context.Background(), &pb.SendTurnRequest{
		SessionId:   uuid.NewString(),
		Input:       "hi",
		HostContext: proto.String(strings.Repeat("a", MaxHostContextBytes+1)),
	})
	require.Error(t, err)
	assert.Equal(t, codes.InvalidArgument, status.Code(err))
}

// sessionToProto carries the start-time private snapshot; proto3 absent is false.
func TestSessionToProto_CarriesPrivateSessions(t *testing.T) {
	for _, private := range []bool{true, false} {
		sess := &session.Session{
			SessionID:       uuid.New(),
			Status:          session.StatusRunning,
			PrivateSessions: private,
		}
		assert.Equal(t, private, sessionToProto(sess).GetPrivateSessions())
	}
}
