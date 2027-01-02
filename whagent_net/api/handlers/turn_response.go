package handlers

import (
	"context"

	"github.com/google/uuid"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
	"github.com/whale-net/everything/whagent_net/session"
)

// validateTurnResponseOverride rejects an invalid one-turn override before a
// turn is signalled, using the same precedence resolver as the worker and UI.
func validateTurnResponseOverride(pinned *pb.ResponseSettings, override *pb.TurnResponseOverride) error {
	_, err := responsecontract.Resolve(pinned, override)
	return err
}

// sendTurnCorrelation returns the turn ordinal the accepted request will run
// under using the session's usage rows. A running turn has a row as soon as
// its first response is recorded.
func (s *SessionServer) sendTurnCorrelation(ctx context.Context, sessionID uuid.UUID) (int32, error) {
	summary, err := s.store.Usage().Summary(ctx, sessionID)
	if err != nil {
		return 0, err
	}
	return int32(summary.TurnsUsed) + 1, nil
}

// acceptedTurnResponse builds SendTurn's asynchronous acceptance response.
// The terminal response outcome is not known at acceptance and is never
// guessed here; callers correlate with Turn and read typed ResponseProgress
// and ResponseOutcome from ReadTranscript or StreamEvents.
func acceptedTurnResponse(sess *session.Session, turn int32) *pb.SendTurnResponse {
	return &pb.SendTurnResponse{Session: sessionToProto(sess), Turn: turn}
}
