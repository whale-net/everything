package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	temporalclient "go.temporal.io/sdk/client"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"

	"github.com/whale-net/everything/libs/go/grpcauth"
	"github.com/whale-net/everything/whagent_net/events"
	"github.com/whale-net/everything/whagent_net/mcp/tools"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

type rcSvcOverrideCase struct {
	Name              string `json:"name"`
	PinnedSchema      string `json:"pinned_schema"`
	PinnedLimit       int32  `json:"pinned_limit"`
	Mode              string `json:"mode"`
	ReplacementSchema string `json:"replacement_schema"`
	OverrideLimit     int32  `json:"override_limit"`
	OverrideLimitSet  bool   `json:"override_limit_set"`
	Valid             bool   `json:"valid"`
	Enforced          bool   `json:"enforced"`
	Limit             int32  `json:"limit"`
	Path              string `json:"path"`
}

type rcSvcFixture struct {
	Canary        string              `json:"canary"`
	OverrideCases []rcSvcOverrideCase `json:"override_cases"`
}

func loadRCSvcFixture(t *testing.T) rcSvcFixture {
	t.Helper()
	path, err := runfiles.Rlocation("_main/whagent_net/conformance/testdata/response_cases.json")
	require.NoError(t, err)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var f rcSvcFixture
	require.NoError(t, json.Unmarshal(raw, &f))
	require.NotEmpty(t, f.Canary)
	require.NotEmpty(t, f.OverrideCases)
	return f
}

func rcSvcSchema(name string) *pb.ResponseSchema {
	switch name {
	case "boolean":
		return &pb.ResponseSchema{Root: &pb.ResponseField{Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_BOOLEAN}}
	case "nested", "object_allow", "object_reject", "object_optional":
		return &pb.ResponseSchema{Root: &pb.ResponseField{
			Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_OBJECT,
			Fields: []*pb.ResponseField{
				{Name: "answer", Type: pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING},
			},
		}}
	default:
		return &pb.ResponseSchema{Root: &pb.ResponseField{
			Type:       pb.ResponseFieldType_RESPONSE_FIELD_TYPE_STRING,
			EnumValues: []string{"ok", "retry"},
		}}
	}
}

func rcSvcInt32(v int32) *int32 { return &v }

type rcSvcSessions struct {
	session.SessionStore
	mu   sync.Mutex
	rows map[uuid.UUID]*session.Session
}

func newRCSvcSessions() *rcSvcSessions {
	return &rcSvcSessions{rows: map[uuid.UUID]*session.Session{}}
}

func (f *rcSvcSessions) Create(_ context.Context, s *session.Session) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := *s
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now
	if cp.PinnedContext != nil {
		cp.PinnedContextBytes = len(*cp.PinnedContext)
	}
	f.rows[s.SessionID] = &cp
	return nil
}

func (f *rcSvcSessions) GetByID(_ context.Context, id uuid.UUID) (*session.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[id]
	if !ok {
		return nil, nil
	}
	cp := *row
	return &cp, nil
}

func (f *rcSvcSessions) GetPinnedContext(_ context.Context, id uuid.UUID) (*string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if row, ok := f.rows[id]; ok {
		return row.PinnedContext, nil
	}
	return nil, nil
}

func (f *rcSvcSessions) UpdateStatus(_ context.Context, id uuid.UUID, st session.Status, terminal *session.TerminalReason) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	row, ok := f.rows[id]
	if !ok {
		return nil
	}
	if row.Status.IsTerminal() && !st.IsTerminal() {
		return nil
	}
	row.Status = st
	if terminal != nil {
		row.CapKind, row.ErrorCategory, row.ErrorDetail = terminal.CapKind, terminal.ErrorCategory, terminal.ErrorDetail
	}
	return nil
}

func (f *rcSvcSessions) all() []*session.Session {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*session.Session, 0, len(f.rows))
	for _, row := range f.rows {
		cp := *row
		out = append(out, &cp)
	}
	return out
}

type rcSvcAgentDefs struct {
	session.AgentDefinitionStore
	mu          sync.Mutex
	byName      map[string]*session.AgentDefinition
	byID        map[uuid.UUID]*session.AgentDefinition
	assignments map[uuid.UUID]uuid.UUID
}

func newRCSvcAgentDefs() *rcSvcAgentDefs {
	return &rcSvcAgentDefs{
		byName:      map[string]*session.AgentDefinition{},
		byID:        map[uuid.UUID]*session.AgentDefinition{},
		assignments: map[uuid.UUID]uuid.UUID{},
	}
}

func cloneRCSvcDef(d *session.AgentDefinition) *session.AgentDefinition {
	if d == nil {
		return nil
	}
	cp := *d
	if d.ResponseSettings != nil {
		cp.ResponseSettings = proto.Clone(d.ResponseSettings).(*pb.ResponseSettings)
	}
	return &cp
}

func (f *rcSvcAgentDefs) put(def *session.AgentDefinition) *session.AgentDefinition {
	f.mu.Lock()
	defer f.mu.Unlock()
	if def.ID == uuid.Nil {
		def.ID = uuid.New()
	}
	cp := cloneRCSvcDef(def)
	f.byName[cp.AgentID] = cp
	f.byID[cp.ID] = cp
	return cloneRCSvcDef(cp)
}

func (f *rcSvcAgentDefs) GetCurrent(_ context.Context, agentID string) (*session.AgentDefinition, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return cloneRCSvcDef(f.byName[agentID]), nil
}

func (f *rcSvcAgentDefs) GetByID(_ context.Context, id uuid.UUID) (*session.AgentDefinition, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return cloneRCSvcDef(f.byID[id]), nil
}

func (f *rcSvcAgentDefs) AssignToSession(_ context.Context, sessionID, defID uuid.UUID) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.assignments[sessionID] = defID
	return nil
}

func (f *rcSvcAgentDefs) CurrentAssignment(_ context.Context, sessionID uuid.UUID) (*session.SessionAgent, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	defID, ok := f.assignments[sessionID]
	if !ok {
		return nil, nil
	}
	return &session.SessionAgent{SessionID: sessionID, AgentDefinitionID: defID}, nil
}

type rcSvcUsage struct {
	session.UsageStore
	mu    sync.Mutex
	turns map[uuid.UUID]int
}

func newRCSvcUsage() *rcSvcUsage {
	return &rcSvcUsage{turns: map[uuid.UUID]int{}}
}

func (f *rcSvcUsage) Summary(_ context.Context, sessionID uuid.UUID) (session.UsageSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return session.UsageSummary{TurnsUsed: f.turns[sessionID]}, nil
}

type rcSvcTranscript struct {
	session.TranscriptStore
	mu     sync.Mutex
	events map[uuid.UUID][]events.Event
	seq    map[uuid.UUID]int64
}

func newRCSvcTranscript() *rcSvcTranscript {
	return &rcSvcTranscript{events: map[uuid.UUID][]events.Event{}, seq: map[uuid.UUID]int64{}}
}

func (f *rcSvcTranscript) Append(_ context.Context, sessionID uuid.UUID, turn int, eventType string, payload json.RawMessage) (events.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq[sessionID]++
	ev := events.Event{
		EventID:     uuid.New(),
		Seq:         f.seq[sessionID],
		SessionID:   sessionID,
		Turn:        turn,
		Type:        eventType,
		Payload:     append([]byte(nil), payload...),
		CommittedAt: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC),
	}
	f.events[sessionID] = append(f.events[sessionID], ev)
	return ev, nil
}

func (f *rcSvcTranscript) Read(_ context.Context, sessionID uuid.UUID, fromSeq int64, limit int) ([]events.Event, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if limit <= 0 {
		limit = 100
	}
	var out []events.Event
	for _, ev := range f.events[sessionID] {
		if ev.Seq < fromSeq {
			continue
		}
		out = append(out, ev)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

type rcSvcTemporal struct {
	temporalclient.Client
	mu      sync.Mutex
	started []temporalclient.StartWorkflowOptions
	signals []rcSvcSignal
}

type rcSvcSignal struct {
	ID   string
	Name string
	Arg  any
}

func (f *rcSvcTemporal) ExecuteWorkflow(_ context.Context, options temporalclient.StartWorkflowOptions, _ interface{}, _ ...interface{}) (temporalclient.WorkflowRun, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.started = append(f.started, options)
	return &rcSvcWorkflowRun{id: options.ID}, nil
}

func (f *rcSvcTemporal) SignalWorkflow(_ context.Context, workflowID, _ string, signalName string, arg interface{}) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.signals = append(f.signals, rcSvcSignal{ID: workflowID, Name: signalName, Arg: arg})
	return nil
}

func (f *rcSvcTemporal) signalSnapshot() []rcSvcSignal {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]rcSvcSignal, len(f.signals))
	copy(out, f.signals)
	return out
}

type rcSvcWorkflowRun struct {
	temporalclient.WorkflowRun
	id string
}

func (r *rcSvcWorkflowRun) GetID() string    { return r.id }
func (r *rcSvcWorkflowRun) GetRunID() string { return "" }
func (r *rcSvcWorkflowRun) Get(context.Context, interface{}) error {
	return nil
}

type rcSvcStore struct {
	sessionStore
	sessions   *rcSvcSessions
	defs       *rcSvcAgentDefs
	usage      *rcSvcUsage
	transcript *rcSvcTranscript
}

func (s *rcSvcStore) Sessions() session.SessionStore                 { return s.sessions }
func (s *rcSvcStore) AgentDefinitions() session.AgentDefinitionStore { return s.defs }
func (s *rcSvcStore) Usage() session.UsageStore                      { return s.usage }
func (s *rcSvcStore) Transcript() session.TranscriptStore            { return s.transcript }

type rcSvcHarness struct {
	client   pb.SessionServiceClient
	store    *rcSvcStore
	temporal *rcSvcTemporal
}

func newRCSvcHarness(t *testing.T) *rcSvcHarness {
	t.Helper()
	store := &rcSvcStore{
		sessions:   newRCSvcSessions(),
		defs:       newRCSvcAgentDefs(),
		usage:      newRCSvcUsage(),
		transcript: newRCSvcTranscript(),
	}
	temporal := &rcSvcTemporal{}
	srv := &SessionServer{
		store:          store,
		issuer:         "https://issuer.example.com",
		temporalClient: temporal,
		taskQueue:      "whagent-net-session",
	}
	unaryAuth, streamAuth, err := grpcauth.NewServerInterceptors(context.Background(), grpcauth.ServerConfig{Mode: grpcauth.AuthModeNone})
	require.NoError(t, err)
	lis := bufconn.Listen(1024 * 1024)
	grpcServer := grpc.NewServer(
		grpc.ChainUnaryInterceptor(unaryAuth, RequireClaimsUnaryInterceptor),
		grpc.ChainStreamInterceptor(streamAuth, RequireClaimsStreamInterceptor),
	)
	pb.RegisterSessionServiceServer(grpcServer, srv)
	go func() { _ = grpcServer.Serve(lis) }()
	t.Cleanup(grpcServer.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	return &rcSvcHarness{client: pb.NewSessionServiceClient(conn), store: store, temporal: temporal}
}

func (h *rcSvcHarness) seedAgent(t *testing.T, agentID string, settings *pb.ResponseSettings) *session.AgentDefinition {
	t.Helper()
	model := "test-model"
	return h.store.defs.put(&session.AgentDefinition{
		AgentID:          agentID,
		Model:            &model,
		MaxTurns:         10,
		MaxCostUSD:       1.0,
		ResponseSettings: settings,
	})
}

func rcSvcBuildOverride(t *testing.T, tc rcSvcOverrideCase) *pb.TurnResponseOverride {
	t.Helper()
	if tc.Name == "inherit_omitted" || tc.Name == "no_pinned_no_override" {
		return nil
	}
	override := &pb.TurnResponseOverride{}
	switch tc.Mode {
	case "inherit":
		override.Mode = pb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT
	case "replace":
		override.Mode = pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE
	case "disable":
		override.Mode = pb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE
	}
	if tc.ReplacementSchema != "" {
		override.Schema = rcSvcSchema(tc.ReplacementSchema)
	}
	if tc.OverrideLimitSet || tc.OverrideLimit != 0 {
		override.AttemptLimit = rcSvcInt32(tc.OverrideLimit)
	}
	return override
}

func rcSvcOverrideArg(t *testing.T, override *pb.TurnResponseOverride) any {
	t.Helper()
	if override == nil {
		return nil
	}
	out := map[string]any{}
	switch override.GetMode() {
	case pb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT:
		out["mode"] = "inherit"
	case pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE:
		out["mode"] = "replace"
	case pb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE:
		out["mode"] = "disable"
	}
	if override.GetSchema() != nil {
		out["schema"] = map[string]any{"root": map[string]any{"type": "boolean"}}
	}
	if override.AttemptLimit != nil {
		out["attempt_limit"] = *override.AttemptLimit
	}
	return out
}

func rcSvcCallMCPTool(t *testing.T, client pb.SessionServiceClient, name string, args map[string]any) (*mcp.CallToolResult, map[string]any) {
	t.Helper()
	ctx := context.Background()
	srv := mcp.NewServer(&mcp.Implementation{Name: "rc-svc-conformance", Version: "0.0.1"}, nil)
	tools.RegisterStartSession(srv, client, nil, nil)
	tools.RegisterSendTurn(srv, client, nil, nil)
	tools.RegisterReadTranscript(srv, client, nil, nil)
	ct, st := mcp.NewInMemoryTransports()
	_, err := srv.Connect(ctx, st, nil)
	require.NoError(t, err)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "rc-svc-client", Version: "0.0.1"}, nil).Connect(ctx, ct, nil)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cs.Close() })
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	require.NoError(t, err)
	if res.IsError {
		return res, nil
	}
	raw, err := json.Marshal(res.StructuredContent)
	require.NoError(t, err)
	var out map[string]any
	require.NoError(t, json.Unmarshal(raw, &out))
	return res, out
}

func rcSvcToolErrorText(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func rcSvcSignalOverride(t *testing.T, sig rcSvcSignal) *pb.TurnResponseOverride {
	t.Helper()
	if v, ok := sig.Arg.(sendTurnSignal); ok {
		return v.ResponseOverride
	}
	raw, err := json.Marshal(sig.Arg)
	require.NoError(t, err)
	var payload struct {
		ResponseOverride *pb.TurnResponseOverride `json:"ResponseOverride"`
	}
	require.NoError(t, json.Unmarshal(raw, &payload))
	return payload.ResponseOverride
}

func TestResponseServiceConformance_PinAgentDefaults(t *testing.T) {
	h := newRCSvcHarness(t)
	v1Settings := &pb.ResponseSettings{Schema: rcSvcSchema("string_enum"), AttemptLimit: rcSvcInt32(4)}
	v1 := h.seedAgent(t, "pin-agent", v1Settings)

	start1, err := h.client.StartSession(context.Background(), &pb.StartSessionRequest{AgentId: "pin-agent"})
	require.NoError(t, err)
	sess1 := start1.GetSession().GetSessionId()

	// New revision replaces current defaults; existing session must keep v1.
	v2Settings := &pb.ResponseSettings{Schema: rcSvcSchema("boolean"), AttemptLimit: rcSvcInt32(9)}
	h.seedAgent(t, "pin-agent", v2Settings)
	start2, err := h.client.StartSession(context.Background(), &pb.StartSessionRequest{AgentId: "pin-agent"})
	require.NoError(t, err)
	sess2 := start2.GetSession().GetSessionId()

	got1, err := h.client.GetSession(context.Background(), &pb.GetSessionRequest{SessionId: sess1})
	require.NoError(t, err)
	require.NotNil(t, got1.GetSession().GetResponseSettings())
	assert.True(t, proto.Equal(v1Settings, got1.GetSession().GetResponseSettings()), "old session keeps pinned revision settings")

	got2, err := h.client.GetSession(context.Background(), &pb.GetSessionRequest{SessionId: sess2})
	require.NoError(t, err)
	require.NotNil(t, got2.GetSession().GetResponseSettings())
	assert.True(t, proto.Equal(v2Settings, got2.GetSession().GetResponseSettings()), "new session uses new revision settings")

	stillV1, err := h.store.defs.GetByID(context.Background(), v1.ID)
	require.NoError(t, err)
	require.NotNil(t, stillV1)
	assert.True(t, proto.Equal(v1Settings, stillV1.ResponseSettings))
}

func TestResponseServiceConformance_SelectOneTurnOverride(t *testing.T) {
	fixture := loadRCSvcFixture(t)
	for _, tc := range fixture.OverrideCases {
		t.Run(tc.Name, func(t *testing.T) {
			h := newRCSvcHarness(t)
			pinned := &pb.ResponseSettings{Schema: rcSvcSchema(tc.PinnedSchema)}
			if tc.PinnedLimit > 0 {
				pinned.AttemptLimit = rcSvcInt32(tc.PinnedLimit)
			}
			h.seedAgent(t, "override-agent", pinned)
			start, err := h.client.StartSession(context.Background(), &pb.StartSessionRequest{AgentId: "override-agent"})
			require.NoError(t, err)
			sessionID := start.GetSession().GetSessionId()
			override := rcSvcBuildOverride(t, tc)

			_, err = h.client.SendTurn(context.Background(), &pb.SendTurnRequest{
				SessionId: sessionID, Input: "answer", ResponseOverride: override,
			})
			if !tc.Valid {
				require.Error(t, err)
				assert.Equal(t, codes.InvalidArgument, status.Code(err))
				assert.Contains(t, err.Error(), tc.Path)
				assert.Empty(t, h.temporal.signalSnapshot())
				def, derr := h.store.defs.GetCurrent(context.Background(), "override-agent")
				require.NoError(t, derr)
				assert.True(t, proto.Equal(pinned, def.ResponseSettings))
				return
			}
			require.NoError(t, err)
			signals := h.temporal.signalSnapshot()
			require.Len(t, signals, 1)
			assert.True(t, proto.Equal(override, rcSvcSignalOverride(t, signals[0])), "service forwards exact override")
			_, err = h.client.SendTurn(context.Background(), &pb.SendTurnRequest{SessionId: sessionID, Input: "second"})
			require.NoError(t, err)
			signals = h.temporal.signalSnapshot()
			require.Len(t, signals, 2)
			assert.Nil(t, rcSvcSignalOverride(t, signals[1]))
		})
	}
}

func TestResponseServiceConformance_InvalidOverrideBeforeMutation(t *testing.T) {
	h := newRCSvcHarness(t)
	pinned := &pb.ResponseSettings{Schema: rcSvcSchema("string_enum"), AttemptLimit: rcSvcInt32(4)}
	h.seedAgent(t, "invalid-agent", pinned)
	start, err := h.client.StartSession(context.Background(), &pb.StartSessionRequest{AgentId: "invalid-agent"})
	require.NoError(t, err)
	sessionID := start.GetSession().GetSessionId()
	beforeSignals := len(h.temporal.signalSnapshot())

	invalid := []struct {
		name     string
		override *pb.TurnResponseOverride
		want     string
	}{
		{"limit_zero", &pb.TurnResponseOverride{AttemptLimit: rcSvcInt32(0)}, "responseOverride.attemptLimit"},
		{"limit_eleven", &pb.TurnResponseOverride{AttemptLimit: rcSvcInt32(11)}, "responseOverride.attemptLimit"},
		{"replace_missing_schema", &pb.TurnResponseOverride{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_REPLACE}, "responseOverride.schema"},
		{"inherit_with_schema", &pb.TurnResponseOverride{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_INHERIT, Schema: rcSvcSchema("boolean")}, "responseOverride.schema"},
		{"disable_with_schema", &pb.TurnResponseOverride{Mode: pb.TurnResponseMode_TURN_RESPONSE_MODE_DISABLE, Schema: rcSvcSchema("boolean")}, "responseOverride.schema"},
		{"unsupported_mode", &pb.TurnResponseOverride{Mode: pb.TurnResponseMode(99)}, "responseOverride.mode"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			_, err := h.client.SendTurn(context.Background(), &pb.SendTurnRequest{
				SessionId: sessionID, Input: "bad", ResponseOverride: tc.override,
			})
			require.Error(t, err)
			assert.Equal(t, codes.InvalidArgument, status.Code(err))
			assert.Contains(t, err.Error(), tc.want)
			assert.Len(t, h.temporal.signalSnapshot(), beforeSignals)
			eventsRead, rerr := h.client.ReadTranscript(context.Background(), &pb.ReadTranscriptRequest{SessionId: sessionID})
			require.NoError(t, rerr)
			assert.Empty(t, eventsRead.GetEvents())
			def, derr := h.store.defs.GetCurrent(context.Background(), "invalid-agent")
			require.NoError(t, derr)
			assert.True(t, proto.Equal(pinned, def.ResponseSettings))
		})
	}

	beforeSessions := len(h.store.sessions.all())
	res, _ := rcSvcCallMCPTool(t, h.client, "start_session", map[string]any{
		"agent_id": "invalid-agent", "first_turn": "bad", "response_override": map[string]any{"attempt_limit": 0},
	})
	require.True(t, res.IsError)
	assert.Len(t, h.store.sessions.all(), beforeSessions, "invalid parent override must not create a session")
}

func rcSvcAppendOutcomePair(t *testing.T, tr *rcSvcTranscript, sessionID uuid.UUID) {
	t.Helper()
	progressPayload, err := (events.ResponseProgress{Attempt: 2, AttemptLimit: 3}).MarshalPayload()
	require.NoError(t, err)
	_, err = tr.Append(context.Background(), sessionID, 1, events.ResponseProgressEventType(2), progressPayload)
	require.NoError(t, err)
	accepted := `{"answer":true}`
	msg, err := json.Marshal(map[string]any{"role": "assistant", "content": accepted})
	require.NoError(t, err)
	acceptedPayload, err := events.AttachResponseOutcome(msg, events.AcceptedResponseOutcome(accepted))
	require.NoError(t, err)
	_, err = tr.Append(context.Background(), sessionID, 1, events.EventTypeAssistantMessage, acceptedPayload)
	require.NoError(t, err)

	_, err = tr.Append(context.Background(), sessionID, 2, events.ResponseProgressEventType(2), progressPayload)
	require.NoError(t, err)
	failurePayload, err := events.ExhaustedResponseOutcome(3, 3, "root", "malformed JSON").MarshalPayload()
	require.NoError(t, err)
	_, err = tr.Append(context.Background(), sessionID, 2, events.EventTypeResponseOutcome, failurePayload)
	require.NoError(t, err)
}

func TestResponseServiceConformance_CallerParity(t *testing.T) {
	fixture := loadRCSvcFixture(t)
	h := newRCSvcHarness(t)
	pinned := &pb.ResponseSettings{Schema: rcSvcSchema("string_enum"), AttemptLimit: rcSvcInt32(4)}
	h.seedAgent(t, "parity-agent", pinned)

	// Fixture replace_schema override: same override must reach the real
	// service from service RPC, consumer MCP send_turn and parent MCP
	// start_session (first_turn).
	var replaceCase rcSvcOverrideCase
	for _, tc := range fixture.OverrideCases {
		if tc.Name == "replace_schema" {
			replaceCase = tc
		}
	}
	require.Equal(t, "replace_schema", replaceCase.Name)
	override := rcSvcBuildOverride(t, replaceCase)
	overrideArg := rcSvcOverrideArg(t, override)

	start, err := h.client.StartSession(context.Background(), &pb.StartSessionRequest{AgentId: "parity-agent"})
	require.NoError(t, err)
	serviceSessionID := start.GetSession().GetSessionId()
	_, err = h.client.SendTurn(context.Background(), &pb.SendTurnRequest{SessionId: serviceSessionID, Input: "answer", ResponseOverride: override})
	require.NoError(t, err)
	serviceSignal := h.temporal.signalSnapshot()[0]
	require.True(t, proto.Equal(override, rcSvcSignalOverride(t, serviceSignal)))

	consumerStart, err := h.client.StartSession(context.Background(), &pb.StartSessionRequest{AgentId: "parity-agent"})
	require.NoError(t, err)
	consumerSessionID := consumerStart.GetSession().GetSessionId()
	res, consumerOut := rcSvcCallMCPTool(t, h.client, "send_turn", map[string]any{
		"session_id": consumerSessionID, "input": "answer", "response_override": overrideArg,
	})
	require.False(t, res.IsError)
	require.NotNil(t, consumerOut)
	signals := h.temporal.signalSnapshot()
	require.Len(t, signals, 2)
	require.True(t, proto.Equal(override, rcSvcSignalOverride(t, signals[1])), "consumer forwards exact override")

	parentRes, parentOut := rcSvcCallMCPTool(t, h.client, "start_session", map[string]any{
		"agent_id": "parity-agent", "first_turn": "answer", "response_override": overrideArg,
	})
	require.False(t, parentRes.IsError)
	require.NotNil(t, parentOut)
	signals = h.temporal.signalSnapshot()
	require.Len(t, signals, 3)
	require.True(t, proto.Equal(override, rcSvcSignalOverride(t, signals[2])), "parent forwards exact override")
	assert.Nil(t, consumerOut["response_outcome"], "async acceptance carries no guessed outcome")
	assert.Nil(t, parentOut["response_outcome"], "async acceptance carries no guessed outcome")
	parentSessionID, ok := parentOut["session_id"].(string)
	require.True(t, ok)
	require.NotEmpty(t, parentSessionID)

	// Seed identical accepted+exhausted transcripts into service, consumer
	// and parent sessions; both service RPC and MCP read_transcript must
	// return identical typed progress/outcomes without rerunning.
	consumerUUID := uuid.MustParse(consumerSessionID)
	parentUUID := uuid.MustParse(parentSessionID)
	serviceUUID := uuid.MustParse(serviceSessionID)
	for _, id := range []uuid.UUID{serviceUUID, consumerUUID, parentUUID} {
		rcSvcAppendOutcomePair(t, h.store.transcript, id)
	}

	readService := func(id string) *pb.ReadTranscriptResponse {
		t.Helper()
		resp, err := h.client.ReadTranscript(context.Background(), &pb.ReadTranscriptRequest{SessionId: id})
		require.NoError(t, err)
		return resp
	}
	readMCP := func(id string) []any {
		t.Helper()
		res, out := rcSvcCallMCPTool(t, h.client, "read_transcript", map[string]any{"session_id": id})
		require.False(t, res.IsError)
		evs, ok := out["events"].([]any)
		require.True(t, ok)
		return evs
	}

	firstService := readService(serviceSessionID)
	require.Len(t, firstService.GetEvents(), 4)
	var views []string
	for _, id := range []string{serviceSessionID, consumerSessionID, parentSessionID} {
		svc := readService(id)
		mcpEvents := readMCP(id)
		require.Equal(t, len(svc.GetEvents()), len(mcpEvents))
		for i, ev := range svc.GetEvents() {
			mcpEv, ok := mcpEvents[i].(map[string]any)
			require.True(t, ok)
			assert.Equal(t, ev.GetType(), mcpEv["type"])
			assert.Equal(t, float64(ev.GetSeq()), mcpEv["seq"])
			if ev.GetResponseOutcome() != nil {
				out, ok := mcpEv["response_outcome"].(map[string]any)
				require.True(t, ok)
				if ev.GetResponseOutcome().GetAcceptedJson() != "" {
					assert.Equal(t, ev.GetResponseOutcome().GetAcceptedJson(), out["accepted_json"])
				} else {
					f, ok := out["failure"].(map[string]any)
					require.True(t, ok)
					assert.Equal(t, ev.GetResponseOutcome().GetFailure().GetCode(), f["code"])
					assert.Equal(t, float64(ev.GetResponseOutcome().GetFailure().GetAttemptsUsed()), f["attempts_used"])
				}
			}
			if ev.GetResponseProgress() != nil {
				progress, ok := mcpEv["response_progress"].(map[string]any)
				require.True(t, ok)
				assert.Equal(t, float64(ev.GetResponseProgress().GetAttempt()), progress["attempt"])
				assert.Equal(t, float64(ev.GetResponseProgress().GetAttemptLimit()), progress["attempt_limit"])
			}
		}
		var canonical []string
		for _, ev := range svc.GetEvents() {
			cloned := proto.Clone(ev).(*pb.TranscriptEvent)
			cloned.EventId = ""
			cloned.CommittedAt = nil
			raw, err := json.Marshal(cloned)
			require.NoError(t, err)
			canonical = append(canonical, string(raw))
		}
		views = append(views, strings.Join(canonical, "\n"))
	}
	assert.Equal(t, views[0], views[1], "service and consumer recover identical typed events")
	assert.Equal(t, views[0], views[2], "service and parent recover identical typed events")
}

func TestResponseServiceConformance_ExposeOnlyAcceptedJSON(t *testing.T) {
	h := newRCSvcHarness(t)
	h.seedAgent(t, "expose-agent", &pb.ResponseSettings{Schema: rcSvcSchema("string_enum"), AttemptLimit: rcSvcInt32(3)})
	start, err := h.client.StartSession(context.Background(), &pb.StartSessionRequest{AgentId: "expose-agent"})
	require.NoError(t, err)
	id := uuid.MustParse(start.GetSession().GetSessionId())

	// Accepted enforced turn is one assistant_message carrying validated JSON.
	rcSvcAppendOutcomePair(t, h.store.transcript, id)
	resp, err := h.client.ReadTranscript(context.Background(), &pb.ReadTranscriptRequest{SessionId: id.String()})
	require.NoError(t, err)
	require.Len(t, resp.GetEvents(), 4)
	acceptedEvent := resp.GetEvents()[1]
	assert.Equal(t, events.EventTypeAssistantMessage, acceptedEvent.GetType())
	require.NotNil(t, acceptedEvent.GetResponseOutcome())
	assert.Equal(t, `{"answer":true}`, acceptedEvent.GetResponseOutcome().GetAcceptedJson())
	assert.NotContains(t, string(acceptedEvent.GetPayload()), `"type"`)
	// Exhausted turn publishes no assistant answer, only structured failure.
	failureEvent := resp.GetEvents()[3]
	assert.Equal(t, events.EventTypeResponseOutcome, failureEvent.GetType())
	require.NotNil(t, failureEvent.GetResponseOutcome())
	require.NotNil(t, failureEvent.GetResponseOutcome().GetFailure())
	assert.Equal(t, events.ResponseValidationExhaustedCode, failureEvent.GetResponseOutcome().GetFailure().GetCode())
	assert.Empty(t, failureEvent.GetResponseOutcome().GetAcceptedJson())
}

func TestResponseServiceConformance_StructuredFailureReconnect(t *testing.T) {
	h := newRCSvcHarness(t)
	h.seedAgent(t, "reconnect-agent", &pb.ResponseSettings{Schema: rcSvcSchema("string_enum")})
	start, err := h.client.StartSession(context.Background(), &pb.StartSessionRequest{AgentId: "reconnect-agent"})
	require.NoError(t, err)
	id := start.GetSession().GetSessionId()
	rcSvcAppendOutcomePair(t, h.store.transcript, uuid.MustParse(id))

	first, err := h.client.ReadTranscript(context.Background(), &pb.ReadTranscriptRequest{SessionId: id})
	require.NoError(t, err)
	second, err := h.client.ReadTranscript(context.Background(), &pb.ReadTranscriptRequest{SessionId: id})
	require.NoError(t, err)
	require.Equal(t, len(first.GetEvents()), len(second.GetEvents()))
	for i := range first.GetEvents() {
		assert.True(t, proto.Equal(first.GetEvents()[i].GetResponseOutcome(), second.GetEvents()[i].GetResponseOutcome()))
		assert.True(t, proto.Equal(first.GetEvents()[i].GetResponseProgress(), second.GetEvents()[i].GetResponseProgress()))
		assert.Equal(t, string(first.GetEvents()[i].GetPayload()), string(second.GetEvents()[i].GetPayload()))
	}
	// Reconnecting from the end returns nothing and reruns no turn (no new events).
	resume, err := h.client.ReadTranscript(context.Background(), &pb.ReadTranscriptRequest{SessionId: id, FromSeq: first.GetNextFromSeq()})
	require.NoError(t, err)
	assert.Empty(t, resume.GetEvents())
	assert.Equal(t, first.GetNextFromSeq(), resume.GetNextFromSeq())
	again, err := h.client.ReadTranscript(context.Background(), &pb.ReadTranscriptRequest{SessionId: id})
	require.NoError(t, err)
	assert.Len(t, again.GetEvents(), 4, "reconnect never reruns or appends duplicate events")
	_ = status.Code(nil)
}

func TestResponseServiceConformance_CanaryAbsentFromStreamAndHistory(t *testing.T) {
	fixture := loadRCSvcFixture(t)
	var logBuf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)

	h := newRCSvcHarness(t)
	h.seedAgent(t, "canary-agent", &pb.ResponseSettings{Schema: rcSvcSchema("string_enum")})
	start, err := h.client.StartSession(context.Background(), &pb.StartSessionRequest{AgentId: "canary-agent"})
	require.NoError(t, err)
	id := uuid.MustParse(start.GetSession().GetSessionId())

	// Simulate a rejected candidate attempt with an event payload that
	// illegitimately carries candidate content; real transcript mapping must
	// withhold malformed failure content.
	malformed := json.RawMessage(`{"failure":{"code":"x","reason":"` + fixture.Canary + `","attempts_used":0,"attempt_limit":1,"path":"root"}}`)
	mapped := transcriptEventToProto(events.Event{EventID: uuid.New(), Seq: 1, Turn: 1, Type: events.EventTypeResponseOutcome, Payload: malformed})
	assert.Nil(t, mapped.GetResponseOutcome(), "malformed failure carrying candidate must be withheld")
	rawMapped, err := json.Marshal(mapped)
	require.NoError(t, err)
	assert.NotContains(t, string(rawMapped), fixture.Canary)

	// A legitimate sanitized exhaustion outcome never carries the canary in
	// history or stream reads.
	payload, err := events.ExhaustedResponseOutcome(3, 3, "root", "malformed JSON").MarshalPayload()
	require.NoError(t, err)
	_, err = h.store.transcript.Append(context.Background(), id, 1, events.EventTypeResponseOutcome, payload)
	require.NoError(t, err)
	read, err := h.client.ReadTranscript(context.Background(), &pb.ReadTranscriptRequest{SessionId: id.String()})
	require.NoError(t, err)
	require.NotEmpty(t, read.GetEvents())
	for _, ev := range read.GetEvents() {
		assert.NotContains(t, string(ev.GetPayload()), fixture.Canary)
		assert.NotContains(t, ev.String(), fixture.Canary)
	}
	assert.NotContains(t, logBuf.String(), fixture.Canary, "service logs must not reveal rejected candidate content")
}
