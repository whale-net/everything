package handlers

import (
	"github.com/whale-net/everything/whagent_net/events"
	pb "github.com/whale-net/everything/whagent_net/protos"
)

// responseEventFields maps a committed response-contract event to its typed
// wire fields. Both ReadTranscript and StreamEvents pass every event through
// transcriptEventToProto, so live, reconnect, and archived reads produce the
// identical typed progress or terminal outcome. Candidate content is never
// stored in these events, so nothing here can reveal rejected values.
func responseEventFields(ev events.Event) (*pb.ResponseProgress, *pb.ResponseOutcome) {
	progress, outcome, ok := events.ResponseEventPayload(ev.Type, ev.Payload)
	if !ok {
		return nil, nil
	}
	if progress != nil {
		return &pb.ResponseProgress{
			Attempt:      progress.Attempt,
			AttemptLimit: progress.AttemptLimit,
		}, nil
	}
	if outcome == nil {
		return nil, nil
	}
	return nil, responseOutcomeToProto(*outcome)
}

func responseOutcomeToProto(outcome events.ResponseOutcome) *pb.ResponseOutcome {
	if outcome.AcceptedJSON != nil && outcome.Failure == nil {
		return &pb.ResponseOutcome{
			Outcome: &pb.ResponseOutcome_AcceptedJson{AcceptedJson: *outcome.AcceptedJSON},
		}
	}
	if outcome.Failure != nil && outcome.AcceptedJSON == nil {
		f := outcome.Failure
		return &pb.ResponseOutcome{
			Outcome: &pb.ResponseOutcome_Failure{Failure: &pb.ResponseFailure{
				Code:         f.Code,
				AttemptsUsed: f.AttemptsUsed,
				AttemptLimit: f.AttemptLimit,
				Path:         f.Path,
				Reason:       f.Reason,
			}},
		}
	}
	return nil
}
