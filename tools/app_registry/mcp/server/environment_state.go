package server

import (
	"context"
	"errors"
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/releasescope"
)

// GetEnvironmentStateToolName reads what is deployed: one environment's
// column of the /deployments page, or one target across every environment.
const GetEnvironmentStateToolName = "get_environment_state"

type getEnvironmentStateIn struct {
	Environment string `json:"environment,omitempty" jsonschema:"environment key from list_environments; set this or name, not both"`
	Domain      string `json:"domain,omitempty" jsonschema:"optional domain filter, with environment only"`
	Name        string `json:"name,omitempty" jsonschema:"app, chart or firmware name (as list_apps / list_charts return it) to read across every environment; set this or environment, not both"`
	Kind        string `json:"kind,omitempty" jsonschema:"with name only: image, chart, binary or firmware, required when name matches more than one kind"`
	Cursor      string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call with the same inputs"`
}

// EnvironmentStateEntryOut is one target's current promotion in one environment.
type EnvironmentStateEntryOut struct {
	Environment string `json:"environment"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Domain      string `json:"domain"`
	// NeverPromoted is set in target mode for environments without a current promotion.
	NeverPromoted bool               `json:"never_promoted,omitempty"`
	Version       string             `json:"version,omitempty"`
	ArtifactID    string             `json:"artifact_id,omitempty"`
	PromotionID   string             `json:"promotion_id,omitempty"`
	Outcome       string             `json:"outcome,omitempty"`
	IsOverride    bool               `json:"is_override,omitempty"`
	Drift         []EnvironmentDrift `json:"drift"`
	// SyncApplicability is observed, not_observed or not_applicable (firmware).
	SyncApplicability string `json:"sync_applicability,omitempty"`
	SyncStatus        string `json:"sync_status,omitempty"`
	HealthStatus      string `json:"health_status,omitempty"`
	OperationPhase    string `json:"operation_phase,omitempty"`
	ObservedAt        int64  `json:"observed_at,omitempty"`
}

// EnvironmentDrift is an image promoted with override away from its chart's pin.
type EnvironmentDrift struct {
	AppFullName       string `json:"app_full_name"`
	ChartPinnedDigest string `json:"chart_pinned_digest"`
	PromotedDigest    string `json:"promoted_digest"`
	PromotionID       string `json:"promotion_id"`
}

// Sync/health values for entries where no ArgoCD observation applies.
const (
	envStateNotApplicable = "not_applicable"
	envStateNotObserved   = "not_observed"
	envStateUnknown       = "unknown"
)

const (
	envStateModeEnvironment = "environment"
	envStateModeTarget      = "target"
)

// envStateFilters binds a cursor to the mode and its inputs.
type envStateFilters struct {
	Mode        string `json:"mode"`
	Environment string `json:"environment,omitempty"`
	Domain      string `json:"domain,omitempty"`
	Name        string `json:"name,omitempty"`
	Kind        string `json:"kind,omitempty"`
}

type getEnvironmentStateOut struct {
	Mode    string                     `json:"mode"`
	Entries []EnvironmentStateEntryOut `json:"entries"`
	PageInfo
}

func registerGetEnvironmentState(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        GetEnvironmentStateToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "What is deployed (read-only). Pass exactly one of: `environment` (a key from list_environments, optional `domain`) for every app, chart and firmware currently promoted there, as the /deployments page column shows it; or `name` (optional `kind`) for that target in every environment in rank order, with `never_promoted` where it has no current promotion. " +
			"Each entry has version, `artifact_id` (feeds promote's artifact_id), `promotion_id` (feeds get_promotion and get_consequence_report), `name`+`kind` (feed rollback's owner_full_name+kind), outcome (the promotion state), is_override, drift, and the registry's latest sync/health (`not_applicable` for firmware, `not_observed` before ArgoCD reports). Paged: pass `next_cursor` back as `cursor` with the same inputs.",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getEnvironmentStateIn) (*mcp.CallToolResult, getEnvironmentStateOut, error) {
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, getEnvironmentStateOut{}, err
		}
		out, err := ReadEnvironmentState(callCtx, reg, in)
		if err != nil {
			return nil, getEnvironmentStateOut{}, err
		}
		return nil, out, nil
	})
}

// ReadEnvironmentState serves both modes of get_environment_state.
func ReadEnvironmentState(ctx context.Context, reg *RegistryClient, in getEnvironmentStateIn) (getEnvironmentStateOut, error) {
	switch {
	case in.Environment != "" && in.Name != "":
		return getEnvironmentStateOut{}, errors.New("pass environment or name, not both")
	case in.Environment != "":
		if in.Kind != "" {
			return getEnvironmentStateOut{}, errors.New("kind applies only with name")
		}
		return readEnvironmentColumn(ctx, reg, in)
	case in.Name != "":
		if in.Domain != "" {
			return getEnvironmentStateOut{}, errors.New("domain applies only with environment")
		}
		return readTargetAcrossEnvironments(ctx, reg, in)
	default:
		return getEnvironmentStateOut{}, errors.New("pass environment (a key from list_environments) or name (from list_apps / list_charts)")
	}
}

func readEnvironmentColumn(ctx context.Context, reg *RegistryClient, in getEnvironmentStateIn) (getEnvironmentStateOut, error) {
	filters := envStateFilters{Mode: envStateModeEnvironment, Environment: in.Environment, Domain: in.Domain}
	if _, err := DecodeCursor(in.Cursor, GetEnvironmentStateToolName, filters); err != nil {
		return getEnvironmentStateOut{}, err
	}
	env, err := ResolveEnvironment(ctx, reg, in.Environment)
	if err != nil {
		return getEnvironmentStateOut{}, err
	}
	cat, err := fetchResolveCatalog(ctx, reg)
	if err != nil {
		return getEnvironmentStateOut{}, err
	}
	if err := cat.checkDomain(in.Domain); err != nil {
		return getEnvironmentStateOut{}, err
	}
	resp, err := reg.Promotion.GetEnvironmentState(ctx, &pb.GetEnvironmentStateRequest{
		EnvironmentKey: env.GetKey(),
		Domain:         in.Domain,
	})
	if err != nil {
		return getEnvironmentStateOut{}, fmt.Errorf("app-registry-api GetEnvironmentState(%q): %w", env.GetKey(), err)
	}
	owners := newEnvStateOwners(cat)
	entries := make([]EnvironmentStateEntryOut, 0, len(resp.GetEntries()))
	for _, e := range resp.GetEntries() {
		entries = append(entries, mapEnvironmentStateEntry(env.GetKey(), owners.of(e.GetPromotion()), e))
	}
	return pageEnvironmentState(envStateModeEnvironment, filters, in.Cursor, entries)
}

func readTargetAcrossEnvironments(ctx context.Context, reg *RegistryClient, in getEnvironmentStateIn) (getEnvironmentStateOut, error) {
	filters := envStateFilters{Mode: envStateModeTarget, Name: in.Name, Kind: in.Kind}
	if _, err := DecodeCursor(in.Cursor, GetEnvironmentStateToolName, filters); err != nil {
		return getEnvironmentStateOut{}, err
	}
	target, err := ResolveTarget(ctx, reg, in.Name, in.Kind)
	if err != nil {
		return getEnvironmentStateOut{}, err
	}
	envResp, err := reg.Environment.ListEnvironments(ctx, &pb.ListEnvironmentsRequest{})
	if err != nil {
		return getEnvironmentStateOut{}, fmt.Errorf("app-registry-api ListEnvironments: %w", err)
	}
	var entries []EnvironmentStateEntryOut
	for _, env := range envResp.GetEnvironments() {
		if env.GetArchived() {
			continue
		}
		resp, err := reg.Promotion.GetEnvironmentState(ctx, &pb.GetEnvironmentStateRequest{
			EnvironmentKey: env.GetKey(),
			Domain:         target.Domain,
		})
		if err != nil {
			return getEnvironmentStateOut{}, fmt.Errorf("app-registry-api GetEnvironmentState(%q): %w", env.GetKey(), err)
		}
		var found *pb.EnvironmentStateEntry
		for _, e := range resp.GetEntries() {
			if envStateEntryIsTarget(e.GetPromotion(), target) {
				found = e
				break
			}
		}
		if found == nil {
			entries = append(entries, neverPromotedEntry(env.GetKey(), target))
			continue
		}
		entries = append(entries, mapEnvironmentStateEntry(env.GetKey(), target, found))
	}
	return pageEnvironmentState(envStateModeTarget, filters, in.Cursor, entries)
}

func pageEnvironmentState(mode string, filters envStateFilters, cursor string, entries []EnvironmentStateEntryOut) (getEnvironmentStateOut, error) {
	page, err := PaginateSlice(GetEnvironmentStateToolName, filters, cursor, entries)
	if err != nil {
		return getEnvironmentStateOut{}, err
	}
	items := page.Items
	if items == nil {
		items = []EnvironmentStateEntryOut{}
	}
	return getEnvironmentStateOut{Mode: mode, Entries: items, PageInfo: page.PageInfo}, nil
}

// envStateEntryIsTarget reports whether p is target's promotion.
func envStateEntryIsTarget(p *pb.Promotion, target ResolvedTarget) bool {
	if target.ChartID != "" {
		return p.GetChartId() == target.ChartID
	}
	return p.GetChartId() == "" && p.GetAppId() == target.AppID
}

// envStateOwners maps promotion owners (app or chart ids) to targets.
type envStateOwners struct {
	apps   map[string]ResolvedTarget
	charts map[string]ResolvedTarget
}

func newEnvStateOwners(cat *resolveCatalog) envStateOwners {
	o := envStateOwners{apps: map[string]ResolvedTarget{}, charts: map[string]ResolvedTarget{}}
	for _, a := range cat.apps {
		o.apps[a.GetAppId()] = ResolvedTarget{OwnerFullName: a.GetFullName(), Name: a.GetName(), Domain: a.GetDomain(),
			Kind: kindName(releasescope.TargetKindFromApp(a)), AppID: a.GetAppId()}
	}
	for _, c := range cat.charts {
		o.charts[c.GetChartId()] = ResolvedTarget{OwnerFullName: c.GetFullName(), Name: c.GetName(), Domain: c.GetDomain(),
			Kind: "chart", ChartID: c.GetChartId()}
	}
	return o
}

func (o envStateOwners) of(p *pb.Promotion) ResolvedTarget {
	if p.GetChartId() != "" {
		if t, ok := o.charts[p.GetChartId()]; ok {
			return t
		}
		return ResolvedTarget{Kind: "chart", ChartID: p.GetChartId()}
	}
	return o.apps[p.GetAppId()]
}

func neverPromotedEntry(envKey string, target ResolvedTarget) EnvironmentStateEntryOut {
	out := EnvironmentStateEntryOut{
		Environment:   envKey,
		Name:          target.OwnerFullName,
		Kind:          target.Kind,
		Domain:        target.Domain,
		NeverPromoted: true,
		Drift:         []EnvironmentDrift{},
	}
	if target.Kind == "firmware" {
		setEnvStateNotApplicable(&out)
	}
	return out
}

func mapEnvironmentStateEntry(envKey string, owner ResolvedTarget, e *pb.EnvironmentStateEntry) EnvironmentStateEntryOut {
	p := e.GetPromotion()
	kind := owner.Kind
	if kind == "" {
		kind = kindName(e.GetArtifact().GetKind())
	}
	out := EnvironmentStateEntryOut{
		Environment: envKey,
		Name:        owner.OwnerFullName,
		Kind:        kind,
		Domain:      owner.Domain,
		Version:     p.GetVersion(),
		ArtifactID:  p.GetArtifactId(),
		PromotionID: p.GetPromotionId(),
		Outcome:     promotionStateName(p.GetState()),
		IsOverride:  p.GetIsOverride(),
		Drift:       make([]EnvironmentDrift, 0, len(e.GetDrift())),
	}
	if out.Version == "" {
		out.Version = e.GetArtifact().GetVersion()
	}
	if out.ArtifactID == "" {
		out.ArtifactID = e.GetArtifact().GetArtifactId()
	}
	for _, d := range e.GetDrift() {
		out.Drift = append(out.Drift, EnvironmentDrift{
			AppFullName:       d.GetAppFullName(),
			ChartPinnedDigest: d.GetChartPinnedDigest(),
			PromotedDigest:    d.GetPromotedDigest(),
			PromotionID:       d.GetPromotionId(),
		})
	}
	ls := e.GetLatestSync()
	switch {
	case kind == "firmware" || ls.GetApplicability() == pb.SyncApplicability_SYNC_APPLICABILITY_NOT_APPLICABLE:
		setEnvStateNotApplicable(&out)
	case ls.GetApplicability() == pb.SyncApplicability_SYNC_APPLICABILITY_NOT_OBSERVED:
		out.SyncApplicability = envStateNotObserved
		out.SyncStatus = envStateNotObserved
		out.HealthStatus = envStateNotObserved
	case ls.GetApplicability() == pb.SyncApplicability_SYNC_APPLICABILITY_OBSERVED:
		out.SyncApplicability = "observed"
		out.SyncStatus = ls.GetSyncStatus()
		out.HealthStatus = ls.GetHealthStatus()
		out.OperationPhase = ls.GetOperationPhase()
		out.ObservedAt = ls.GetObservedAt()
	default:
		out.SyncApplicability = envStateUnknown
		out.SyncStatus = envStateUnknown
		out.HealthStatus = envStateUnknown
	}
	return out
}

func setEnvStateNotApplicable(out *EnvironmentStateEntryOut) {
	out.SyncApplicability = envStateNotApplicable
	out.SyncStatus = envStateNotApplicable
	out.HealthStatus = envStateNotApplicable
}
