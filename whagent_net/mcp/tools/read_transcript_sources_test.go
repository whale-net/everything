package tools

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

// read_transcript returns a response's sources with its payload.
func TestReadTranscript_PayloadKeepsSources(t *testing.T) {
	payload := `{"role":"assistant","sources":[{"url":"https://a.example","title":"A"}]}`
	fc := &fakeSessionServiceClient{
		readTranscriptFunc: func(context.Context, *pb.ReadTranscriptRequest) (*pb.ReadTranscriptResponse, error) {
			return &pb.ReadTranscriptResponse{Events: []*pb.TranscriptEvent{
				{EventId: "ev-1", Seq: 1, Type: "assistant_message:0", Payload: []byte(payload)},
			}}, nil
		},
	}
	tool := &readTranscriptTool{client: fc}

	_, out, err := tool.call(context.Background(), nil, ReadTranscriptInput{SessionID: "sess-1"})

	require.NoError(t, err)
	require.Len(t, out.Events, 1)
	assert.Equal(t, payload, out.Events[0].Payload)
}
