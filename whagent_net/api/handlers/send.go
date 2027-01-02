// SendTurn (issue #2117's write path, FR1). Asynchronous by contract: the
// call returns once the turn is accepted and queued onto the workflow, not
// once it completes -- no "wait for completion" mode, no completion field
// on the response. The operator learns of progress via ReadTranscript (FR2)
// and GetSession (FR3).
package handlers

import (
	"context"
	"unicode/utf8"

	"github.com/google/uuid"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// SendTurn signals the session's running SessionWorkflow with the
// operator's turn input. NOT_FOUND for an unknown session id;
// PERMISSION_DENIED when the caller neither is the session's on_behalf_of
// subject nor an allowlisted client that started it (canControl --
// FR1/C13/FR10; there is no admin override in M1);
// FAILED_PRECONDITION for a session that has already reached a terminal
// status (done/stopped/failed/capped) -- there is no running workflow left
// to signal; INVALID_ARGUMENT for host_context over MaxHostContextBytes or
// not valid UTF-8, refused before any lookup so nothing is signalled.
func (s *SessionServer) SendTurn(ctx context.Context, req *pb.SendTurnRequest) (*pb.SendTurnResponse, error) {
	if err := validateSendTurnHostContext(req.GetHostContext()); err != nil {
		return nil, err
	}
	sess, _, err := s.authorizeTurn(ctx, req.GetSessionId())
	if err != nil {
		return nil, err
	}
	id := sess.SessionID

	override := req.GetResponseOverride()
	if override != nil {
		def, err := s.currentDefinition(ctx, id)
		if err != nil {
			return nil, err
		}
		if err := validateTurnResponseOverride(def.ResponseSettings, override); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "invalid response_override: %v", err)
		}
	}
	turn, err := s.sendTurnCorrelation(ctx, id)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "resolve turn correlation: %v", err)
	}

	// Fire-and-forget: SignalWorkflow queues the turn onto the running
	// workflow and returns as soon as Temporal has accepted it, well before
	// the workflow actually processes it -- exactly the asynchronous
	// contract this RPC promises.
	if err := s.temporalClient.SignalWorkflow(ctx, id.String(), "", signalSendTurn, sendTurnSignal{Input: req.GetInput(), ResponseOverride: override, HostContext: req.GetHostContext()}); err != nil {
		return nil, status.Errorf(codes.Internal, "signal session workflow: %v", err)
	}

	return acceptedTurnResponse(sess, turn), nil
}

// authorizeTurn applies the access and status checks SendTurn and
// TranscribeSpeech share: an unreadable session is NotFound, missing
// control is PermissionDenied, and a terminal session is
// FailedPrecondition.
func (s *SessionServer) authorizeTurn(ctx context.Context, sessionID string) (*session.Session, session.Subject, error) {
	id, err := uuid.Parse(sessionID)
	if err != nil {
		return nil, session.Subject{}, status.Errorf(codes.InvalidArgument, "invalid session_id: %v", err)
	}

	sess, err := s.store.Sessions().GetByID(ctx, id)
	if err != nil {
		return nil, session.Subject{}, status.Errorf(codes.Internal, "get session: %v", err)
	}
	if sess == nil {
		return nil, session.Subject{}, status.Error(codes.NotFound, "session not found")
	}

	caller, clientID, err := s.callerIdentity(ctx)
	if err != nil {
		return nil, session.Subject{}, err
	}
	if !s.canRead(ctx, sess, caller, clientID) {
		return nil, session.Subject{}, status.Error(codes.NotFound, "session not found")
	}
	if !s.canControl(sess, caller, clientID) {
		return nil, session.Subject{}, status.Error(codes.PermissionDenied, "control is scoped to the session's on-behalf-of subject or to an allowlisted client that started it")
	}

	if sess.Status.IsTerminal() {
		return nil, session.Subject{}, status.Errorf(codes.FailedPrecondition, "session %s is already %s", id, sess.Status)
	}

	return sess, caller, nil
}

// sendTurnSignal mirrors worker.SendTurnSignal (whagent_net/worker/
// workflow.go) exactly -- duplicated here for the same `package main`
// reason as sessionWorkflowInput (start.go). Temporal's default JSON data
// converter serializes by field name, so the two types must keep identical
// exported field names, not identical Go types.
type sendTurnSignal struct {
	Input            string
	ResponseOverride *pb.TurnResponseOverride
	HostContext      string
}

// MaxHostContextBytes caps host_context on SendTurn (UTF-8 bytes).
const MaxHostContextBytes = 8192

// validateSendTurnHostContext refuses host_context over MaxHostContextBytes
// or not valid UTF-8. The error names the limit, never the content.
func validateSendTurnHostContext(hostContext string) error {
	if len(hostContext) > MaxHostContextBytes {
		return status.Errorf(codes.InvalidArgument, "host_context is %d bytes; the limit is %d", len(hostContext), MaxHostContextBytes)
	}
	if !utf8.ValidString(hostContext) {
		return status.Error(codes.InvalidArgument, "host_context is not valid UTF-8")
	}
	return nil
}
