package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

// GetPromotionHistoryToolName lists one target's promotions in one
// environment, newest first.
const GetPromotionHistoryToolName = "get_promotion_history"

// promotionHistoryEventSlack widens the events read below the page's oldest
// promotion, covering clock skew between the API host and the database.
const promotionHistoryEventSlack = int64(5 * 60)

type getPromotionHistoryIn struct {
	Name        string `json:"name" jsonschema:"app, chart or firmware full name as list_apps or list_charts returns it"`
	Kind        string `json:"kind,omitempty" jsonschema:"artifact kind when name is shared: image, chart, binary or firmware"`
	Environment string `json:"environment" jsonschema:"environment key as list_environments returns it"`
	Cursor      string `json:"cursor,omitempty" jsonschema:"next_cursor from a previous call with the same name, kind and environment"`
}

// PromotionHistoryEntry is one promotion of the target in the environment.
type PromotionHistoryEntry struct {
	Version string `json:"version"`
	// Action is "promote", "rollback" or "retire"; "unknown" when no audit event exists.
	Action string `json:"action"`
	Actor  string `json:"actor"`
	// Time is when the promotion became current, or for "retire" when it was
	// retired, RFC 3339 UTC.
	Time string `json:"time"`
	// Outcome is the recorded promotion state, never its sync result.
	Outcome     string `json:"outcome"`
	IsOverride  bool   `json:"is_override"`
	PromotionID string `json:"promotion_id"`
	ArtifactID  string `json:"artifact_id"`
	// AntiRollbackAcknowledgedBy is set on a rollback below the firmware
	// anti-rollback ratchet.
	AntiRollbackAcknowledgedBy string `json:"anti_rollback_acknowledged_by,omitempty"`
}

type getPromotionHistoryOut struct {
	Target      ResolvedTarget          `json:"target"`
	Environment string                  `json:"environment"`
	Entries     []PromotionHistoryEntry `json:"entries"`
	PageInfo
}

// promotionHistoryFilters binds a cursor to one target and environment.
type promotionHistoryFilters struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Environment string `json:"environment"`
}

func registerGetPromotionHistory(srv *mcp.Server, reg *RegistryClient) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        GetPromotionHistoryToolName,
		Annotations: ReadOnlyAnnotations(),
		Description: "List an app, chart or firmware's promotions in one environment, newest first: version, action (promote, rollback or retire), actor, time, outcome (recorded promotion state, not sync result), override flag, and who acknowledged a below-ratchet firmware rollback. " +
			"An entry's artifact_id feeds promote's artifact_id (re-promote an older build); its promotion_id feeds get_promotion and get_consequence_report. " +
			"name and kind come from list_apps/list_charts, environment from list_environments. Paged: pass next_cursor back as cursor while more is true (read-only).",
	}, func(ctx context.Context, req *mcp.CallToolRequest, in getPromotionHistoryIn) (*mcp.CallToolResult, getPromotionHistoryOut, error) {
		callCtx, err := CallerContext(ctx, req)
		if err != nil {
			return nil, getPromotionHistoryOut{}, err
		}
		out, err := readPromotionHistory(callCtx, reg, in)
		if err != nil {
			return nil, getPromotionHistoryOut{}, err
		}
		return nil, out, nil
	})
}

// readPromotionHistory pages ListPromotions for the target in the
// environment; the cursor follows that read alone, and each page's action
// and actor come from the matching audit events.
func readPromotionHistory(ctx context.Context, reg *RegistryClient, in getPromotionHistoryIn) (getPromotionHistoryOut, error) {
	if in.Name == "" {
		return getPromotionHistoryOut{}, errors.New("name is required")
	}
	if in.Environment == "" {
		return getPromotionHistoryOut{}, errors.New("environment is required")
	}
	target, err := ResolveTarget(ctx, reg, in.Name, in.Kind)
	if err != nil {
		return getPromotionHistoryOut{}, err
	}
	env, err := ResolveEnvironment(ctx, reg, in.Environment)
	if err != nil {
		return getPromotionHistoryOut{}, err
	}
	filters := promotionHistoryFilters{Name: target.OwnerFullName, Kind: target.Kind, Environment: env.GetKey()}
	page, err := PaginateRegistry(ctx, GetPromotionHistoryToolName, filters, in.Cursor,
		func(ctx context.Context, token string, size int32) ([]*pb.Promotion, string, error) {
			resp, err := reg.Promotion.ListPromotions(ctx, &pb.ListPromotionsRequest{
				EnvironmentKey: env.GetKey(),
				OwnerFullName:  target.OwnerFullName,
				IncludeHistory: true,
				Page:           &pb.PageRequest{PageSize: size, PageToken: token},
			})
			if err != nil {
				return nil, "", fmt.Errorf("app-registry-api ListPromotions: %w", err)
			}
			var mine []*pb.Promotion
			for _, p := range resp.GetPromotions() {
				if promotionHistoryBelongsTo(p, target) {
					mine = append(mine, p)
				}
			}
			return mine, resp.GetPage().GetNextPageToken(), nil
		})
	if err != nil {
		return getPromotionHistoryOut{}, err
	}
	events, err := promotionHistoryEvents(ctx, reg, env.GetKey(), target.OwnerFullName, page.Items)
	if err != nil {
		return getPromotionHistoryOut{}, err
	}
	out := getPromotionHistoryOut{
		Target:      target,
		Environment: env.GetKey(),
		Entries:     make([]PromotionHistoryEntry, 0, len(page.Items)),
		PageInfo:    page.PageInfo,
	}
	for _, p := range page.Items {
		out.Entries = append(out.Entries, promotionHistoryEntry(p, events[p.GetPromotionId()]))
	}
	return out, nil
}

// promotionHistoryBelongsTo drops promotions of another kind sharing the
// target's owner name (an app and a chart with one full name).
func promotionHistoryBelongsTo(p *pb.Promotion, t ResolvedTarget) bool {
	if t.ChartID != "" {
		return p.GetChartId() == t.ChartID
	}
	return p.GetChartId() == "" && p.GetAppId() == t.AppID
}

// promotionHistoryEvent is the audit events one promotion is labelled by.
type promotionHistoryEvent struct {
	// origin created the promotion (promote, override or rollback).
	origin *pb.PromotionEvent
	// retire is the promotion's retire event, when it was retired.
	retire *pb.PromotionEvent
}

// promotionHistoryEvents maps each promotion id to its audit events, reading
// only events at or after the page's oldest promotion.
func promotionHistoryEvents(ctx context.Context, reg *RegistryClient, envKey, owner string, proms []*pb.Promotion) (map[string]promotionHistoryEvent, error) {
	events := map[string]promotionHistoryEvent{}
	if len(proms) == 0 {
		return events, nil
	}
	want := map[string]bool{}
	since := proms[0].GetValidFrom()
	for _, p := range proms {
		want[p.GetPromotionId()] = true
		since = min(since, p.GetValidFrom())
	}
	since = max(since-promotionHistoryEventSlack, 1)
	token := ""
	for {
		resp, err := reg.Promotion.ListPromotionEvents(ctx, &pb.ListPromotionEventsRequest{
			EnvironmentKey: envKey,
			OwnerFullName:  owner,
			Since:          since,
			Page:           &pb.PageRequest{PageSize: MCPPageSize, PageToken: token},
		})
		if err != nil {
			return nil, fmt.Errorf("app-registry-api ListPromotionEvents: %w", err)
		}
		for _, e := range resp.GetEvents() {
			if !want[e.GetPromotionId()] {
				continue
			}
			ev := events[e.GetPromotionId()]
			switch {
			case e.GetAction() == pb.PromotionAction_PROMOTION_ACTION_RETIRE:
				// Events arrive newest first; keep the latest retire.
				if ev.retire == nil {
					ev.retire = e
				}
			case promotionHistoryIsOrigin(e.GetAction()):
				// Events arrive newest first; keep the oldest originating one.
				ev.origin = e
			default:
				continue
			}
			events[e.GetPromotionId()] = ev
		}
		next := resp.GetPage().GetNextPageToken()
		if next == "" {
			return events, nil
		}
		if next == token {
			return nil, fmt.Errorf("registry returned the same page token %q twice", next)
		}
		token = next
	}
}

func promotionHistoryIsOrigin(a pb.PromotionAction) bool {
	switch a {
	case pb.PromotionAction_PROMOTION_ACTION_PROMOTE, pb.PromotionAction_PROMOTION_ACTION_OVERRIDE,
		pb.PromotionAction_PROMOTION_ACTION_ROLLBACK:
		return true
	}
	return false
}

func promotionHistoryEntry(p *pb.Promotion, ev promotionHistoryEvent) PromotionHistoryEntry {
	e := PromotionHistoryEntry{
		Version:     p.GetVersion(),
		Action:      "unknown",
		Time:        time.Unix(p.GetValidFrom(), 0).UTC().Format(time.RFC3339),
		Outcome:     promotionStateName(p.GetState()),
		IsOverride:  p.GetIsOverride(),
		PromotionID: p.GetPromotionId(),
		ArtifactID:  p.GetArtifactId(),
	}
	if p.GetAntiRollbackAcknowledged() {
		e.AntiRollbackAcknowledgedBy = p.GetAntiRollbackAcknowledgedBy()
	}
	if origin := ev.origin; origin != nil {
		e.Actor = origin.GetActor()
		e.Action = "promote"
		if origin.GetAction() == pb.PromotionAction_PROMOTION_ACTION_ROLLBACK {
			e.Action = "rollback"
		}
		if origin.GetAntiRollbackAcknowledged() {
			e.AntiRollbackAcknowledgedBy = origin.GetAntiRollbackAcknowledgedBy()
		}
	}
	if retire := ev.retire; retire != nil {
		e.Action = "retire"
		e.Actor = retire.GetActor()
		e.Time = time.Unix(retire.GetOccurredAt(), 0).UTC().Format(time.RFC3339)
	}
	return e
}
