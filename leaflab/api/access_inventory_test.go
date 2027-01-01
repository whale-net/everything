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

// apiAccessRule is the declared access rule for one LeafLabAPI method.
// Group is the caller class the rule is grouped under; Target is the
// inventory outcome (the text after "=>") for that method.
type apiAccessRule struct {
	Group  string
	Target string
}

var apiAccessRules = map[string]apiAccessRule{
	// current
	"ListBoards":               {apiRuleCurrent, "ANY: all ids and device ids; CRED: OWN"},
	"ListBoardsWithState":      {apiRuleCurrent, "ANY: every board with name, state, last reading, location, owner; CRED: OWN"},
	"GetBoardDetail":           {apiRuleCurrent, "ANY: any board with owner contact, sensors, latest readings; CRED: OWN"},
	"ListSensors":              {apiRuleCurrent, "ANY: all sensors with board and location; CRED: OWN"},
	"ListSensorTypes":          {apiRuleCurrent, "ANY: types in use by anyone; CRED: types of own sensors"},
	"GetRegionTree":            {apiRuleCurrent, "OWN: own locations and own sensor counts"},
	"ListOwnedBoards":          {apiRuleCurrent, "unchanged (admin only; CRED refused)"},
	"ListUsers":                {apiRuleCurrent, "unchanged (admin only; CRED refused)"},
	"GetUserSettings":          {apiRuleCurrent, "unchanged (own zone; CRED refused)"},
	"GetSetupAgentSettings":    {apiRuleCurrent, "unchanged (own setup-agent change setting; CRED refused)"},
	"GetSetupChangeProposal":   {apiRuleCurrent, "own change proposal; CRED refused"},
	"ListSetupChangeProposals": {apiRuleCurrent, "own change proposals; CRED refused"},
	"ListChipTypes":            {apiRuleCurrent, "shared chip catalog"},
	"GetBrowserFlashRelease":   {apiRuleCurrent, "shared firmware build; CRED refused"},
	"GetBrowserFlashPart":      {apiRuleCurrent, "shared firmware image bytes; CRED refused"},

	// history
	"GetSensorReadingHistory": {apiRuleHistory, "OWN; CRED refused"},
	"GetDeviceConfig":         {apiRuleHistory, "OWN; CRED refused"},
	"QueryReadings":           {apiRuleHistory, "OWN; CRED refused"},
	"ExportReadings":          {apiRuleHistory, "OWN; CRED refused"},
	"GetSensorWiringHistory":  {apiRuleHistory, "OWN; CRED: OWN"},
	"ListSensorChanges":       {apiRuleHistory, "OWN; CRED: OWN"},
	"GetSensorChange":         {apiRuleHistory, "OWN; CRED: OWN"},
	"GetBoardSensorTimeline":  {apiRuleHistory, "OWN; CRED refused"},
	"GetBoardFirmwareStatus":  {apiRuleHistory, "report and dev commit from current ownership only, else not reported"},
	"GetBoardFirmwareHistory": {apiRuleHistory, "unchanged (owner, within history window; CRED refused)"},
	"GetEnrolmentCodeStatus":  {apiRuleHistory, "board only while owned"},
	"CheckBrowserFlashBoard":  {apiRuleHistory, "ANY: ownership, name if unowned or own; CRED: name only if own"},
	"GetBrowserFlashCheckIn":  {apiRuleHistory, "ANY: build and time for unowned or own; CRED: own only"},

	// board-write
	"PushDeviceConfig": {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)"},
	"AddSensorChip":    {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)"},
	"RewireChip":       {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)"},
	"RenameSensor":     {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)"},
	"RetireSensor":     {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)"},
	"RenameBoard":      {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)"},
	"PlaceSensor":      {apiRuleBoardWrite, "own location only"},
	"SetBoardRegion":   {apiRuleBoardWrite, "owner only, own location"},
	"CreateRegion":     {apiRuleBoardWrite, "under own location only"},
	"RenameRegion":     {apiRuleBoardWrite, "owner only, own parent"},
	"ReparentRegion":   {apiRuleBoardWrite, "owner only, own parent"},

	// ownership-write
	"CreateEnrolmentCode":     {apiRuleOwnershipWrite, "unchanged (any user, incl. CRED)"},
	"CreateRepairCode":        {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)"},
	"RequestDevUpload":        {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)"},
	"QueueDevOffer":           {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)"},
	"ApproveRelease":          {apiRuleOwnershipWrite, "board owner, no CRED; needs a firmware report from the current ownership"},
	"ReleaseBoard":            {apiRuleOwnershipWrite, "unchanged (board owner, no CRED)"},
	"ReassignBoardOwner":      {apiRuleOwnershipWrite, "admin, no CRED; also clears the board name"},
	"ClearBoardOwner":         {apiRuleOwnershipWrite, "unchanged (admin, no CRED)"},
	"SetUserTimeZone":         {apiRuleOwnershipWrite, "unchanged (self, no CRED)"},
	"SetSetupAgentChanges":    {apiRuleOwnershipWrite, "unchanged (self, no CRED)"},
	"ProposeSetupChange":      {apiRuleBoardWrite, "claim caller proposes own board change; no CRED"},
	"ApproveSetupChange":      {apiRuleOwnershipWrite, "proposing user's web UI token only; no CRED"},
	"DeclineSetupChange":      {apiRuleOwnershipWrite, "proposing user's web UI token only; no CRED"},
	"ImportFirmwareRelease":   {apiRuleOwnershipWrite, "unchanged (release identity, no CRED)"},
	"WithdrawFirmwareRelease": {apiRuleOwnershipWrite, "unchanged (release identity or admin, no CRED)"},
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
