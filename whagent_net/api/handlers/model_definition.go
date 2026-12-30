package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/google/uuid"

	pb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/session"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func modelDefToProto(d *session.ModelDefinition) (*pb.ModelDefinition, error) {
	prov, err := json.Marshal(d.Provider)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "encode provider: %v", err)
	}
	return &pb.ModelDefinition{
		Id: d.ID.String(), Name: d.Name, Model: d.Model, Provider: string(prov),
		Retired: d.RetiredAt != nil,
	}, nil
}

// parseProvider reads the optional provider-routing JSON object, rejecting
// unknown fields so a typo never silently drops a routing preference.
func parseProvider(raw string) (session.ProviderPreferences, error) {
	var prefs session.ProviderPreferences
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return prefs, nil
	}
	bad := status.Error(codes.InvalidArgument, "provider must be a JSON object of provider-routing preferences")
	if !strings.HasPrefix(raw, "{") {
		return prefs, bad
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&prefs); err != nil {
		return prefs, status.Errorf(codes.InvalidArgument, "provider: %v", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return prefs, bad
	}
	return prefs, nil
}

func (s *SessionServer) requireModelAdmin(ctx context.Context) error {
	if !s.isAgentAdmin(ctx) {
		return status.Error(codes.PermissionDenied, "writing model definitions requires the agent admin role")
	}
	return nil
}

func parseModelDefinitionID(raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "id is not a valid UUID")
	}
	return id, nil
}

// modelWriteError maps a ModelDefinitionStore write error to a status.
func modelWriteError(op, id string, err error) error {
	var inUse *session.ModelDefinitionInUseError
	switch {
	case errors.Is(err, session.ErrModelDefinitionNotFound):
		return status.Errorf(codes.NotFound, "model definition %s not found", id)
	case errors.Is(err, session.ErrModelDefinitionReferenced):
		return status.Errorf(codes.FailedPrecondition, "model definition %s is referenced by an agent definition and cannot be changed; create a new one instead", id)
	case errors.As(err, &inUse):
		return status.Error(codes.FailedPrecondition, inUse.Error())
	default:
		return status.Errorf(codes.Internal, "%s model definition: %v", op, err)
	}
}

// ListModelDefinitions returns model definitions ordered by model then id.
// Any authenticated caller may call it; retired rows are returned only to an
// admin who asks for them.
func (s *SessionServer) ListModelDefinitions(ctx context.Context, req *pb.ListModelDefinitionsRequest) (*pb.ListModelDefinitionsResponse, error) {
	defs, err := s.store.ModelDefinitions().List(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list model definitions: %v", err)
	}
	withRetired := req.GetIncludeRetired() && s.isAgentAdmin(ctx)
	resp := &pb.ListModelDefinitionsResponse{}
	for _, d := range defs {
		if d.RetiredAt != nil && !withRetired {
			continue
		}
		p, err := modelDefToProto(d)
		if err != nil {
			return nil, err
		}
		resp.ModelDefinitions = append(resp.ModelDefinitions, p)
	}
	return resp, nil
}

// GetModelDefinition returns one model definition; a retired one is visible
// only to an admin.
func (s *SessionServer) GetModelDefinition(ctx context.Context, req *pb.GetModelDefinitionRequest) (*pb.GetModelDefinitionResponse, error) {
	id, err := parseModelDefinitionID(req.GetId())
	if err != nil {
		return nil, err
	}
	d, err := s.store.ModelDefinitions().GetByID(ctx, id)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "get model definition: %v", err)
	}
	if d == nil || (d.RetiredAt != nil && !s.isAgentAdmin(ctx)) {
		return nil, status.Errorf(codes.NotFound, "model definition %s not found", id)
	}
	p, err := modelDefToProto(d)
	if err != nil {
		return nil, err
	}
	return &pb.GetModelDefinitionResponse{ModelDefinition: p}, nil
}

// CreateModelDefinition adds a model definition under an unused name (admin
// only).
func (s *SessionServer) CreateModelDefinition(ctx context.Context, req *pb.CreateModelDefinitionRequest) (*pb.CreateModelDefinitionResponse, error) {
	if err := s.requireModelAdmin(ctx); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.GetName()) == "" || strings.TrimSpace(req.GetModel()) == "" {
		return nil, status.Error(codes.InvalidArgument, "name and model are required")
	}
	prefs, err := parseProvider(req.GetProvider())
	if err != nil {
		return nil, err
	}
	d := &session.ModelDefinition{Name: req.GetName(), Model: req.GetModel(), Provider: prefs}
	switch err := s.store.ModelDefinitions().Create(ctx, d); {
	case errors.Is(err, session.ErrModelDefinitionExists):
		return nil, status.Errorf(codes.AlreadyExists, "model definition name %q is already used by a current or retired definition", req.GetName())
	case err != nil:
		return nil, status.Errorf(codes.Internal, "create model definition: %v", err)
	}
	p, err := modelDefToProto(d)
	if err != nil {
		return nil, err
	}
	return &pb.CreateModelDefinitionResponse{ModelDefinition: p}, nil
}

// UpdateModelDefinition replaces an unreferenced definition's model and
// provider preferences (admin only).
func (s *SessionServer) UpdateModelDefinition(ctx context.Context, req *pb.UpdateModelDefinitionRequest) (*pb.UpdateModelDefinitionResponse, error) {
	if err := s.requireModelAdmin(ctx); err != nil {
		return nil, err
	}
	id, err := parseModelDefinitionID(req.GetId())
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.GetModel()) == "" {
		return nil, status.Error(codes.InvalidArgument, "model is required")
	}
	prefs, err := parseProvider(req.GetProvider())
	if err != nil {
		return nil, err
	}
	d, err := s.store.ModelDefinitions().Update(ctx, id, req.GetModel(), prefs)
	if err != nil {
		return nil, modelWriteError("update", req.GetId(), err)
	}
	p, err := modelDefToProto(d)
	if err != nil {
		return nil, err
	}
	return &pb.UpdateModelDefinitionResponse{ModelDefinition: p}, nil
}

// RetireModelDefinition retires a definition no current agent uses (admin
// only).
func (s *SessionServer) RetireModelDefinition(ctx context.Context, req *pb.RetireModelDefinitionRequest) (*pb.RetireModelDefinitionResponse, error) {
	if err := s.requireModelAdmin(ctx); err != nil {
		return nil, err
	}
	id, err := parseModelDefinitionID(req.GetId())
	if err != nil {
		return nil, err
	}
	d, err := s.store.ModelDefinitions().Retire(ctx, id)
	if err != nil {
		return nil, modelWriteError("retire", req.GetId(), err)
	}
	p, err := modelDefToProto(d)
	if err != nil {
		return nil, err
	}
	return &pb.RetireModelDefinitionResponse{ModelDefinition: p}, nil
}
