package server

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

const promoHistTok = "tok-promohist"

// promoHistFixture seeds two environments, an image app and a chart that
// share the full name "phdemo-api", and a firmware app.
func promoHistFixture(t *testing.T) (*discoveryFakeRegistry, *RegistryClient) {
	t.Helper()
	f, reg := newDiscoveryFakeRegistry(t)
	f.Environments = []*pb.Environment{
		{EnvironmentId: "env-ph-dev", Key: "dev", Rank: 10},
		{EnvironmentId: "env-ph-prod", Key: "prod", Rank: 20},
	}
	f.Apps = []*pb.App{
		{AppId: "app-ph-api", Domain: "phdemo", Name: "api", FullName: "phdemo-api", Status: pb.AppStatus_APP_STATUS_ACTIVE},
		{AppId: "app-ph-fw", Domain: "phdemo", Name: "fw", FullName: "phdemo-fw", AppType: "firmware", Status: pb.AppStatus_APP_STATUS_ACTIVE},
	}
	f.Charts = []*pb.Chart{
		{ChartId: "chart-ph-api", Domain: "phdemo", Name: "api", FullName: "phdemo-api", Status: pb.AppStatus_APP_STATUS_ACTIVE},
	}
	return f, reg
}

// promoHistAdd records one promotion and its originating event.
func promoHistAdd(f *discoveryFakeRegistry, p *pb.Promotion, ev *pb.PromotionEvent) {
	f.Promotions = append(f.Promotions, p)
	if ev != nil {
		ev.PromotionId = p.GetPromotionId()
		if ev.EventId == "" {
			ev.EventId = "ev-" + p.GetPromotionId()
		}
		f.PromotionEvents = append(f.PromotionEvents, ev)
	}
}

func promoHistRead(t *testing.T, reg *RegistryClient, in getPromotionHistoryIn) getPromotionHistoryOut {
	t.Helper()
	out, err := readPromotionHistory(discoveryCallerCtx(promoHistTok), reg, in)
	if err != nil {
		t.Fatalf("get_promotion_history(%+v): %v", in, err)
	}
	return out
}

func TestPromotionHistoryNewestFirstWithActionsAndOutcome(t *testing.T) {
	f, reg := promoHistFixture(t)
	promoHistAdd(f, &pb.Promotion{PromotionId: "ph-1", EnvironmentKey: "dev", AppId: "app-ph-api", ArtifactId: "art-ph-1",
		Version: "v1.0.0", State: pb.PromotionState_PROMOTION_STATE_SUPERSEDED, ValidFrom: 1000, ValidTo: 2000},
		&pb.PromotionEvent{Action: pb.PromotionAction_PROMOTION_ACTION_PROMOTE, Actor: "alice", OccurredAt: 1000})
	promoHistAdd(f, &pb.Promotion{PromotionId: "ph-2", EnvironmentKey: "dev", AppId: "app-ph-api", ArtifactId: "art-ph-2",
		Version: "v1.1.0", State: pb.PromotionState_PROMOTION_STATE_SUPERSEDED, IsOverride: true, ValidFrom: 2000, ValidTo: 3000},
		&pb.PromotionEvent{Action: pb.PromotionAction_PROMOTION_ACTION_OVERRIDE, Actor: "bob", OccurredAt: 2000})
	promoHistAdd(f, &pb.Promotion{PromotionId: "ph-3", EnvironmentKey: "dev", AppId: "app-ph-api", ArtifactId: "art-ph-1",
		Version: "v1.0.0", State: pb.PromotionState_PROMOTION_STATE_ACTIVE, ValidFrom: 3000},
		&pb.PromotionEvent{Action: pb.PromotionAction_PROMOTION_ACTION_ROLLBACK, Actor: "carol", OccurredAt: 3000})
	// A later approval on ph-3 must not replace its originating actor.
	f.PromotionEvents = append(f.PromotionEvents, &pb.PromotionEvent{EventId: "ev-ph-3-approve", PromotionId: "ph-3",
		Action: pb.PromotionAction_PROMOTION_ACTION_APPROVE, Actor: "approver", OccurredAt: 3100})
	// Other environment and the same-named chart are excluded.
	promoHistAdd(f, &pb.Promotion{PromotionId: "ph-prod", EnvironmentKey: "prod", AppId: "app-ph-api", ArtifactId: "art-ph-1",
		Version: "v1.0.0", State: pb.PromotionState_PROMOTION_STATE_ACTIVE, ValidFrom: 2500},
		&pb.PromotionEvent{Action: pb.PromotionAction_PROMOTION_ACTION_PROMOTE, Actor: "alice", OccurredAt: 2500})
	promoHistAdd(f, &pb.Promotion{PromotionId: "ph-chart", EnvironmentKey: "dev", ChartId: "chart-ph-api", ArtifactId: "art-ph-chart",
		Version: "0.3.0", State: pb.PromotionState_PROMOTION_STATE_ACTIVE, ValidFrom: 2600},
		&pb.PromotionEvent{Action: pb.PromotionAction_PROMOTION_ACTION_PROMOTE, Actor: "dave", OccurredAt: 2600})
	// The registry's sync result says failed; outcome must stay the promotion state.
	f.PromotionDetails["ph-3"] = &pb.PromotionDetails{
		Promotion: &pb.Promotion{PromotionId: "ph-3", EnvironmentKey: "dev", AppId: "app-ph-api", ArtifactId: "art-ph-1",
			State: pb.PromotionState_PROMOTION_STATE_ACTIVE},
		Outcome: pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNC_FAILED,
	}

	out := promoHistRead(t, reg, getPromotionHistoryIn{Name: "phdemo-api", Kind: "image", Environment: "dev"})
	if out.Target.Kind != "image" || out.Environment != "dev" || out.More || out.NextCursor != "" {
		t.Fatalf("out header = target %+v env %q more %v cursor %q", out.Target, out.Environment, out.More, out.NextCursor)
	}
	var got []string
	for _, e := range out.Entries {
		got = append(got, fmt.Sprintf("%s:%s:%s:%s:%s:%v:%s", e.PromotionID, e.Version, e.Action, e.Actor, e.Outcome, e.IsOverride, e.ArtifactID))
	}
	want := []string{
		"ph-3:v1.0.0:rollback:carol:active:false:art-ph-1",
		"ph-2:v1.1.0:promote:bob:superseded:true:art-ph-2",
		"ph-1:v1.0.0:promote:alice:superseded:false:art-ph-1",
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("entries =\n%v\nwant\n%v", got, want)
	}
	if out.Entries[0].Time != "1970-01-01T00:50:00Z" {
		t.Errorf("time = %q", out.Entries[0].Time)
	}
	for _, c := range f.Calls() {
		if c.Auth != "Bearer "+promoHistTok {
			t.Errorf("%s carried %q, want the caller's token", c.Method, c.Auth)
		}
		if c.Method == "Promote" || c.Method == "Rollback" {
			t.Errorf("history made a write call %s", c.Method)
		}
	}

	chart := promoHistRead(t, reg, getPromotionHistoryIn{Name: "phdemo-api", Kind: "chart", Environment: "dev"})
	if len(chart.Entries) != 1 || chart.Entries[0].PromotionID != "ph-chart" || chart.Entries[0].Actor != "dave" {
		t.Errorf("chart history = %+v", chart.Entries)
	}
}

func TestPromotionHistoryFirmwareRollbackShowsAcknowledger(t *testing.T) {
	f, reg := promoHistFixture(t)
	promoHistAdd(f, &pb.Promotion{PromotionId: "ph-fw-1", EnvironmentKey: "prod", AppId: "app-ph-fw", ArtifactId: "art-ph-fw-9",
		Version: "9", State: pb.PromotionState_PROMOTION_STATE_SUPERSEDED, ValidFrom: 100, ValidTo: 200},
		&pb.PromotionEvent{Action: pb.PromotionAction_PROMOTION_ACTION_PROMOTE, Actor: "ci", OccurredAt: 100})
	promoHistAdd(f, &pb.Promotion{PromotionId: "ph-fw-2", EnvironmentKey: "prod", AppId: "app-ph-fw", ArtifactId: "art-ph-fw-7",
		Version: "7", State: pb.PromotionState_PROMOTION_STATE_ACTIVE, ValidFrom: 200},
		&pb.PromotionEvent{Action: pb.PromotionAction_PROMOTION_ACTION_ROLLBACK, Actor: "erin", OccurredAt: 200,
			AntiRollbackAcknowledged: true, AntiRollbackAcknowledgedBy: "erin"})

	out := promoHistRead(t, reg, getPromotionHistoryIn{Name: "phdemo-fw", Environment: "prod"})
	if out.Target.Kind != "firmware" || len(out.Entries) != 2 {
		t.Fatalf("firmware history = %+v", out)
	}
	if e := out.Entries[0]; e.Action != "rollback" || e.AntiRollbackAcknowledgedBy != "erin" {
		t.Errorf("below-ratchet rollback = %+v, want acknowledged by erin", e)
	}
	if e := out.Entries[1]; e.AntiRollbackAcknowledgedBy != "" {
		t.Errorf("plain promote carries acknowledger %q", e.AntiRollbackAcknowledgedBy)
	}
}

// A promotion with a retire event is labelled retire with that event's actor
// and time; every promotion keeps exactly one entry in order.
func TestPromotionHistoryRetireReportsRetireEvent(t *testing.T) {
	f, reg := promoHistFixture(t)
	promoHistAdd(f, &pb.Promotion{PromotionId: "ph-ret-1", EnvironmentKey: "dev", AppId: "app-ph-api", ArtifactId: "art-ph-ret-1",
		Version: "v3.0.0", State: pb.PromotionState_PROMOTION_STATE_SUPERSEDED, ValidFrom: 1000, ValidTo: 2000},
		&pb.PromotionEvent{Action: pb.PromotionAction_PROMOTION_ACTION_PROMOTE, Actor: "alice", OccurredAt: 1000})
	f.PromotionEvents = append(f.PromotionEvents, &pb.PromotionEvent{EventId: "ev-ph-ret-1-retire", PromotionId: "ph-ret-1",
		Action: pb.PromotionAction_PROMOTION_ACTION_RETIRE, Actor: "frank", OccurredAt: 1500})
	promoHistAdd(f, &pb.Promotion{PromotionId: "ph-ret-2", EnvironmentKey: "dev", AppId: "app-ph-api", ArtifactId: "art-ph-ret-2",
		Version: "v3.1.0", State: pb.PromotionState_PROMOTION_STATE_ACTIVE, ValidFrom: 2000},
		&pb.PromotionEvent{Action: pb.PromotionAction_PROMOTION_ACTION_PROMOTE, Actor: "bob", OccurredAt: 2000})

	out := promoHistRead(t, reg, getPromotionHistoryIn{Name: "phdemo-api", Kind: "image", Environment: "dev"})
	if len(out.Entries) != 2 {
		t.Fatalf("entries = %+v, want one per promotion", out.Entries)
	}
	if e := out.Entries[0]; e.PromotionID != "ph-ret-2" || e.Action != "promote" || e.Actor != "bob" {
		t.Errorf("newest = %+v", e)
	}
	if e := out.Entries[1]; e.PromotionID != "ph-ret-1" || e.Action != "retire" || e.Actor != "frank" || e.Time != "1970-01-01T00:25:00Z" {
		t.Errorf("retired = %+v, want retire by frank at 00:25:00Z", e)
	}
}

func TestPromotionHistoryRejectsUnknownAndAmbiguousNames(t *testing.T) {
	_, reg := promoHistFixture(t)
	ctx := discoveryCallerCtx(promoHistTok)

	_, err := readPromotionHistory(ctx, reg, getPromotionHistoryIn{Name: "phdemo-api", Kind: "image", Environment: "qa"})
	var unknown *UnknownValueError
	if !errors.As(err, &unknown) || unknown.Kind != "environment" || fmt.Sprint(unknown.Valid) != "[dev prod]" {
		t.Errorf("unknown env err = %v", err)
	}

	_, err = readPromotionHistory(ctx, reg, getPromotionHistoryIn{Name: "phdemo-nope", Environment: "dev"})
	if !errors.As(err, &unknown) || !strings.Contains(err.Error(), "phdemo-fw") || !strings.Contains(err.Error(), "phdemo-api") {
		t.Errorf("unknown name err = %v, want valid names listed", err)
	}

	_, err = readPromotionHistory(ctx, reg, getPromotionHistoryIn{Name: "phdemo-api", Environment: "dev"})
	var amb *AmbiguousKindError
	if !errors.As(err, &amb) || fmt.Sprint(amb.Kinds) != "[chart image]" {
		t.Errorf("ambiguous err = %v, want kinds [chart image]", err)
	}
}

func TestPromotionHistoryPagesEachEntryExactlyOnce(t *testing.T) {
	f, reg := promoHistFixture(t)
	f.PageCap = 17
	n := MCPPageSize*2 + 9
	var want []string
	for i := range n {
		id := fmt.Sprintf("ph-page-%03d", i)
		promoHistAdd(f, &pb.Promotion{PromotionId: id, EnvironmentKey: "dev", AppId: "app-ph-api", ArtifactId: "art-" + id,
			Version: fmt.Sprintf("v0.0.%d", i), State: pb.PromotionState_PROMOTION_STATE_SUPERSEDED, ValidFrom: int64(10000 + i*10)},
			&pb.PromotionEvent{Action: pb.PromotionAction_PROMOTION_ACTION_PROMOTE, Actor: "actor-" + id, OccurredAt: int64(10000 + i*10)})
		// Interleaved chart promotions are filtered out without skipping app ones.
		if i%5 == 0 {
			promoHistAdd(f, &pb.Promotion{PromotionId: id + "-chart", EnvironmentKey: "dev", ChartId: "chart-ph-api",
				ValidFrom: int64(10000 + i*10 + 5)}, nil)
		}
	}
	for i := n - 1; i >= 0; i-- {
		want = append(want, fmt.Sprintf("ph-page-%03d", i))
	}

	var got []string
	in := getPromotionHistoryIn{Name: "phdemo-api", Kind: "image", Environment: "dev"}
	for page := 0; ; page++ {
		if page > 20 {
			t.Fatal("cursor never ended")
		}
		out := promoHistRead(t, reg, in)
		if out.More != (out.NextCursor != "") {
			t.Fatalf("page %d: more=%v cursor=%q", page, out.More, out.NextCursor)
		}
		for _, e := range out.Entries {
			if e.Actor != "actor-"+e.PromotionID {
				t.Errorf("%s actor = %q", e.PromotionID, e.Actor)
			}
			got = append(got, e.PromotionID)
		}
		if !out.More {
			break
		}
		in.Cursor = out.NextCursor
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("drained %d entries, want %d newest first exactly once", len(got), len(want))
	}
}

func TestPromotionHistoryRejectsForeignCursor(t *testing.T) {
	f, reg := promoHistFixture(t)
	for i := range MCPPageSize + 3 {
		promoHistAdd(f, &pb.Promotion{PromotionId: fmt.Sprintf("ph-cur-%d", i), EnvironmentKey: "dev", AppId: "app-ph-api",
			ValidFrom: int64(100 + i)}, nil)
	}
	ctx := discoveryCallerCtx(promoHistTok)
	first, err := readPromotionHistory(ctx, reg, getPromotionHistoryIn{Name: "phdemo-api", Kind: "image", Environment: "dev"})
	if err != nil || !first.More {
		t.Fatalf("first page: more=%v err=%v", first.More, err)
	}
	// Same cursor, other environment.
	_, err = readPromotionHistory(ctx, reg, getPromotionHistoryIn{Name: "phdemo-api", Kind: "image", Environment: "prod", Cursor: first.NextCursor})
	if !errors.Is(err, ErrInvalidCursor) {
		t.Errorf("changed-environment cursor err = %v, want ErrInvalidCursor", err)
	}
	// A cursor minted by another tool.
	foreign := EncodeCursor(GetPromotionToolName, promotionHistoryFilters{Name: "phdemo-api", Kind: "image", Environment: "dev"}, CursorState{Offset: 1})
	_, err = readPromotionHistory(ctx, reg, getPromotionHistoryIn{Name: "phdemo-api", Kind: "image", Environment: "dev", Cursor: foreign})
	if !errors.Is(err, ErrInvalidCursor) {
		t.Errorf("foreign cursor err = %v, want ErrInvalidCursor", err)
	}
}

func TestPromotionHistoryPropagatesRegistryDenial(t *testing.T) {
	f, reg := promoHistFixture(t)
	f.Denied["tok-promohist-denied"] = true
	_, err := readPromotionHistory(discoveryCallerCtx("tok-promohist-denied"), reg,
		getPromotionHistoryIn{Name: "phdemo-api", Kind: "image", Environment: "dev"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("denied err = %v, want PermissionDenied", err)
	}
}

// An entry's artifact_id feeds promote and its promotion_id feeds get_promotion.
func TestPromotionHistoryIdentifiersRoundTrip(t *testing.T) {
	f, reg := promoHistFixture(t)
	promoHistAdd(f, &pb.Promotion{PromotionId: "ph-rt", EnvironmentKey: "dev", AppId: "app-ph-api", ArtifactId: "art-ph-rt",
		Version: "v2.0.0", State: pb.PromotionState_PROMOTION_STATE_ACTIVE, ValidFrom: 500},
		&pb.PromotionEvent{Action: pb.PromotionAction_PROMOTION_ACTION_PROMOTE, Actor: "alice", OccurredAt: 500})
	f.Artifacts["art-ph-rt"] = &pb.Artifact{ArtifactId: "art-ph-rt", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		AppId: "app-ph-api", Repository: "ghcr.io/whale-net/phdemo-api", Version: "v2.0.0", Digest: "sha256:phrt"}
	f.PromotionDetails["ph-rt"] = &pb.PromotionDetails{
		Promotion: &pb.Promotion{PromotionId: "ph-rt", EnvironmentKey: "dev", AppId: "app-ph-api", ArtifactId: "art-ph-rt",
			State: pb.PromotionState_PROMOTION_STATE_ACTIVE},
		ToVersion: "v2.0.0",
		Outcome:   pb.PromotionSyncOutcome_PROMOTION_SYNC_OUTCOME_SYNC_FAILED,
	}
	out := promoHistRead(t, reg, getPromotionHistoryIn{Name: "phdemo-api", Kind: "image", Environment: "dev"})
	if len(out.Entries) != 1 {
		t.Fatalf("entries = %+v", out.Entries)
	}
	e := out.Entries[0]
	ctx := discoveryCallerCtx(promoHistTok)

	p, err := previewPromote(ctx, reg, promoteIn{ArtifactID: e.ArtifactID, Environment: "prod", IdempotencyKey: "promohist-rt"})
	if err != nil {
		t.Fatalf("promote preview of %q: %v", e.ArtifactID, err)
	}
	if p.To.ArtifactID != "art-ph-rt" || p.To.Version != "v2.0.0" {
		t.Errorf("preview = %+v", p)
	}

	rep, err := ReadPromotion(ctx, reg, "", e.PromotionID)
	if err != nil {
		t.Fatalf("get_promotion(%q): %v", e.PromotionID, err)
	}
	if rep.PromotionID != "ph-rt" || rep.ArtifactID != e.ArtifactID {
		t.Errorf("get_promotion = %+v", rep)
	}
	// Sync failed on the promotion detail, yet history's outcome is the state.
	if rep.SyncOutcome != "sync_failed" || e.Outcome != "active" {
		t.Errorf("sync_outcome %q / history outcome %q, want sync_failed / active", rep.SyncOutcome, e.Outcome)
	}
}
