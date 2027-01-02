package main

import "time"

// BoardShare is one grant of a board from an ownership period to a recipient
// user. Ended rows are kept; valid_to nil marks an open share.
type BoardShare struct {
	BoardShareID        int64
	BoardID             int64
	RecipientUserID     int64
	BoardOwnerHistoryID int64
	ValidFrom           time.Time
	ValidTo             *time.Time
	CreatedByUserID     int64
	EndedByUserID       *int64
}

// HouseholdShare is one grant of a board or a location from its owner to the
// owner's household (M17-04). Exactly one of BoardID (with BoardOwnerHistoryID)
// or RegionID is set. Ended rows are kept; valid_to nil marks an open share.
type HouseholdShare struct {
	HouseholdShareID    int64
	HouseholdID         int64
	BoardID             *int64
	BoardOwnerHistoryID *int64
	RegionID            *int64
	ValidFrom           time.Time
	ValidTo             *time.Time
	CreatedByUserID     int64
	EndedByUserID       *int64
}

// householdBoardGrant is one open household share of a board joined to the
// board's still-open ownership period, reduced to what the access rule
// resolves.
type householdBoardGrant struct {
	shareID          int64
	boardID          int64
	ownerHistoryID   int64
	validFrom        time.Time
	fullHistory      bool
	deviceID         string
	ownerDisplayName string
}

// friendGrant is one open board share joined to the board's still-open
// ownership period, reduced to what the access rule resolves.
type friendGrant struct {
	shareID          int64
	boardID          int64
	ownerHistoryID   int64
	validFrom        time.Time
	fullHistory      bool
	deviceID         string
	ownerDisplayName string
}
