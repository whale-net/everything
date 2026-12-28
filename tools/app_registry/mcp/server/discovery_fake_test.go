package server

import (
	"context"
	"net"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/whale-net/everything/libs/go/grpcauth"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// discoveryFakeRegistry is the shared registry fake for the read-only
// discovery, environment-state and history tools. It serves every read
// those tools make from settable fixtures, over gRPC with the real
// user-token dial option, and records the caller token of every call.
// Extend it here rather than adding a parallel fake.
type discoveryFakeRegistry struct {
	pb.UnimplementedEnvironmentRegistryServer
	pb.UnimplementedAppRegistryServer
	pb.UnimplementedArtifactRegistryServer
	pb.UnimplementedPromotionRegistryServer

	mu sync.Mutex

	// Fixtures. Set before the first call or under mu.
	Environments []*pb.Environment
	Apps         []*pb.App
	Charts       []*pb.Chart
	Artifacts    map[string]*pb.Artifact
	// Firmware is each firmware owner's ("<domain>/<app>") builds.
	Firmware map[string][]*pb.FirmwareArtifact
	// EnvState is each environment key's current entries.
	EnvState         map[string][]*pb.EnvironmentStateEntry
	Promotions       []*pb.Promotion
	PromotionEvents  []*pb.PromotionEvent
	PromotionDetails map[string]*pb.PromotionDetails

	// PageCap clamps every paged response, as the registry clamps page_size;
	// 0 means no clamp beyond the requested size.
	PageCap int
	// Denied tokens get PermissionDenied on every call.
	Denied map[string]bool
	// CallerAccess is each caller token's GetCallerAccess answer; a token
	// with no entry holds no roles and may promote nowhere.
	CallerAccess map[string]*pb.GetCallerAccessResponse
	// CallerAccessErr, when set, is GetCallerAccess's error for every caller.
	CallerAccessErr error

	calls []discoveryFakeCall
}

// discoveryFakeCall is one inbound RPC and the authorization it carried.
type discoveryFakeCall struct {
	Method string
	Auth   string
}

// newDiscoveryFakeRegistry returns an empty fake and a RegistryClient
// dialled to it with strict user-token credentials.
func newDiscoveryFakeRegistry(t *testing.T) (*discoveryFakeRegistry, *RegistryClient) {
	t.Helper()
	f := &discoveryFakeRegistry{
		Artifacts:        map[string]*pb.Artifact{},
		Firmware:         map[string][]*pb.FirmwareArtifact{},
		EnvState:         map[string][]*pb.EnvironmentStateEntry{},
		PromotionDetails: map[string]*pb.PromotionDetails{},
		Denied:           map[string]bool{},
	}
	lis := bufconn.Listen(1 << 20)
	gs := grpc.NewServer()
	pb.RegisterEnvironmentRegistryServer(gs, f)
	pb.RegisterAppRegistryServer(gs, f)
	pb.RegisterArtifactRegistryServer(gs, f)
	pb.RegisterPromotionRegistryServer(gs, f)
	go gs.Serve(lis)
	t.Cleanup(gs.Stop)

	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpcauth.NewUserTokenDialOption(grpcauth.AuthModeOIDC))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return f, &RegistryClient{
		Environment: pb.NewEnvironmentRegistryClient(conn),
		App:         pb.NewAppRegistryClient(conn),
		Promotion:   pb.NewPromotionRegistryClient(conn),
		Artifact:    pb.NewArtifactRegistryClient(conn),
	}
}

// discoveryCallerCtx is a context carrying token, as CallerContext builds.
func discoveryCallerCtx(token string) context.Context {
	return grpcauth.WithUserToken(context.Background(), token)
}

// Calls returns every recorded call, oldest first.
func (f *discoveryFakeRegistry) Calls() []discoveryFakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]discoveryFakeCall(nil), f.calls...)
}

// CallCount is how many times method was called.
func (f *discoveryFakeRegistry) CallCount(method string) int {
	n := 0
	for _, c := range f.Calls() {
		if c.Method == method {
			n++
		}
	}
	return n
}

// record logs the call and refuses denied tokens. Callers hold no lock.
func (f *discoveryFakeRegistry) record(ctx context.Context, method string) error {
	md, _ := metadata.FromIncomingContext(ctx)
	auth := strings.Join(md.Get("authorization"), ",")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, discoveryFakeCall{Method: method, Auth: auth})
	if f.Denied[strings.TrimPrefix(auth, "Bearer ")] {
		return status.Error(codes.PermissionDenied, "caller may not read this")
	}
	return nil
}

// discoveryFakePage slices items at the offset token encodes, honouring
// size and the fake's PageCap.
func discoveryFakePage[T any](f *discoveryFakeRegistry, items []T, token string, size int32) ([]T, string, error) {
	off := 0
	if token != "" {
		n, err := strconv.Atoi(token)
		if err != nil || n < 0 || n > len(items) {
			return nil, "", status.Errorf(codes.InvalidArgument, "invalid page_token %q", token)
		}
		off = n
	}
	n := int(size)
	if n <= 0 {
		n = 100
	}
	if f.PageCap > 0 && n > f.PageCap {
		n = f.PageCap
	}
	end := min(off+n, len(items))
	next := ""
	if end < len(items) {
		next = strconv.Itoa(end)
	}
	return items[off:end], next, nil
}

func discoveryFakeStatusAllowed(st pb.AppStatus, want []pb.AppStatus) bool {
	if len(want) == 0 {
		want = []pb.AppStatus{pb.AppStatus_APP_STATUS_ACTIVE, pb.AppStatus_APP_STATUS_MISSING}
	}
	return slices.Contains(want, st)
}

// ownerOf is the full_name of the app or chart a promotion belongs to.
func (f *discoveryFakeRegistry) ownerOf(p *pb.Promotion) string {
	for _, c := range f.Charts {
		if p.GetChartId() != "" && c.GetChartId() == p.GetChartId() {
			return c.GetFullName()
		}
	}
	for _, a := range f.Apps {
		if p.GetChartId() == "" && a.GetAppId() == p.GetAppId() {
			return a.GetFullName()
		}
	}
	return ""
}

// domainOf is the domain of the app or chart a promotion belongs to.
func (f *discoveryFakeRegistry) domainOf(p *pb.Promotion) string {
	for _, c := range f.Charts {
		if p.GetChartId() != "" && c.GetChartId() == p.GetChartId() {
			return c.GetDomain()
		}
	}
	for _, a := range f.Apps {
		if p.GetChartId() == "" && a.GetAppId() == p.GetAppId() {
			return a.GetDomain()
		}
	}
	return ""
}

func (f *discoveryFakeRegistry) ListEnvironments(ctx context.Context, in *pb.ListEnvironmentsRequest) (*pb.ListEnvironmentsResponse, error) {
	if err := f.record(ctx, "ListEnvironments"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*pb.Environment
	for _, e := range f.Environments {
		if !e.GetArchived() || in.GetIncludeArchived() {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].GetRank() < out[j].GetRank() })
	return &pb.ListEnvironmentsResponse{Environments: out}, nil
}

// GetCallerAccess answers from CallerAccess, listing every non-archived
// environment in rank order as the registry does.
func (f *discoveryFakeRegistry) GetCallerAccess(ctx context.Context, _ *pb.GetCallerAccessRequest) (*pb.GetCallerAccessResponse, error) {
	if err := f.record(ctx, "GetCallerAccess"); err != nil {
		return nil, err
	}
	md, _ := metadata.FromIncomingContext(ctx)
	token := strings.TrimPrefix(strings.Join(md.Get("authorization"), ","), "Bearer ")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.CallerAccessErr != nil {
		return nil, f.CallerAccessErr
	}
	if r, ok := f.CallerAccess[token]; ok {
		return r, nil
	}
	envs := slices.Clone(f.Environments)
	sort.SliceStable(envs, func(i, j int) bool { return envs[i].GetRank() < envs[j].GetRank() })
	resp := &pb.GetCallerAccessResponse{Roles: []string{}}
	for _, e := range envs {
		if !e.GetArchived() {
			resp.Environments = append(resp.Environments, &pb.EnvironmentAccess{EnvironmentKey: e.GetKey()})
		}
	}
	return resp, nil
}

func (f *discoveryFakeRegistry) ListApps(ctx context.Context, in *pb.ListAppsRequest) (*pb.ListAppsResponse, error) {
	if err := f.record(ctx, "ListApps"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var match []*pb.App
	for _, a := range f.Apps {
		if in.GetDomain() != "" && a.GetDomain() != in.GetDomain() {
			continue
		}
		if in.GetDeployUnit() != 0 && a.GetDeployUnit() != in.GetDeployUnit() {
			continue
		}
		if discoveryFakeStatusAllowed(a.GetStatus(), in.GetStatuses()) {
			match = append(match, a)
		}
	}
	sort.SliceStable(match, func(i, j int) bool {
		return match[i].GetDomain()+"/"+match[i].GetName() < match[j].GetDomain()+"/"+match[j].GetName()
	})
	items, next, err := discoveryFakePage(f, match, in.GetPage().GetPageToken(), in.GetPage().GetPageSize())
	if err != nil {
		return nil, err
	}
	return &pb.ListAppsResponse{Apps: items, Page: &pb.PageResponse{NextPageToken: next, TotalSize: int32(len(match))}}, nil
}

func (f *discoveryFakeRegistry) GetApp(ctx context.Context, in *pb.GetAppRequest) (*pb.GetAppResponse, error) {
	if err := f.record(ctx, "GetApp"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.Apps {
		if a.GetAppId() == in.GetAppId() {
			return &pb.GetAppResponse{App: a}, nil
		}
	}
	return nil, status.Errorf(codes.NotFound, "app %q not found", in.GetAppId())
}

func (f *discoveryFakeRegistry) ListCharts(ctx context.Context, in *pb.ListChartsRequest) (*pb.ListChartsResponse, error) {
	if err := f.record(ctx, "ListCharts"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var match []*pb.Chart
	for _, c := range f.Charts {
		if in.GetDomain() != "" && c.GetDomain() != in.GetDomain() {
			continue
		}
		if discoveryFakeStatusAllowed(c.GetStatus(), in.GetStatuses()) {
			match = append(match, c)
		}
	}
	sort.SliceStable(match, func(i, j int) bool {
		return match[i].GetDomain()+"/"+match[i].GetName() < match[j].GetDomain()+"/"+match[j].GetName()
	})
	items, next, err := discoveryFakePage(f, match, in.GetPage().GetPageToken(), in.GetPage().GetPageSize())
	if err != nil {
		return nil, err
	}
	return &pb.ListChartsResponse{Charts: items, Page: &pb.PageResponse{NextPageToken: next, TotalSize: int32(len(match))}}, nil
}

func (f *discoveryFakeRegistry) GetArtifact(ctx context.Context, in *pb.GetArtifactRequest) (*pb.GetArtifactResponse, error) {
	if err := f.record(ctx, "GetArtifact"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.Artifacts[in.GetArtifactId()]; ok {
		return &pb.GetArtifactResponse{Artifact: a}, nil
	}
	return nil, status.Errorf(codes.NotFound, "artifact %q not found", in.GetArtifactId())
}

// ListFirmwareArtifacts returns builds above after_build_number in
// ascending build order, as the registry does.
func (f *discoveryFakeRegistry) ListFirmwareArtifacts(ctx context.Context, in *pb.ListFirmwareArtifactsRequest) (*pb.ListFirmwareArtifactsResponse, error) {
	if err := f.record(ctx, "ListFirmwareArtifacts"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	builds, ok := f.Firmware[in.GetOwner()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "firmware app %q not found", in.GetOwner())
	}
	var match []*pb.FirmwareArtifact
	for _, b := range builds {
		if b.GetBuildNumber() > in.GetAfterBuildNumber() {
			match = append(match, b)
		}
	}
	sort.SliceStable(match, func(i, j int) bool { return match[i].GetBuildNumber() < match[j].GetBuildNumber() })
	items, next, err := discoveryFakePage(f, match, in.GetPageToken(), in.GetPageSize())
	if err != nil {
		return nil, err
	}
	return &pb.ListFirmwareArtifactsResponse{Firmware: items, NextPageToken: next}, nil
}

func (f *discoveryFakeRegistry) GetEnvironmentState(ctx context.Context, in *pb.GetEnvironmentStateRequest) (*pb.GetEnvironmentStateResponse, error) {
	if err := f.record(ctx, "GetEnvironmentState"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var env *pb.Environment
	for _, e := range f.Environments {
		if e.GetKey() == in.GetEnvironmentKey() {
			env = e
		}
	}
	if env == nil {
		return nil, status.Errorf(codes.NotFound, "environment %q not found", in.GetEnvironmentKey())
	}
	var entries []*pb.EnvironmentStateEntry
	for _, e := range f.EnvState[env.GetKey()] {
		if in.GetDomain() == "" || f.domainOf(e.GetPromotion()) == in.GetDomain() {
			entries = append(entries, e)
		}
	}
	return &pb.GetEnvironmentStateResponse{Environment: env, Entries: entries, StateHash: "fake-" + env.GetKey()}, nil
}

// ListPromotions returns promotions newest first (valid_from desc).
func (f *discoveryFakeRegistry) ListPromotions(ctx context.Context, in *pb.ListPromotionsRequest) (*pb.ListPromotionsResponse, error) {
	if err := f.record(ctx, "ListPromotions"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var match []*pb.Promotion
	for _, p := range f.Promotions {
		if in.GetEnvironmentKey() != "" && p.GetEnvironmentKey() != in.GetEnvironmentKey() {
			continue
		}
		if in.GetOwnerFullName() != "" && f.ownerOf(p) != in.GetOwnerFullName() {
			continue
		}
		if !in.GetIncludeHistory() && p.GetValidTo() != 0 {
			continue
		}
		match = append(match, p)
	}
	sort.SliceStable(match, func(i, j int) bool { return match[i].GetValidFrom() > match[j].GetValidFrom() })
	items, next, err := discoveryFakePage(f, match, in.GetPage().GetPageToken(), in.GetPage().GetPageSize())
	if err != nil {
		return nil, err
	}
	return &pb.ListPromotionsResponse{Promotions: items, Page: &pb.PageResponse{NextPageToken: next, TotalSize: int32(len(match))}}, nil
}

// ListPromotionEvents returns events newest first (occurred_at desc).
func (f *discoveryFakeRegistry) ListPromotionEvents(ctx context.Context, in *pb.ListPromotionEventsRequest) (*pb.ListPromotionEventsResponse, error) {
	if err := f.record(ctx, "ListPromotionEvents"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	byID := map[string]*pb.Promotion{}
	for _, p := range f.Promotions {
		byID[p.GetPromotionId()] = p
	}
	var match []*pb.PromotionEvent
	for _, e := range f.PromotionEvents {
		p := byID[e.GetPromotionId()]
		switch {
		case in.GetPromotionId() != "" && e.GetPromotionId() != in.GetPromotionId():
		case in.GetEnvironmentKey() != "" && p.GetEnvironmentKey() != in.GetEnvironmentKey():
		case in.GetOwnerFullName() != "" && (p == nil || f.ownerOf(p) != in.GetOwnerFullName()):
		case in.GetActor() != "" && e.GetActor() != in.GetActor():
		case in.GetSince() != 0 && e.GetOccurredAt() < in.GetSince():
		default:
			match = append(match, e)
		}
	}
	sort.SliceStable(match, func(i, j int) bool { return match[i].GetOccurredAt() > match[j].GetOccurredAt() })
	items, next, err := discoveryFakePage(f, match, in.GetPage().GetPageToken(), in.GetPage().GetPageSize())
	if err != nil {
		return nil, err
	}
	return &pb.ListPromotionEventsResponse{Events: items, Page: &pb.PageResponse{NextPageToken: next, TotalSize: int32(len(match))}}, nil
}

func (f *discoveryFakeRegistry) GetPromotionDetails(ctx context.Context, in *pb.GetPromotionDetailsRequest) (*pb.GetPromotionDetailsResponse, error) {
	if err := f.record(ctx, "GetPromotionDetails"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if d, ok := f.PromotionDetails[in.GetPromotionId()]; ok {
		return &pb.GetPromotionDetailsResponse{Details: d}, nil
	}
	return nil, status.Errorf(codes.NotFound, "promotion %q not found", in.GetPromotionId())
}

// Promote serves dry runs only: it accepts a non-archived environment key
// and a known artifact, and refuses any real write.
func (f *discoveryFakeRegistry) Promote(ctx context.Context, in *pb.PromoteRequest) (*pb.PromoteResponse, error) {
	if err := f.record(ctx, "Promote"); err != nil {
		return nil, err
	}
	if !in.GetDryRun() {
		return nil, status.Error(codes.FailedPrecondition, "discovery fake serves dry-run promotes only")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var env *pb.Environment
	for _, e := range f.Environments {
		if e.GetKey() == in.GetEnvironmentKey() && !e.GetArchived() {
			env = e
		}
	}
	if env == nil {
		return nil, status.Errorf(codes.NotFound, "environment %q not found", in.GetEnvironmentKey())
	}
	a, ok := f.Artifacts[in.GetArtifactId()]
	if !ok {
		return nil, status.Errorf(codes.NotFound, "artifact %q not found", in.GetArtifactId())
	}
	return &pb.PromoteResponse{Promotion: &pb.Promotion{
		EnvironmentId: env.GetEnvironmentId(), EnvironmentKey: env.GetKey(), AppId: a.GetAppId(), ChartId: a.GetChartId(),
		ArtifactId: a.GetArtifactId(), Repository: a.GetRepository(), Version: a.GetVersion(), Digest: a.GetDigest(),
	}}, nil
}
