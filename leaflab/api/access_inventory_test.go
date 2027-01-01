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
// shared with the caller. Every method must name one so a method cannot add a
// read or write path with no declared shared-content rule.
type apiSharedRule string

const (
	// apiSharedOptInRead: own-only by default with shared_left_out, and
	// include_shared or a named item adds view-only shared content with owner names.
	apiSharedOptInRead apiSharedRule = "own-only default with shared_left_out; include_shared or named item adds view-only shared content with owner names"
	// apiSharedNamedRead: naming a shared board or sensor gives an active friend
	// the view-limited answer; a former grantee or unrelated caller gets NotFound.
	apiSharedNamedRead apiSharedRule = "named shared board or sensor is view-limited for an active friend; former grantee and unrelated get NotFound"
	// apiSharedPublic: the shared catalog every signed-in caller sees alike.
	apiSharedPublic apiSharedRule = "shared catalog; every signed-in caller sees the same and no private owner data"
	// apiSharedShares: the caller's own share records in both directions.
	apiSharedShares apiSharedRule = "caller's own share records in both directions; active friend sees shares with them, former and unrelated see none"
	// apiSharedCallerOwn: the caller's own account or items only.
	apiSharedCallerOwn apiSharedRule = "caller's own account or items only; shared grants add nothing and no other owner's data is returned"
	// apiSharedOwnerOnly: shared content grants no access to another owner's thing.
	apiSharedOwnerOnly apiSharedRule = "shared content grants no access: owner sees its item and friend, former grantee or unrelated caller is refused as unknown"
	// apiSharedRoleOnly: access depends on the caller's own role, never sharing.
	apiSharedRoleOnly apiSharedRule = "access depends on the caller's own role only; shared grants add nothing"
	// apiSharedMinimal: ownership check only, with a name shown only to the owner.
	apiSharedMinimal apiSharedRule = "ownership check only: owner sees its name, non-owner sees the board exists without its name"
)

// apiAccessRule is the declared access rule for one LeafLabAPI method.
// Group is the caller class the rule is grouped under; Target is the
// inventory outcome (the text after "=>") for that method; Shared is the
// declared rule for content another owner has shared with the caller.
type apiAccessRule struct {
	Group  string
	Target string
	Shared apiSharedRule
}

var apiAccessRules = map[string]apiAccessRule{
	// current
	"ListBoards":               {apiRuleCurrent, "ANY: all ids and device ids; CRED: OWN", apiSharedOptInRead},
	"ListBoardsWithState":      {apiRuleCurrent, "ANY: every board with name, state, last reading, location, owner; CRED: OWN", apiSharedOptInRead},
	"GetBoardDetail":           {apiRuleCurrent, "ANY: any board with owner contact, sensors, latest readings; CRED: OWN", apiSharedNamedRead},
	"ListSensors":              {apiRuleCurrent, "ANY: all sensors with board and location; CRED: OWN", apiSharedOptInRead},
	"ListSensorTypes":          {apiRuleCurrent, "ANY: types in use by anyone; CRED: types of own sensors", apiSharedOptInRead},
	"GetRegionTree":            {apiRuleCurrent, "OWN: own locations and own sensor counts", apiSharedCallerOwn},
	"ListOwnedBoards":          {apiRuleCurrent, "unchanged (admin only; CRED refused)", apiSharedRoleOnly},
	"ListUsers":                {apiRuleCurrent, "unchanged (admin only; CRED refused)", apiSharedRoleOnly},
	"GetUserSettings":          {apiRuleCurrent, "unchanged (own zone; CRED refused)", apiSharedCallerOwn},
	"GetSetupAgentSettings":    {apiRuleCurrent, "unchanged (own setup-agent change setting; CRED refused)", apiSharedCallerOwn},
	"GetSetupChangeProposal":   {apiRuleCurrent, "own change proposal; CRED refused", apiSharedOwnerOnly},
	"ListSetupChangeProposals": {apiRuleCurrent, "own change proposals; CRED refused", apiSharedCallerOwn},
	"ListChipTypes":            {apiRuleCurrent, "shared chip catalog", apiSharedPublic},
	"GetBrowserFlashRelease":   {apiRuleCurrent, "shared firmware build; CRED refused", apiSharedPublic},
	"GetBrowserFlashPart":      {apiRuleCurrent, "shared firmware image bytes; CRED refused", apiSharedPublic},

	// Board sharing (M15-04)
	"ShareBoard":    {apiRuleOwnershipWrite, "board owner, web sign-in only, exact verified email; no CRED", apiSharedOwnerOnly},
	"EndBoardShare": {apiRuleOwnershipWrite, "board owner or recipient, web sign-in only; no CRED", apiSharedOwnerOnly},
	"ListShares":    {apiRuleCurrent, "both directions of caller's board shares; CRED allowed", apiSharedShares},

	// history
	"GetSensorReadingHistory": {apiRuleHistory, "OWN; CRED refused", apiSharedNamedRead},
	"GetDeviceConfig":         {apiRuleHistory, "OWN; CRED refused", apiSharedOwnerOnly},
	"QueryReadings":           {apiRuleHistory, "OWN; CRED refused", apiSharedOptInRead},
	"ExportReadings":          {apiRuleHistory, "OWN; CRED refused", apiSharedOptInRead},
	"GetSensorWiringHistory":  {apiRuleHistory, "OWN; CRED: OWN", apiSharedOwnerOnly},
	"ListSensorChanges":       {apiRuleHistory, "OWN; CRED: OWN", apiSharedOwnerOnly},
	"GetSensorChange":         {apiRuleHistory, "OWN; CRED: OWN", apiSharedOwnerOnly},
	"GetBoardSensorTimeline":  {apiRuleHistory, "OWN; CRED refused", apiSharedNamedRead},
	"GetBoardFirmwareStatus":  {apiRuleHistory, "report and dev commit from current ownership only, else not reported", apiSharedOwnerOnly},
	"GetBoardFirmwareHistory": {apiRuleHistory, "unchanged (owner, within history window; CRED refused)", apiSharedOwnerOnly},
	"GetEnrolmentCodeStatus":  {apiRuleHistory, "board only while owned", apiSharedOwnerOnly},
	"CheckBrowserFlashBoard":  {apiRuleHistory, "ANY: ownership, name if unowned or own; CRED: name only if own", apiSharedMinimal},
	"GetBrowserFlashCheckIn":  {apiRuleHistory, "ANY: build and time for unowned or own; CRED: own only", apiSharedOwnerOnly},

	// board-write
	"PushDeviceConfig": {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnerOnly},
	"AddSensorChip":    {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnerOnly},
	"RewireChip":       {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnerOnly},
	"RenameSensor":     {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnerOnly},
	"RetireSensor":     {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnerOnly},
	"RenameBoard":      {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnerOnly},
	"PlaceSensor":      {apiRuleBoardWrite, "own location only", apiSharedOwnerOnly},
	"SetBoardRegion":   {apiRuleBoardWrite, "owner only, own location", apiSharedOwnerOnly},
	"CreateRegion":     {apiRuleBoardWrite, "under own location only", apiSharedOwnerOnly},
	"RenameRegion":     {apiRuleBoardWrite, "owner only, own parent", apiSharedOwnerOnly},
	"ReparentRegion":   {apiRuleBoardWrite, "owner only, own parent", apiSharedOwnerOnly},

	// ownership-write
	"CreateEnrolmentCode":     {apiRuleOwnershipWrite, "unchanged (any user, incl. CRED)", apiSharedCallerOwn},
	"CreateRepairCode":        {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnerOnly},
	"RequestDevUpload":        {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnerOnly},
	"QueueDevOffer":           {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnerOnly},
	"ApproveRelease":          {apiRuleOwnershipWrite, "board owner, no CRED; needs a firmware report from the current ownership", apiSharedOwnerOnly},
	"ReleaseBoard":            {apiRuleOwnershipWrite, "unchanged (board owner, no CRED)", apiSharedOwnerOnly},
	"ReassignBoardOwner":      {apiRuleOwnershipWrite, "admin, no CRED; also clears the board name", apiSharedRoleOnly},
	"ClearBoardOwner":         {apiRuleOwnershipWrite, "unchanged (admin, no CRED)", apiSharedRoleOnly},
	"SetUserTimeZone":         {apiRuleOwnershipWrite, "unchanged (self, no CRED)", apiSharedCallerOwn},
	"SetSetupAgentChanges":    {apiRuleOwnershipWrite, "unchanged (self, no CRED)", apiSharedCallerOwn},
	"ProposeSetupChange":      {apiRuleBoardWrite, "claim caller proposes own board change; no CRED", apiSharedOwnerOnly},
	"ApproveSetupChange":      {apiRuleOwnershipWrite, "proposing user's web UI token only; no CRED", apiSharedOwnerOnly},
	"DeclineSetupChange":      {apiRuleOwnershipWrite, "proposing user's web UI token only; no CRED", apiSharedOwnerOnly},
	"ImportFirmwareRelease":   {apiRuleOwnershipWrite, "unchanged (release identity, no CRED)", apiSharedRoleOnly},
	"WithdrawFirmwareRelease": {apiRuleOwnershipWrite, "unchanged (release identity or admin, no CRED)", apiSharedRoleOnly},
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
		apiSharedOptInRead: true,
		apiSharedNamedRead: true,
		apiSharedPublic:    true,
		apiSharedShares:    true,
		apiSharedCallerOwn: true,
		apiSharedOwnerOnly: true,
		apiSharedRoleOnly:  true,
		apiSharedMinimal:   true,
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
