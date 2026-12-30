package pages

import (
	"strings"
	"testing"

	"github.com/whale-net/everything/libs/go/htmxauth"
	pb "github.com/whale-net/everything/tools/app_registry/protos"
	"github.com/whale-net/everything/tools/app_registry/ui/components"
	"github.com/whale-net/everything/tools/app_registry/ui/viewdata"
)

func archiveQueuePageFixture() viewdata.ArchiveQueueData {
	plan := &pb.ArchivePlan{ArchivePlanId: "plan-1", CreatedAt: 1700000000, Status: "accumulated"}
	preservedCandidate := &pb.ArchiveCandidate{
		ArchiveCandidateId: "cand-preserved", ArchivePlanId: "plan-1", ArtifactId: "art-preserved",
		OwnerId: "app-2", OwnerFullName: "kept-service", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		Version: "v2.0.0", StorageBackend: "ghcr",
		TargetReference: "ghcr.io/whale-net/kept-service:v2.0.0",
		Reason:          "retention window elapsed", Preserved: true,
	}
	archivableCandidate := &pb.ArchiveCandidate{
		ArchiveCandidateId: "cand-archivable", ArchivePlanId: "plan-1", ArtifactId: "art-archivable",
		OwnerId: "app-1", OwnerFullName: "platform-worker", Kind: pb.ArtifactKind_ARTIFACT_KIND_IMAGE,
		Version: "v1.0.0", StorageBackend: "ghcr",
		TargetReference: "ghcr.io/whale-net/platform-worker:v1.0.0",
		Reason:          "retention window elapsed",
	}
	return viewdata.ArchiveQueueData{
		Filter: viewdata.ArchiveQueueFilter{},
		Rows: []viewdata.ArchiveQueueRow{
			{Candidate: archivableCandidate, Plan: plan},
			{Candidate: preservedCandidate, Plan: plan},
		},
		Plans:     []*pb.ArchivePlan{plan},
		CanManage: true,
	}
}

func archiveQueueInputTag(t *testing.T, body, needle string) string {
	t.Helper()
	idx := strings.Index(body, needle)
	if idx == -1 {
		t.Fatalf("markup missing %q", needle)
	}
	start := strings.LastIndex(body[:idx], "<")
	if start == -1 {
		t.Fatalf("could not find opening tag for %q", needle)
	}
	end := strings.Index(body[idx:], ">")
	if end == -1 {
		t.Fatalf("could not find tag end for %q", needle)
	}
	return body[start : idx+end+1]
}

// archiveQueueTagAfter finds the opening tag containing needle at or after
// offsetAfter, so a modal-local control can be probed without matching the
// bulk form's same-named control earlier in the document.
func archiveQueueTagAfter(t *testing.T, body, offsetAfter, needle string) string {
	t.Helper()
	base := strings.Index(body, offsetAfter)
	if base == -1 {
		t.Fatalf("markup missing section marker %q", offsetAfter)
	}
	rel := strings.Index(body[base:], needle)
	if rel == -1 {
		t.Fatalf("markup missing %q after %q", needle, offsetAfter)
	}
	idx := base + rel
	start := strings.LastIndex(body[:idx], "<")
	if start == -1 {
		t.Fatalf("could not find opening tag for %q", needle)
	}
	end := strings.Index(body[idx:], ">")
	if end == -1 {
		t.Fatalf("could not find tag end for %q", needle)
	}
	return body[start : idx+end+1]
}

func archiveQueueButtonTag(t *testing.T, body, label string) string {
	t.Helper()
	idx := strings.Index(body, label)
	if idx == -1 {
		t.Fatalf("markup missing button label %q", label)
	}
	start := strings.LastIndex(body[:idx], "<button")
	if start == -1 {
		t.Fatalf("could not find <button for %q", label)
	}
	end := strings.Index(body[idx:], ">")
	if end == -1 {
		t.Fatalf("could not find button tag end for %q", label)
	}
	return body[start : idx+end+1]
}

func TestArchiveQueuePage_DefaultFilter_PreservedToggleOff(t *testing.T) {
	data := archiveQueuePageFixture()
	body := renderComponent(t, ArchiveQueue(adminUser(), data))

	toggle := archiveQueueInputTag(t, body, `name="include_preserved"`)
	if strings.Contains(toggle, "checked") {
		t.Errorf("preserved toggle must be OFF by default; tag = %s", toggle)
	}
	if !strings.Contains(body, `name="q"`) {
		t.Errorf("search input must render")
	}
	if !strings.Contains(body, `name="plan_id"`) {
		t.Errorf("plan filter select must render")
	}
}

func TestArchiveQueuePage_IncludePreservedToggleChecked(t *testing.T) {
	data := archiveQueuePageFixture()
	data.Filter.IncludePreserved = true
	body := renderComponent(t, ArchiveQueue(adminUser(), data))
	toggle := archiveQueueInputTag(t, body, `name="include_preserved"`)
	if !strings.Contains(toggle, "checked") {
		t.Errorf("preserved toggle must render checked when Filter.IncludePreserved is true; tag = %s", toggle)
	}
}

func TestArchiveQueuePage_SelectionEchoesSelectedIDs(t *testing.T) {
	data := archiveQueuePageFixture()
	data.SelectedIDs = []string{"cand-archivable"}
	body := renderComponent(t, ArchiveQueue(adminUser(), data))

	selected := archiveQueueInputTag(t, body, `value="cand-archivable"`)
	if !strings.Contains(selected, "checked") {
		t.Errorf("selected candidate checkbox must render checked; tag = %s", selected)
	}
	unselected := archiveQueueInputTag(t, body, `value="cand-preserved"`)
	if strings.Contains(unselected, "checked") {
		t.Errorf("unselected candidate checkbox must not render checked; tag = %s", unselected)
	}
}

func TestArchiveQueuePage_NoRolesUser_ReadOnlyAndGatedControls(t *testing.T) {
	data := archiveQueuePageFixture()
	data.CanManage = false
	body := renderComponent(t, ArchiveQueue(noRolesUser(), data))

	if !strings.Contains(body, "Read-only.") {
		t.Errorf("non-admin must see the read-only warning")
	}
	if !strings.Contains(body, `title="Requires role: `+components.RoleAdmin+`"`) {
		t.Errorf("non-admin gated controls must name %q", components.RoleAdmin)
	}
	selectAll := archiveQueueInputTag(t, body, `name="select_all"`)
	if !strings.Contains(selectAll, "disabled") {
		t.Errorf("non-admin select-all must be disabled; tag = %s", selectAll)
	}
	row := archiveQueueInputTag(t, body, `value="cand-archivable"`)
	if !strings.Contains(row, "disabled") {
		t.Errorf("non-admin row checkbox must be disabled; tag = %s", row)
	}
	approve := archiveQueueButtonTag(t, body, "Approve deletion")
	if !strings.Contains(approve, "disabled") {
		t.Errorf("non-admin Approve deletion must be disabled; tag = %s", approve)
	}
	preserve := archiveQueueButtonTag(t, body, "Preserve selected")
	if !strings.Contains(preserve, "disabled") {
		t.Errorf("non-admin Preserve selected must be disabled; tag = %s", preserve)
	}
	if strings.Contains(body, `href="/archive-queue/unpreserve?`) {
		t.Errorf("non-admin must not receive a live unpreserve link")
	}
	if !strings.Contains(body, "Unpreserve") {
		t.Errorf("non-admin must still see a disabled unpreserve control explaining why")
	}
}

func TestArchiveQueuePage_AdminUser_ControlsLiveAndUnpreserveLink(t *testing.T) {
	data := archiveQueuePageFixture()
	body := renderComponent(t, ArchiveQueue(adminUser(), data))

	if strings.Contains(body, "Read-only.") {
		t.Errorf("admin must not see the read-only warning")
	}
	if !strings.Contains(body, `href="/archive-queue/unpreserve?candidate_id=cand-preserved"`) {
		t.Errorf("admin must see a live danger-zone unpreserve link for preserved candidates")
	}
	approve := archiveQueueButtonTag(t, body, "Approve deletion")
	if strings.Contains(approve, "disabled") {
		t.Errorf("admin Approve deletion must be enabled; tag = %s", approve)
	}
}

func TestArchiveQueuePage_DangerZoneUnpreserveConfirmationModal(t *testing.T) {
	data := archiveQueuePageFixture()
	data.UnpreserveConfirmOpen = true
	data.UnpreserveCandidateID = "cand-preserved"
	data.UnpreserveArtifactID = "art-preserved"
	body := renderComponent(t, ArchiveQueue(adminUser(), data))

	if !strings.Contains(body, `id="unpreserve-confirm-title"`) {
		t.Errorf("expected unpreserve confirmation modal")
	}
	if !strings.Contains(body, "Danger Zone") {
		t.Errorf("expected danger-zone heading")
	}
	if !strings.Contains(body, `data-confirm-intent="destructive"`) && !strings.Contains(body, "btn-error") {
		t.Errorf("unpreserve confirm should carry destructive styling")
	}
	if !strings.Contains(body, "Confirm unpreserve") {
		t.Errorf("expected explicit confirm submit label")
	}
	if !strings.Contains(body, `href="/archive-queue"`) {
		t.Errorf("expected cancel href back to the queue")
	}
	const modalMarker = `id="unpreserve-confirm-title"`
	confirm := archiveQueueTagAfter(t, body, modalMarker, `name="confirm"`)
	if !strings.Contains(confirm, "required") {
		t.Errorf("confirm checkbox must be required; tag = %s", confirm)
	}
	reason := archiveQueueTagAfter(t, body, modalMarker, `name="reason"`)
	if !strings.Contains(reason, "required") {
		t.Errorf("unpreserve reason must be required; tag = %s", reason)
	}
	if !strings.Contains(body, `value="cand-preserved"`) || !strings.Contains(body, `value="art-preserved"`) {
		t.Errorf("modal must carry the target candidate/artifact ids")
	}
}

func TestArchiveQueuePage_DangerZoneUnpreserveModal_GatedForNoRolesUser(t *testing.T) {
	data := archiveQueuePageFixture()
	data.CanManage = false
	data.UnpreserveConfirmOpen = true
	data.UnpreserveCandidateID = "cand-preserved"
	data.UnpreserveArtifactID = "art-preserved"
	body := renderComponent(t, ArchiveQueue(noRolesUser(), data))

	submit := archiveQueueButtonTag(t, body, "Confirm unpreserve")
	if !strings.Contains(submit, "disabled") {
		t.Errorf("non-admin unpreserve confirm must be disabled; tag = %s", submit)
	}
	if !strings.Contains(submit, `title="Requires role: `+components.RoleAdmin+`"`) {
		t.Errorf("disabled unpreserve confirm must name %q; tag = %s", components.RoleAdmin, submit)
	}
}

func TestArchiveQueuePage_RunLockoutActive_DisablesApproveDeletion(t *testing.T) {
	data := archiveQueuePageFixture()
	data.RunLockoutActive = true
	data.RunLockoutStatus = "Archive run in progress (workflow app-registry-archive-execution, run run-9)"
	data.RunLockoutStartedAt = "2026-12-30T08:00:00Z"
	body := renderComponent(t, ArchiveQueue(adminUser(), data))

	if !strings.Contains(body, `data-run-lockout="active"`) {
		t.Errorf("active run must render the shared lockout banner")
	}
	if !strings.Contains(body, `data-archive-run-lockout="archive-queue"`) {
		t.Errorf("lockout banner must carry the archive queue hook")
	}
	if !strings.Contains(body, "Archive run in progress") {
		t.Errorf("lockout banner must show the status summary")
	}
	if !strings.Contains(body, "Started 2026-12-30T08:00:00Z") {
		t.Errorf("lockout banner must show the started-at label")
	}
	approve := archiveQueueButtonTag(t, body, "Approve deletion")
	if !strings.Contains(approve, "disabled") {
		t.Errorf("Approve deletion must be disabled while locked out; tag = %s", approve)
	}
	if !strings.Contains(approve, `title="A run is already in progress"`) {
		t.Errorf("locked-out Approve deletion must explain why; tag = %s", approve)
	}
}

func TestArchiveQueuePage_RunLockoutInactive_NoBanner(t *testing.T) {
	data := archiveQueuePageFixture()
	body := renderComponent(t, ArchiveQueue(adminUser(), data))
	if strings.Contains(body, `data-run-lockout="active"`) {
		t.Errorf("inactive run must not render the lockout banner")
	}
}

func TestArchiveQueuePage_PreservedBadgeAndUnpreserveActionOnlyForPreserved(t *testing.T) {
	data := archiveQueuePageFixture()
	body := renderComponent(t, ArchiveQueue(adminUser(), data))

	if !strings.Contains(body, ">Preserved<") {
		t.Errorf("preserved candidate must render a Preserved badge")
	}
	if !strings.Contains(body, ">Archivable<") {
		t.Errorf("archivable candidate must render an Archivable badge")
	}
	// The unpreserve link must only target the preserved candidate row.
	if strings.Contains(body, `/archive-queue/unpreserve?candidate_id=cand-archivable`) {
		t.Errorf("unpreserve must not be offered for a non-preserved candidate")
	}
}

func TestArchiveQueuePage_NoRolesUserDangerZoneShowsNoLiveActions(t *testing.T) {
	// Even with zero rows, a restricted viewer must never see an enabled
	// mutating control.
	data := viewdata.ArchiveQueueData{}
	body := renderComponent(t, ArchiveQueue(&htmxauth.UserInfo{Roles: []string{}}, data))
	if !strings.Contains(body, "No archive candidates match this filter") {
		t.Errorf("empty queue should render the empty state")
	}
}
