package pages

import (
	"math"
	"strconv"
	"strings"

	"github.com/a-h/templ"
	"fmt"
	"time"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/libs/go/htmxui"
)

// boardStateLabel and boardStateVariant translate the API's ReportingState
// enum into the label/colour the boards list shows (FR5) -- exactly these
// three concrete states are ever rendered as text. Both switches fall
// through to the "never reported" case on their default arm, so
// REPORTING_STATE_UNSPECIFIED (which api.proto documents as something that
// "should never arrive") gets the same neutral, non-crashing treatment as
// a genuinely never-reported board instead of a fourth visual state, a
// blank label, or a panic.
func boardStateLabel(state leaflabapipb.ReportingState) string {
	switch state {
	case leaflabapipb.ReportingState_REPORTING_STATE_REPORTING:
		return "Reporting"
	case leaflabapipb.ReportingState_REPORTING_STATE_STALE:
		return "Stale"
	default:
		return "Never reported"
	}
}

func boardStateVariant(state leaflabapipb.ReportingState) htmxui.BadgeVariant {
	switch state {
	case leaflabapipb.ReportingState_REPORTING_STATE_REPORTING:
		return htmxui.BadgeSuccess
	case leaflabapipb.ReportingState_REPORTING_STATE_STALE:
		return htmxui.BadgeWarning
	default:
		return htmxui.BadgeNeutral
	}
}

// needsApprovalMessage is the notice shared by the board list and board page.
const needsApprovalMessage = "Needs approval to keep working"

// ownershipLossWarning is shown wherever a board leaves its current owner
// (release, clear, reassign). The owner is not told; the export hint is the
// only way they keep their readings and name.
const ownershipLossWarning = "The current owner will lose sight of this board's past readings and board name, so they must export them first. Sensor names pass to the next owner."

// ownershipSameUserNote covers reassigning a board to the user who already owns it.
const ownershipSameUserNote = "Reassigning to the same user also hides earlier history."

// adminClearConfirm and adminReassignConfirm are the admin's hx-confirm prompts.
const adminClearConfirm = "Clear ownership of this board? It will become unowned. " + ownershipLossWarning + " The owner has not been notified, so ask them to export first."

const adminReassignConfirm = "Reassign this board? " + ownershipLossWarning + " The owner has not been notified, so ask them to export first. " + ownershipSameUserNote

// updateResultLabel and updateResultVariant map a board's last update result.
func updateResultLabel(result string) string {
	switch result {
	case "applied":
		return "Applied"
	case "rejected":
		return "Rejected"
	case "download_failed":
		return "Download failed"
	case "rolled_back":
		return "Rolled back"
	default:
		return result
	}
}

func updateResultVariant(result string) htmxui.BadgeVariant {
	switch result {
	case "applied":
		return htmxui.BadgeSuccess
	case "rejected", "download_failed":
		return htmxui.BadgeError
	case "rolled_back":
		return htmxui.BadgeWarning
	default:
		return htmxui.BadgeNeutral
	}
}

// boardReportingState is the best state among a board's sensors.
func boardReportingState(d *leaflabapipb.GetBoardDetailResponse) leaflabapipb.ReportingState {
	out := leaflabapipb.ReportingState_REPORTING_STATE_NEVER_REPORTED
	for _, s := range d.GetSensors() {
		switch s.GetReportingState() {
		case leaflabapipb.ReportingState_REPORTING_STATE_REPORTING:
			return s.GetReportingState()
		case leaflabapipb.ReportingState_REPORTING_STATE_STALE:
			out = s.GetReportingState()
		}
	}
	return out
}

func boardTabHref(boardID int64, tab BoardTab) templ.SafeURL {
	if tab == TabOverview {
		return templ.URL(fmt.Sprintf("/boards/%d", boardID))
	}
	return templ.URL(fmt.Sprintf("/boards/%d?tab=%s", boardID, tab))
}

// overviewHref is the overview tab's address, with or without hidden sensors.
func overviewHref(boardID int64, showAll bool) templ.SafeURL {
	if showAll {
		return templ.URL(fmt.Sprintf("/boards/%d?sensors=all", boardID))
	}
	return boardTabHref(boardID, TabOverview)
}

// sensorActive treats an unreported state as active, so nothing hides by mistake.
func sensorActive(s *leaflabapipb.SensorDetail) bool {
	return s.GetState() != leaflabapipb.SensorState_SENSOR_STATE_INACTIVE &&
		s.GetState() != leaflabapipb.SensorState_SENSOR_STATE_RETIRED
}

func sensorRetired(s *leaflabapipb.SensorDetail) bool {
	return s.GetState() == leaflabapipb.SensorState_SENSOR_STATE_RETIRED
}

func sensorStateLabel(state leaflabapipb.SensorState) string {
	if state == leaflabapipb.SensorState_SENSOR_STATE_RETIRED {
		return "Retired"
	}
	return "Inactive"
}

func sensorStateVariant(state leaflabapipb.SensorState) htmxui.BadgeVariant {
	if state == leaflabapipb.SensorState_SENSOR_STATE_RETIRED {
		return htmxui.BadgeNeutral
	}
	return htmxui.BadgeWarning
}

func hiddenSensorsText(n int) string {
	if n == 1 {
		return "1 sensor hidden"
	}
	return fmt.Sprintf("%d sensors hidden", n)
}

// sensorSeries returns a sensor's series that have figures.
func sensorSeries(resp *leaflabapipb.QueryReadingsResponse, sensorID int64) []*leaflabapipb.ReadingSeries {
	var out []*leaflabapipb.ReadingSeries
	for _, s := range resp.GetSeries() {
		if s.GetSensorId() == sensorID && len(s.GetPoints()) > 0 {
			out = append(out, s)
		}
	}
	return out
}

// formatSummaryValue rounds to two decimals.
func formatSummaryValue(v float64, unit string) string {
	out := strconv.FormatFloat(math.Round(v*100)/100, 'f', -1, 64)
	if unit == "" {
		return out
	}
	return out + " " + unit
}

type releaseState struct {
	Label   string
	Variant htmxui.BadgeVariant
}

// releaseStates is what a release is to this board, most relevant first.
func releaseStates(e *leaflabapipb.BoardFirmwareHistoryEntry) []releaseState {
	var out []releaseState
	if e.GetRunning() {
		out = append(out, releaseState{"Running", htmxui.BadgeSuccess})
	}
	switch e.GetApprovalState() {
	case leaflabapipb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_PENDING:
		out = append(out, releaseState{"Pending", htmxui.BadgeInfo})
	case leaflabapipb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_INSTALLED:
		out = append(out, releaseState{"Installed", htmxui.BadgeNeutral})
	case leaflabapipb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_SUPERSEDED:
		out = append(out, releaseState{"Superseded", htmxui.BadgeNeutral})
	case leaflabapipb.FirmwareApprovalState_FIRMWARE_APPROVAL_STATE_CANCELLED:
		out = append(out, releaseState{"Cancelled", htmxui.BadgeWarning})
	}
	if e.GetRelease().GetWithdrawnAt() != nil {
		out = append(out, releaseState{"Withdrawn", htmxui.BadgeError})
	}
	if len(out) == 0 {
		if e.GetApprovable() {
			return []releaseState{{"Not approved", htmxui.BadgeNeutral}}
		}
		return []releaseState{{"Too old to install", htmxui.BadgeNeutral}}
	}
	return out
}

// primaryReleaseID is the newest approvable release, or 0 when the page
// already has a primary action or an approval is pending.
func primaryReleaseID(page BoardPageData) int64 {
	if page.Firmware.GetPendingRelease() != nil || page.Firmware.GetApprovalNeededRelease() != nil {
		return 0
	}
	for _, e := range page.History.GetReleases() {
		if e.GetApprovable() {
			return e.GetRelease().GetReleaseId()
		}
	}
	return 0
}

// FlattenRegions walks a forest of RegionTreeNodes depth-first and returns
// every region as one flat list in display order -- the source list the
// regions screen's create parent-picker and re-parent pickers select from
// (#2317). It is purely a transform of what GetRegionTree returned: no
// filtering by ownership (GetRegionTree already returns only the regions the
// caller can see) and no cycle filtering -- FR5's re-parent cycle rejection is the API's
// enforcement point (NFR2), so pickers deliberately offer every region and
// the rendered error carries the API's own message.
func FlattenRegions(nodes []*leaflabapipb.RegionTreeNode) []*leaflabapipb.RegionTreeNode {
	var out []*leaflabapipb.RegionTreeNode
	var walk func(ns []*leaflabapipb.RegionTreeNode)
	walk = func(ns []*leaflabapipb.RegionTreeNode) {
		for _, n := range ns {
			out = append(out, n)
			walk(n.GetChildren())
		}
	}
	walk(nodes)
	return out
}

// formatReadingTime renders a timestamp as absolute UTC RFC3339.
func formatReadingTime(ts time.Time) string {
	return ts.UTC().Format(time.RFC3339)
}

// lastReadingAge renders FR5's "last reading 42 minutes ago" caption for a
// stale board, computed straight off the API's last_reading_at timestamp --
// no independently-derived threshold or state here, per FR5's "the UI does
// not recompute the state" rule; this only formats an age the API already
// implies is stale by returning REPORTING_STATE_STALE alongside it. Callers
// (boards.templ) only invoke this for the stale case -- last_reading_at is
// unset for REPORTING_STATE_NEVER_REPORTED (api.proto), so ts == nil is a
// defensive fallback, not an expected path.
func lastReadingAge(ts time.Time) string {
	return fmt.Sprintf("last reading %s ago", roughDuration(time.Since(ts)))
}

// roughDuration renders a coarse, human-scale age ("42 minutes", "3
// hours", "2 days") -- deliberately not to the second, since the exact
// duration since the last reading is not itself meaningful past the unit
// a person would say out loud.
func roughDuration(d time.Duration) string {
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return "less than a minute"
	case d < time.Hour:
		minutes := int(d.Minutes())
		if minutes == 1 {
			return "1 minute"
		}
		return fmt.Sprintf("%d minutes", minutes)
	case d < 24*time.Hour:
		hours := int(d.Hours())
		if hours == 1 {
			return "1 hour"
		}
		return fmt.Sprintf("%d hours", hours)
	default:
		days := int(d.Hours() / 24)
		if days == 1 {
			return "1 day"
		}
		return fmt.Sprintf("%d days", days)
	}
}

// boardDetailRecordedRegionID returns the recorded_region_id field of a
// GetBoardDetailResponse, nil-safely for the load-error render path
// (pages.BoardDetail renders the recorded-region card even when resp is
// nil -- BoardHeader already renders from a nil resp the same way, via
// generated getters; recorded_region_id needs the nil *int64 preserved, so
// a getter (which would flatten it to a 0 sentinel -- there is no
// region_id = 0, absence is nil) can't be used here).
func boardDetailRecordedRegionID(resp *leaflabapipb.GetBoardDetailResponse) *int64 {
	if resp == nil {
		return nil
	}
	return resp.RecordedRegionId
}

// joinSupportViewNames lists names for one viewed-item kind on one line.
func joinSupportViewNames(names []string) string {
	return strings.Join(names, ", ")
}
