package main

import (
	"strings"
	"testing"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

const needsApprovalNotice = "Needs approval to keep working"

func TestBoardFirmwarePanel_NeedsApproval(t *testing.T) {
	f := newFirmwareAPIFake(true)
	f.status.ApprovalNeededRelease = firmwareRelease(3, 43)
	panel := firmwarePanel(t, firmwarePage(t, f, ""))
	assertContains(t, panel, needsApprovalNotice, `hx-post="/boards/7/firmware/approve"`,
		`name="release_id" value="3"`, "Approve build 43", "Approve build 42")
	// The needed release is offered once, and is the only primary action.
	if n := strings.Count(panel, "Approve build 43"); n != 1 {
		t.Errorf("Approve build 43 count = %d, want 1", n)
	}
	if n := strings.Count(panel, "btn-primary"); n != 1 {
		t.Errorf("btn-primary count = %d, want 1", n)
	}
	if strings.Index(panel, needsApprovalNotice) > strings.Index(panel, "Approve build 43") {
		t.Errorf("notice does not precede its approve action: %q", panel)
	}
}

func TestBoardFirmwarePanel_NeedsApprovalOnlyRelease(t *testing.T) {
	f := newFirmwareAPIFake(true)
	f.status.ApprovableReleases = []*leaflabapipb.FirmwareRelease{firmwareRelease(3, 43)}
	f.status.ApprovalNeededRelease = firmwareRelease(3, 43)
	panel := firmwarePanel(t, firmwarePage(t, f, ""))
	assertContains(t, panel, needsApprovalNotice, "Approve build 43")
	assertNotContains(t, panel, "No newer release to approve")
}

func TestBoardFirmwarePanel_NoNeedsApprovalNotice(t *testing.T) {
	panel := firmwarePanel(t, firmwarePage(t, newFirmwareAPIFake(true), ""))
	assertNotContains(t, panel, needsApprovalNotice)
}
