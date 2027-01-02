package handlers

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/libs/go/logging"
	"github.com/whale-net/everything/whagent_net/llm"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

// MaxSpeechAudioBytes is the largest recording TranscribeSpeech accepts
// (16 MiB), matching the UI route's body limit.
const MaxSpeechAudioBytes = 16 << 20

// DefaultSpeechTranscriptionModel is the transcription model used when
// WHAGENT_SPEECH_TRANSCRIPTION_MODEL is unset.
const DefaultSpeechTranscriptionModel = "openai/whisper-large-v3-turbo"

const (
	// DefaultSpeechModel is the text-to-speech model used when
	// WHAGENT_SPEECH_MODEL is unset.
	DefaultSpeechModel = "hexgrad/kokoro-82m"
	// DefaultSpeechVoice is the voice used when WHAGENT_SPEECH_VOICE is unset.
	DefaultSpeechVoice = "af_heart"
	// DefaultSpeechMaxChars is the per-request text limit used when
	// WHAGENT_SPEECH_MAX_CHARS is unset.
	DefaultSpeechMaxChars = 1000
	// MinSpeechMaxChars and MaxSpeechMaxChars bound WHAGENT_SPEECH_MAX_CHARS.
	MinSpeechMaxChars = 100
	MaxSpeechMaxChars = 10000
)

// speechTranscriptionTimeout bounds the detached provider call and the
// detached cost-record update.
const speechTranscriptionTimeout = 60 * time.Second

// SpeechConfig holds the deployment's speech settings, both transcription
// and spoken replies. MaxChars is the most code points one spoken reply
// request carries; zero means DefaultSpeechMaxChars.
type SpeechConfig struct {
	TranscriptionModel string
	RestrictProviders  bool
	SpeechModel        string
	Voice              string
	MaxChars           int
}

// SpeechClient is the speech provider TranscribeSpeech and SpeakReply call.
type SpeechClient interface {
	Transcribe(ctx context.Context, req llm.TranscriptionRequest) (llm.TranscriptionResult, error)
	Synthesize(ctx context.Context, req llm.SynthesisRequest) (llm.SynthesisResult, error)
}

// SetSpeechClient wires the speech provider and settings for
// TranscribeSpeech and SpeakReply.
func (s *SessionServer) SetSpeechClient(client SpeechClient, cfg SpeechConfig) {
	s.speechClient = client
	s.speechConfig = cfg
}

// TranscribeSpeech transcribes recorded audio for a session, opening a
// speech_usage row for the cost before calling the provider.
func (s *SessionServer) TranscribeSpeech(ctx context.Context, req *pb.TranscribeSpeechRequest) (*pb.TranscribeSpeechResponse, error) {
	sess, caller, err := s.authorizeTurn(ctx, req.GetSessionId())
	if err != nil {
		return nil, err
	}

	audio := req.GetAudio()
	if len(audio) == 0 {
		return nil, status.Error(codes.InvalidArgument, "audio is required")
	}
	format, err := llm.SpeechAudioFormat(req.GetMimeType())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "unsupported audio type")
	}
	if len(audio) > MaxSpeechAudioBytes {
		return nil, status.Errorf(codes.InvalidArgument, "audio exceeds %d byte limit", MaxSpeechAudioBytes)
	}
	if s.speechClient == nil {
		return nil, status.Error(codes.Unavailable, "speech transcription is not configured")
	}
	if s.speechStore == nil {
		return nil, status.Error(codes.Internal, "speech usage store is not configured")
	}

	model := s.speechConfig.TranscriptionModel
	if model == "" {
		model = DefaultSpeechTranscriptionModel
	}

	rowID, err := s.speechStore.BeginRequest(ctx, sess.SessionID, caller, session.SpeechToText, model)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "record speech request: %v", err)
	}

	providerCtx, providerCancel := context.WithTimeout(context.WithoutCancel(ctx), speechTranscriptionTimeout)
	defer providerCancel()

	result, transcribeErr := s.speechClient.Transcribe(providerCtx, llm.TranscriptionRequest{
		Model:             model,
		Audio:             audio,
		Format:            format,
		RestrictProviders: s.speechConfig.RestrictProviders,
	})

	if transcribeErr != nil {
		var speechErr *llm.SpeechError
		notCharged := errors.As(transcribeErr, &speechErr) && speechErr.NotCharged
		if notCharged {
			s.finishSpeechRequest(ctx, rowID, true, nil, nil)
		} else {
			var generationID *string
			if errors.As(transcribeErr, &speechErr) {
				generationID = speechErr.GenerationID
			}
			s.finishSpeechRequest(ctx, rowID, false, generationID, nil)
		}
		return nil, s.speechProviderError(ctx, sess.SessionID, transcribeErr, providerCtx)
	}

	s.finishSpeechRequest(ctx, rowID, false, result.GenerationID, result.CostUSD)

	text := result.Text
	if strings.TrimSpace(text) == "" {
		text = ""
	}
	return &pb.TranscribeSpeechResponse{Text: text}, nil
}

// finishSpeechRequest discards a request the provider did not charge, or
// settles the row with what the provider reported. It runs on a context
// detached from the caller's cancellation so a disconnected caller still
// leaves the real cost on the record.
func (s *SessionServer) finishSpeechRequest(ctx context.Context, rowID uuid.UUID, discard bool, generationID *string, costUSD *float64) {
	updateCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), speechTranscriptionTimeout)
	defer cancel()

	var err error
	if discard {
		err = s.speechStore.DiscardRequest(updateCtx, rowID)
	} else {
		err = s.speechStore.SettleRequest(updateCtx, rowID, generationID, costUSD)
	}
	if err != nil {
		logging.Get("speech").WarnContext(ctx, "failed to update speech usage record", "error", err)
	}
}

// speechProviderError maps a provider failure to a gRPC status without
// echoing audio, transcript or provider response bodies.
func (s *SessionServer) speechProviderError(ctx context.Context, sessionID uuid.UUID, err error, providerCtx context.Context) error {
	var speechErr *llm.SpeechError
	if errors.As(err, &speechErr) && speechErr.NoQualifyingProvider {
		logging.Get("speech").WarnContext(ctx, "speech transcription has no qualifying provider", "session_id", sessionID.String())
		return status.Errorf(codes.FailedPrecondition, "no provider meeting the deployment's restriction serves the speech model %q", s.effectiveTranscriptionModel())
	}
	if providerCtx.Err() == context.DeadlineExceeded || errors.Is(err, context.DeadlineExceeded) {
		logging.Get("speech").WarnContext(ctx, "speech transcription timed out", "session_id", sessionID.String())
		return status.Error(codes.DeadlineExceeded, "speech transcription timed out")
	}
	logging.Get("speech").WarnContext(ctx, "speech transcription failed", "session_id", sessionID.String(), "error", err)
	return status.Error(codes.Unavailable, "speech transcription provider unavailable")
}

func (s *SessionServer) effectiveTranscriptionModel() string {
	if s.speechConfig.TranscriptionModel != "" {
		return s.speechConfig.TranscriptionModel
	}
	return DefaultSpeechTranscriptionModel
}
