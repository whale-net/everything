package apitoken

// The leaflab-api method policy for credentials (API tokens and agent
// credentials). The API enforces it; API and MCP parity tests read it.

const apiMethodPrefix = "/leaflab.api.v1.LeafLabAPI/"

// CredentialWrites are the changing RPCs, by full method name, that a
// credential with change access may call. Each still applies its owner's
// rights: board and sensor actions on boards the owner owns, location
// actions on locations they own. No credential gets an admin bypass.
var CredentialWrites = map[string]bool{
	// Board and sensor actions.
	apiMethodPrefix + "PushDeviceConfig": true,
	apiMethodPrefix + "RequestDevUpload": true,
	apiMethodPrefix + "QueueDevOffer":    true,
	apiMethodPrefix + "RenameBoard":      true,
	apiMethodPrefix + "RenameSensor":     true,
	apiMethodPrefix + "RetireSensor":     true,
	apiMethodPrefix + "PlaceSensor":      true,
	apiMethodPrefix + "SetBoardRegion":   true,
	apiMethodPrefix + "AddSensorChip":    true,
	apiMethodPrefix + "RewireChip":       true,
	// Enrolment and re-pair codes.
	apiMethodPrefix + "CreateEnrolmentCode": true,
	apiMethodPrefix + "CreateRepairCode":    true,
	// Location actions.
	apiMethodPrefix + "CreateRegion":   true,
	apiMethodPrefix + "RenameRegion":   true,
	apiMethodPrefix + "ReparentRegion": true,
}

// CredentialDenied are the RPCs no credential may ever call, whatever its
// owner's roles, mapped to the refused action.
var CredentialDenied = map[string]string{
	apiMethodPrefix + "ReassignBoardOwner":      "reassign a board's owner",
	apiMethodPrefix + "ClearBoardOwner":         "clear a board's owner",
	apiMethodPrefix + "ImportFirmwareRelease":   "import firmware",
	apiMethodPrefix + "WithdrawFirmwareRelease": "withdraw firmware",
	apiMethodPrefix + "ApproveRelease":          "approve firmware",
	apiMethodPrefix + "ReleaseBoard":            "release a board",
	apiMethodPrefix + "ShareBoard":              "share a board",
	apiMethodPrefix + "EndBoardShare":           "end a board share",
}
