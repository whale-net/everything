package server

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/whale-net/everything/tools/app_registry/releasescope"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// UnknownValueError names a value a read tool does not recognise and lists
// the valid values of that kind, e.g. Kind "environment".
type UnknownValueError struct {
	Kind  string
	Value string
	Valid []string
}

func (e *UnknownValueError) Error() string {
	valid := "(none)"
	if len(e.Valid) > 0 {
		valid = strings.Join(e.Valid, ", ")
	}
	return fmt.Sprintf("unknown %s %q; valid %s values: %s", e.Kind, e.Value, e.Kind, valid)
}

// AmbiguousKindError reports a name matching more than one artifact kind
// when no kind was given; Kinds use rollback's spelling (image, chart,
// binary, firmware).
type AmbiguousKindError struct {
	Name  string
	Kinds []string
}

func (e *AmbiguousKindError) Error() string {
	return fmt.Sprintf("name %q matches more than one artifact kind; pass kind as one of: %s",
		e.Name, strings.Join(e.Kinds, ", "))
}

// ResolvedTarget is one app, chart or firmware named by its web UI name.
// Kind is rollback's lowercase spelling; AppID or ChartID is set by kind.
type ResolvedTarget struct {
	OwnerFullName string `json:"owner_full_name"`
	Name          string `json:"name"`
	Domain        string `json:"domain"`
	Kind          string `json:"kind"`
	AppID         string `json:"app_id,omitempty"`
	ChartID       string `json:"chart_id,omitempty"`
}

// resolveAllStatuses lists archived entries too, so history of a retired
// app or chart still resolves.
var resolveAllStatuses = []pb.AppStatus{
	pb.AppStatus_APP_STATUS_ACTIVE, pb.AppStatus_APP_STATUS_MISSING, pb.AppStatus_APP_STATUS_ARCHIVED,
}

// ResolveEnvironment returns the non-archived environment keyed key, or an
// UnknownValueError listing every valid key in rank order.
func ResolveEnvironment(ctx context.Context, reg *RegistryClient, key string) (*pb.Environment, error) {
	resp, err := reg.Environment.ListEnvironments(ctx, &pb.ListEnvironmentsRequest{})
	if err != nil {
		return nil, fmt.Errorf("app-registry-api ListEnvironments: %w", err)
	}
	var valid []string
	for _, e := range resp.GetEnvironments() {
		if e.GetArchived() {
			continue
		}
		if e.GetKey() == key {
			return e, nil
		}
		valid = append(valid, e.GetKey())
	}
	return nil, &UnknownValueError{Kind: "environment", Value: key, Valid: valid}
}

// resolveCatalog is every app and chart in every status and domain.
type resolveCatalog struct {
	apps   []*pb.App
	charts []*pb.Chart
}

func fetchResolveCatalog(ctx context.Context, reg *RegistryClient) (*resolveCatalog, error) {
	cat := &resolveCatalog{}
	page := &pb.PageRequest{PageSize: MCPPageSize}
	for {
		resp, err := reg.App.ListApps(ctx, &pb.ListAppsRequest{Statuses: resolveAllStatuses, Page: page})
		if err != nil {
			return nil, fmt.Errorf("app-registry-api ListApps: %w", err)
		}
		cat.apps = append(cat.apps, resp.GetApps()...)
		next := resp.GetPage().GetNextPageToken()
		if next == "" || next == page.GetPageToken() {
			break
		}
		page = &pb.PageRequest{PageSize: MCPPageSize, PageToken: next}
	}
	page = &pb.PageRequest{PageSize: MCPPageSize}
	for {
		resp, err := reg.App.ListCharts(ctx, &pb.ListChartsRequest{Statuses: resolveAllStatuses, Page: page})
		if err != nil {
			return nil, fmt.Errorf("app-registry-api ListCharts: %w", err)
		}
		cat.charts = append(cat.charts, resp.GetCharts()...)
		next := resp.GetPage().GetNextPageToken()
		if next == "" || next == page.GetPageToken() {
			break
		}
		page = &pb.PageRequest{PageSize: MCPPageSize, PageToken: next}
	}
	return cat, nil
}

func (c *resolveCatalog) domains() []string {
	set := map[string]bool{}
	for _, a := range c.apps {
		set[a.GetDomain()] = true
	}
	for _, ch := range c.charts {
		set[ch.GetDomain()] = true
	}
	return sortedResolveKeys(set)
}

func (c *resolveCatalog) checkDomain(domain string) error {
	if domain == "" {
		return nil
	}
	known := c.domains()
	for _, d := range known {
		if d == domain {
			return nil
		}
	}
	return &UnknownValueError{Kind: "domain", Value: domain, Valid: known}
}

// ResolveDomain returns nil when domain owns any app or chart (in any
// status), or an UnknownValueError listing the known domains. An empty
// domain means "every domain" and is always valid.
func ResolveDomain(ctx context.Context, reg *RegistryClient, domain string) error {
	if domain == "" {
		return nil
	}
	cat, err := fetchResolveCatalog(ctx, reg)
	if err != nil {
		return err
	}
	return cat.checkDomain(domain)
}

// ResolveTarget resolves name (an app or chart full_name) to one target.
// An empty kind with a name matching several kinds is an
// AmbiguousKindError; an unknown name is an UnknownValueError.
func ResolveTarget(ctx context.Context, reg *RegistryClient, name, kind string) (ResolvedTarget, error) {
	return ResolveTargetInDomain(ctx, reg, "", name, kind)
}

// ResolveTargetInDomain is ResolveTarget restricted to domain when it is
// non-empty; the valid names listed on an unknown name are domain-scoped too.
func ResolveTargetInDomain(ctx context.Context, reg *RegistryClient, domain, name, kind string) (ResolvedTarget, error) {
	var want pb.ArtifactKind
	if kind != "" {
		k, err := parseRollbackKind(kind)
		if err != nil {
			return ResolvedTarget{}, err
		}
		want = k
	}
	cat, err := fetchResolveCatalog(ctx, reg)
	if err != nil {
		return ResolvedTarget{}, err
	}
	if err := cat.checkDomain(domain); err != nil {
		return ResolvedTarget{}, err
	}

	// Best candidate per kind: active beats missing beats archived.
	byKind := map[pb.ArtifactKind]ResolvedTarget{}
	rankOf := map[pb.ArtifactKind]int{}
	validNames := map[string]bool{}
	offer := func(k pb.ArtifactKind, st pb.AppStatus, t ResolvedTarget) {
		if domain != "" && t.Domain != domain {
			return
		}
		if want != 0 && k != want {
			return
		}
		validNames[t.OwnerFullName] = true
		if t.OwnerFullName != name {
			return
		}
		r := resolveStatusRank(st)
		if prev, ok := rankOf[k]; ok && prev <= r {
			return
		}
		rankOf[k] = r
		byKind[k] = t
	}
	for _, a := range cat.apps {
		k := releasescope.TargetKindFromApp(a)
		offer(k, a.GetStatus(), ResolvedTarget{OwnerFullName: a.GetFullName(), Name: a.GetName(),
			Domain: a.GetDomain(), Kind: kindName(k), AppID: a.GetAppId()})
	}
	for _, c := range cat.charts {
		offer(pb.ArtifactKind_ARTIFACT_KIND_CHART, c.GetStatus(), ResolvedTarget{OwnerFullName: c.GetFullName(),
			Name: c.GetName(), Domain: c.GetDomain(), Kind: "chart", ChartID: c.GetChartId()})
	}

	switch len(byKind) {
	case 0:
		label := "name"
		if want != 0 {
			label = kindName(want) + " name"
		}
		delete(validNames, "")
		return ResolvedTarget{}, &UnknownValueError{Kind: label, Value: name, Valid: sortedResolveKeys(validNames)}
	case 1:
		for _, t := range byKind {
			return t, nil
		}
	}
	var kinds []string
	for k := range byKind {
		kinds = append(kinds, kindName(k))
	}
	sort.Strings(kinds)
	return ResolvedTarget{}, &AmbiguousKindError{Name: name, Kinds: kinds}
}

func resolveStatusRank(st pb.AppStatus) int {
	switch st {
	case pb.AppStatus_APP_STATUS_ACTIVE:
		return 0
	case pb.AppStatus_APP_STATUS_MISSING:
		return 1
	default:
		return 2
	}
}

func sortedResolveKeys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
