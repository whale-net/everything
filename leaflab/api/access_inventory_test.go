package main

// The API access-rule registry: one entry per LeafLabAPI method, copied from
// the access inventory (NFRs fc47ddb6 and 7b8eb3b6). TestAccessInventory_
// EveryMethodDeclared fails when a method has no rule or a rule has no method.

import (
	"sort"
	"strings"
	"testing"

	pb "github.com/whale-net/everything/leaflab/api/proto"
)

const (
	apiRuleCurrent        = "current"
	apiRuleHistory        = "history"
	apiRuleBoardWrite     = "board-write"
	apiRuleOwnershipWrite = "ownership-write"
)

// apiSharedRule declares how one API method treats content another owner has
// shared with the caller, across the friend board share, the help-run
// household board share and the view-only household location share. Every
// method must name one so a method cannot add a read or write path with no
// declared shared-content rule.
type apiSharedRule string

const (
	// apiSharedOptInRead: own-only by default with shared_left_out, and
	// include_shared or a named item adds shared content naming its owner.
	apiSharedOptInRead apiSharedRule = "own-only default with shared_left_out; include_shared or named item adds shared content naming its owner: household member gets a shared board as its owner does and shared locations with the owner's sensors in them, friend view-limited board rows, location viewer the shared locations and the owner's sensors in them; former member, former grantee and unrelated get nothing"
	// apiSharedNamedRead: naming a shared board or sensor gives each caller
	// their declared shared answer; former member, former grantee and unrelated
	// get NotFound.
	apiSharedNamedRead apiSharedRule = "named shared board or sensor: current household member reads a shared board as its owner does and a location viewer a sensor in a shared location view-limited with location names; active friend gets the view-limited board answer; former member, former grantee and unrelated get NotFound"
	// apiSharedMemberRead: a named shared board's owner-level history or setup
	// reads are open to a current household member; everyone else is refused.
	apiSharedMemberRead apiSharedRule = "named shared board or its sensors: current household member reads it as the owner does within the current ownership (board change log, configuration, wiring history, sensor changes, firmware status and history); location viewer, friend, former member, former grantee and unrelated refused as unknown or not found"
	// apiSharedPublic: the shared catalog every signed-in caller sees alike.
	apiSharedPublic apiSharedRule = "shared catalog; every signed-in caller sees the same and no private owner data"
	// apiSharedShares: the caller's own share records in both directions.
	apiSharedShares apiSharedRule = "caller's own friend and household board and location share records in both directions; a member sees the household shares with them and by them, an active friend sees shares with them, former member, former grantee and unrelated see none"
	// apiSharedCallerOwn: the caller's own account or items only.
	apiSharedCallerOwn apiSharedRule = "caller's own account or items only; shared grants add nothing and no other owner's data is returned"
	// apiSharedOwnerOnly: shared content grants no access to another owner's thing.
	apiSharedOwnerOnly apiSharedRule = "shared content grants no access: owner sees its item and household member, location viewer, friend, former member, former grantee or unrelated caller gets no other owner's data"
	// apiSharedHouseholdOwn: households and invitations belong to their caller.
	apiSharedHouseholdOwn apiSharedRule = "caller's own household, membership and invitations only; being another owner's household member shares none of that owner's boards or locations and a second household or re-invite is refused; former member, former grantee and unrelated see nothing of the owner's"
	// apiSharedRoleOnly: access depends on the caller's own role, never sharing.
	apiSharedRoleOnly apiSharedRule = "access depends on the caller's own role only; shared grants add nothing"
	// apiSharedMinimal: ownership check only, with a name shown only to the owner.
	apiSharedMinimal apiSharedRule = "ownership check only: owner sees its name, non-owner sees the board exists without its name"
	// apiSharedMemberWrite: the M17-07 change set on a named shared board. A
	// current household member may change it (rename, sensors, config push,
	// placement in the owner's shared locations) and is logged as the member;
	// friend, location-only viewer, former member, former grantee and unrelated
	// are refused.
	apiSharedMemberWrite apiSharedRule = "named shared board: current household member may change it (rename board and sensors, retire/undo retire, config push, placement in the owner's shared locations) and is logged as the member; location viewer, friend, former member, former grantee and unrelated refused"
	// apiSharedOwnerOnlyRefusal: the household grant covers the item but this
	// action belongs to the owner, so a member is told so and nothing is written.
	apiSharedOwnerOnlyRefusal apiSharedRule = "action belongs to the owner: current household member refused with the belongs-to-the-owner message and nothing written; location viewer, friend, former member, former grantee and unrelated refused"

	apiSupportServed     = "served"
	apiSupportRefused    = "refused"
	apiSupportUnaffected = "unaffected"
)

// apiAccessRule is the declared access rule for one LeafLabAPI method.
// Group is the caller class the rule is grouped under; Target is the
// inventory outcome (the text after "=>") for that method; Shared is the
// declared rule for content another owner has shared with the caller; Support
// is what an honoured support-access request does on that method.
type apiAccessRule struct {
	Group   string
	Target  string
	Shared  apiSharedRule
	Support string
}

var apiAccessRules = map[string]apiAccessRule{
	// current
	"ListBoards":               {apiRuleCurrent, "ANY: all ids and device ids; CRED: OWN", apiSharedOptInRead, apiSupportServed},
	"ListBoardsWithState":      {apiRuleCurrent, "ANY: every board with name, state, last reading, location, owner; CRED: OWN", apiSharedOptInRead, apiSupportServed},
	"GetBoardDetail":           {apiRuleCurrent, "ANY: any board with owner contact, sensors, latest readings; CRED: OWN", apiSharedNamedRead, apiSupportServed},
	"ListBoardChanges":         {apiRuleHistory, "board owner or current household member; friend, location-only viewer and unrelated get NotFound", apiSharedMemberRead, apiSupportServed},
	"ListSensors":              {apiRuleCurrent, "ANY: all sensors with board and location; CRED: OWN", apiSharedOptInRead, apiSupportServed},
	"ListSensorTypes":          {apiRuleCurrent, "ANY: types in use by anyone; CRED: types of own sensors", apiSharedOptInRead, apiSupportServed},
	"GetRegionTree":            {apiRuleCurrent, "OWN: own locations and own sensor counts; include_shared or a named shared root adds household location shares with access levels and sensor counts", apiSharedOptInRead, apiSupportServed},
	"ListOwnedBoards":          {apiRuleCurrent, "unchanged (admin only; CRED refused)", apiSharedRoleOnly, apiSupportRefused},
	"ListUsers":                {apiRuleCurrent, "unchanged (admin only; CRED refused)", apiSharedRoleOnly, apiSupportRefused},
	"GetUserSettings":          {apiRuleCurrent, "unchanged (own zone; CRED refused)", apiSharedCallerOwn, apiSupportRefused},
	"GetSetupAgentSettings":    {apiRuleCurrent, "unchanged (own setup-agent change setting; CRED refused)", apiSharedCallerOwn, apiSupportRefused},
	"GetSetupChangeProposal":   {apiRuleCurrent, "own change proposal; CRED refused", apiSharedOwnerOnly, apiSupportRefused},
	"ListSetupChangeProposals": {apiRuleCurrent, "own change proposals; CRED refused", apiSharedCallerOwn, apiSupportRefused},
	"ListChipTypes":            {apiRuleCurrent, "shared chip catalog", apiSharedPublic, apiSupportUnaffected},
	"GetBrowserFlashRelease":   {apiRuleCurrent, "shared firmware build; CRED refused", apiSharedPublic, apiSupportUnaffected},
	"GetBrowserFlashPart":      {apiRuleCurrent, "shared firmware image bytes; CRED refused", apiSharedPublic, apiSupportUnaffected},

	// Board sharing (M15-04)
	"ShareBoard":    {apiRuleOwnershipWrite, "board owner, web sign-in only, exact verified email; no CRED; a household member gets the belongs-to-the-owner refusal", apiSharedOwnerOnlyRefusal, apiSupportRefused},
	"EndBoardShare": {apiRuleOwnershipWrite, "board owner or recipient, web sign-in only; no CRED; a household member gets the belongs-to-the-owner refusal", apiSharedOwnerOnlyRefusal, apiSupportRefused},
	"ListShares":    {apiRuleCurrent, "both directions of caller's friend and household board and location shares; CRED allowed", apiSharedShares, apiSupportRefused},

	// Household shares (M17-04)
	"ShareWithHousehold": {apiRuleOwnershipWrite, "board or location owner, caller's own household, web sign-in only; no CRED; a household member gets the belongs-to-the-owner refusal", apiSharedOwnerOnlyRefusal, apiSupportRefused},
	"EndHouseholdShare":  {apiRuleOwnershipWrite, "owner withdraws a household share of their board or location, web sign-in only; no CRED; a household member gets the belongs-to-the-owner refusal", apiSharedOwnerOnlyRefusal, apiSupportRefused},

	// Households (M17-02)
	"GetHousehold":        {apiRuleCurrent, "caller's own household, members and manager, or invitee's own invitation; web sign-in only, no CRED", apiSharedHouseholdOwn, apiSupportRefused},
	"CreateHousehold":     {apiRuleOwnershipWrite, "signed-in web user, one household each; no CRED", apiSharedHouseholdOwn, apiSupportRefused},
	"InviteToHousehold":   {apiRuleOwnershipWrite, "household manager, exact verified email; no CRED", apiSharedHouseholdOwn, apiSupportRefused},
	"RespondToInvitation": {apiRuleOwnershipWrite, "invitee's own invitation, web sign-in only; no CRED", apiSharedHouseholdOwn, apiSupportRefused},
	"RemoveMember":        {apiRuleOwnershipWrite, "household manager only, web sign-in only; no CRED", apiSharedHouseholdOwn, apiSupportRefused},
	"CancelInvitation":    {apiRuleOwnershipWrite, "household manager only, web sign-in only; no CRED", apiSharedHouseholdOwn, apiSupportRefused},
	"LeaveHousehold":      {apiRuleOwnershipWrite, "member only; manager leaving dissolves the household; web sign-in only; no CRED", apiSharedHouseholdOwn, apiSupportRefused},

	// history
	"GetSensorReadingHistory": {apiRuleHistory, "OWN; CRED refused", apiSharedNamedRead, apiSupportServed},
	"GetDeviceConfig":         {apiRuleHistory, "board owner or current household member, CRED refused", apiSharedMemberRead, apiSupportServed},
	"QueryReadings":           {apiRuleHistory, "OWN; CRED refused", apiSharedOptInRead, apiSupportServed},
	"ExportReadings":          {apiRuleHistory, "OWN; CRED refused", apiSharedOptInRead, apiSupportRefused},
	"GetSensorWiringHistory":  {apiRuleHistory, "board owner or current household member; CRED: OWN", apiSharedMemberRead, apiSupportServed},
	"ListSensorChanges":       {apiRuleHistory, "board owner or current household member; CRED: OWN", apiSharedMemberRead, apiSupportServed},
	"GetSensorChange":         {apiRuleHistory, "board owner or current household member; CRED: OWN", apiSharedMemberRead, apiSupportServed},
	"GetBoardSensorTimeline":  {apiRuleHistory, "board owner, current household member or active friend; CRED refused", apiSharedNamedRead, apiSupportServed},
	"GetBoardFirmwareStatus":  {apiRuleHistory, "board owner or current household member, report from current ownership only, else not reported", apiSharedMemberRead, apiSupportServed},
	"GetBoardFirmwareHistory": {apiRuleHistory, "board owner or current household member, within history window; CRED refused", apiSharedMemberRead, apiSupportServed},
	"GetEnrolmentCodeStatus":  {apiRuleHistory, "board only while owned", apiSharedOwnerOnly, apiSupportRefused},
	"CheckBrowserFlashBoard":  {apiRuleHistory, "ANY: ownership, name if unowned or own; CRED: name only if own; household member refused before any flash", apiSharedOwnerOnlyRefusal, apiSupportUnaffected},
	"GetBrowserFlashCheckIn":  {apiRuleHistory, "ANY: build and time for unowned or own; CRED: own only", apiSharedOwnerOnly, apiSupportUnaffected},

	// board-write: the M17-07 change set a household member may also take
	"PushDeviceConfig": {apiRuleBoardWrite, "board owner or current household member (incl. CRED); log under the caller", apiSharedMemberWrite, apiSupportRefused},
	"AddSensorChip":    {apiRuleBoardWrite, "board owner or current household member (incl. CRED)", apiSharedMemberWrite, apiSupportRefused},
	"RewireChip":       {apiRuleBoardWrite, "board owner or current household member (incl. CRED)", apiSharedMemberWrite, apiSupportRefused},
	"RenameSensor":     {apiRuleBoardWrite, "board owner or current household member (incl. CRED)", apiSharedMemberWrite, apiSupportRefused},
	"RetireSensor":     {apiRuleBoardWrite, "board owner or current household member (incl. CRED)", apiSharedMemberWrite, apiSupportRefused},
	"RenameBoard":      {apiRuleBoardWrite, "board owner or current household member (incl. CRED)", apiSharedMemberWrite, apiSupportRefused},
	"PlaceSensor":      {apiRuleBoardWrite, "own location, or a household member into the owner's shared locations only", apiSharedMemberWrite, apiSupportRefused},
	"SetBoardRegion":   {apiRuleBoardWrite, "own location, or a household member into the owner's shared locations only", apiSharedMemberWrite, apiSupportRefused},
	"CreateRegion":     {apiRuleBoardWrite, "under own location only; household member refused with the belongs-to-the-owner message", apiSharedOwnerOnlyRefusal, apiSupportRefused},
	"RenameRegion":     {apiRuleBoardWrite, "owner only, own parent; household member refused with the belongs-to-the-owner message", apiSharedOwnerOnlyRefusal, apiSupportRefused},
	"ReparentRegion":   {apiRuleBoardWrite, "owner only, own parent; household member refused with the belongs-to-the-owner message", apiSharedOwnerOnlyRefusal, apiSupportRefused},

	// ownership-write
	"CreateEnrolmentCode":     {apiRuleOwnershipWrite, "unchanged (any user, incl. CRED)", apiSharedCallerOwn, apiSupportRefused},
	"CreateRepairCode":        {apiRuleOwnershipWrite, "board owner, incl. CRED; household member refused with the belongs-to-the-owner message", apiSharedOwnerOnlyRefusal, apiSupportRefused},
	"RequestDevUpload":        {apiRuleOwnershipWrite, "board owner, incl. CRED; household member refused with the belongs-to-the-owner message", apiSharedOwnerOnlyRefusal, apiSupportRefused},
	"QueueDevOffer":           {apiRuleOwnershipWrite, "board owner, incl. CRED; household member refused with the belongs-to-the-owner message", apiSharedOwnerOnlyRefusal, apiSupportRefused},
	"ApproveRelease":          {apiRuleOwnershipWrite, "board owner, no CRED; needs a firmware report from the current ownership; household member refused with the belongs-to-the-owner message", apiSharedOwnerOnlyRefusal, apiSupportRefused},
	"ReleaseBoard":            {apiRuleOwnershipWrite, "board owner, no CRED; household member refused with the belongs-to-the-owner message", apiSharedOwnerOnlyRefusal, apiSupportRefused},
	"ReassignBoardOwner":      {apiRuleOwnershipWrite, "admin, no CRED; also clears the board name", apiSharedRoleOnly, apiSupportRefused},
	"ClearBoardOwner":         {apiRuleOwnershipWrite, "unchanged (admin, no CRED)", apiSharedRoleOnly, apiSupportRefused},
	"SetUserTimeZone":         {apiRuleOwnershipWrite, "unchanged (self, no CRED)", apiSharedCallerOwn, apiSupportRefused},
	"SetSetupAgentChanges":    {apiRuleOwnershipWrite, "unchanged (self, no CRED)", apiSharedCallerOwn, apiSupportRefused},
	"ProposeSetupChange":      {apiRuleBoardWrite, "caller proposes own or household-shared board change; no CRED", apiSharedMemberWrite, apiSupportRefused},
	"ApproveSetupChange":      {apiRuleOwnershipWrite, "proposing user's web UI token only, applies as the proposer and is logged as the member for a shared board; no CRED", apiSharedMemberWrite, apiSupportRefused},
	"DeclineSetupChange":      {apiRuleOwnershipWrite, "proposing user's web UI token only; no CRED", apiSharedOwnerOnly, apiSupportRefused},
	"ImportFirmwareRelease":   {apiRuleOwnershipWrite, "unchanged (release identity, no CRED)", apiSharedRoleOnly, apiSupportRefused},
	"WithdrawFirmwareRelease": {apiRuleOwnershipWrite, "unchanged (release identity or admin, no CRED)", apiSharedRoleOnly, apiSupportRefused},

	// Support access (M16)
	"StartSupportAccess":     {apiRuleOwnershipWrite, "admin, web sign-in only; no CRED", apiSharedRoleOnly, apiSupportUnaffected},
	"EndSupportAccess":       {apiRuleOwnershipWrite, "admin, web sign-in only; no CRED", apiSharedRoleOnly, apiSupportUnaffected},
	"GetActiveSupportAccess": {apiRuleCurrent, "admin, own active access; web sign-in only; no CRED", apiSharedRoleOnly, apiSupportUnaffected},
	"FindSupportUsers":       {apiRuleCurrent, "admin, matching users only; web sign-in only; no CRED", apiSharedRoleOnly, apiSupportUnaffected},
	"ListSupportTrail":       {apiRuleCurrent, "target user's own trail only; web sign-in only; no CRED", apiSharedRoleOnly, apiSupportUnaffected},
	"GetSupportNotice":       {apiRuleCurrent, "target user's own notice only; web sign-in only; no CRED", apiSharedRoleOnly, apiSupportUnaffected},
	"MarkSupportTrailOpened": {apiRuleOwnershipWrite, "target user's own trail only; web sign-in only; no CRED", apiSharedRoleOnly, apiSupportUnaffected},
}

// apiReflectionServices are the only non-LeafLabAPI services allowed: gRPC
// reflection, unauthenticated and schema only.
var apiReflectionServices = map[string]bool{
	"grpc.reflection.v1.ServerReflection":      true,
	"grpc.reflection.v1alpha.ServerReflection": true,
}

var apiRuleGroups = map[string]bool{
	apiRuleCurrent:        true,
	apiRuleHistory:        true,
	apiRuleBoardWrite:     true,
	apiRuleOwnershipWrite: true,
}

func TestAccessInventory_EveryMethodDeclared(t *testing.T) {
	sharedRules := map[apiSharedRule]bool{
		apiSharedOptInRead:        true,
		apiSharedNamedRead:        true,
		apiSharedPublic:           true,
		apiSharedShares:           true,
		apiSharedCallerOwn:        true,
		apiSharedOwnerOnly:        true,
		apiSharedRoleOnly:         true,
		apiSharedMinimal:          true,
		apiSharedMemberRead:       true,
		apiSharedMemberWrite:      true,
		apiSharedOwnerOnlyRefusal: true,
		apiSharedHouseholdOwn:     true,
	}
	supportRules := map[string]bool{
		apiSupportServed:     true,
		apiSupportRefused:    true,
		apiSupportUnaffected: true,
	}
	srv := newGRPCServer(&pb.UnimplementedLeafLabAPIServer{}, nil, nil, nil, "", nil)
	defer srv.Stop()

	services := srv.GetServiceInfo()
	const leafLabService = "leaflab.api.v1.LeafLabAPI"
	info, ok := services[leafLabService]
	if !ok {
		t.Fatalf("service %s is not registered", leafLabService)
	}

	registered := map[string]bool{}
	for _, m := range info.Methods {
		registered[m.Name] = true
		if _, declared := apiAccessRules[m.Name]; !declared {
			t.Errorf("method %s has no access rule in apiAccessRules", m.Name)
		}
	}
	var stale []string
	for name := range apiAccessRules {
		if !registered[name] {
			stale = append(stale, name)
		}
	}
	sort.Strings(stale)
	for _, name := range stale {
		t.Errorf("access rule %s has no registered method", name)
	}

	for name, rule := range apiAccessRules {
		if !apiRuleGroups[rule.Group] {
			t.Errorf("access rule %s has unknown group %q", name, rule.Group)
		}
		if strings.TrimSpace(rule.Target) == "" {
			t.Errorf("access rule %s has an empty target", name)
		}
		if strings.TrimSpace(string(rule.Shared)) == "" {
			t.Errorf("access rule %s has no shared-content rule", name)
		} else if !sharedRules[rule.Shared] {
			t.Errorf("access rule %s has unknown shared-content rule %q", name, rule.Shared)
		}
		if strings.TrimSpace(rule.Support) == "" {
			t.Errorf("access rule %s has no support-access rule", name)
		} else if !supportRules[rule.Support] {
			t.Errorf("access rule %s has unknown support-access rule %q", name, rule.Support)
		}
	}

	for svc := range services {
		if svc != leafLabService && !apiReflectionServices[svc] {
			t.Errorf("service %s is registered with no access inventory", svc)
		}
	}
	if len(info.Methods) != len(apiAccessRules) {
		t.Errorf("registered %d LeafLabAPI methods, declared %d rules", len(info.Methods), len(apiAccessRules))
	}
}
