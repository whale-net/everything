package pages

import (
	"strings"
	"testing"

	firmwarepb "github.com/whale-net/everything/firmware/proto"
	configpb "github.com/whale-net/everything/firmware/proto/config"
	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
	"github.com/whale-net/everything/leaflab/ui/components"
)

func setupProposalTestBoard() *leaflabapipb.GetBoardDetailResponse {
	addr := uint32(0x44)
	regionID := int64(101)
	return &leaflabapipb.GetBoardDetailResponse{
		BoardId:            1,
		DeviceId:           "leaflab-test0001",
		BoardName:          "Old Shed",
		RecordedRegionId:   &regionID,
		RecordedRegionName: "Old Shelf",
		Sensors: []*leaflabapipb.SensorDetail{
			{
				SensorId:   11,
				SensorName: "Old Soil",
				RegionId:   &regionID,
				RegionName: "Old Shelf",
				I2CAddress: &addr,
				MuxPath: []*configpb.MuxHop{
					{MuxAddress: 0x70, MuxChannel: 1},
				},
			},
			{SensorId: 12, SensorName: "Old Air"},
		},
	}
}

func setupProposalTestContext(names map[int64]string) SetupProposalContext {
	return SetupProposalContext{Board: setupProposalTestBoard(), RegionNames: names}
}

func TestSetupProposalChangeRows_EveryKindShowsStoredOldAndNewValues(t *testing.T) {
	newRegion := int64(202)
	cases := []struct {
		name     string
		proposal *leaflabapipb.SetupChangeProposal
		ctx      SetupProposalContext
		want     []SetupProposalChangeRow
	}{
		{
			name: "rename board",
			proposal: &leaflabapipb.SetupChangeProposal{
				Kind: leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
				Change: &leaflabapipb.SetupChangeProposal_RenameBoard{
					RenameBoard: &leaflabapipb.RenameBoardRequest{BoardId: 1, Name: "New Shed"},
				},
			},
			ctx: setupProposalTestContext(nil),
			want: []SetupProposalChangeRow{
				{Label: "Board name", Before: "Old Shed", After: "New Shed"},
			},
		},
		{
			name: "rename sensor",
			proposal: &leaflabapipb.SetupChangeProposal{
				Kind: leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_SENSOR,
				Change: &leaflabapipb.SetupChangeProposal_RenameSensor{
					RenameSensor: &leaflabapipb.RenameSensorRequest{SensorId: 11, Name: "New Soil"},
				},
			},
			ctx: setupProposalTestContext(nil),
			want: []SetupProposalChangeRow{
				{Label: "Sensor name", Before: "Old Soil", After: "New Soil"},
			},
		},
		{
			name: "set board location",
			proposal: &leaflabapipb.SetupChangeProposal{
				Kind: leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_SET_BOARD_LOCATION,
				Change: &leaflabapipb.SetupChangeProposal_SetBoardLocation{
					SetBoardLocation: &leaflabapipb.SetBoardRegionRequest{BoardId: 1, RegionId: &newRegion},
				},
			},
			ctx: setupProposalTestContext(map[int64]string{202: "New Bed"}),
			want: []SetupProposalChangeRow{
				{Label: "Recorded location", Before: "Old Shelf", After: "New Bed"},
			},
		},
		{
			name: "place sensor",
			proposal: &leaflabapipb.SetupChangeProposal{
				Kind: leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_PLACE_SENSOR,
				Change: &leaflabapipb.SetupChangeProposal_PlaceSensor{
					PlaceSensor: &leaflabapipb.PlaceSensorRequest{SensorId: 11, RegionId: 202},
				},
			},
			ctx: setupProposalTestContext(map[int64]string{202: "New Bed"}),
			want: []SetupProposalChangeRow{
				{Label: "Location of Old Soil", Before: "Old Shelf", After: "New Bed"},
			},
		},
		{
			name: "add sensor chip",
			proposal: &leaflabapipb.SetupChangeProposal{
				Kind: leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_ADD_SENSOR_CHIP,
				Change: &leaflabapipb.SetupChangeProposal_AddSensorChip{
					AddSensorChip: &leaflabapipb.AddSensorChipRequest{
						BoardId:    1,
						ChipType:   configpb.ChipType_CHIP_TYPE_SHT3X,
						I2CAddress: 0x44,
						Mux:        &configpb.MuxHop{MuxAddress: 0x70, MuxChannel: 2},
						Sensors: []*leaflabapipb.ChipSensorName{
							{SensorType: firmwarepb.SensorType_SENSOR_TYPE_TEMPERATURE, Name: "Canopy Temp"},
							{SensorType: firmwarepb.SensorType_SENSOR_TYPE_HUMIDITY, Name: "Canopy Humidity"},
						},
					},
				},
			},
			ctx: setupProposalTestContext(nil),
			want: []SetupProposalChangeRow{
				{Label: "Chip", Before: "Not on the board", After: "SHT3X at 0x44, Mux 0x70 channel 2"},
				{Label: "New sensors", Before: "None", After: "Canopy Temp (temperature), Canopy Humidity (humidity)"},
			},
		},
		{
			name: "rewire chip",
			proposal: &leaflabapipb.SetupChangeProposal{
				Kind: leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_REWIRE_CHIP,
				Change: &leaflabapipb.SetupChangeProposal_RewireChip{
					RewireChip: &leaflabapipb.RewireChipRequest{
						SensorId:   11,
						I2CAddress: 0x45,
						Mux:        &configpb.MuxHop{MuxAddress: 0x71, MuxChannel: 4},
					},
				},
			},
			ctx: setupProposalTestContext(nil),
			want: []SetupProposalChangeRow{
				{Label: "Wiring of Old Soil", Before: "0x44, Mux 0x70 channel 1", After: "0x45, Mux 0x71 channel 4"},
			},
		},
		{
			name: "retire sensor",
			proposal: &leaflabapipb.SetupChangeProposal{
				Kind: leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RETIRE_SENSOR,
				Change: &leaflabapipb.SetupChangeProposal_RetireSensor{
					RetireSensor: &leaflabapipb.RetireSensorRequest{SensorId: 11},
				},
			},
			ctx: setupProposalTestContext(nil),
			want: []SetupProposalChangeRow{
				{Label: "Sensor", Before: "Old Soil", After: "Retired"},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := SetupProposalChangeRows(tc.proposal, tc.ctx)
			if len(got) != len(tc.want) {
				t.Fatalf("got %d rows, want %d: %#v", len(got), len(tc.want), got)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("row %d = %#v, want %#v", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestSetupProposalChangeRows_UnknownCurrentValueStaysExplicit(t *testing.T) {
	rows := SetupProposalChangeRows(&leaflabapipb.SetupChangeProposal{
		Change: &leaflabapipb.SetupChangeProposal_RenameBoard{
			RenameBoard: &leaflabapipb.RenameBoardRequest{BoardId: 1, Name: "New Shed"},
		},
	}, SetupProposalContext{})
	if len(rows) != 1 || rows[0].Before != "Unknown" || rows[0].After != "New Shed" {
		t.Fatalf("rows = %#v, want before Unknown after New Shed", rows)
	}
}

func TestSetupProposalPage_PendingShowsApproveAndDeclineFormsAndRetiredSensors(t *testing.T) {
	proposal := &leaflabapipb.SetupChangeProposal{
		ProposalId: 7,
		Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_ADD_SENSOR_CHIP,
		BoardId:    1,
		State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
		Change: &leaflabapipb.SetupChangeProposal_AddSensorChip{
			AddSensorChip: &leaflabapipb.AddSensorChipRequest{
				BoardId:    1,
				ChipType:   configpb.ChipType_CHIP_TYPE_BH1750,
				I2CAddress: 0x23,
				Sensors:    []*leaflabapipb.ChipSensorName{{Name: "Canopy Light"}},
			},
		},
		RetiredSensors: []*leaflabapipb.SensorToRetire{
			{SensorId: 11, Name: "Old Soil", Need: "name"},
			{SensorId: 12, Name: "", Need: "hardware"},
			{SensorId: 99, Name: "", Need: "capacity"},
		},
	}
	body := renderPage(t, SetupProposalPage(SetupProposalPageData{
		Title:    "Proposed change",
		User:     &components.LayoutData{Title: "Proposed change"},
		Proposal: proposal,
		Context:  setupProposalTestContext(nil),
	}))

	for _, want := range []string{
		"Add a sensor chip",
		"Waiting for your decision",
		`action="/help/setup/changes/7/approve"`,
		`action="/help/setup/changes/7/decline"`,
		`id="setup-proposal-approve"`,
		`id="setup-proposal-decline"`,
		"What will change",
		"On board Old Shed",
		"BH1750 at 0x23",
		"Canopy Light",
		"Sensors this change retires",
		"Old Soil",
		"Its name is needed by this change.",
		"Old Air",
		"Its hardware is needed by this change.",
		"Sensor #99",
		"Its slot capacity is needed by this change.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("pending page missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `id="setup-proposal-setting-off"`) {
		t.Errorf("pending page with setting on shows setting-off notice")
	}
}

func TestSetupProposalPage_DecidedShowsResultAndNoDecisionForms(t *testing.T) {
	cases := []struct {
		name     string
		proposal *leaflabapipb.SetupChangeProposal
		want     []string
	}{
		{
			name: "approved applied",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId: 1,
				Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
				State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED,
				Outcome:    leaflabapipb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_APPLIED,
				Change: &leaflabapipb.SetupChangeProposal_RenameBoard{
					RenameBoard: &leaflabapipb.RenameBoardRequest{BoardId: 1, Name: "New Shed"},
				},
			},
			want: []string{"Applied", "This change was applied to your board."},
		},
		{
			name: "approved waiting on board",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId: 1,
				Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
				State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED,
				Outcome:    leaflabapipb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_WAITING_ON_BOARD,
				Change: &leaflabapipb.SetupChangeProposal_RenameBoard{
					RenameBoard: &leaflabapipb.RenameBoardRequest{BoardId: 1, Name: "New Shed"},
				},
			},
			want: []string{
				"Waiting on the board",
				"LeafLab approved this change and is waiting for the board to apply it. It is not done yet.",
				"The board has not answered yet. Reload this page to check again.",
			},
		},
		{
			name: "refused with reason escaped",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId:    1,
				Kind:          leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
				State:         leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_REFUSED,
				RefusalReason: "Board is offline <b>now</b>",
				Change: &leaflabapipb.SetupChangeProposal_RenameBoard{
					RenameBoard: &leaflabapipb.RenameBoardRequest{BoardId: 1, Name: "New Shed"},
				},
			},
			want: []string{
				"Refused",
				"LeafLab refused this change.",
				"LeafLab's reason: Board is offline &lt;b&gt;now&lt;/b&gt;",
			},
		},
		{
			name: "approved outcome refused with reason",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId:    1,
				Kind:          leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
				State:         leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_APPROVED,
				Outcome:       leaflabapipb.SetupChangeOutcome_SETUP_CHANGE_OUTCOME_REFUSED,
				RefusalReason: "The board rejected the configuration",
				Change: &leaflabapipb.SetupChangeProposal_RenameBoard{
					RenameBoard: &leaflabapipb.RenameBoardRequest{BoardId: 1, Name: "New Shed"},
				},
			},
			want: []string{
				"Refused",
				"LeafLab refused this change when applying it.",
				"LeafLab's reason: The board rejected the configuration",
			},
		},
		{
			name: "declined",
			proposal: &leaflabapipb.SetupChangeProposal{
				ProposalId: 1,
				Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
				State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_DECLINED,
				Change: &leaflabapipb.SetupChangeProposal_RenameBoard{
					RenameBoard: &leaflabapipb.RenameBoardRequest{BoardId: 1, Name: "New Shed"},
				},
			},
			want: []string{"Declined", "No change was made."},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := renderPage(t, SetupProposalPage(SetupProposalPageData{
				Title:    "Proposed change",
				User:     &components.LayoutData{Title: "Proposed change"},
				Proposal: tc.proposal,
				Context:  setupProposalTestContext(nil),
			}))
			for _, want := range tc.want {
				if !strings.Contains(body, want) {
					t.Errorf("decided page missing %q:\n%s", want, body)
				}
			}
			for _, unwanted := range []string{
				`id="setup-proposal-approve"`,
				`id="setup-proposal-decline"`,
				`/help/setup/changes/1/approve`,
				`/help/setup/changes/1/decline`,
			} {
				if strings.Contains(body, unwanted) {
					t.Errorf("decided page still offers %q:\n%s", unwanted, body)
				}
			}
		})
	}
}

func TestSetupProposalPage_SettingOffSaysWhereToAllowAndHidesApprove(t *testing.T) {
	body := renderPage(t, SetupProposalPage(SetupProposalPageData{
		Title: "Proposed change",
		User:  &components.LayoutData{Title: "Proposed change"},
		Proposal: &leaflabapipb.SetupChangeProposal{
			ProposalId: 1,
			Kind:       leaflabapipb.SetupChangeProposalKind_SETUP_CHANGE_PROPOSAL_KIND_RENAME_BOARD,
			State:      leaflabapipb.SetupChangeProposalState_SETUP_CHANGE_PROPOSAL_STATE_PENDING,
			Change: &leaflabapipb.SetupChangeProposal_RenameBoard{
				RenameBoard: &leaflabapipb.RenameBoardRequest{BoardId: 1, Name: "New Shed"},
			},
		},
		Context:    setupProposalTestContext(nil),
		SettingOff: true,
	}))
	for _, want := range []string{
		`id="setup-proposal-setting-off"`,
		`href="/settings"`,
		`Allow the setup agent to change my configuration`,
		`id="setup-proposal-decline"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("setting-off page missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, `id="setup-proposal-approve"`) || strings.Contains(body, `/help/setup/changes/1/approve`) {
		t.Errorf("setting-off page still offers Approve:\n%s", body)
	}
}

func TestSetupProposalPage_LoadErrorHidesDecisionForms(t *testing.T) {
	body := renderPage(t, SetupProposalPage(SetupProposalPageData{
		Title: "Proposed change",
		User:  &components.LayoutData{Title: "Proposed change"},
		Error: "Could not load this change proposal. Try again.",
	}))
	if !strings.Contains(body, "Could not load this change proposal. Try again.") {
		t.Errorf("error page missing error notice:\n%s", body)
	}
	if strings.Contains(body, `id="setup-proposal-approve"`) || strings.Contains(body, `id="setup-proposal-decline"`) {
		t.Errorf("error page offers decision forms:\n%s", body)
	}
}
