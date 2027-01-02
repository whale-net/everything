package tools

// fakeSessionServiceClient is a hand-rolled pb.SessionServiceClient double
// shared by every test in this package: each RPC's behavior is supplied by
// a caller-set func field (nil means "must not be called" -- calling it
// panics, so a wrongly-invoked RPC fails the test loudly instead of
// returning a misleading zero value), and every call is recorded in
// order in calls so a test can assert exactly which request reached which
// RPC, how many times, and in what order -- e.g. start_session's two-RPC
// composition (issue #2120's Implementation section). This package's tools
// are pure pass-throughs to pb.SessionServiceClient (no business logic, no
// store access), so an interface-level fake proves that contract directly
// without standing up a gRPC server at all.
import (
	"context"

	"google.golang.org/grpc"

	pb "github.com/whale-net/everything/whagent_net/protos"
)

type fakeCall struct {
	rpc string
	req any
}

type fakeSessionServiceClient struct {
	startSessionFunc          func(ctx context.Context, in *pb.StartSessionRequest) (*pb.StartSessionResponse, error)
	sendTurnFunc              func(ctx context.Context, in *pb.SendTurnRequest) (*pb.SendTurnResponse, error)
	stopSessionFunc           func(ctx context.Context, in *pb.StopSessionRequest) (*pb.StopSessionResponse, error)
	getSessionFunc            func(ctx context.Context, in *pb.GetSessionRequest) (*pb.GetSessionResponse, error)
	readTranscriptFunc        func(ctx context.Context, in *pb.ReadTranscriptRequest) (*pb.ReadTranscriptResponse, error)
	getContextFunc            func(ctx context.Context, in *pb.GetContextRequest) (*pb.GetContextResponse, error)
	listAgentsFunc            func(ctx context.Context, in *pb.ListAgentsRequest) (*pb.ListAgentsResponse, error)
	getAgentFunc              func(ctx context.Context, in *pb.GetAgentRequest) (*pb.GetAgentResponse, error)
	updateAgentFunc           func(ctx context.Context, in *pb.UpdateAgentRequest) (*pb.UpdateAgentResponse, error)
	createAgentFunc           func(ctx context.Context, in *pb.CreateAgentRequest) (*pb.CreateAgentResponse, error)
	retireAgentFunc           func(ctx context.Context, in *pb.RetireAgentRequest) (*pb.RetireAgentResponse, error)
	listModelDefinitionsFunc  func(ctx context.Context, in *pb.ListModelDefinitionsRequest) (*pb.ListModelDefinitionsResponse, error)
	getModelDefinitionFunc    func(ctx context.Context, in *pb.GetModelDefinitionRequest) (*pb.GetModelDefinitionResponse, error)
	createModelDefinitionFunc func(ctx context.Context, in *pb.CreateModelDefinitionRequest) (*pb.CreateModelDefinitionResponse, error)
	updateModelDefinitionFunc func(ctx context.Context, in *pb.UpdateModelDefinitionRequest) (*pb.UpdateModelDefinitionResponse, error)
	retireModelDefinitionFunc func(ctx context.Context, in *pb.RetireModelDefinitionRequest) (*pb.RetireModelDefinitionResponse, error)

	calls []fakeCall
}

func (f *fakeSessionServiceClient) StartSession(ctx context.Context, in *pb.StartSessionRequest, _ ...grpc.CallOption) (*pb.StartSessionResponse, error) {
	f.calls = append(f.calls, fakeCall{"StartSession", in})
	if f.startSessionFunc == nil {
		panic("fakeSessionServiceClient: StartSession called but no startSessionFunc set")
	}
	return f.startSessionFunc(ctx, in)
}

func (f *fakeSessionServiceClient) SendTurn(ctx context.Context, in *pb.SendTurnRequest, _ ...grpc.CallOption) (*pb.SendTurnResponse, error) {
	f.calls = append(f.calls, fakeCall{"SendTurn", in})
	if f.sendTurnFunc == nil {
		panic("fakeSessionServiceClient: SendTurn called but no sendTurnFunc set")
	}
	return f.sendTurnFunc(ctx, in)
}

func (f *fakeSessionServiceClient) StopSession(ctx context.Context, in *pb.StopSessionRequest, _ ...grpc.CallOption) (*pb.StopSessionResponse, error) {
	f.calls = append(f.calls, fakeCall{"StopSession", in})
	if f.stopSessionFunc == nil {
		panic("fakeSessionServiceClient: StopSession called but no stopSessionFunc set")
	}
	return f.stopSessionFunc(ctx, in)
}

func (f *fakeSessionServiceClient) GetSession(ctx context.Context, in *pb.GetSessionRequest, _ ...grpc.CallOption) (*pb.GetSessionResponse, error) {
	f.calls = append(f.calls, fakeCall{"GetSession", in})
	if f.getSessionFunc == nil {
		panic("fakeSessionServiceClient: GetSession called but no getSessionFunc set")
	}
	return f.getSessionFunc(ctx, in)
}

// ListSessions has no matching tool (issue #2120's Implementation section:
// no list_agents/list_sessions tool in M1) -- any test that reaches this is
// exercising a code path this package must never have.
func (f *fakeSessionServiceClient) ListSessions(context.Context, *pb.ListSessionsRequest, ...grpc.CallOption) (*pb.ListSessionsResponse, error) {
	panic("fakeSessionServiceClient: ListSessions called -- no whagent-net mcp tool forwards to this RPC")
}

func (f *fakeSessionServiceClient) ReadTranscript(ctx context.Context, in *pb.ReadTranscriptRequest, _ ...grpc.CallOption) (*pb.ReadTranscriptResponse, error) {
	f.calls = append(f.calls, fakeCall{"ReadTranscript", in})
	if f.readTranscriptFunc == nil {
		panic("fakeSessionServiceClient: ReadTranscript called but no readTranscriptFunc set")
	}
	return f.readTranscriptFunc(ctx, in)
}

func (f *fakeSessionServiceClient) GetContext(ctx context.Context, in *pb.GetContextRequest, _ ...grpc.CallOption) (*pb.GetContextResponse, error) {
	f.calls = append(f.calls, fakeCall{"GetContext", in})
	if f.getContextFunc == nil {
		panic("fakeSessionServiceClient: GetContext called but no getContextFunc set")
	}
	return f.getContextFunc(ctx, in)
}

// ListAgentDefinitionScopes has no matching tool -- like ListSessions
// above, any test that reaches this is exercising a code path this
// package must never have.
func (f *fakeSessionServiceClient) ListAgentDefinitionScopes(context.Context, *pb.ListAgentDefinitionScopesRequest, ...grpc.CallOption) (*pb.ListAgentDefinitionScopesResponse, error) {
	panic("fakeSessionServiceClient: ListAgentDefinitionScopes called -- no whagent-net mcp tool forwards to this RPC")
}

// GetSessionUsage has no matching tool yet (issue #2238 is the RPC's
// read-path task; a UI/tool consumer is separate scope) -- any test that
// reaches this is exercising a code path this package must never have.
func (f *fakeSessionServiceClient) GetSessionUsage(context.Context, *pb.GetSessionUsageRequest, ...grpc.CallOption) (*pb.GetSessionUsageResponse, error) {
	panic("fakeSessionServiceClient: GetSessionUsage called -- no whagent-net mcp tool forwards to this RPC")
}

// GetUsageReport has no matching tool.
func (f *fakeSessionServiceClient) GetUsageReport(context.Context, *pb.GetUsageReportRequest, ...grpc.CallOption) (*pb.GetUsageReportResponse, error) {
	panic("fakeSessionServiceClient: GetUsageReport called -- no whagent-net mcp tool forwards to this RPC")
}

// TranscribeSpeech has no matching tool.
func (f *fakeSessionServiceClient) TranscribeSpeech(context.Context, *pb.TranscribeSpeechRequest, ...grpc.CallOption) (*pb.TranscribeSpeechResponse, error) {
	panic("fakeSessionServiceClient: TranscribeSpeech called -- no whagent-net mcp tool forwards to this RPC")
}

// SpeakReply has no matching tool.
func (f *fakeSessionServiceClient) SpeakReply(context.Context, *pb.SpeakReplyRequest, ...grpc.CallOption) (*pb.SpeakReplyResponse, error) {
	panic("fakeSessionServiceClient: SpeakReply called -- no whagent-net mcp tool forwards to this RPC")
}

// GetSpeechReport has no matching tool.
func (f *fakeSessionServiceClient) GetSpeechReport(context.Context, *pb.GetSpeechReportRequest, ...grpc.CallOption) (*pb.GetSpeechReportResponse, error) {
	panic("fakeSessionServiceClient: GetSpeechReport called -- no whagent-net mcp tool forwards to this RPC")
}

// StreamEvents (issue #2239) has no matching tool -- like ListSessions
// above, any test that reaches this is exercising a code path this
// package must never have.
func (f *fakeSessionServiceClient) StreamEvents(context.Context, *pb.StreamEventsRequest, ...grpc.CallOption) (pb.SessionService_StreamEventsClient, error) {
	panic("fakeSessionServiceClient: StreamEvents called -- no whagent-net mcp tool forwards to this RPC")
}

func (f *fakeSessionServiceClient) ListAgents(ctx context.Context, in *pb.ListAgentsRequest, _ ...grpc.CallOption) (*pb.ListAgentsResponse, error) {
	f.calls = append(f.calls, fakeCall{"ListAgents", in})
	if f.listAgentsFunc == nil {
		panic("fakeSessionServiceClient: ListAgents called but no listAgentsFunc set")
	}
	return f.listAgentsFunc(ctx, in)
}

func (f *fakeSessionServiceClient) GetAgent(ctx context.Context, in *pb.GetAgentRequest, _ ...grpc.CallOption) (*pb.GetAgentResponse, error) {
	f.calls = append(f.calls, fakeCall{"GetAgent", in})
	if f.getAgentFunc == nil {
		panic("fakeSessionServiceClient: GetAgent called but no getAgentFunc set")
	}
	return f.getAgentFunc(ctx, in)
}

func (f *fakeSessionServiceClient) GetModelDefinition(ctx context.Context, in *pb.GetModelDefinitionRequest, _ ...grpc.CallOption) (*pb.GetModelDefinitionResponse, error) {
	f.calls = append(f.calls, fakeCall{"GetModelDefinition", in})
	if f.getModelDefinitionFunc == nil {
		panic("fakeSessionServiceClient: GetModelDefinition called but no getModelDefinitionFunc set")
	}
	return f.getModelDefinitionFunc(ctx, in)
}

func (f *fakeSessionServiceClient) CreateModelDefinition(ctx context.Context, in *pb.CreateModelDefinitionRequest, _ ...grpc.CallOption) (*pb.CreateModelDefinitionResponse, error) {
	f.calls = append(f.calls, fakeCall{"CreateModelDefinition", in})
	if f.createModelDefinitionFunc == nil {
		panic("fakeSessionServiceClient: CreateModelDefinition called but no createModelDefinitionFunc set")
	}
	return f.createModelDefinitionFunc(ctx, in)
}

func (f *fakeSessionServiceClient) UpdateModelDefinition(ctx context.Context, in *pb.UpdateModelDefinitionRequest, _ ...grpc.CallOption) (*pb.UpdateModelDefinitionResponse, error) {
	f.calls = append(f.calls, fakeCall{"UpdateModelDefinition", in})
	if f.updateModelDefinitionFunc == nil {
		panic("fakeSessionServiceClient: UpdateModelDefinition called but no updateModelDefinitionFunc set")
	}
	return f.updateModelDefinitionFunc(ctx, in)
}

func (f *fakeSessionServiceClient) RetireModelDefinition(ctx context.Context, in *pb.RetireModelDefinitionRequest, _ ...grpc.CallOption) (*pb.RetireModelDefinitionResponse, error) {
	f.calls = append(f.calls, fakeCall{"RetireModelDefinition", in})
	if f.retireModelDefinitionFunc == nil {
		panic("fakeSessionServiceClient: RetireModelDefinition called but no retireModelDefinitionFunc set")
	}
	return f.retireModelDefinitionFunc(ctx, in)
}

func (f *fakeSessionServiceClient) ListModelDefinitions(ctx context.Context, in *pb.ListModelDefinitionsRequest, _ ...grpc.CallOption) (*pb.ListModelDefinitionsResponse, error) {
	f.calls = append(f.calls, fakeCall{"ListModelDefinitions", in})
	if f.listModelDefinitionsFunc == nil {
		panic("fakeSessionServiceClient: ListModelDefinitions called but no listModelDefinitionsFunc set")
	}
	return f.listModelDefinitionsFunc(ctx, in)
}

func (f *fakeSessionServiceClient) UpdateAgent(ctx context.Context, in *pb.UpdateAgentRequest, _ ...grpc.CallOption) (*pb.UpdateAgentResponse, error) {
	f.calls = append(f.calls, fakeCall{"UpdateAgent", in})
	if f.updateAgentFunc == nil {
		panic("fakeSessionServiceClient: UpdateAgent called but no updateAgentFunc set")
	}
	return f.updateAgentFunc(ctx, in)
}

func (f *fakeSessionServiceClient) CreateAgent(ctx context.Context, in *pb.CreateAgentRequest, _ ...grpc.CallOption) (*pb.CreateAgentResponse, error) {
	f.calls = append(f.calls, fakeCall{"CreateAgent", in})
	if f.createAgentFunc == nil {
		panic("fakeSessionServiceClient: CreateAgent called but no createAgentFunc set")
	}
	return f.createAgentFunc(ctx, in)
}

func (f *fakeSessionServiceClient) RetireAgent(ctx context.Context, in *pb.RetireAgentRequest, _ ...grpc.CallOption) (*pb.RetireAgentResponse, error) {
	f.calls = append(f.calls, fakeCall{"RetireAgent", in})
	if f.retireAgentFunc == nil {
		panic("fakeSessionServiceClient: RetireAgent called but no retireAgentFunc set")
	}
	return f.retireAgentFunc(ctx, in)
}

func (f *fakeSessionServiceClient) GetDashboardSummary(context.Context, *pb.GetDashboardSummaryRequest, ...grpc.CallOption) (*pb.GetDashboardSummaryResponse, error) {
	panic("fakeSessionServiceClient: GetDashboardSummary called -- no whagent-net mcp tool forwards to this RPC")
}
