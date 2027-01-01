package handlers

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/whale-net/everything/libs/go/grpcauth"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// GetContext is the read-only Context API's single RPC: it serves explicit
// ordered ID lists and single-head parent chains off the shared
// session.CachingContextStore wired onto SessionServer. Read authorization
// matches GetSession/ReadTranscript: any authenticated caller may read any
// session, and a caller without read access is denied.
func (s *SessionServer) GetContext(ctx context.Context, req *pb.GetContextRequest) (*pb.GetContextResponse, error) {
	if _, ok := grpcauth.ClaimsFromContext(ctx); !ok {
		return nil, status.Error(codes.PermissionDenied, "caller lacks read access to session context")
	}

	sessionID, err := uuid.Parse(req.GetSessionId())
	if err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid session_id: %v", err)
	}

	sess, err := s.store.Sessions().GetByID(ctx, sessionID)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get session: %v", err)
	}
	if sess == nil {
		return nil, status.Error(codes.NotFound, "session not found")
	}
	if !s.canReadContext(ctx, sess) {
		return nil, status.Error(codes.NotFound, "session not found")
	}

	if s.contextStore == nil {
		return nil, status.Error(codes.Unavailable, "context store not configured")
	}

	var records []session.ContextRecord
	switch lookup := req.GetLookup().(type) {
	case *pb.GetContextRequest_ExplicitIds:
		ids, parseErr := parseContextRecordIDs(lookup.ExplicitIds.GetIds())
		if parseErr != nil {
			return nil, parseErr
		}
		records, err = s.contextStore.GetRecordsByIDs(ctx, sessionID, ids)
		if err != nil {
			return nil, mapContextStoreError(err)
		}
		if foreign := foreignContextRecordIDs(records, sessionID); len(foreign) > 0 {
			return nil, status.Errorf(codes.NotFound, "context records not found: %s", joinContextRecordIDs(foreign))
		}
	case *pb.GetContextRequest_HeadId:
		headID, parseErr := uuid.Parse(lookup.HeadId)
		if parseErr != nil {
			return nil, status.Errorf(codes.InvalidArgument, "invalid head_id: %v", parseErr)
		}
		records, err = s.contextStore.ResolveHeadChain(ctx, sessionID, headID, s.contextChainLimitsOrDefault())
		if err != nil {
			return nil, mapContextStoreError(err)
		}
		if foreign := foreignContextRecordIDs(records, sessionID); len(foreign) > 0 {
			return nil, status.Errorf(codes.FailedPrecondition, "context chain link missing: %s", joinContextRecordIDs(foreign))
		}
	default:
		return nil, status.Error(codes.InvalidArgument, "oneof lookup must set explicit_ids or head_id")
	}

	out := make([]*pb.ContextRecord, len(records))
	for i, rec := range records {
		out[i] = contextRecordToProto(rec)
	}
	return &pb.GetContextResponse{Records: out}, nil
}

func parseContextRecordIDs(raw []string) ([]uuid.UUID, error) {
	ids := make([]uuid.UUID, len(raw))
	for i, s := range raw {
		id, err := uuid.Parse(s)
		if err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "invalid context record id %q: %v", s, err)
		}
		ids[i] = id
	}
	return ids, nil
}

// foreignContextRecordIDs catches session-mismatched records that the shared
// ID-keyed cache could otherwise serve across sessions.
func foreignContextRecordIDs(records []session.ContextRecord, sessionID uuid.UUID) []uuid.UUID {
	var foreign []uuid.UUID
	for _, rec := range records {
		if rec.SessionID != sessionID {
			foreign = append(foreign, rec.ID)
		}
	}
	return foreign
}

func joinContextRecordIDs(ids []uuid.UUID) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = id.String()
	}
	return strings.Join(parts, ", ")
}

func mapContextStoreError(err error) error {
	var notFound *session.ErrContextNotFound
	switch {
	case errors.As(err, &notFound):
		return status.Errorf(codes.NotFound, "context records not found: %s", joinContextRecordIDs(notFound.MissingIDs))
	case errors.Is(err, session.ErrContextMissingLink), errors.Is(err, session.ErrContextCycle):
		return status.Errorf(codes.FailedPrecondition, "%v", err)
	case errors.Is(err, session.ErrContextChainLimitExceeded):
		return status.Errorf(codes.ResourceExhausted, "%v", err)
	default:
		return status.Errorf(codes.Internal, "get context: %v", err)
	}
}

func contextRecordToProto(rec session.ContextRecord) *pb.ContextRecord {
	out := &pb.ContextRecord{
		Id:             rec.ID.String(),
		SessionId:      rec.SessionID.String(),
		Kind:           rec.Kind,
		ExplicitRefIds: contextRecordIDStrings(rec.ExplicitRefIDs),
		Payload:        rec.Payload,
		ByteSize:       rec.ByteSize,
		Sha256:         rec.SHA256,
		CreatedAt:      timestamppb.New(rec.CreatedAt),
	}
	if rec.ParentHeadID != nil {
		parent := rec.ParentHeadID.String()
		out.ParentHeadId = &parent
	}
	return out
}

func contextRecordIDStrings(ids []uuid.UUID) []string {
	if len(ids) == 0 {
		return nil
	}
	out := make([]string, len(ids))
	for i, id := range ids {
		out[i] = id.String()
	}
	return out
}
