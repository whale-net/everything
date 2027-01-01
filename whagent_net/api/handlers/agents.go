package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/libs/go/grpcauth"
	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// isAgentAdmin reports whether the caller's token roles include the
// configured API admin role. An unset or empty role fails closed.
func (s *SessionServer) isAgentAdmin(ctx context.Context) bool {
	if s.agentAdminRole == "" {
		return false
	}
	claims, ok := grpcauth.ClaimsFromContext(ctx)
	if !ok {
		return false
	}
	return hasRole(claims.Roles, s.agentAdminRole)
}

func agentDefToProto(d *session.AgentDefinition) (*pb.AgentDefinition, error) {
	toolSet, err := json.Marshal(d.ToolSet)
	if err != nil {
		return nil, err
	}
	out := &pb.AgentDefinition{
		Id:                d.ID.String(),
		AgentId:           d.AgentID,
		ToolSet:           string(toolSet),
		MaxTurns:          int32(d.MaxTurns),
		MaxCostUsd:        d.MaxCostUSD,
		MaxToolIterations: int32(d.MaxToolIterations),
		ToolLoadingMode:   string(d.ToolLoadingMode),
		RequiredRole:      d.RequiredRole,
		ValidFrom:         timestamppb.New(d.ValidFrom),

		WebSearch:            d.WebSearch,
		WebSearchMaxSearches: int32(d.WebSearchMaxSearches),

		CodeExecution:         d.CodeExecution,
		PrivateSessions:       d.PrivateSessions,
		ToolResultOffloadMode: string(d.ToolResultOffloadMode),
		ResponseSettings:      agentResponseSettingsToProto(d.ResponseSettings),
	}
	if d.Scope != nil {
		out.Scope = *d.Scope
	}
	if d.Model != nil {
		out.Model = *d.Model
	}
	if d.ModelDefinitionID != nil {
		id := d.ModelDefinitionID.String()
		out.ModelDefinitionId = &id
	}
	if d.SystemPrompt != nil {
		out.SystemPrompt = *d.SystemPrompt
	}
	if d.IdleTimeoutSeconds != nil {
		v := session.FormatIdleTimeout(*d.IdleTimeoutSeconds)
		out.IdleTimeout = &v
	}
	if d.ValidTo != nil {
		out.ValidTo = timestamppb.New(*d.ValidTo)
	}
	return out, nil
}

// ListAgents returns every current agent definition ordered by agent_id;
// include_retired adds retired agents and requires the admin role.
func (s *SessionServer) ListAgents(ctx context.Context, req *pb.ListAgentsRequest) (*pb.ListAgentsResponse, error) {
	if req.GetIncludeRetired() && !s.isAgentAdmin(ctx) {
		return nil, status.Error(codes.PermissionDenied, "listing retired agents requires the agent admin role")
	}
	defs, err := s.store.AgentDefinitions().ListCurrent(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list agents: %v", err)
	}
	if req.GetIncludeRetired() {
		retired, err := s.store.AgentDefinitions().ListRetired(ctx)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "list retired agents: %v", err)
		}
		defs = append(defs, retired...)
		slices.SortStableFunc(defs, func(a, b *session.AgentDefinition) int { return strings.Compare(a.AgentID, b.AgentID) })
	}
	resp := &pb.ListAgentsResponse{}
	for _, d := range defs {
		p, err := agentDefToProto(d)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "encode agent: %v", err)
		}
		// Only retired agents' latest rows are closed in this listing.
		p.Retired = d.ValidTo != nil
		resp.Agents = append(resp.Agents, p)
	}
	return resp, nil
}

// GetAgent returns one agent's current definition. include_history, and
// reading a retired agent, require the admin role.
func (s *SessionServer) GetAgent(ctx context.Context, req *pb.GetAgentRequest) (*pb.GetAgentResponse, error) {
	admin := s.isAgentAdmin(ctx)
	if req.GetIncludeHistory() && !admin {
		return nil, status.Error(codes.PermissionDenied, "definition history requires the agent admin role")
	}
	cur, err := s.store.AgentDefinitions().GetCurrent(ctx, req.GetAgentId())
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get agent: %v", err)
	}
	var hist []*session.AgentDefinition
	if req.GetIncludeHistory() || (cur == nil && admin) {
		if hist, err = s.store.AgentDefinitions().History(ctx, req.GetAgentId()); err != nil {
			return nil, status.Errorf(codes.Internal, "agent history: %v", err)
		}
	}
	retired := cur == nil && len(hist) > 0
	if retired {
		cur = hist[len(hist)-1]
	}
	if cur == nil {
		return nil, status.Errorf(codes.NotFound, "agent %q not found", req.GetAgentId())
	}
	resp := &pb.GetAgentResponse{}
	if resp.Current, err = agentDefToProto(cur); err != nil {
		return nil, status.Errorf(codes.Internal, "encode agent: %v", err)
	}
	resp.Current.Retired = retired
	if req.GetIncludeHistory() {
		for _, d := range hist {
			p, err := agentDefToProto(d)
			if err != nil {
				return nil, status.Errorf(codes.Internal, "encode agent: %v", err)
			}
			resp.History = append(resp.History, p)
		}
	}
	return resp, nil
}

// UpdateAgent supersedes an agent's current definition with the full
// desired definition in the request (admin only).
func (s *SessionServer) UpdateAgent(ctx context.Context, req *pb.UpdateAgentRequest) (*pb.UpdateAgentResponse, error) {
	if !s.isAgentAdmin(ctx) {
		return nil, status.Error(codes.PermissionDenied, "updating an agent requires the agent admin role")
	}
	def, err := s.validateAgentDefinition(ctx, req, false)
	if err != nil {
		return nil, err
	}
	// Omitted settings are resolved by the store under its row lock.
	var opts []session.SupersedeOption
	if req.CodeExecution == nil {
		opts = append(opts, session.PreserveCodeExecution())
	}
	if req.ToolResultOffloadMode == nil {
		opts = append(opts, session.PreserveToolResultOffloadMode())
	}
	if req.PrivateSessions == nil {
		opts = append(opts, session.PreservePrivateSessions())
	}
	cur, err := s.store.AgentDefinitions().Supersede(ctx, req.GetAgentId(), def, opts...)
	switch {
	case errors.Is(err, session.ErrAgentNotFound):
		return nil, status.Errorf(codes.NotFound, "agent %q not found", req.GetAgentId())
	case errors.Is(err, session.ErrSupersedeConflict):
		return nil, status.Errorf(codes.Aborted, "agent %q was modified concurrently; retry", req.GetAgentId())
	case errors.Is(err, session.ErrModelDefinitionRetired):
		return nil, status.Errorf(codes.InvalidArgument, "model_definition_id %s is retired", req.GetModelDefinitionId())
	case err != nil:
		return nil, status.Errorf(codes.Internal, "update agent: %v", err)
	}
	p, err := agentDefToProto(cur)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode agent: %v", err)
	}
	return &pb.UpdateAgentResponse{Current: p}, nil
}

// validateAgentDefinition builds the definition req describes, for a create
// or an update.
func (s *SessionServer) validateAgentDefinition(ctx context.Context, req *pb.UpdateAgentRequest, create bool) (*session.AgentDefinition, error) {
	bad := func(format string, a ...any) error { return status.Errorf(codes.InvalidArgument, format, a...) }
	if req.GetAgentId() == "" {
		return nil, bad("agent_id is required")
	}
	def := &session.AgentDefinition{
		AgentID:           req.GetAgentId(),
		MaxTurns:          int(req.GetMaxTurns()),
		MaxCostUSD:        req.GetMaxCostUsd(),
		MaxToolIterations: int(req.GetMaxToolIterations()),
		ToolLoadingMode:   session.ToolLoadingMode(req.GetToolLoadingMode()),
		RequiredRole:      req.RequiredRole,

		WebSearch:            req.GetWebSearch(),
		WebSearchMaxSearches: session.DefaultWebSearchMaxSearches,

		CodeExecution:   req.GetCodeExecution(),
		PrivateSessions: req.GetPrivateSessions(),
	}
	if create && req.CodeExecution == nil {
		def.CodeExecution = true
	}
	if req.ToolResultOffloadMode != nil {
		switch m := session.ToolResultOffloadMode(req.GetToolResultOffloadMode()); m {
		case session.ToolResultOffloadModeOff, session.ToolResultOffloadModeThreshold, session.ToolResultOffloadModeAlways:
			def.ToolResultOffloadMode = m
		default:
			return nil, bad("tool_result_offload_mode %q must be \"off\", \"threshold\" or \"always\"", m)
		}
	}
	if req.WebSearchMaxSearches != nil {
		n := int(req.GetWebSearchMaxSearches())
		if n < 1 || n > session.MaxWebSearchMaxSearches {
			return nil, bad("web_search_max_searches must be between 1 and %d: got %d", session.MaxWebSearchMaxSearches, n)
		}
		def.WebSearchMaxSearches = n
	}
	hasModel, hasDef := req.GetModel() != "", req.ModelDefinitionId != nil
	if hasModel == hasDef {
		return nil, bad("exactly one of model or model_definition_id must be set")
	}
	if hasModel {
		m := req.GetModel()
		def.Model = &m
	} else {
		id, err := uuid.Parse(req.GetModelDefinitionId())
		if err != nil {
			return nil, bad("model_definition_id is not a valid UUID")
		}
		md, err := s.store.ModelDefinitions().GetByID(ctx, id)
		if err != nil {
			return nil, status.Errorf(codes.Internal, "look up model definition: %v", err)
		}
		if md == nil {
			return nil, bad("model_definition_id %s does not exist", id)
		}
		if md.RetiredAt != nil {
			return nil, bad("model_definition_id %s is retired", id)
		}
		def.ModelDefinitionID = &id
	}
	if def.MaxTurns <= 0 {
		return nil, bad("max_turns must be >= 1: got %d", def.MaxTurns)
	}
	if def.MaxToolIterations <= 0 || def.MaxCostUSD <= 0 {
		return nil, bad("max_turns, max_cost_usd and max_tool_iterations must be positive")
	}
	// The ceiling applies only when the value changes, so an existing
	// over-ceiling definition can still be edited for its other fields.
	var cur *session.AgentDefinition
	if !create {
		var err error
		if cur, err = s.store.AgentDefinitions().GetCurrent(ctx, req.GetAgentId()); err != nil {
			return nil, status.Errorf(codes.Internal, "look up agent: %v", err)
		}
	}
	if cur == nil || cur.MaxCostUSD != def.MaxCostUSD {
		if err := session.ValidateMaxCostUSD("max_cost_usd", def.MaxCostUSD); err != nil {
			return nil, bad("%s", err.Error())
		}
	}
	switch def.ToolLoadingMode {
	case session.ToolLoadingModeBulk, session.ToolLoadingModeSearch:
	default:
		return nil, bad("tool_loading_mode %q must be \"bulk\" or \"search\"", req.GetToolLoadingMode())
	}
	// Scope is optional; when set it must be non-blank (config.Validate rule).
	if req.GetScope() != "" {
		sc := req.GetScope()
		if strings.TrimSpace(sc) == "" {
			return nil, bad("scope, if set, must not be blank")
		}
		def.Scope = &sc
	}
	if req.GetToolSet() != "" {
		if err := json.Unmarshal([]byte(req.GetToolSet()), &def.ToolSet); err != nil {
			return nil, bad("tool_set must be a JSON array of tool server refs: %v", err)
		}
		for i, ref := range def.ToolSet {
			if ref.ServerURL == "" {
				return nil, bad("tool_set[%d]: server_url is required", i)
			}
		}
	}
	if req.GetSystemPrompt() != "" {
		sp := req.GetSystemPrompt()
		def.SystemPrompt = &sp
	}
	// Unset clears the definition's idle timeout; set must be a valid duration.
	if req.IdleTimeout != nil {
		d, err := session.ParseIdleTimeout("idle_timeout", req.GetIdleTimeout())
		if err != nil {
			return nil, bad("%s", err.Error())
		}
		secs := session.IdleTimeoutSeconds(d)
		def.IdleTimeoutSeconds = &secs
	}
	if err := validateAgentResponseSettings(req.GetResponseSettings()); err != nil {
		return nil, err
	}
	// An empty settings bundle carries neither schema nor limit; keep it
	// absent so clearing both fields stores SQL NULL like a legacy row.
	if settings := req.GetResponseSettings(); settings != nil && (settings.Schema != nil || settings.AttemptLimit != nil) {
		def.ResponseSettings = settings
	}
	return def, nil
}

// CreateAgent writes a new agent's first definition (admin only).
func (s *SessionServer) CreateAgent(ctx context.Context, req *pb.CreateAgentRequest) (*pb.CreateAgentResponse, error) {
	if !s.isAgentAdmin(ctx) {
		return nil, status.Error(codes.PermissionDenied, "creating an agent requires the agent admin role")
	}
	def, err := s.validateAgentDefinition(ctx, createAsUpdate(req), true)
	if err != nil {
		return nil, err
	}
	switch err := s.store.AgentDefinitions().Create(ctx, def); {
	case errors.Is(err, session.ErrAgentExists):
		return nil, status.Errorf(codes.AlreadyExists, "agent id %q is already used by a current or retired agent", req.GetAgentId())
	case errors.Is(err, session.ErrModelDefinitionRetired):
		return nil, status.Errorf(codes.InvalidArgument, "model_definition_id %s is retired", req.GetModelDefinitionId())
	case err != nil:
		return nil, status.Errorf(codes.Internal, "create agent: %v", err)
	}
	p, err := agentDefToProto(def)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode agent: %v", err)
	}
	return &pb.CreateAgentResponse{Current: p}, nil
}

// createAsUpdate maps a create request onto the update request so both are
// validated by the same rules.
func createAsUpdate(req *pb.CreateAgentRequest) *pb.UpdateAgentRequest {
	return &pb.UpdateAgentRequest{
		AgentId:              req.GetAgentId(),
		Model:                req.GetModel(),
		ModelDefinitionId:    req.ModelDefinitionId,
		ToolSet:              req.GetToolSet(),
		MaxTurns:             req.GetMaxTurns(),
		MaxCostUsd:           req.GetMaxCostUsd(),
		MaxToolIterations:    req.GetMaxToolIterations(),
		ToolLoadingMode:      req.GetToolLoadingMode(),
		RequiredRole:         req.RequiredRole,
		Scope:                req.GetScope(),
		SystemPrompt:         req.GetSystemPrompt(),
		IdleTimeout:          req.IdleTimeout,
		WebSearch:            req.GetWebSearch(),
		WebSearchMaxSearches: req.WebSearchMaxSearches,

		CodeExecution:         req.CodeExecution,
		PrivateSessions:       req.PrivateSessions,
		ToolResultOffloadMode: req.ToolResultOffloadMode,
		ResponseSettings:      req.ResponseSettings,
	}
}

// RetireAgent closes an agent's current definition (admin only).
func (s *SessionServer) RetireAgent(ctx context.Context, req *pb.RetireAgentRequest) (*pb.RetireAgentResponse, error) {
	if !s.isAgentAdmin(ctx) {
		return nil, status.Error(codes.PermissionDenied, "retiring an agent requires the agent admin role")
	}
	def, err := s.store.AgentDefinitions().Retire(ctx, req.GetAgentId())
	switch {
	case errors.Is(err, session.ErrAgentNotFound):
		return nil, status.Errorf(codes.NotFound, "agent %q not found", req.GetAgentId())
	case errors.Is(err, session.ErrSupersedeConflict):
		return nil, status.Errorf(codes.Aborted, "agent %q was modified concurrently; retry", req.GetAgentId())
	case err != nil:
		return nil, status.Errorf(codes.Internal, "retire agent: %v", err)
	}
	p, err := agentDefToProto(def)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode agent: %v", err)
	}
	p.Retired = true
	return &pb.RetireAgentResponse{Definition: p}, nil
}

// GetDashboardSummary returns today's (UTC) per-agent traffic and cost.
// Any authenticated caller may call it.
func (s *SessionServer) GetDashboardSummary(ctx context.Context, _ *pb.GetDashboardSummaryRequest) (*pb.GetDashboardSummaryResponse, error) {
	today := time.Now().UTC().Format("2006-01-02")
	vis := s.requestVisibility(ctx)
	var sum *session.DashboardSummary
	var err error
	if filtered, ok := s.store.(interface {
		GetDashboardSummaryFor(context.Context, string, session.SessionVisibility) (*session.DashboardSummary, error)
	}); ok {
		sum, err = filtered.GetDashboardSummaryFor(ctx, today, vis)
	} else {
		sum, err = s.store.GetDashboardSummary(ctx, today)
	}
	if err != nil {
		return nil, status.Errorf(codes.Internal, "dashboard summary: %v", err)
	}
	resp := &pb.GetDashboardSummaryResponse{
		UtcDate:              sum.UTCDate,
		TotalCostUsdToday:    sum.TotalCostUSDToday,
		CostIncludesEstimate: sum.CostIncludesEstimate,
	}
	for _, a := range sum.Agents {
		resp.Agents = append(resp.Agents, &pb.AgentTraffic{AgentId: a.AgentID, SessionsToday: a.SessionsToday, TurnsToday: a.TurnsToday})
	}
	return resp, nil
}
