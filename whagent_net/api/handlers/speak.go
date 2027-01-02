package handlers

import (
	"context"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/llm"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
	"github.com/whale-net/everything/whagent_net/speechtext"
)

// SpeakReply returns one part of the spoken audio for a stored assistant
// reply, reading no caller-supplied text. It is a read: access rules match
// ReadTranscript, so an ended session can be listened to by any reader, and
// the reader is the payer. One call makes one provider request for the part
// at req.offset; the server never generates ahead and keeps no audio.
func (s *SessionServer) SpeakReply(ctx context.Context, req *pb.SpeakReplyRequest) (*pb.SpeakReplyResponse, error) {
	sessionID, _, err := s.authorizeTranscriptRead(ctx, req.GetSessionId())
	if err != nil {
		return nil, err
	}
	payer, _, err := s.callerIdentity(ctx)
	if err != nil {
		return nil, err
	}

	eventID, err := uuid.Parse(req.GetEventId())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid event_id: %v", err)
	}
	transcriptEvents, err := s.store.Transcript().ReadByIDs(ctx, sessionID, []uuid.UUID{eventID})
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read transcript: %v", err)
	}
	if len(transcriptEvents) == 0 {
		return nil, status.Error(codes.NotFound, "reply not found")
	}

	ev := transcriptEvents[0]
	text, isReply, err := speechtext.Text(ev.Type, ev.Payload)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "read spoken text: %v", err)
	}
	if !isReply {
		return nil, status.Error(codes.NotFound, "event is not a reply")
	}

	part, nextOffset, done, err := speechtext.NextPart(text, int(req.GetOffset()), s.effectiveSpeechMaxChars())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid offset: %v", err)
	}
	if part == "" && done {
		// Only whitespace remained past the offset: nothing left to speak.
		return &pb.SpeakReplyResponse{NextOffset: int32(nextOffset), Done: true}, nil
	}

	if s.speechClient == nil {
		return nil, status.Error(codes.Unavailable, "speech synthesis is not configured")
	}
	if s.speechStore == nil {
		return nil, status.Error(codes.Internal, "speech usage store is not configured")
	}

	model := s.effectiveSpeechModel()
	rowID, err := s.speechStore.BeginRequest(ctx, sessionID, payer, session.TextToSpeech, model)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "record speech request: %v", err)
	}

	providerCtx, providerCancel := speechProviderContext(ctx)
	defer providerCancel()

	result, synthErr := s.speechClient.Synthesize(providerCtx, llm.SynthesisRequest{
		Model:             model,
		Voice:             s.speechConfig.Voice,
		Text:              part,
		RestrictProviders: s.speechConfig.RestrictProviders,
	})
	if synthErr != nil {
		s.recordSpeechFailure(ctx, rowID, synthErr)
		return nil, s.speechProviderError(ctx, sessionID, synthErr, providerCtx, "speech synthesis", model)
	}

	// The provider reports no cost for synthesis: leave it NULL so the
	// unknown-cost worker fills it in later.
	s.finishSpeechRequest(ctx, rowID, false, result.GenerationID, nil)

	return &pb.SpeakReplyResponse{
		Audio:      result.Audio,
		MimeType:   result.MimeType,
		NextOffset: int32(nextOffset),
		Done:       done,
	}, nil
}
