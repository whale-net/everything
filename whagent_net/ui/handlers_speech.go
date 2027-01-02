package main

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/whale-net/everything/libs/go/logging"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

const (
	// transcribeMaxAudioBytes is the 16 MiB recording limit for
	// POST /sessions/{id}/transcriptions.
	transcribeMaxAudioBytes = 16 << 20

	defaultSpeechUploadTimeout        = 60 * time.Second
	defaultSpeechTranscriptionTimeout = 60 * time.Second
)

// speechRouteDeadline is the connection read/write budget the speech
// routes extend to: a slow phone upload plus the api's 60-second
// transcription limit.
func (app *App) speechRouteDeadline() time.Duration {
	upload := app.speechUploadTimeout
	if upload <= 0 {
		upload = defaultSpeechUploadTimeout
	}
	transcription := app.speechTranscriptionTimeout
	if transcription <= 0 {
		transcription = defaultSpeechTranscriptionTimeout
	}
	return upload + transcription
}

// extendSpeechRouteDeadline pushes this connection's read and write
// deadlines out to now+budget through http.NewResponseController, which
// reaches the net.Conn through otelhttp's httpsnoop wrapper (it exposes
// Unwrap). Only the speech routes extend their connections; every other
// route keeps the server-wide 15-second ReadTimeout/WriteTimeout.
func extendSpeechRouteDeadline(w http.ResponseWriter, budget time.Duration) error {
	rc := http.NewResponseController(w)
	deadline := time.Now().Add(budget)
	if err := rc.SetReadDeadline(deadline); err != nil {
		return err
	}
	return rc.SetWriteDeadline(deadline)
}

// writeSpeechJSONError writes {"error": "<plain sentence>"} with status.
func writeSpeechJSONError(w http.ResponseWriter, statusCode int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(statusCode)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// speechErrorStatus maps an api gRPC error to an HTTP status that keeps
// not allowed, session ended, too large, provider unavailable and timeout
// distinct.
func speechErrorStatus(err error) int {
	switch status.Code(err) {
	case codes.PermissionDenied:
		return http.StatusForbidden
	case codes.FailedPrecondition:
		return http.StatusConflict
	case codes.InvalidArgument:
		return http.StatusBadRequest
	case codes.NotFound:
		return http.StatusNotFound
	case codes.ResourceExhausted:
		return http.StatusRequestEntityTooLarge
	case codes.Unavailable:
		return http.StatusServiceUnavailable
	case codes.DeadlineExceeded:
		return http.StatusGatewayTimeout
	default:
		return http.StatusInternalServerError
	}
}

// handleTranscribeSpeech is POST /sessions/{id}/transcriptions: it forwards
// the raw recording to the api's TranscribeSpeech RPC using the signed-in
// operator's own forwarded token -- ui never holds the OpenRouter key.
// Audio is read into memory only, never written to disk and never logged.
func (app *App) handleTranscribeSpeech(w http.ResponseWriter, r *http.Request) {
	logger := logging.Get("main")
	ctx := r.Context()

	if err := extendSpeechRouteDeadline(w, app.speechRouteDeadline()); err != nil && !errors.Is(err, http.ErrNotSupported) {
		logger.Warn("failed to extend transcription route deadline", "error", err)
	}

	sessionID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeSpeechJSONError(w, http.StatusBadRequest, "invalid session id")
		return
	}

	// Ownership is checked before the body is read; the api re-checks
	// control and session state.
	if _, ok := app.controlSessionOwner(w, r, sessionID); !ok {
		return
	}

	contentType := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || (mediaType != "audio/webm" && mediaType != "audio/mp4") {
		writeSpeechJSONError(w, http.StatusUnsupportedMediaType, "send the recording with an audio/webm or audio/mp4 content type")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, transcribeMaxAudioBytes)
	audio, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeSpeechJSONError(w, http.StatusRequestEntityTooLarge, "recording is too large: limit is 16 MiB")
			return
		}
		writeSpeechJSONError(w, http.StatusBadRequest, "could not read the recording")
		return
	}

	resp, err := app.session.Client().TranscribeSpeech(ctx, &whagentpb.TranscribeSpeechRequest{
		SessionId: sessionID.String(),
		Audio:     audio,
		MimeType:  contentType,
	})
	if err != nil {
		if isUnexpectedAPIError(err) {
			logger.Error("transcribe speech failed", "session_id", sessionID, "error", err)
		}
		writeSpeechJSONError(w, speechErrorStatus(err), mapAPIError(err))
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"text": resp.GetText()})
}
