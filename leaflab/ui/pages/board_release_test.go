package pages

import (
	"strings"
	"testing"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestBoardDetail_ReleaseZoneIsOwnerOnlyAndWarns(t *testing.T) {
	for _, owned := range []bool{true, false} {
		body := renderPage(t, BoardDetail(layoutData(), BoardPageData{
			Tab:    TabEdit,
			Detail: &leaflabapipb.GetBoardDetailResponse{BoardId: 7, DeviceId: "dev", OwnedByCaller: owned},
		}))
		for _, want := range []string{`action="/boards/7/release"`, "may keep reporting for up to 24 hours"} {
			if strings.Contains(body, want) != owned {
				t.Errorf("owned=%v: contains %q = %v", owned, want, !owned)
			}
		}
	}
}

// TestBoardDetail_ReleaseZoneNamesOwnershipLossAndExport proves the owner's
// release confirmation says what is lost and passed on, points to export,
// and does not claim the outgoing owner was told.
func TestBoardDetail_ReleaseZoneNamesOwnershipLossAndExport(t *testing.T) {
	body := renderPage(t, BoardDetail(layoutData(), BoardPageData{
		Tab:    TabEdit,
		Detail: &leaflabapipb.GetBoardDetailResponse{BoardId: 7, DeviceId: "dev", OwnedByCaller: true},
	}))
	for _, want := range []string{"past readings", "board name", "export", "Sensor names pass to the next owner", `href="/notebooks"`} {
		if !strings.Contains(body, want) {
			t.Errorf("release zone missing %q", want)
		}
	}
	for _, banned := range []string{"owner was informed", "owner has been informed", "owner was notified", "owner has been notified"} {
		if strings.Contains(body, banned) {
			t.Errorf("release zone must not claim %q", banned)
		}
	}
}

// A board that has not reported its build says the status appears after it next connects.
func TestBoardHistory_NotReportedSaysStatusAppearsAfterConnect(t *testing.T) {
	page := view(TabHistory, boardDetailResp(7, "leaflab-aaaaaaaaaaaa", "", true, nil, nil))
	body := renderPage(t, BoardDetail(layoutData(), page))

	if !strings.Contains(body, "has not yet reported its build") {
		t.Fatalf("not-reported notice missing")
	}
	if !strings.Contains(body, "firmware status appears after the board next connects") {
		t.Errorf("status-appears sentence missing")
	}
}
