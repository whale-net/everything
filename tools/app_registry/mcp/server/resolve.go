package server

import (
	"context"
	"errors"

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
	return "not implemented"
}

// AmbiguousKindError reports a name matching more than one artifact kind
// when no kind was given; Kinds use rollback's spelling (image, chart,
// binary, firmware).
type AmbiguousKindError struct {
	Name  string
	Kinds []string
}

func (e *AmbiguousKindError) Error() string {
	return "not implemented"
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

// ResolveEnvironment returns the non-archived environment keyed key, or an
// UnknownValueError listing every valid key in rank order.
func ResolveEnvironment(ctx context.Context, reg *RegistryClient, key string) (*pb.Environment, error) {
	return nil, errors.New("not implemented")
}

// ResolveDomain returns nil when domain owns any app or chart (in any
// status), or an UnknownValueError listing the known domains.
func ResolveDomain(ctx context.Context, reg *RegistryClient, domain string) error {
	return errors.New("not implemented")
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
	return ResolvedTarget{}, errors.New("not implemented")
}
