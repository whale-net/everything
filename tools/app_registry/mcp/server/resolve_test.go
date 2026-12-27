package server

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

const resolveTestToken = "resolve-caller-token"

// newResolveTestRegistry seeds a fake with three environments (one
// archived), apps of every app-backed kind, charts, and one name shared by
// an app and a chart.
func newResolveTestRegistry(t *testing.T) (*discoveryFakeRegistry, *RegistryClient) {
	t.Helper()
	f, reg := newDiscoveryFakeRegistry(t)
	f.Environments = []*pb.Environment{
		{Key: "prod", Rank: 30},
		{Key: "dev", Rank: 10},
		{Key: "old", Rank: 5, Archived: true},
		{Key: "staging", Rank: 20},
	}
	active := pb.AppStatus_APP_STATUS_ACTIVE
	f.Apps = []*pb.App{
		{AppId: "a-api", Domain: "manmanv2", Name: "api", FullName: "manmanv2-api", AppType: "external-api", Status: active},
		{AppId: "a-cli", Domain: "manmanv2", Name: "cli", FullName: "manmanv2-cli", AppType: "cli", Status: active},
		{AppId: "a-fw", Domain: "leaflab", Name: "sensor", FullName: "leaflab-sensor", AppType: "firmware", Status: active},
		{AppId: "a-both", Domain: "manmanv2", Name: "worker", FullName: "manmanv2-worker", AppType: "worker", Status: active},
		{AppId: "a-old", Domain: "retired", Name: "gone", FullName: "retired-gone", AppType: "worker", Status: pb.AppStatus_APP_STATUS_ARCHIVED},
	}
	f.Charts = []*pb.Chart{
		{ChartId: "c-both", Domain: "manmanv2", Name: "worker", FullName: "manmanv2-worker", Status: active},
		{ChartId: "c-fcm", Domain: "fcm", Name: "bot", FullName: "fcm-bot", Status: active},
	}
	return f, reg
}

func resolveTestAssertCallerOnly(t *testing.T, f *discoveryFakeRegistry) {
	t.Helper()
	calls := f.Calls()
	if len(calls) == 0 {
		t.Fatal("expected registry calls")
	}
	for _, c := range calls {
		if c.Auth != "Bearer "+resolveTestToken {
			t.Fatalf("%s carried %q, want only the caller's token", c.Method, c.Auth)
		}
		if !strings.HasPrefix(c.Method, "List") && !strings.HasPrefix(c.Method, "Get") {
			t.Fatalf("resolver made non-read call %s", c.Method)
		}
	}
}

func resolveTestUnknown(t *testing.T, err error, kind, value string, valid []string) {
	t.Helper()
	var u *UnknownValueError
	if !errors.As(err, &u) {
		t.Fatalf("got %v (%T), want *UnknownValueError", err, err)
	}
	if u.Kind != kind || u.Value != value || !slices.Equal(u.Valid, valid) {
		t.Fatalf("got %+v, want kind=%q value=%q valid=%v", u, kind, value, valid)
	}
	for _, v := range append([]string{value}, valid...) {
		if !strings.Contains(err.Error(), v) {
			t.Fatalf("message %q should mention %q", err, v)
		}
	}
}

func TestResolveEnvironmentKnown(t *testing.T) {
	f, reg := newResolveTestRegistry(t)
	env, err := ResolveEnvironment(discoveryCallerCtx(resolveTestToken), reg, "staging")
	if err != nil {
		t.Fatal(err)
	}
	if env.GetKey() != "staging" {
		t.Fatalf("got %q", env.GetKey())
	}
	resolveTestAssertCallerOnly(t, f)
}

func TestResolveEnvironmentUnknownListsValidKeysInRankOrder(t *testing.T) {
	_, reg := newResolveTestRegistry(t)
	ctx := discoveryCallerCtx(resolveTestToken)
	_, err := ResolveEnvironment(ctx, reg, "qa")
	resolveTestUnknown(t, err, "environment", "qa", []string{"dev", "staging", "prod"})

	// Archived environments are unknown and not offered.
	_, err = ResolveEnvironment(ctx, reg, "old")
	resolveTestUnknown(t, err, "environment", "old", []string{"dev", "staging", "prod"})
}

func TestResolveEnvironmentDeniedCallerGetsRegistryDenial(t *testing.T) {
	f, reg := newResolveTestRegistry(t)
	f.Denied[resolveTestToken] = true
	_, err := ResolveEnvironment(discoveryCallerCtx(resolveTestToken), reg, "dev")
	if status.Code(errors.Unwrap(err)) != codes.PermissionDenied {
		t.Fatalf("got %v, want the registry's PermissionDenied", err)
	}
}

func TestResolveDomain(t *testing.T) {
	f, reg := newResolveTestRegistry(t)
	ctx := discoveryCallerCtx(resolveTestToken)
	if err := ResolveDomain(ctx, reg, ""); err != nil {
		t.Fatalf("empty domain means every domain: %v", err)
	}
	if n := len(f.Calls()); n != 0 {
		t.Fatalf("empty domain should not call the registry, made %d calls", n)
	}
	for _, d := range []string{"manmanv2", "fcm", "leaflab", "retired"} {
		if err := ResolveDomain(ctx, reg, d); err != nil {
			t.Fatalf("domain %q: %v", d, err)
		}
	}
	err := ResolveDomain(ctx, reg, "nope")
	resolveTestUnknown(t, err, "domain", "nope", []string{"fcm", "leaflab", "manmanv2", "retired"})
	resolveTestAssertCallerOnly(t, f)
}

func TestResolveTargetEachKind(t *testing.T) {
	_, reg := newResolveTestRegistry(t)
	ctx := discoveryCallerCtx(resolveTestToken)
	cases := []struct {
		name string
		want ResolvedTarget
	}{
		{"manmanv2-api", ResolvedTarget{OwnerFullName: "manmanv2-api", Name: "api", Domain: "manmanv2", Kind: "image", AppID: "a-api"}},
		{"manmanv2-cli", ResolvedTarget{OwnerFullName: "manmanv2-cli", Name: "cli", Domain: "manmanv2", Kind: "binary", AppID: "a-cli"}},
		{"leaflab-sensor", ResolvedTarget{OwnerFullName: "leaflab-sensor", Name: "sensor", Domain: "leaflab", Kind: "firmware", AppID: "a-fw"}},
		{"fcm-bot", ResolvedTarget{OwnerFullName: "fcm-bot", Name: "bot", Domain: "fcm", Kind: "chart", ChartID: "c-fcm"}},
		{"retired-gone", ResolvedTarget{OwnerFullName: "retired-gone", Name: "gone", Domain: "retired", Kind: "image", AppID: "a-old"}},
	}
	for _, c := range cases {
		got, err := ResolveTarget(ctx, reg, c.name, "")
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got != c.want {
			t.Fatalf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestResolveTargetAmbiguousNameListsKinds(t *testing.T) {
	f, reg := newResolveTestRegistry(t)
	_, err := ResolveTarget(discoveryCallerCtx(resolveTestToken), reg, "manmanv2-worker", "")
	var amb *AmbiguousKindError
	if !errors.As(err, &amb) {
		t.Fatalf("got %v, want *AmbiguousKindError", err)
	}
	if amb.Name != "manmanv2-worker" || !slices.Equal(amb.Kinds, []string{"chart", "image"}) {
		t.Fatalf("got %+v", amb)
	}
	if !strings.Contains(err.Error(), "chart, image") {
		t.Fatalf("message %q should list the kinds", err)
	}
	resolveTestAssertCallerOnly(t, f)
}

func TestResolveTargetExplicitKindDisambiguates(t *testing.T) {
	_, reg := newResolveTestRegistry(t)
	ctx := discoveryCallerCtx(resolveTestToken)
	img, err := ResolveTarget(ctx, reg, "manmanv2-worker", "image")
	if err != nil {
		t.Fatal(err)
	}
	if img.Kind != "image" || img.AppID != "a-both" || img.ChartID != "" {
		t.Fatalf("image: %+v", img)
	}
	// Kind parsing is rollback's: case-insensitive.
	ch, err := ResolveTarget(ctx, reg, "manmanv2-worker", "Chart")
	if err != nil {
		t.Fatal(err)
	}
	if ch.Kind != "chart" || ch.ChartID != "c-both" || ch.AppID != "" {
		t.Fatalf("chart: %+v", ch)
	}
	// A kind the name does not have is an unknown name of that kind.
	_, err = ResolveTarget(ctx, reg, "manmanv2-worker", "firmware")
	resolveTestUnknown(t, err, "firmware name", "manmanv2-worker", []string{"leaflab-sensor"})
}

func TestResolveTargetInvalidKindRejected(t *testing.T) {
	f, reg := newResolveTestRegistry(t)
	_, err := ResolveTarget(discoveryCallerCtx(resolveTestToken), reg, "manmanv2-api", "container")
	if err == nil || !strings.Contains(err.Error(), "image, chart, binary, firmware") {
		t.Fatalf("got %v, want rollback's kind error", err)
	}
	if n := len(f.Calls()); n != 0 {
		t.Fatalf("invalid kind should fail before any registry call, made %d", n)
	}
}

func TestResolveTargetUnknownNameListsValidNames(t *testing.T) {
	_, reg := newResolveTestRegistry(t)
	ctx := discoveryCallerCtx(resolveTestToken)
	_, err := ResolveTarget(ctx, reg, "manmanv2-nope", "")
	resolveTestUnknown(t, err, "name", "manmanv2-nope", []string{
		"fcm-bot", "leaflab-sensor", "manmanv2-api", "manmanv2-cli", "manmanv2-worker", "retired-gone",
	})
}

func TestResolveTargetInDomainScopesNames(t *testing.T) {
	_, reg := newResolveTestRegistry(t)
	ctx := discoveryCallerCtx(resolveTestToken)

	got, err := ResolveTargetInDomain(ctx, reg, "fcm", "fcm-bot", "")
	if err != nil || got.ChartID != "c-fcm" {
		t.Fatalf("got %+v, %v", got, err)
	}
	// A real name outside the domain is unknown there; valid names are the domain's.
	_, err = ResolveTargetInDomain(ctx, reg, "fcm", "manmanv2-api", "")
	resolveTestUnknown(t, err, "name", "manmanv2-api", []string{"fcm-bot"})

	_, err = ResolveTargetInDomain(ctx, reg, "nope", "fcm-bot", "")
	resolveTestUnknown(t, err, "domain", "nope", []string{"fcm", "leaflab", "manmanv2", "retired"})
}

func TestResolveTargetPrefersActiveOverArchivedSameKind(t *testing.T) {
	f, reg := newResolveTestRegistry(t)
	f.Apps = append(f.Apps, &pb.App{AppId: "a-api-old", Domain: "manmanv2", Name: "api", FullName: "manmanv2-api",
		AppType: "external-api", Status: pb.AppStatus_APP_STATUS_ARCHIVED})
	// Archived row sorts first in the fake; the active one must still win.
	f.Apps[0], f.Apps[len(f.Apps)-1] = f.Apps[len(f.Apps)-1], f.Apps[0]
	got, err := ResolveTarget(discoveryCallerCtx(resolveTestToken), reg, "manmanv2-api", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.AppID != "a-api" {
		t.Fatalf("got %+v, want the active app", got)
	}
}

func TestResolveTargetFollowsRegistryPages(t *testing.T) {
	f, reg := newResolveTestRegistry(t)
	f.PageCap = 2
	for i := 0; i < 2*MCPPageSize; i++ {
		f.Apps = append(f.Apps, &pb.App{AppId: fmt.Sprintf("bulk-%d", i), Domain: "zzz",
			Name: fmt.Sprintf("b%03d", i), FullName: fmt.Sprintf("zzz-b%03d", i), Status: pb.AppStatus_APP_STATUS_ACTIVE})
	}
	got, err := ResolveTarget(discoveryCallerCtx(resolveTestToken), reg, "zzz-b099", "")
	if err != nil {
		t.Fatal(err)
	}
	if got.AppID != "bulk-99" {
		t.Fatalf("got %+v", got)
	}
	if f.CallCount("ListApps") < 2 {
		t.Fatalf("expected paged ListApps calls, got %d", f.CallCount("ListApps"))
	}
	resolveTestAssertCallerOnly(t, f)
}
