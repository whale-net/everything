package handlers

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// SpeakReply returns one part of the spoken audio for a stored assistant
// reply, reading no caller-supplied text. Access rules match ReadTranscript.
func (s *SessionServer) SpeakReply(ctx context.Context, req *pb.SpeakReplyRequest) (*pb.SpeakReplyResponse, error) {
	return nil, status.Error(codes.Unimplemented, "SpeakReply is not implemented yet")
}
