package main

import (
	"context"
	"errors"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

// ListBoardsInput is the input schema for list_boards.
type ListBoardsInput struct {
	IncludeShared bool `json:"include_shared,omitempty" jsonschema:"also include boards shared with your household, view-only or help-run; default false covers your own only"`
}

// BoardItem is one of the caller's boards.
type BoardItem struct {
	BoardID          int64  `json:"board_id"`
	DeviceID         string `json:"device_id"`
	Name             string `json:"name,omitempty"`
	Online           bool   `json:"online"`
	ReportingState   string `json:"reporting_state"`
	LastReadingAt    string `json:"last_reading_at,omitempty"`
	RegionID         *int64 `json:"region_id,omitempty"`
	RegionName       string `json:"region_name,omitempty"`
	OwnerDisplayName string `json:"owner_display_name,omitempty"`
	AccessLevel      string `json:"access_level,omitempty"`
}

// ListBoardsOutput is the output schema for list_boards.
type ListBoardsOutput struct {
	Boards        []BoardItem `json:"boards"`
	SharedLeftOut bool        `json:"shared_left_out,omitempty"`
	Owners        []OwnerItem `json:"owners,omitempty"`
	Notices       []string    `json:"notices,omitempty"`
}

// SharedWithMeItem is one open board or location share granted to the caller,
// by a friend or by the owner's household.
type SharedWithMeItem struct {
	BoardShareID     int64  `json:"board_share_id,omitempty"`
	HouseholdShareID int64  `json:"household_share_id,omitempty"`
	ShareKind        string `json:"share_kind,omitempty" jsonschema:"friend or household"`
	TargetKind       string `json:"target_kind,omitempty" jsonschema:"board or location"`
	TargetID         int64  `json:"target_id,omitempty"`
	TargetName       string `json:"target_name,omitempty"`
	BoardID          int64  `json:"board_id,omitempty"`
	BoardName        string `json:"board_name,omitempty"`
	OwnerDisplayName string `json:"owner_display_name,omitempty"`
	ViewOnly         bool   `json:"view_only"`
	Access           string `json:"access,omitempty" jsonschema:"view or help-run"`
	Since            string `json:"since,omitempty"`
}

// SharedByMeItem is one open board or location share the caller granted, to a
// friend or to the caller's household.
type SharedByMeItem struct {
	BoardShareID          int64  `json:"board_share_id,omitempty"`
	HouseholdShareID      int64  `json:"household_share_id,omitempty"`
	ShareKind             string `json:"share_kind,omitempty" jsonschema:"friend or household"`
	TargetKind            string `json:"target_kind,omitempty" jsonschema:"board or location"`
	TargetID              int64  `json:"target_id,omitempty"`
	TargetName            string `json:"target_name,omitempty"`
	BoardID               int64  `json:"board_id,omitempty"`
	BoardName             string `json:"board_name,omitempty"`
	RecipientDisplayName  string `json:"recipient_display_name,omitempty"`
	SharedWithDisplayName string `json:"shared_with_display_name,omitempty"`
	ViewOnly              bool   `json:"view_only"`
	Access                string `json:"access,omitempty" jsonschema:"view or help-run"`
	Since                 string `json:"since,omitempty"`
}

// sharedEnumName reports the lower-case suffix of a share enum value, or ""
// when it is unspecified so the field is left out.
func sharedEnumName(prefix, full string) string {
	name := enumName(prefix, full)
	if name == "unspecified" {
		return ""
	}
	return strings.ReplaceAll(name, "_", "-")
}

// shareKindName reports friend or household.
func shareKindName(k leaflabapipb.ShareKind) string { return sharedEnumName("SHARE_KIND_", k.String()) }

// shareTargetKindName reports board or location.
func shareTargetKindName(k leaflabapipb.ShareTargetKind) string {
	return sharedEnumName("SHARE_TARGET_KIND_", k.String())
}

// sharedAccessName reports view or help-run.
func sharedAccessName(a leaflabapipb.SharedAccess) string {
	return sharedEnumName("SHARED_ACCESS_", a.String())
}

// ListSharesInput is the input schema for list_shares.
type ListSharesInput struct{}

// ListSharesOutput is the output schema for list_shares.
type ListSharesOutput struct {
	SharedWithMe []SharedWithMeItem `json:"shared_with_me"`
	SharedByMe   []SharedByMeItem   `json:"shared_by_me"`
}

func emptyListSharesOutput() ListSharesOutput {
	return ListSharesOutput{
		SharedWithMe: make([]SharedWithMeItem, 0),
		SharedByMe:   make([]SharedByMeItem, 0),
	}
}

// BoardIDInput names one board.
type BoardIDInput struct {
	BoardID int64 `json:"board_id"`
}

// BoardSensorItem is one sensor of a board with its wiring and location.
type BoardSensorItem struct {
	SensorID       int64        `json:"sensor_id"`
	Name           string       `json:"name"`
	SensorType     string       `json:"sensor_type"`
	Unit           string       `json:"unit"`
	ChipType       string       `json:"chip_type" jsonschema:"unknown when not recorded"`
	I2CAddress     *uint32      `json:"i2c_address,omitempty"`
	I2CAddressHex  string       `json:"i2c_address_hex,omitempty"`
	Mux            []MuxHopItem `json:"mux" jsonschema:"empty is the root bus"`
	RegionID       *int64       `json:"region_id,omitempty"`
	RegionName     string       `json:"region_name,omitempty"`
	ReportingState string       `json:"reporting_state"`
	State          string       `json:"state" jsonschema:"active, inactive (not in the board's latest sensor report) or retired"`
	LastHeardAt    string       `json:"last_heard_at,omitempty" jsonschema:"latest reading; absent if never read"`
	Disabled       bool         `json:"disabled" jsonschema:"the board's last accepted config disables it"`
}

// GetBoardOutput is the output schema for get_board.
type GetBoardOutput struct {
	BoardID          int64             `json:"board_id"`
	DeviceID         string            `json:"device_id"`
	Name             string            `json:"name,omitempty"`
	Online           bool              `json:"online"`
	RegionID         *int64            `json:"region_id,omitempty"`
	RegionName       string            `json:"region_name,omitempty"`
	Sensors          []BoardSensorItem `json:"sensors"`
	OwnerDisplayName string            `json:"owner_display_name,omitempty"`
	AccessLevel      string            `json:"access_level,omitempty"`
}

// ListChipTypesInput is the input schema for list_chip_types.
type ListChipTypesInput struct{}

// ChipMeasurementItem is one measurement a chip provides.
type ChipMeasurementItem struct {
	SensorType string `json:"sensor_type"`
	Unit       string `json:"unit"`
}

// ChipAddressItem is one known address of a chip.
type ChipAddressItem struct {
	I2CAddress    uint32 `json:"i2c_address"`
	I2CAddressHex string `json:"i2c_address_hex"`
	IsDefault     bool   `json:"is_default"`
	Wiring        string `json:"wiring,omitempty"`
}

// ChipTypeItem is one chip that can be added to a board.
type ChipTypeItem struct {
	ChipType     string                `json:"chip_type"`
	Name         string                `json:"name"`
	Description  string                `json:"description,omitempty"`
	Measurements []ChipMeasurementItem `json:"measurements"`
	Addresses    []ChipAddressItem     `json:"addresses"`
}

// ListChipTypesOutput is the output schema for list_chip_types.
type ListChipTypesOutput struct {
	ChipTypes []ChipTypeItem `json:"chip_types"`
}

// ChangeSensorItem is one sensor of a submitted change.
type ChangeSensorItem struct {
	SensorID   *int64 `json:"sensor_id,omitempty" jsonschema:"absent until the board reports the sensor"`
	SensorType string `json:"sensor_type"`
	Name       string `json:"name"`
}

// SensorChangeItem is a submitted add or rewire and where it stands.
type SensorChangeItem struct {
	ChangeID        int64              `json:"change_id"`
	BoardID         int64              `json:"board_id"`
	Kind            string             `json:"kind"`
	ChipType        string             `json:"chip_type"`
	I2CAddress      uint32             `json:"i2c_address"`
	I2CAddressHex   string             `json:"i2c_address_hex"`
	Mux             *MuxHopItem        `json:"mux,omitempty"`
	Sensors         []ChangeSensorItem `json:"sensors"`
	SubmittedAt     string             `json:"submitted_at"`
	Status          string             `json:"status" jsonschema:"waiting, rejected, accepted_not_reported, configured_no_readings or live"`
	RejectionReason string             `json:"rejection_reason,omitempty"`
	BoardOffline    bool               `json:"board_offline"`
	Superseded      bool               `json:"superseded"`
}

// GetSensorChangeInput is the input schema for get_sensor_change.
type GetSensorChangeInput struct {
	ChangeID int64 `json:"change_id"`
}

// ListSensorChangesOutput is the output schema for list_sensor_changes.
type ListSensorChangesOutput struct {
	Changes []SensorChangeItem `json:"changes"`
}

// SensorIDInput names one sensor.
type SensorIDInput struct {
	SensorID int64 `json:"sensor_id"`
}

// WiringPeriodItem is one stretch of a sensor's wiring history.
type WiringPeriodItem struct {
	I2CAddress    *uint32      `json:"i2c_address,omitempty"`
	I2CAddressHex string       `json:"i2c_address_hex,omitempty"`
	Mux           []MuxHopItem `json:"mux"`
	ValidFrom     string       `json:"valid_from"`
	ValidTo       string       `json:"valid_to,omitempty" jsonschema:"absent for the current wiring"`
}

// WiringHistoryOutput is the output schema for get_sensor_wiring_history.
type WiringHistoryOutput struct {
	Periods []WiringPeriodItem `json:"periods"`
}

// GetEnrolmentCodeStatusInput is the input schema for get_enrolment_code_status.
type GetEnrolmentCodeStatusInput struct {
	CodeID int64 `json:"code_id"`
}

// EnrolmentCodeStatusOutput is what became of a code.
type EnrolmentCodeStatusOutput struct {
	State          string `json:"state" jsonschema:"unused, expired, locked_out or used"`
	BoardID        *int64 `json:"board_id,omitempty"`
	DeviceID       string `json:"device_id,omitempty"`
	ReportingState string `json:"reporting_state,omitempty"`
}

// credentialContext makes leaflab-api calls carry the opaque credential, which
// limits board reads to the owner's boards. It needs no change access.
func credentialContext(ctx context.Context) (context.Context, error) {
	raw, _ := ctx.Value(rawCredentialKey{}).(string)
	if raw == "" {
		return nil, errors.New("no credential to forward for this read")
	}
	return withUserToken(ctx, raw), nil
}

// addOwnerReadTool registers a read limited to what the credential's owner owns.
func addOwnerReadTool[In, Out any](srv *mcp.Server, name, description string, call func(context.Context, In) (Out, error)) {
	mcp.AddTool(srv, &mcp.Tool{
		Name:        name,
		Description: description,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var zero Out
		ctx, err := credentialContext(ctx)
		if err != nil {
			return nil, zero, err
		}
		out, err := call(ctx, in)
		if err != nil {
			return nil, zero, apiError(name, err)
		}
		return nil, out, nil
	})
}

func registerReadBackTools(srv *mcp.Server, client LeafLabMCPClient) {
	addOwnerReadTool(srv, "list_boards", "List your boards, whether each is online, and its location. Set include_shared to also list boards shared with your household, view-only or help-run. "+ownershipScopeNote,
		func(ctx context.Context, in ListBoardsInput) (ListBoardsOutput, error) {
			resp, err := client.ListBoardsWithState(ctx, &leaflabapipb.ListBoardsWithStateRequest{IncludeShared: in.IncludeShared})
			if err != nil {
				return ListBoardsOutput{}, err
			}
			out := ListBoardsOutput{
				Boards:        make([]BoardItem, 0, len(resp.GetBoards())),
				SharedLeftOut: resp.GetSharedLeftOut(),
			}
			ownerRows := make([]OwnerItem, 0, len(resp.GetBoards()))
			for _, b := range resp.GetBoards() {
				out.Boards = append(out.Boards, BoardItem{
					BoardID: b.GetBoardId(), DeviceID: b.GetDeviceId(), Name: b.GetBoardName(), Online: b.GetOnline(),
					ReportingState: reportingStateName(b.GetReportingState()),
					LastReadingAt:  formatPBTime(b.GetLastReadingAt()),
					RegionID:       b.RecordedRegionId, RegionName: b.GetRecordedRegionName(),
					OwnerDisplayName: b.GetOwnerDisplayName(), AccessLevel: b.GetAccessLevel(),
				})
				ownerRows = append(ownerRows, OwnerItem{OwnerDisplayName: b.GetOwnerDisplayName(), AccessLevel: b.GetAccessLevel()})
			}
			out.Owners = ownersFromRows(ownerRows)
			out.Notices = sharedNotices(out.SharedLeftOut, len(out.Boards) == 0)
			return out, nil
		})

	addOwnerReadTool(srv, "list_shares",
		"List what is shared with you and what you have shared, both directions: friend board shares and household board and location shares, with the owner or recipient name, view or help-run, and since when. Nothing here creates or changes a household or a share: those are made only on LeafLab's pages.",
		func(ctx context.Context, _ ListSharesInput) (ListSharesOutput, error) {
			resp, err := client.ListShares(ctx, &leaflabapipb.ListSharesRequest{})
			if err != nil {
				return ListSharesOutput{}, err
			}
			out := emptyListSharesOutput()
			for _, s := range resp.GetSharedWithMe() {
				if s == nil {
					continue
				}
				out.SharedWithMe = append(out.SharedWithMe, SharedWithMeItem{
					BoardShareID: s.GetBoardShareId(), HouseholdShareID: s.GetHouseholdShareId(),
					ShareKind: shareKindName(s.GetShareKind()), TargetKind: shareTargetKindName(s.GetTargetKind()),
					TargetID: s.GetTargetId(), TargetName: s.GetTargetName(),
					BoardID: s.GetBoardId(), BoardName: s.GetBoardName(),
					OwnerDisplayName: s.GetOwnerDisplayName(), ViewOnly: s.GetViewOnly(),
					Access: sharedAccessName(s.GetAccess()), Since: formatPBTime(s.GetSince()),
				})
			}
			for _, s := range resp.GetSharedByMe() {
				if s == nil {
					continue
				}
				out.SharedByMe = append(out.SharedByMe, SharedByMeItem{
					BoardShareID: s.GetBoardShareId(), HouseholdShareID: s.GetHouseholdShareId(),
					ShareKind: shareKindName(s.GetShareKind()), TargetKind: shareTargetKindName(s.GetTargetKind()),
					TargetID: s.GetTargetId(), TargetName: s.GetTargetName(),
					BoardID: s.GetBoardId(), BoardName: s.GetBoardName(),
					RecipientDisplayName: s.GetRecipientDisplayName(), SharedWithDisplayName: s.GetSharedWithDisplayName(),
					ViewOnly: s.GetViewOnly(), Access: sharedAccessName(s.GetAccess()), Since: formatPBTime(s.GetSince()),
				})
			}
			return out, nil
		})

	addOwnerReadTool(srv, "get_board",
		"One of your boards, or a board shared with your household named by board_id, with each sensor's name, chip type, I2C address, mux position, location and state, including inactive and retired sensors. A shared board names its owner and whether you can view or change it. "+ownershipScopeNote,
		func(ctx context.Context, in BoardIDInput) (GetBoardOutput, error) {
			resp, err := client.GetBoardDetail(ctx, &leaflabapipb.GetBoardDetailRequest{BoardId: in.BoardID})
			if err != nil {
				return GetBoardOutput{}, err
			}
			out := GetBoardOutput{
				BoardID: resp.GetBoardId(), DeviceID: resp.GetDeviceId(), Name: resp.GetBoardName(), Online: resp.GetOnline(),
				RegionID: resp.RecordedRegionId, RegionName: resp.GetRecordedRegionName(),
				Sensors:          make([]BoardSensorItem, 0, len(resp.GetSensors())),
				OwnerDisplayName: resp.GetOwnerDisplayName(), AccessLevel: resp.GetAccessLevel(),
			}
			for _, s := range resp.GetSensors() {
				item := BoardSensorItem{
					SensorID: s.GetSensorId(), Name: s.GetSensorName(), SensorType: s.GetSensorTypeName(), Unit: s.GetUnit(),
					ChipType: chipTypeName(s.GetChipType()), I2CAddress: s.I2CAddress, Mux: muxItems(s.GetMuxPath()),
					RegionID: s.RegionId, RegionName: s.GetRegionName(),
					ReportingState: reportingStateName(s.GetReportingState()),
					State:          sensorStateName(s.GetState()),
					LastHeardAt:    formatPBTime(s.GetLastHeard()),
					Disabled:       s.GetDisabled(),
				}
				if s.I2CAddress != nil {
					item.I2CAddressHex = hexAddress(s.GetI2CAddress())
				}
				out.Sensors = append(out.Sensors, item)
			}
			return out, nil
		})

	addOwnerReadTool(srv, "list_chip_types", "List the chips that can be added, with their measurements and known addresses.",
		func(ctx context.Context, _ ListChipTypesInput) (ListChipTypesOutput, error) {
			resp, err := client.ListChipTypes(ctx, &leaflabapipb.ListChipTypesRequest{})
			if err != nil {
				return ListChipTypesOutput{}, err
			}
			out := ListChipTypesOutput{ChipTypes: make([]ChipTypeItem, 0, len(resp.GetChipTypes()))}
			for _, c := range resp.GetChipTypes() {
				item := ChipTypeItem{
					ChipType: chipTypeName(c.GetChipType()), Name: c.GetName(), Description: c.GetDescription(),
					Measurements: make([]ChipMeasurementItem, 0, len(c.GetMeasurements())),
					Addresses:    make([]ChipAddressItem, 0, len(c.GetAddresses())),
				}
				for _, m := range c.GetMeasurements() {
					item.Measurements = append(item.Measurements,
						ChipMeasurementItem{SensorType: sensorTypeName(m.GetSensorType()), Unit: m.GetUnit()})
				}
				for _, a := range c.GetAddresses() {
					item.Addresses = append(item.Addresses, ChipAddressItem{
						I2CAddress: a.GetI2CAddress(), I2CAddressHex: hexAddress(a.GetI2CAddress()),
						IsDefault: a.GetIsDefault(), Wiring: a.GetAddrConfig(),
					})
				}
				out.ChipTypes = append(out.ChipTypes, item)
			}
			return out, nil
		})

	addOwnerReadTool(srv, "list_sensor_changes",
		"List the sensor adds and rewires submitted for one of your boards, or a board shared with your household that you help run, newest first, with status and reason. "+ownershipScopeNote,
		func(ctx context.Context, in BoardIDInput) (ListSensorChangesOutput, error) {
			resp, err := client.ListSensorChanges(ctx, &leaflabapipb.ListSensorChangesRequest{BoardId: in.BoardID})
			if err != nil {
				return ListSensorChangesOutput{}, err
			}
			out := ListSensorChangesOutput{Changes: make([]SensorChangeItem, 0, len(resp.GetChanges()))}
			for _, c := range resp.GetChanges() {
				out.Changes = append(out.Changes, sensorChangeItem(c))
			}
			return out, nil
		})

	addOwnerReadTool(srv, "get_sensor_change", "Read one submitted sensor change by its change_id. "+ownershipScopeNote,
		func(ctx context.Context, in GetSensorChangeInput) (SensorChangeItem, error) {
			resp, err := client.GetSensorChange(ctx, &leaflabapipb.GetSensorChangeRequest{ChangeId: in.ChangeID})
			if err != nil {
				return SensorChangeItem{}, err
			}
			return sensorChangeItem(resp.GetChange()), nil
		})

	addOwnerReadTool(srv, "get_sensor_wiring_history", "Where one of your sensors has been wired, newest first. "+ownershipScopeNote,
		func(ctx context.Context, in SensorIDInput) (WiringHistoryOutput, error) {
			resp, err := client.GetSensorWiringHistory(ctx, &leaflabapipb.GetSensorWiringHistoryRequest{SensorId: in.SensorID})
			if err != nil {
				return WiringHistoryOutput{}, err
			}
			out := WiringHistoryOutput{Periods: make([]WiringPeriodItem, 0, len(resp.GetPeriods()))}
			for _, p := range resp.GetPeriods() {
				item := WiringPeriodItem{
					I2CAddress: p.I2CAddress, Mux: muxItems(p.GetMuxPath()),
					ValidFrom: formatPBTime(p.GetValidFrom()), ValidTo: formatPBTime(p.GetValidTo()),
				}
				if p.I2CAddress != nil {
					item.I2CAddressHex = hexAddress(p.GetI2CAddress())
				}
				out.Periods = append(out.Periods, item)
			}
			return out, nil
		})

	addOwnerReadTool(srv, "get_enrolment_code_status",
		"Whether a code you issued is unused, expired, locked out or used, and by which board. "+ownershipScopeNote,
		func(ctx context.Context, in GetEnrolmentCodeStatusInput) (EnrolmentCodeStatusOutput, error) {
			resp, err := client.GetEnrolmentCodeStatus(ctx, &leaflabapipb.GetEnrolmentCodeStatusRequest{CodeId: in.CodeID})
			if err != nil {
				return EnrolmentCodeStatusOutput{}, err
			}
			out := EnrolmentCodeStatusOutput{
				State:   strings.ToLower(strings.TrimPrefix(resp.GetState().String(), "ENROLMENT_CODE_STATE_")),
				BoardID: resp.BoardId, DeviceID: resp.GetDeviceId(),
			}
			if resp.GetReportingState() != leaflabapipb.ReportingState_REPORTING_STATE_UNSPECIFIED {
				out.ReportingState = reportingStateName(resp.GetReportingState())
			}
			return out, nil
		})
}

func reportingStateName(s leaflabapipb.ReportingState) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "REPORTING_STATE_"))
}

func sensorStateName(s leaflabapipb.SensorState) string {
	return strings.ToLower(strings.TrimPrefix(s.String(), "SENSOR_STATE_"))
}

func sensorChangeItem(c *leaflabapipb.SensorChange) SensorChangeItem {
	out := SensorChangeItem{
		ChangeID: c.GetChangeId(), BoardID: c.GetBoardId(),
		Kind:       strings.ToLower(strings.TrimPrefix(c.GetKind().String(), "SENSOR_CHANGE_KIND_")),
		ChipType:   chipTypeName(c.GetChipType()),
		I2CAddress: c.GetI2CAddress(), I2CAddressHex: hexAddress(c.GetI2CAddress()),
		Mux:             muxItem(c.GetMux()),
		Sensors:         make([]ChangeSensorItem, 0, len(c.GetSensors())),
		SubmittedAt:     formatPBTime(c.GetSubmittedAt()),
		Status:          strings.ToLower(strings.TrimPrefix(c.GetStatus().String(), "SENSOR_CHANGE_STATUS_")),
		RejectionReason: c.GetRejectionReason(),
		BoardOffline:    c.GetBoardOffline(),
		Superseded:      c.GetSuperseded(),
	}
	for _, s := range c.GetSensors() {
		out.Sensors = append(out.Sensors, ChangeSensorItem{
			SensorID: s.SensorId, SensorType: sensorTypeName(s.GetSensorType()), Name: s.GetName(),
		})
	}
	return out
}
