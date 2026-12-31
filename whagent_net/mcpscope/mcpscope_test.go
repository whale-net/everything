package mcpscope

// Pure unit tests against a hand-rolled session.AgentDefinitionStore fake
// (no Postgres, runs as part of `bazel test //...`): proves Resolver's own
// logic -- which store method it calls for which input, how it maps a
// "no rows" nil into ErrNotFound, and that a transport/database error is
// never mistaken for ErrNotFound -- independently of whether the real
// Postgres-backed store actually behaves that way (that's
// mcpscope_integration_test.go's job). Each fake method panics if called
// unset, mirroring whagent_net/mcp/tools/fake_client_test.go's
// fakeSessionServiceClient convention, so a wrongly-invoked store method
// fails the test loudly instead of returning a misleading zero value.

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
)

// fakeAgentDefinitionStore is a session.AgentDefinitionStore double: every
// method's behavior is supplied by a caller-set func field, nil meaning
// "must not be called".
type fakeAgentDefinitionStore struct {
	getCurrentFunc        func(ctx context.Context, agentID string) (*session.AgentDefinition, error)
	getByIDFunc           func(ctx context.Context, id uuid.UUID) (*session.AgentDefinition, error)
	upsertFunc            func(ctx context.Context, def *session.AgentDefinition) error
	assignToSessionFunc   func(ctx context.Context, sessionID uuid.UUID, agentDefinitionID uuid.UUID) error
	currentAssignmentFunc func(ctx context.Context, sessionID uuid.UUID) (*session.SessionAgent, error)
	listScopesFunc        func(ctx context.Context) ([]string, error)
}

var _ session.AgentDefinitionStore = (*fakeAgentDefinitionStore)(nil)

func (f *fakeAgentDefinitionStore) GetCurrent(ctx context.Context, agentID string) (*session.AgentDefinition, error) {
	if f.getCurrentFunc == nil {
		panic("fakeAgentDefinitionStore: GetCurrent called but no getCurrentFunc set")
	}
	return f.getCurrentFunc(ctx, agentID)
}

func (f *fakeAgentDefinitionStore) GetByID(ctx context.Context, id uuid.UUID) (*session.AgentDefinition, error) {
	if f.getByIDFunc == nil {
		panic("fakeAgentDefinitionStore: GetByID called but no getByIDFunc set")
	}
	return f.getByIDFunc(ctx, id)
}

func (f *fakeAgentDefinitionStore) Upsert(ctx context.Context, def *session.AgentDefinition) error {
	if f.upsertFunc == nil {
		panic("fakeAgentDefinitionStore: Upsert called but no upsertFunc set")
	}
	return f.upsertFunc(ctx, def)
}

func (f *fakeAgentDefinitionStore) Register(ctx context.Context, def *session.AgentDefinition) (bool, error) {
	return false, nil
}

func (f *fakeAgentDefinitionStore) AssignToSession(ctx context.Context, sessionID uuid.UUID, agentDefinitionID uuid.UUID) error {
	if f.assignToSessionFunc == nil {
		panic("fakeAgentDefinitionStore: AssignToSession called but no assignToSessionFunc set")
	}
	return f.assignToSessionFunc(ctx, sessionID, agentDefinitionID)
}

func (f *fakeAgentDefinitionStore) CurrentAssignment(ctx context.Context, sessionID uuid.UUID) (*session.SessionAgent, error) {
	if f.currentAssignmentFunc == nil {
		panic("fakeAgentDefinitionStore: CurrentAssignment called but no currentAssignmentFunc set")
	}
	return f.currentAssignmentFunc(ctx, sessionID)
}

func (f *fakeAgentDefinitionStore) Supersede(ctx context.Context, agentID string, newDef *session.AgentDefinition, _ ...session.SupersedeOption) (*session.AgentDefinition, error) {
	panic("fakeAgentDefinitionStore: Supersede not supported")
}

func (f *fakeAgentDefinitionStore) ListScopes(ctx context.Context) ([]string, error) {
	if f.listScopesFunc == nil {
		panic("fakeAgentDefinitionStore: ListScopes called but no listScopesFunc set")
	}
	return f.listScopesFunc(ctx)
}

var errTransport = errors.New("boom: connection reset")

func strPtr(s string) *string { return &s }

// TestScopeForAgent_ReturnsScopeFromCurrentDefinition proves the happy
// path: ScopeForAgent forwards to GetCurrent and returns its Scope
// unchanged.
func TestScopeForAgent_ReturnsScopeFromCurrentDefinition(t *testing.T) {
	store := &fakeAgentDefinitionStore{
		getCurrentFunc: func(_ context.Context, agentID string) (*session.AgentDefinition, error) {
			assert.Equal(t, "research-agent", agentID)
			return &session.AgentDefinition{AgentID: agentID, Scope: strPtr("audience_score_system")}, nil
		},
	}
	r := New(store)

	scope, err := r.ScopeForAgent(context.Background(), "research-agent")
	require.NoError(t, err)
	require.NotNil(t, scope)
	assert.Equal(t, "audience_score_system", *scope)
}

// TestScopeForAgent_NilScope_ReturnsNilWithoutError proves an agent
// definition with no scope resolves successfully to a nil *string, not an
// error -- a nil scope means "no delegated-grant scoping", not "not
// found".
func TestScopeForAgent_NilScope_ReturnsNilWithoutError(t *testing.T) {
	store := &fakeAgentDefinitionStore{
		getCurrentFunc: func(_ context.Context, agentID string) (*session.AgentDefinition, error) {
			return &session.AgentDefinition{AgentID: agentID, Scope: nil}, nil
		},
	}
	r := New(store)

	scope, err := r.ScopeForAgent(context.Background(), "research-agent")
	require.NoError(t, err)
	assert.Nil(t, scope)
}

// TestScopeForAgent_UnknownAgent_ReturnsErrNotFound proves GetCurrent's
// documented "no rows -> nil, nil" contract maps to a distinguishable
// ErrNotFound, not a nil scope with a nil error.
func TestScopeForAgent_UnknownAgent_ReturnsErrNotFound(t *testing.T) {
	store := &fakeAgentDefinitionStore{
		getCurrentFunc: func(context.Context, string) (*session.AgentDefinition, error) { return nil, nil },
	}
	r := New(store)

	scope, err := r.ScopeForAgent(context.Background(), "does-not-exist")
	assert.Nil(t, scope)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrNotFound), "unknown agent id must be a distinguishable ErrNotFound, got: %v", err)
}

// TestScopeForAgent_TransportError_NotMistakenForErrNotFound proves a
// genuine store/transport failure surfaces as an error but is never
// errors.Is(err, ErrNotFound) -- a caller must be able to tell "doesn't
// exist" (4xx-shaped) apart from "couldn't ask" (5xx-shaped).
func TestScopeForAgent_TransportError_NotMistakenForErrNotFound(t *testing.T) {
	store := &fakeAgentDefinitionStore{
		getCurrentFunc: func(context.Context, string) (*session.AgentDefinition, error) { return nil, errTransport },
	}
	r := New(store)

	scope, err := r.ScopeForAgent(context.Background(), "research-agent")
	assert.Nil(t, scope)
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrNotFound), "a transport error must not be mistaken for ErrNotFound")
	assert.True(t, errors.Is(err, errTransport), "the underlying transport error must still be unwrappable")
}

// TestScopeForSession_MalformedSessionID_ReturnsErrNotFoundWithoutCallingStore
// proves an invalid uuid short-circuits to ErrNotFound before ever
// reaching the store -- the fake's currentAssignmentFunc is left nil, so
// a call would panic and fail this test.
func TestScopeForSession_MalformedSessionID_ReturnsErrNotFoundWithoutCallingStore(t *testing.T) {
	store := &fakeAgentDefinitionStore{}
	r := New(store)

	scope, err := r.ScopeForSession(context.Background(), "not-a-uuid")
	assert.Nil(t, scope)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrNotFound))
}

// TestScopeForSession_UnknownSession_ReturnsErrNotFound proves
// CurrentAssignment's "no rows -> nil, nil" contract maps to ErrNotFound.
func TestScopeForSession_UnknownSession_ReturnsErrNotFound(t *testing.T) {
	store := &fakeAgentDefinitionStore{
		currentAssignmentFunc: func(context.Context, uuid.UUID) (*session.SessionAgent, error) { return nil, nil },
	}
	r := New(store)

	scope, err := r.ScopeForSession(context.Background(), uuid.NewString())
	assert.Nil(t, scope)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrNotFound))
}

// TestScopeForSession_CurrentAssignmentTransportError_NotMistakenForErrNotFound
// mirrors the ScopeForAgent transport-error case for the
// CurrentAssignment call.
func TestScopeForSession_CurrentAssignmentTransportError_NotMistakenForErrNotFound(t *testing.T) {
	store := &fakeAgentDefinitionStore{
		currentAssignmentFunc: func(context.Context, uuid.UUID) (*session.SessionAgent, error) { return nil, errTransport },
	}
	r := New(store)

	scope, err := r.ScopeForSession(context.Background(), uuid.NewString())
	assert.Nil(t, scope)
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrNotFound))
}

// TestScopeForSession_AssignedDefinitionMissing_ReturnsErrNotFound proves
// the "assigned to an agent_definition row that no longer exists" edge
// case the doc comment calls out: CurrentAssignment succeeds but the
// exact pinned definition id GetByID is then asked for comes back nil.
func TestScopeForSession_AssignedDefinitionMissing_ReturnsErrNotFound(t *testing.T) {
	sid := uuid.New()
	defID := uuid.New()
	store := &fakeAgentDefinitionStore{
		currentAssignmentFunc: func(_ context.Context, gotSID uuid.UUID) (*session.SessionAgent, error) {
			assert.Equal(t, sid, gotSID)
			return &session.SessionAgent{SessionID: sid, AgentID: "research-agent", AgentDefinitionID: defID}, nil
		},
		getByIDFunc: func(_ context.Context, id uuid.UUID) (*session.AgentDefinition, error) {
			assert.Equal(t, defID, id)
			return nil, nil
		},
	}
	r := New(store)

	scope, err := r.ScopeForSession(context.Background(), sid.String())
	assert.Nil(t, scope)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrNotFound))
}

// TestScopeForSession_GetByIDTransportError_NotMistakenForErrNotFound
// mirrors the transport-error case for the GetByID call.
func TestScopeForSession_GetByIDTransportError_NotMistakenForErrNotFound(t *testing.T) {
	sid := uuid.New()
	defID := uuid.New()
	store := &fakeAgentDefinitionStore{
		currentAssignmentFunc: func(context.Context, uuid.UUID) (*session.SessionAgent, error) {
			return &session.SessionAgent{SessionID: sid, AgentID: "research-agent", AgentDefinitionID: defID}, nil
		},
		getByIDFunc: func(context.Context, uuid.UUID) (*session.AgentDefinition, error) { return nil, errTransport },
	}
	r := New(store)

	scope, err := r.ScopeForSession(context.Background(), sid.String())
	assert.Nil(t, scope)
	require.Error(t, err)
	assert.False(t, errors.Is(err, ErrNotFound))
}

// TestScopeForSession_UsesPinnedDefinitionNotCurrent proves the doc
// comment's core promise -- "never the current definition" -- at the
// unit level: GetByID is called with the exact definition id
// CurrentAssignment returned, and its Scope (not some other version's)
// is what comes back. GetCurrent is left unset entirely, so any call to it
// would panic and fail the test -- the strongest possible proof this path
// never falls back to "current".
func TestScopeForSession_UsesPinnedDefinitionNotCurrent(t *testing.T) {
	sid := uuid.New()
	defID := uuid.New()
	store := &fakeAgentDefinitionStore{
		currentAssignmentFunc: func(context.Context, uuid.UUID) (*session.SessionAgent, error) {
			return &session.SessionAgent{SessionID: sid, AgentID: "research-agent", AgentDefinitionID: defID}, nil
		},
		getByIDFunc: func(_ context.Context, id uuid.UUID) (*session.AgentDefinition, error) {
			require.Equal(t, defID, id)
			return &session.AgentDefinition{ID: id, AgentID: "research-agent", Scope: strPtr("old-scope")}, nil
		},
	}
	r := New(store)

	scope, err := r.ScopeForSession(context.Background(), sid.String())
	require.NoError(t, err)
	require.NotNil(t, scope)
	assert.Equal(t, "old-scope", *scope)
}

func (f *fakeAgentDefinitionStore) ListCurrent(context.Context) ([]*session.AgentDefinition, error) {
	panic("fakeAgentDefinitionStore: ListCurrent not used by mcpscope")
}

func (f *fakeAgentDefinitionStore) ResponseSettingsForRevision(context.Context, uuid.UUID) (*whagentpb.ResponseSettings, error) {
	panic("fakeAgentDefinitionStore: ResponseSettingsForRevision not used by mcpscope")
}

func (f *fakeAgentDefinitionStore) History(context.Context, string) ([]*session.AgentDefinition, error) {
	panic("fakeAgentDefinitionStore: History not used by mcpscope")
}

func (f *fakeAgentDefinitionStore) Create(context.Context, *session.AgentDefinition) error {
	panic("fakeAgentDefinitionStore: Create not used by mcpscope")
}

func (f *fakeAgentDefinitionStore) Retire(context.Context, string) (*session.AgentDefinition, error) {
	panic("fakeAgentDefinitionStore: Retire not used by mcpscope")
}

func (f *fakeAgentDefinitionStore) ListRetired(context.Context) ([]*session.AgentDefinition, error) {
	panic("fakeAgentDefinitionStore: ListRetired not used by mcpscope")
}
