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
