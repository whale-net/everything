package pages

import (
	"strings"
	"testing"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

func TestBoards_NeedsApprovalBadge(t *testing.T) {
	boards := []*leaflabapipb.BoardWithState{
		{BoardId: 1, DeviceId: "leaflab-aaaaaaaaaaaa", OwnedByCaller: true, NeedsFirmwareApproval: true},
		{BoardId: 2, DeviceId: "leaflab-bbbbbbbbbbbb", OwnedByCaller: true},
	}
	body := renderPage(t, Boards(layoutData(), boards, nil))
	if n := strings.Count(body, "Needs approval to keep working"); n != 1 {
		t.Errorf("notice count = %d, want 1 in %q", n, body)
	}
}
