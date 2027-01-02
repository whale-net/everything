package main

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"google.golang.org/protobuf/types/known/timestamppb"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	// DefaultSeriesMaxPoints is applied when reading_series omits max_points.
	DefaultSeriesMaxPoints uint32 = 200
	// MaxSeriesMaxPoints is the hard upper bound enforced by reading_series.
	MaxSeriesMaxPoints uint32 = 1000
)

// sharedLeftOutNotice says shared content exists but was not included.
const sharedLeftOutNotice = "Shared content was left out; set include_shared to true to include boards, sensors, locations and readings shared with you."

// sharedAvailableNotice tells a user who owns nothing that shared content is available.
const sharedAvailableNotice = "You own nothing matching this request; shared content is available. Ask again with include_shared set to true."

// belongsToOwnerHint is appended to write tool help so agents tell the user
// whose item it is and ask before changing anything.
const belongsToOwnerHint = "Say whose item it is and ask the user before changing anything. An action that stays with the owner is refused with 'belongs to the owner'."

// OwnerItem names one owner whose content a result covers and the caller's access level.
type OwnerItem struct {
	OwnerDisplayName string `json:"owner_display_name"`
	AccessLevel      string `json:"access_level,omitempty" jsonschema:"change for your own content, view for shared content"`
}

func ownersFromRows(rows []OwnerItem) []OwnerItem {
	var out []OwnerItem
	seen := map[string]bool{}
	for _, row := range rows {
		if strings.TrimSpace(row.OwnerDisplayName) == "" {
			continue
		}
		key := row.OwnerDisplayName + "\x00" + row.AccessLevel
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, row)
	}
	return out
}

func ownersFromContentOwners(owners []*leaflabapipb.ContentOwner) []OwnerItem {
	rows := make([]OwnerItem, 0, len(owners))
	for _, o := range owners {
		if o == nil {
			continue
		}
		rows = append(rows, OwnerItem{OwnerDisplayName: o.GetOwnerDisplayName(), AccessLevel: o.GetAccessLevel()})
	}
	return ownersFromRows(rows)
}

func sharedNotices(sharedLeftOut, includedEmpty bool) []string {
	var notices []string
	if sharedLeftOut {
		if includedEmpty {
			notices = append(notices, sharedAvailableNotice)
		} else {
			notices = append(notices, sharedLeftOutNotice)
		}
	}
	return notices
}

// FindLocationsInput is the input schema for find_locations.
type FindLocationsInput struct {
	RootRegionID  int64  `json:"root_region_id,omitempty"`
	NameQuery     string `json:"name_query,omitempty"`
	IncludeShared bool   `json:"include_shared,omitempty" jsonschema:"also include locations shared with your household, their subtrees and the owner's sensors placed in them; default false covers your own only"`
}

// LocationItem is one location returned by find_locations. It carries only
// the owner's display name, never email or oidc_sub.
type LocationItem struct {
	ID                   int64  `json:"id"`
	Name                 string `json:"name"`
	FullPath             string `json:"full_path"`
	OwnerDisplayName     string `json:"owner_display_name"`
	SensorCount          int64  `json:"sensor_count"`
	InclusiveSensorCount int64  `json:"inclusive_sensor_count"`
	AccessLevel          string `json:"access_level,omitempty" jsonschema:"change for your own content, view for shared content"`
}

// FindLocationsOutput is the output schema for find_locations.
type FindLocationsOutput struct {
	Locations     []LocationItem `json:"locations"`
	SharedLeftOut bool           `json:"shared_left_out,omitempty"`
	Owners        []OwnerItem    `json:"owners,omitempty"`
	Notices       []string       `json:"notices,omitempty"`
}

// FindSensorsInput is the input schema for find_sensors.
type FindSensorsInput struct {
	RegionID      *int64  `json:"region_id,omitempty"`
	BoardID       *int64  `json:"board_id,omitempty"`
	SensorType    *string `json:"sensor_type,omitempty"`
	NameQuery     *string `json:"name_query,omitempty"`
	IncludeShared bool    `json:"include_shared,omitempty" jsonschema:"also include sensors on boards and in locations shared with you; default false covers your own only"`
}

// SensorItem is one sensor returned by find_sensors.
type SensorItem struct {
	SensorID            int64  `json:"sensor_id"`
	SensorName          string `json:"sensor_name"`
	BoardID             int64  `json:"board_id"`
	BoardName           string `json:"board_name"`
	SensorType          string `json:"sensor_type"`
	Unit                string `json:"unit"`
	CurrentLocationPath string `json:"current_location_path"`
	RegionID            *int64 `json:"region_id,omitempty"`
	State               string `json:"state" jsonschema:"active, inactive (not in the board's latest sensor report) or retired"`
	LastHeardAt         string `json:"last_heard_at,omitempty" jsonschema:"latest reading; absent if never read"`
	OwnerDisplayName    string `json:"owner_display_name,omitempty"`
	AccessLevel         string `json:"access_level,omitempty"`
}

// FindSensorsOutput is the output schema for find_sensors.
type FindSensorsOutput struct {
	Sensors       []SensorItem `json:"sensors"`
	SharedLeftOut bool         `json:"shared_left_out,omitempty"`
	Owners        []OwnerItem  `json:"owners,omitempty"`
	Notices       []string     `json:"notices,omitempty"`
}

// ReadingSummaryInput is the input schema for reading_summary.
type ReadingSummaryInput struct {
	SensorIDs     []int64  `json:"sensor_ids,omitempty"`
	RegionIDs     []int64  `json:"region_ids,omitempty"`
	BoardIDs      []int64  `json:"board_ids,omitempty"`
	SensorTypes   []string `json:"sensor_types,omitempty"`
	From          string   `json:"from,omitempty"`
	To            string   `json:"to,omitempty"`
	Period        string   `json:"period,omitempty"`
	TimeZone      string   `json:"time_zone,omitempty"`
	IncludeShared bool     `json:"include_shared,omitempty" jsonschema:"also cover sensors on boards and in locations shared with you; default false covers your own only"`
}

// Extremum describes a highest or lowest reading value with its time and sensor.
type Extremum struct {
	Value            float64 `json:"value"`
	Time             string  `json:"time,omitempty"`
	SensorID         int64   `json:"sensor_id,omitempty"`
	SensorLabel      string  `json:"sensor_label,omitempty"`
	OwnerDisplayName string  `json:"owner_display_name,omitempty"`
}

// SeriesSummary summarizes one series returned by reading_summary.
type SeriesSummary struct {
	Label                string    `json:"label"`
	SensorID             int64     `json:"sensor_id,omitempty"`
	SensorType           string    `json:"sensor_type"`
	Unit                 string    `json:"unit"`
	HasData              bool      `json:"has_data"`
	Count                uint32    `json:"count"`
	Average              *float64  `json:"average,omitempty"`
	Highest              *Extremum `json:"highest,omitempty"`
	Lowest               *Extremum `json:"lowest,omitempty"`
	ExcludedInvalidCount uint32    `json:"excluded_invalid_count"`
	LocationPaths        []string  `json:"location_paths,omitempty"`
	OwnerDisplayName     string    `json:"owner_display_name,omitempty"`
	AccessLevel          string    `json:"access_level,omitempty"`
}

// ReadingSummaryOutput is the output schema for reading_summary.
type ReadingSummaryOutput struct {
	From                 string          `json:"from"`
	To                   string          `json:"to"`
	TimeZone             string          `json:"time_zone"`
	ExcludedInvalidCount uint32          `json:"excluded_invalid_count"`
	PlacementInferred    bool            `json:"placement_inferred"`
	KeptApart            bool            `json:"kept_apart"`
	HasData              bool            `json:"has_data"`
	Statements           []string        `json:"statements,omitempty"`
	Series               []SeriesSummary `json:"series"`
	SharedLeftOut        bool            `json:"shared_left_out,omitempty"`
	Owners               []OwnerItem     `json:"owners,omitempty"`
	Notices              []string        `json:"notices,omitempty"`
}

// ReadingSeriesInput is the input schema for reading_series.
type ReadingSeriesInput struct {
	SensorIDs     []int64  `json:"sensor_ids,omitempty"`
	RegionIDs     []int64  `json:"region_ids,omitempty"`
	BoardIDs      []int64  `json:"board_ids,omitempty"`
	SensorTypes   []string `json:"sensor_types,omitempty"`
	From          string   `json:"from,omitempty"`
	To            string   `json:"to,omitempty"`
	Period        string   `json:"period,omitempty"`
	TimeZone      string   `json:"time_zone,omitempty"`
	MaxPoints     uint32   `json:"max_points,omitempty"`
	Grouping      string   `json:"grouping,omitempty"`
	IncludeShared bool     `json:"include_shared,omitempty" jsonschema:"also cover sensors on boards and in locations shared with you; default false covers your own only"`
}

// SeriesPointItem is one point in a reading_series response.
type SeriesPointItem struct {
	Time        string  `json:"time"`
	Average     float64 `json:"average"`
	Min         float64 `json:"min"`
	Max         float64 `json:"max"`
	Count       uint32  `json:"count"`
	GapBefore   bool    `json:"gap_before,omitempty"`
	SensorCount uint32  `json:"sensor_count,omitempty"`
}

// SeriesItem is one labelled series returned by reading_series.
type SeriesItem struct {
	Label                string            `json:"label"`
	SensorID             int64             `json:"sensor_id,omitempty"`
	BoardID              int64             `json:"board_id,omitempty"`
	SensorType           string            `json:"sensor_type"`
	Unit                 string            `json:"unit"`
	SensorName           string            `json:"sensor_name,omitempty"`
	BoardName            string            `json:"board_name,omitempty"`
	LocationPaths        []string          `json:"location_paths,omitempty"`
	ExcludedInvalidCount uint32            `json:"excluded_invalid_count"`
	Points               []SeriesPointItem `json:"points"`
	OwnerDisplayName     string            `json:"owner_display_name,omitempty"`
	AccessLevel          string            `json:"access_level,omitempty"`
}

// ReadingSeriesOutput is the output schema for reading_series.
type ReadingSeriesOutput struct {
	From                 string       `json:"from"`
	To                   string       `json:"to"`
	TimeZone             string       `json:"time_zone"`
	BucketWidth          string       `json:"bucket_width"`
	MaxPoints            uint32       `json:"max_points"`
	ExcludedInvalidCount uint32       `json:"excluded_invalid_count"`
	PlacementInferred    bool         `json:"placement_inferred"`
	KeptApart            bool         `json:"kept_apart"`
	HasData              bool         `json:"has_data"`
	Statements           []string     `json:"statements,omitempty"`
	Series               []SeriesItem `json:"series"`
	SharedLeftOut        bool         `json:"shared_left_out,omitempty"`
	Owners               []OwnerItem  `json:"owners,omitempty"`
	Notices              []string     `json:"notices,omitempty"`
}

// supportAccessScopeNote is appended to tool help so agents know support access
// is never available through leaflab-mcp.
const supportAccessScopeNote = "Support access is available in the web UI only: no agent tool offers, starts, ends or gains access through it, and agent, token, notebook and export credentials ignore it."

// ownershipScopeNote is appended to tool descriptions whose results are owned
// by default, so agents know shared content is opt-in and the history window applies.
const ownershipScopeNote = "Covers only what you currently own unless the request names a shared item or sets include_shared; history may start at the start of your ownership. Shared content names its owner and says whether you can view or change it, and a shared location shows only the owner's readings taken there. " + supportAccessScopeNote

// writeScopeNote is appended to write tool descriptions so agents know what a
// household member may help run and what stays with the owner.
const writeScopeNote = "Changes apply to what you own and to a board shared with your household that you help run; a shared item names its owner. Release, re-pair, firmware, sharing and the owner's locations stay with the owner: LeafLab refuses them with a message saying the action belongs to the owner. " + belongsToOwnerHint + " " + supportAccessScopeNote

// ownershipScopedToolNames are the tools whose descriptions must carry ownershipScopeNote.
var ownershipScopedToolNames = []string{
	"find_locations", "find_sensors", "reading_summary", "reading_series",
	"list_boards", "get_board", "list_sensor_changes", "get_sensor_change",
	"get_sensor_wiring_history", "get_enrolment_code_status",
	"diagnose_board",
	"plan_mux_wiring",
}

func registerTools(srv *mcp.Server, client LeafLabMCPClient) {
	readOnly := &mcp.ToolAnnotations{ReadOnlyHint: true}

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "find_locations",
		Description: "Find locations (regions) with their id, full_path, owner display name, and current sensor counts. Set include_shared to also cover locations shared with your household and the owner's sensors placed in them. " + ownershipScopeNote,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in FindLocationsInput) (*mcp.CallToolResult, FindLocationsOutput, error) {
		out, err := handleFindLocations(ctx, client, in)
		return nil, out, err
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "find_sensors",
		Description: "Find sensors by current location (including descendants), board, sensor type, or name query. Includes inactive and retired sensors; see state. " + ownershipScopeNote,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in FindSensorsInput) (*mcp.CallToolResult, FindSensorsOutput, error) {
		out, err := handleFindSensors(ctx, client, in)
		return nil, out, err
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "reading_summary",
		Description: "Summarize readings over a period or RFC3339 range with highest, lowest, average, unit, extremum timestamp/sensor, and coverage statements. " + ownershipScopeNote,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ReadingSummaryInput) (*mcp.CallToolResult, ReadingSummaryOutput, error) {
		out, err := handleReadingSummary(ctx, client, in)
		return nil, out, err
	})

	mcp.AddTool(srv, &mcp.Tool{
		Name:        "reading_series",
		Description: "Fetch a downsampled or raw reading series covering the full requested range (default max_points=200, max=1000). " + ownershipScopeNote,
		Annotations: readOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in ReadingSeriesInput) (*mcp.CallToolResult, ReadingSeriesOutput, error) {
		out, err := handleReadingSeries(ctx, client, in)
		return nil, out, err
	})
}

func handleFindLocations(ctx context.Context, client LeafLabMCPClient, in FindLocationsInput) (FindLocationsOutput, error) {
	resp, err := client.GetRegionTree(ctx, &leaflabapipb.GetRegionTreeRequest{
		RootRegionId:  in.RootRegionID,
		NameQuery:     strings.TrimSpace(in.NameQuery),
		IncludeShared: in.IncludeShared,
	})
	if err != nil {
		return FindLocationsOutput{}, apiError("find_locations", err)
	}
	items := make([]LocationItem, 0)
	flattenRegions(resp.GetRegions(), &items)
	ownerRows := make([]OwnerItem, 0, len(items))
	for _, it := range items {
		ownerRows = append(ownerRows, OwnerItem{OwnerDisplayName: it.OwnerDisplayName, AccessLevel: it.AccessLevel})
	}
	return FindLocationsOutput{
		Locations:     items,
		SharedLeftOut: resp.GetSharedLeftOut(),
		Owners:        ownersFromRows(ownerRows),
		Notices:       sharedNotices(resp.GetSharedLeftOut(), len(items) == 0),
	}, nil
}

func flattenRegions(nodes []*leaflabapipb.RegionTreeNode, out *[]LocationItem) {
	for _, n := range nodes {
		if n == nil {
			continue
		}
		*out = append(*out, LocationItem{
			ID:                   n.GetRegionId(),
			Name:                 n.GetName(),
			FullPath:             n.GetFullPath(),
			OwnerDisplayName:     n.GetOwnerDisplayName(),
			SensorCount:          n.GetSensorCount(),
			InclusiveSensorCount: n.GetInclusiveSensorCount(),
			AccessLevel:          n.GetAccessLevel(),
		})
		flattenRegions(n.GetChildren(), out)
	}
}

func handleFindSensors(ctx context.Context, client LeafLabMCPClient, in FindSensorsInput) (FindSensorsOutput, error) {
	resp, err := client.ListSensors(ctx, &leaflabapipb.ListSensorsRequest{
		RegionId:      in.RegionID,
		BoardId:       in.BoardID,
		SensorType:    in.SensorType,
		NameQuery:     in.NameQuery,
		IncludeShared: in.IncludeShared,
	})
	if err != nil {
		return FindSensorsOutput{}, apiError("find_sensors", err)
	}
	items := make([]SensorItem, 0, len(resp.GetSensors()))
	ownerRows := make([]OwnerItem, 0, len(resp.GetSensors()))
	for _, s := range resp.GetSensors() {
		if s == nil {
			continue
		}
		items = append(items, SensorItem{
			SensorID:            s.GetSensorId(),
			SensorName:          s.GetSensorName(),
			BoardID:             s.GetBoardId(),
			BoardName:           s.GetBoardName(),
			SensorType:          s.GetSensorType(),
			Unit:                s.GetUnit(),
			CurrentLocationPath: s.GetCurrentLocationPath(),
			RegionID:            s.RegionId,
			State:               sensorStateName(s.GetState()),
			LastHeardAt:         formatPBTime(s.GetLastHeard()),
			OwnerDisplayName:    s.GetOwnerDisplayName(),
			AccessLevel:         s.GetAccessLevel(),
		})
		ownerRows = append(ownerRows, OwnerItem{OwnerDisplayName: s.GetOwnerDisplayName(), AccessLevel: s.GetAccessLevel()})
	}
	return FindSensorsOutput{
		Sensors:       items,
		SharedLeftOut: resp.GetSharedLeftOut(),
		Owners:        ownersFromRows(ownerRows),
		Notices:       sharedNotices(resp.GetSharedLeftOut(), len(items) == 0),
	}, nil
}

func handleReadingSummary(ctx context.Context, client LeafLabMCPClient, in ReadingSummaryInput) (ReadingSummaryOutput, error) {
	from, to, period, err := parseTimeRange(in.From, in.To, in.Period)
	if err != nil {
		return ReadingSummaryOutput{}, err
	}
	zone, _, err := ResolvePeriodZone(ctx, in.TimeZone, client)
	if err != nil {
		return ReadingSummaryOutput{}, err
	}

	req := &leaflabapipb.QueryReadingsRequest{
		Filter: &leaflabapipb.ReadingFilter{
			SensorIds:   in.SensorIDs,
			RegionIds:   in.RegionIDs,
			BoardIds:    in.BoardIDs,
			SensorTypes: in.SensorTypes,
		},
		TimeZone:      zone,
		Grouping:      leaflabapipb.Grouping_GROUPING_AVERAGE,
		WholePeriod:   true,
		Period:        period,
		IncludeShared: in.IncludeShared,
	}
	if from != nil {
		req.From = timestamppb.New(*from)
	}
	if to != nil {
		req.To = timestamppb.New(*to)
	}

	resp, err := client.QueryReadings(ctx, req)
	if err != nil {
		return ReadingSummaryOutput{}, apiError("reading_summary", err)
	}

	out := ReadingSummaryOutput{
		From:                 formatPBTime(resp.GetFrom()),
		To:                   formatPBTime(resp.GetTo()),
		TimeZone:             nonEmptyOr(resp.GetTimeZone(), zone),
		ExcludedInvalidCount: resp.GetExcludedInvalidCount(),
		PlacementInferred:    resp.GetPlacementInferred(),
		KeptApart:            resp.GetKeptApart(),
		Series:               make([]SeriesSummary, 0, len(resp.GetSeries())),
		SharedLeftOut:        resp.GetSharedLeftOut(),
		Owners:               ownersFromContentOwners(resp.GetOwners()),
	}

	for _, s := range resp.GetSeries() {
		if s == nil {
			continue
		}
		ss := SeriesSummary{
			Label:                s.GetLabel(),
			SensorID:             s.GetSensorId(),
			SensorType:           s.GetSensorType(),
			Unit:                 s.GetUnit(),
			ExcludedInvalidCount: s.GetExcludedInvalidCount(),
			LocationPaths:        s.GetLocationPaths(),
			OwnerDisplayName:     s.GetOwnerDisplayName(),
			AccessLevel:          s.GetAccessLevel(),
		}
		if len(s.GetPoints()) > 0 {
			p := s.GetPoints()[0]
			if p != nil && p.GetCount() > 0 {
				avg := p.GetAverage()
				ss.HasData = true
				ss.Count = p.GetCount()
				ss.Average = &avg
				ss.Highest = &Extremum{
					Value:            p.GetMax(),
					Time:             formatPBTime(p.GetMaxTime()),
					SensorID:         p.GetMaxSensorId(),
					SensorLabel:      p.GetMaxSensorLabel(),
					OwnerDisplayName: p.GetMaxOwnerDisplayName(),
				}
				ss.Lowest = &Extremum{
					Value:            p.GetMin(),
					Time:             formatPBTime(p.GetMinTime()),
					SensorID:         p.GetMinSensorId(),
					SensorLabel:      p.GetMinSensorLabel(),
					OwnerDisplayName: p.GetMinOwnerDisplayName(),
				}
				out.HasData = true
			}
		}
		out.Series = append(out.Series, ss)
	}

	out.Statements = buildCoverageStatements(out.HasData, out.ExcludedInvalidCount, out.PlacementInferred, out.KeptApart)
	out.Notices = sharedNotices(out.SharedLeftOut, len(out.Series) == 0)
	return out, nil
}

func handleReadingSeries(ctx context.Context, client LeafLabMCPClient, in ReadingSeriesInput) (ReadingSeriesOutput, error) {
	maxPoints := in.MaxPoints
	if maxPoints == 0 {
		maxPoints = DefaultSeriesMaxPoints
	}
	if maxPoints > MaxSeriesMaxPoints {
		return ReadingSeriesOutput{}, fmt.Errorf("max_points %d exceeds maximum allowed %d", maxPoints, MaxSeriesMaxPoints)
	}

	from, to, period, err := parseTimeRange(in.From, in.To, in.Period)
	if err != nil {
		return ReadingSeriesOutput{}, err
	}
	zone, _, err := ResolvePeriodZone(ctx, in.TimeZone, client)
	if err != nil {
		return ReadingSeriesOutput{}, err
	}

	grouping := leaflabapipb.Grouping_GROUPING_PER_SENSOR
	switch strings.ToLower(strings.TrimSpace(in.Grouping)) {
	case "", "per_sensor":
		grouping = leaflabapipb.Grouping_GROUPING_PER_SENSOR
	case "average":
		grouping = leaflabapipb.Grouping_GROUPING_AVERAGE
	default:
		return ReadingSeriesOutput{}, fmt.Errorf("invalid grouping %q (expected per_sensor or average)", in.Grouping)
	}

	req := &leaflabapipb.QueryReadingsRequest{
		Filter: &leaflabapipb.ReadingFilter{
			SensorIds:   in.SensorIDs,
			RegionIds:   in.RegionIDs,
			BoardIds:    in.BoardIDs,
			SensorTypes: in.SensorTypes,
		},
		MaxPoints:     maxPoints,
		TimeZone:      zone,
		Grouping:      grouping,
		Period:        period,
		IncludeShared: in.IncludeShared,
	}
	if from != nil {
		req.From = timestamppb.New(*from)
	}
	if to != nil {
		req.To = timestamppb.New(*to)
	}

	resp, err := client.QueryReadings(ctx, req)
	if err != nil {
		return ReadingSeriesOutput{}, apiError("reading_series", err)
	}

	bucketWidth := "raw"
	if bw := resp.GetBucketWidth(); bw != nil {
		bucketWidth = bw.AsDuration().String()
	}

	out := ReadingSeriesOutput{
		From:                 formatPBTime(resp.GetFrom()),
		To:                   formatPBTime(resp.GetTo()),
		TimeZone:             nonEmptyOr(resp.GetTimeZone(), zone),
		BucketWidth:          bucketWidth,
		MaxPoints:            maxPoints,
		ExcludedInvalidCount: resp.GetExcludedInvalidCount(),
		PlacementInferred:    resp.GetPlacementInferred(),
		KeptApart:            resp.GetKeptApart(),
		Series:               make([]SeriesItem, 0, len(resp.GetSeries())),
		SharedLeftOut:        resp.GetSharedLeftOut(),
		Owners:               ownersFromContentOwners(resp.GetOwners()),
	}

	for _, s := range resp.GetSeries() {
		if s == nil {
			continue
		}
		pts := make([]SeriesPointItem, 0, len(s.GetPoints()))
		for _, p := range s.GetPoints() {
			if p == nil {
				continue
			}
			pts = append(pts, SeriesPointItem{
				Time:        formatPBTime(p.GetTime()),
				Average:     p.GetAverage(),
				Min:         p.GetMin(),
				Max:         p.GetMax(),
				Count:       p.GetCount(),
				GapBefore:   p.GetGapBefore(),
				SensorCount: p.GetSensorCount(),
			})
			out.HasData = true
		}
		out.Series = append(out.Series, SeriesItem{
			Label:                s.GetLabel(),
			SensorID:             s.GetSensorId(),
			BoardID:              s.GetBoardId(),
			SensorType:           s.GetSensorType(),
			Unit:                 s.GetUnit(),
			SensorName:           s.GetSensorName(),
			BoardName:            s.GetBoardName(),
			LocationPaths:        s.GetLocationPaths(),
			ExcludedInvalidCount: s.GetExcludedInvalidCount(),
			Points:               pts,
			OwnerDisplayName:     s.GetOwnerDisplayName(),
			AccessLevel:          s.GetAccessLevel(),
		})
	}

	out.Statements = buildCoverageStatements(out.HasData, out.ExcludedInvalidCount, out.PlacementInferred, out.KeptApart)
	out.Notices = sharedNotices(out.SharedLeftOut, len(out.Series) == 0)
	return out, nil
}

func buildCoverageStatements(hasData bool, excludedInvalid uint32, placementInferred, keptApart bool) []string {
	var stmts []string
	if !hasData {
		stmts = append(stmts, "No valid readings found in the requested range.")
	}
	if excludedInvalid > 0 {
		stmts = append(stmts, fmt.Sprintf("%d invalid reading(s) were excluded from this result.", excludedInvalid))
	}
	if placementInferred {
		stmts = append(stmts, "Sensor placement was inferred from current placement rather than recorded at reading time.")
	}
	if keptApart {
		stmts = append(stmts, "Incompatible series were kept separate instead of being averaged together.")
	}
	return stmts
}

func formatPBTime(ts *timestamppb.Timestamp) string {
	if ts == nil || !ts.IsValid() {
		return ""
	}
	return ts.AsTime().UTC().Format(time.RFC3339)
}

func nonEmptyOr(val, fallback string) string {
	if strings.TrimSpace(val) != "" {
		return val
	}
	return fallback
}
