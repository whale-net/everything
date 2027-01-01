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

	apiSharedOwnOnly = "OWN only"
	apiSharedPublic  = "public shared catalog"
)

// apiAccessRule is the declared access rule for one LeafLabAPI method.
// Group is the caller class the rule is grouped under; Target is the
// inventory outcome (the text after "=>") for that method; Shared is the
// rule for content another owner has shared with the caller.
type apiAccessRule struct {
	Group  string
	Target string
	Shared string
}

var apiAccessRules = map[string]apiAccessRule{
	// current
	"ListBoards":               {apiRuleCurrent, "ANY: all ids and device ids; CRED: OWN", apiSharedOwnOnly},
	"ListBoardsWithState":      {apiRuleCurrent, "ANY: every board with name, state, last reading, location, owner; CRED: OWN", apiSharedOwnOnly},
	"GetBoardDetail":           {apiRuleCurrent, "ANY: any board with owner contact, sensors, latest readings; CRED: OWN", apiSharedOwnOnly},
	"ListSensors":              {apiRuleCurrent, "ANY: all sensors with board and location; CRED: OWN", apiSharedOwnOnly},
	"ListSensorTypes":          {apiRuleCurrent, "ANY: types in use by anyone; CRED: types of own sensors", apiSharedOwnOnly},
	"GetRegionTree":            {apiRuleCurrent, "OWN: own locations and own sensor counts", apiSharedOwnOnly},
	"ListOwnedBoards":          {apiRuleCurrent, "unchanged (admin only; CRED refused)", apiSharedOwnOnly},
	"ListUsers":                {apiRuleCurrent, "unchanged (admin only; CRED refused)", apiSharedOwnOnly},
	"GetUserSettings":          {apiRuleCurrent, "unchanged (own zone; CRED refused)", apiSharedOwnOnly},
	"GetSetupAgentSettings":    {apiRuleCurrent, "unchanged (own setup-agent change setting; CRED refused)", apiSharedOwnOnly},
	"GetSetupChangeProposal":   {apiRuleCurrent, "own change proposal; CRED refused", apiSharedOwnOnly},
	"ListSetupChangeProposals": {apiRuleCurrent, "own change proposals; CRED refused", apiSharedOwnOnly},
	"ListChipTypes":            {apiRuleCurrent, "shared chip catalog", apiSharedPublic},
	"GetBrowserFlashRelease":   {apiRuleCurrent, "shared firmware build; CRED refused", apiSharedPublic},
	"GetBrowserFlashPart":      {apiRuleCurrent, "shared firmware image bytes; CRED refused", apiSharedPublic},

	// Board sharing (M15-04)
	"ShareBoard":    {apiRuleOwnershipWrite, "board owner, web sign-in only, exact verified email; no CRED", apiSharedOwnOnly},
	"EndBoardShare": {apiRuleOwnershipWrite, "board owner or recipient, web sign-in only; no CRED", apiSharedOwnOnly},
	"ListShares":    {apiRuleCurrent, "both directions of caller's board shares; CRED allowed", apiSharedOwnOnly},

	// history
	"GetSensorReadingHistory": {apiRuleHistory, "OWN; CRED refused", apiSharedOwnOnly},
	"GetDeviceConfig":         {apiRuleHistory, "OWN; CRED refused", apiSharedOwnOnly},
	"QueryReadings":           {apiRuleHistory, "OWN; CRED refused", apiSharedOwnOnly},
	"ExportReadings":          {apiRuleHistory, "OWN; CRED refused", apiSharedOwnOnly},
	"GetSensorWiringHistory":  {apiRuleHistory, "OWN; CRED: OWN", apiSharedOwnOnly},
	"ListSensorChanges":       {apiRuleHistory, "OWN; CRED: OWN", apiSharedOwnOnly},
	"GetSensorChange":         {apiRuleHistory, "OWN; CRED: OWN", apiSharedOwnOnly},
	"GetBoardSensorTimeline":  {apiRuleHistory, "OWN; CRED refused", apiSharedOwnOnly},
	"GetBoardFirmwareStatus":  {apiRuleHistory, "report and dev commit from current ownership only, else not reported", apiSharedOwnOnly},
	"GetBoardFirmwareHistory": {apiRuleHistory, "unchanged (owner, within history window; CRED refused)", apiSharedOwnOnly},
	"GetEnrolmentCodeStatus":  {apiRuleHistory, "board only while owned", apiSharedOwnOnly},
	"CheckBrowserFlashBoard":  {apiRuleHistory, "ANY: ownership, name if unowned or own; CRED: name only if own", apiSharedPublic},
	"GetBrowserFlashCheckIn":  {apiRuleHistory, "ANY: build and time for unowned or own; CRED: own only", apiSharedPublic},

	// board-write
	"PushDeviceConfig": {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly},
	"AddSensorChip":    {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly},
	"RewireChip":       {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly},
	"RenameSensor":     {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly},
	"RetireSensor":     {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly},
	"RenameBoard":      {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly},
	"PlaceSensor":      {apiRuleBoardWrite, "own location only", apiSharedOwnOnly},
	"SetBoardRegion":   {apiRuleBoardWrite, "owner only, own location", apiSharedOwnOnly},
	"CreateRegion":     {apiRuleBoardWrite, "under own location only", apiSharedOwnOnly},
	"RenameRegion":     {apiRuleBoardWrite, "owner only, own parent", apiSharedOwnOnly},
	"ReparentRegion":   {apiRuleBoardWrite, "owner only, own parent", apiSharedOwnOnly},

	// ownership-write
	"CreateEnrolmentCode":     {apiRuleOwnershipWrite, "unchanged (any user, incl. CRED)", apiSharedOwnOnly},
	"CreateRepairCode":        {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly},
	"RequestDevUpload":        {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly},
	"QueueDevOffer":           {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly},
	"ApproveRelease":          {apiRuleOwnershipWrite, "board owner, no CRED; needs a firmware report from the current ownership", apiSharedOwnOnly},
	"ReleaseBoard":            {apiRuleOwnershipWrite, "unchanged (board owner, no CRED)", apiSharedOwnOnly},
	"ReassignBoardOwner":      {apiRuleOwnershipWrite, "admin, no CRED; also clears the board name", apiSharedOwnOnly},
	"ClearBoardOwner":         {apiRuleOwnershipWrite, "unchanged (admin, no CRED)", apiSharedOwnOnly},
	"SetUserTimeZone":         {apiRuleOwnershipWrite, "unchanged (self, no CRED)", apiSharedOwnOnly},
	"SetSetupAgentChanges":    {apiRuleOwnershipWrite, "unchanged (self, no CRED)", apiSharedOwnOnly},
	"ProposeSetupChange":      {apiRuleBoardWrite, "claim caller proposes own board change; no CRED", apiSharedOwnOnly},
	"ApproveSetupChange":      {apiRuleOwnershipWrite, "proposing user's web UI token only; no CRED", apiSharedOwnOnly},
	"DeclineSetupChange":      {apiRuleOwnershipWrite, "proposing user's web UI token only; no CRED", apiSharedOwnOnly},
	"ImportFirmwareRelease":   {apiRuleOwnershipWrite, "unchanged (release identity, no CRED)", apiSharedOwnOnly},
	"WithdrawFirmwareRelease": {apiRuleOwnershipWrite, "unchanged (release identity or admin, no CRED)", apiSharedOwnOnly},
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
	sharedRules := map[string]bool{
		apiSharedOwnOnly: true,
		apiSharedPublic:  true,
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
		if strings.TrimSpace(rule.Shared) == "" {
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
