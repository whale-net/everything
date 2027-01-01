package handlers

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/whagent_net/llm"
	pb "github.com/whale-net/everything/whagent_net/protos"
)

// MaxSpeechAudioBytes is the largest recording TranscribeSpeech accepts
// (16 MiB), matching the UI route's body limit.
const MaxSpeechAudioBytes = 16 << 20

// SpeechConfig holds the deployment's speech transcription settings.
type SpeechConfig struct {
	TranscriptionModel string
	RestrictProviders  bool
}

// SpeechClient is the transcription provider TranscribeSpeech calls.
type SpeechClient interface {
	Transcribe(ctx context.Context, req llm.TranscriptionRequest) (llm.TranscriptionResult, error)
}

// SetSpeechClient wires TranscribeSpeech's provider and settings.
func (s *SessionServer) SetSpeechClient(client SpeechClient, cfg SpeechConfig) {
	s.speechClient = client
	s.speechConfig = cfg
}

// TranscribeSpeech transcribes recorded audio for a session, opening a
// speech_usage row for the cost before calling the provider.
func (s *SessionServer) TranscribeSpeech(ctx context.Context, req *pb.TranscribeSpeechRequest) (*pb.TranscribeSpeechResponse, error) {
	return nil, status.Error(codes.Unimplemented, "TranscribeSpeech not implemented")
}
