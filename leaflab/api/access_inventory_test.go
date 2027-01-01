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

	apiSupportServed     = "served"
	apiSupportRefused    = "refused"
	apiSupportUnaffected = "unaffected"
)

// apiAccessRule is the declared access rule for one LeafLabAPI method.
// Group is the caller class the rule is grouped under; Target is the
// inventory outcome (the text after "=>") for that method; Shared is the
// rule for content another owner has shared with the caller; Support is what
// an honoured support-access request does on that method.
type apiAccessRule struct {
	Group   string
	Target  string
	Shared  string
	Support string
}

var apiAccessRules = map[string]apiAccessRule{
	// current
	"ListBoards":               {apiRuleCurrent, "ANY: all ids and device ids; CRED: OWN", apiSharedOwnOnly, apiSupportServed},
	"ListBoardsWithState":      {apiRuleCurrent, "ANY: every board with name, state, last reading, location, owner; CRED: OWN", apiSharedOwnOnly, apiSupportServed},
	"GetBoardDetail":           {apiRuleCurrent, "ANY: any board with owner contact, sensors, latest readings; CRED: OWN", apiSharedOwnOnly, apiSupportServed},
	"ListSensors":              {apiRuleCurrent, "ANY: all sensors with board and location; CRED: OWN", apiSharedOwnOnly, apiSupportServed},
	"ListSensorTypes":          {apiRuleCurrent, "ANY: types in use by anyone; CRED: types of own sensors", apiSharedOwnOnly, apiSupportServed},
	"GetRegionTree":            {apiRuleCurrent, "OWN: own locations and own sensor counts", apiSharedOwnOnly, apiSupportServed},
	"ListOwnedBoards":          {apiRuleCurrent, "unchanged (admin only; CRED refused)", apiSharedOwnOnly, apiSupportRefused},
	"ListUsers":                {apiRuleCurrent, "unchanged (admin only; CRED refused)", apiSharedOwnOnly, apiSupportRefused},
	"GetUserSettings":          {apiRuleCurrent, "unchanged (own zone; CRED refused)", apiSharedOwnOnly, apiSupportRefused},
	"GetSetupAgentSettings":    {apiRuleCurrent, "unchanged (own setup-agent change setting; CRED refused)", apiSharedOwnOnly, apiSupportRefused},
	"GetSetupChangeProposal":   {apiRuleCurrent, "own change proposal; CRED refused", apiSharedOwnOnly, apiSupportRefused},
	"ListSetupChangeProposals": {apiRuleCurrent, "own change proposals; CRED refused", apiSharedOwnOnly, apiSupportRefused},
	"ListChipTypes":            {apiRuleCurrent, "shared chip catalog", apiSharedPublic, apiSupportUnaffected},
	"GetBrowserFlashRelease":   {apiRuleCurrent, "shared firmware build; CRED refused", apiSharedPublic, apiSupportUnaffected},
	"GetBrowserFlashPart":      {apiRuleCurrent, "shared firmware image bytes; CRED refused", apiSharedPublic, apiSupportUnaffected},

	// Board sharing (M15-04)
	"ShareBoard":    {apiRuleOwnershipWrite, "board owner, web sign-in only, exact verified email; no CRED", apiSharedOwnOnly, apiSupportRefused},
	"EndBoardShare": {apiRuleOwnershipWrite, "board owner or recipient, web sign-in only; no CRED", apiSharedOwnOnly, apiSupportRefused},
	"ListShares":    {apiRuleCurrent, "both directions of caller's board shares; CRED allowed", apiSharedOwnOnly, apiSupportRefused},

	// history
	"GetSensorReadingHistory": {apiRuleHistory, "OWN; CRED refused", apiSharedOwnOnly, apiSupportServed},
	"GetDeviceConfig":         {apiRuleHistory, "OWN; CRED refused", apiSharedOwnOnly, apiSupportServed},
	"QueryReadings":           {apiRuleHistory, "OWN; CRED refused", apiSharedOwnOnly, apiSupportServed},
	"ExportReadings":          {apiRuleHistory, "OWN; CRED refused", apiSharedOwnOnly, apiSupportRefused},
	"GetSensorWiringHistory":  {apiRuleHistory, "OWN; CRED: OWN", apiSharedOwnOnly, apiSupportServed},
	"ListSensorChanges":       {apiRuleHistory, "OWN; CRED: OWN", apiSharedOwnOnly, apiSupportServed},
	"GetSensorChange":         {apiRuleHistory, "OWN; CRED: OWN", apiSharedOwnOnly, apiSupportServed},
	"GetBoardSensorTimeline":  {apiRuleHistory, "OWN; CRED refused", apiSharedOwnOnly, apiSupportServed},
	"GetBoardFirmwareStatus":  {apiRuleHistory, "report and dev commit from current ownership only, else not reported", apiSharedOwnOnly, apiSupportServed},
	"GetBoardFirmwareHistory": {apiRuleHistory, "unchanged (owner, within history window; CRED refused)", apiSharedOwnOnly, apiSupportServed},
	"GetEnrolmentCodeStatus":  {apiRuleHistory, "board only while owned", apiSharedOwnOnly, apiSupportRefused},
	"CheckBrowserFlashBoard":  {apiRuleHistory, "ANY: ownership, name if unowned or own; CRED: name only if own", apiSharedPublic, apiSupportUnaffected},
	"GetBrowserFlashCheckIn":  {apiRuleHistory, "ANY: build and time for unowned or own; CRED: own only", apiSharedPublic, apiSupportUnaffected},

	// board-write
	"PushDeviceConfig": {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly, apiSupportRefused},
	"AddSensorChip":    {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly, apiSupportRefused},
	"RewireChip":       {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly, apiSupportRefused},
	"RenameSensor":     {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly, apiSupportRefused},
	"RetireSensor":     {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly, apiSupportRefused},
	"RenameBoard":      {apiRuleBoardWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly, apiSupportRefused},
	"PlaceSensor":      {apiRuleBoardWrite, "own location only", apiSharedOwnOnly, apiSupportRefused},
	"SetBoardRegion":   {apiRuleBoardWrite, "owner only, own location", apiSharedOwnOnly, apiSupportRefused},
	"CreateRegion":     {apiRuleBoardWrite, "under own location only", apiSharedOwnOnly, apiSupportRefused},
	"RenameRegion":     {apiRuleBoardWrite, "owner only, own parent", apiSharedOwnOnly, apiSupportRefused},
	"ReparentRegion":   {apiRuleBoardWrite, "owner only, own parent", apiSharedOwnOnly, apiSupportRefused},

	// ownership-write
	"CreateEnrolmentCode":     {apiRuleOwnershipWrite, "unchanged (any user, incl. CRED)", apiSharedOwnOnly, apiSupportRefused},
	"CreateRepairCode":        {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly, apiSupportRefused},
	"RequestDevUpload":        {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly, apiSupportRefused},
	"QueueDevOffer":           {apiRuleOwnershipWrite, "unchanged (board owner, incl. CRED)", apiSharedOwnOnly, apiSupportRefused},
	"ApproveRelease":          {apiRuleOwnershipWrite, "board owner, no CRED; needs a firmware report from the current ownership", apiSharedOwnOnly, apiSupportRefused},
	"ReleaseBoard":            {apiRuleOwnershipWrite, "unchanged (board owner, no CRED)", apiSharedOwnOnly, apiSupportRefused},
	"ReassignBoardOwner":      {apiRuleOwnershipWrite, "admin, no CRED; also clears the board name", apiSharedOwnOnly, apiSupportRefused},
	"ClearBoardOwner":         {apiRuleOwnershipWrite, "unchanged (admin, no CRED)", apiSharedOwnOnly, apiSupportRefused},
	"SetUserTimeZone":         {apiRuleOwnershipWrite, "unchanged (self, no CRED)", apiSharedOwnOnly, apiSupportRefused},
	"SetSetupAgentChanges":    {apiRuleOwnershipWrite, "unchanged (self, no CRED)", apiSharedOwnOnly, apiSupportRefused},
	"ProposeSetupChange":      {apiRuleBoardWrite, "claim caller proposes own board change; no CRED", apiSharedOwnOnly, apiSupportRefused},
	"ApproveSetupChange":      {apiRuleOwnershipWrite, "proposing user's web UI token only; no CRED", apiSharedOwnOnly, apiSupportRefused},
	"DeclineSetupChange":      {apiRuleOwnershipWrite, "proposing user's web UI token only; no CRED", apiSharedOwnOnly, apiSupportRefused},
	"ImportFirmwareRelease":   {apiRuleOwnershipWrite, "unchanged (release identity, no CRED)", apiSharedOwnOnly, apiSupportRefused},
	"WithdrawFirmwareRelease": {apiRuleOwnershipWrite, "unchanged (release identity or admin, no CRED)", apiSharedOwnOnly, apiSupportRefused},

	// Support access (M16)
	"StartSupportAccess":     {apiRuleOwnershipWrite, "admin, web sign-in only; no CRED", apiSharedOwnOnly, apiSupportUnaffected},
	"EndSupportAccess":       {apiRuleOwnershipWrite, "admin, web sign-in only; no CRED", apiSharedOwnOnly, apiSupportUnaffected},
	"GetActiveSupportAccess": {apiRuleCurrent, "admin, own active access; web sign-in only; no CRED", apiSharedOwnOnly, apiSupportUnaffected},
	"FindSupportUsers":       {apiRuleCurrent, "admin, matching users only; web sign-in only; no CRED", apiSharedOwnOnly, apiSupportUnaffected},
	"ListSupportTrail":       {apiRuleCurrent, "target user's own trail only; web sign-in only; no CRED", apiSharedOwnOnly, apiSupportUnaffected},
	"GetSupportNotice":       {apiRuleCurrent, "target user's own notice only; web sign-in only; no CRED", apiSharedOwnOnly, apiSupportUnaffected},
	"MarkSupportTrailOpened": {apiRuleOwnershipWrite, "target user's own trail only; web sign-in only; no CRED", apiSharedOwnOnly, apiSupportUnaffected},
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
		if strings.TrimSpace(rule.Shared) == "" {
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
