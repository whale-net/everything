package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"

	"github.com/whale-net/everything/libs/go/logging"
	whagentpb "github.com/whale-net/everything/whagent_net/protos"
)

const (
	speakMaxRequestBytes = 1 << 10
	// speakMaxResponseBytes matches the api's speech audio receive limit,
	// well above gRPC's 4 MiB default.
	speakMaxResponseBytes = 16 << 20

	defaultSpeechReplyTimeout = 75 * time.Second
)

// speechReplyDeadline is the connection read/write budget for speaking a
// reply: the api allows 60 seconds of synthesis and the server's normal
// 15-second limit would cut it off.
func (app *App) speechReplyDeadline() time.Duration {
	if app.speechReplyTimeout > 0 {
		return app.speechReplyTimeout
	}
	return defaultSpeechReplyTimeout
}

// decodeSpeakRequest reads the JSON body {"offset": <number>} and rejects
// unknown fields so no caller-supplied text can ever be submitted.
func decodeSpeakRequest(w http.ResponseWriter, r *http.Request) (int32, bool) {
	contentType := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil || mediaType != "application/json" {
		writeSpeechJSONError(w, http.StatusUnsupportedMediaType, "send the request as application/json")
		return 0, false
	}

	r.Body = http.MaxBytesReader(w, r.Body, speakMaxRequestBytes)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeSpeechJSONError(w, http.StatusRequestEntityTooLarge, "request is too large: limit is 1 KiB")
			return 0, false
		}
		writeSpeechJSONError(w, http.StatusBadRequest, "could not read the request body")
		return 0, false
	}

	var payload struct {
		Offset int32 `json:"offset"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&payload); err != nil {
		writeSpeechJSONError(w, http.StatusBadRequest, "send a JSON object with only an offset")
		return 0, false
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		writeSpeechJSONError(w, http.StatusBadRequest, "send a JSON object with only an offset")
		return 0, false
	}
	return payload.Offset, true
}

// handleSpeakReply is POST /sessions/{id}/replies/{event_id}/speech: it
// forwards one part's speak request to the api's SpeakReply RPC using the
// signed-in reader's own forwarded token -- ui never holds the OpenRouter
// key. No owner check runs here: anyone who can read the session may
// listen, and the api decides. Audio is held in memory only, never written
// to disk and never logged.
func (app *App) handleSpeakReply(w http.ResponseWriter, r *http.Request) {
	logger := logging.Get("main")
	ctx := r.Context()

	if err := extendSpeechRouteDeadline(w, app.speechReplyDeadline()); err != nil && !errors.Is(err, http.ErrNotSupported) {
		logger.Warn("failed to extend speak reply route deadline", "error", err)
	}

	sessionID, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeSpeechJSONError(w, http.StatusBadRequest, "invalid session id")
		return
	}
	eventID, err := uuid.Parse(r.PathValue("event_id"))
	if err != nil {
		writeSpeechJSONError(w, http.StatusBadRequest, "invalid event id")
		return
	}

	offset, ok := decodeSpeakRequest(w, r)
	if !ok {
		return
	}

	resp, err := app.session.Client().SpeakReply(ctx, &whagentpb.SpeakReplyRequest{
		SessionId: sessionID.String(),
		EventId:   eventID.String(),
		Offset:    offset,
	}, grpc.MaxCallRecvMsgSize(speakMaxResponseBytes))
	if err != nil {
		if isUnexpectedAPIError(err) {
			logger.Error("speak reply failed", "session_id", sessionID, "event_id", eventID, "error", err)
		}
		writeSpeechJSONError(w, speechErrorStatus(err), mapAPIError(err))
		return
	}

	w.Header().Set("Content-Type", resp.GetMimeType())
	w.Header().Set("X-Speech-Next-Offset", strconv.Itoa(int(resp.GetNextOffset())))
	w.Header().Set("X-Speech-Done", strconv.FormatBool(resp.GetDone()))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(resp.GetAudio())
}
