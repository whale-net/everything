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

// householdLocationGrant is one open household share of a location (M17-05):
// the shared region, its owner and when the share began.
type householdLocationGrant struct {
	shareID          int64
	regionID         int64
	ownerUserID      int64
	validFrom        time.Time
	ownerDisplayName string
}

// householdLocationRegion is one region the caller may see through a
// household location share (M17-05): the shared location itself and the
// owner's locations beneath it. From is when the region entered the shared
// subtree, so a region reparented in later is shared only from then.
type householdLocationRegion struct {
	shareID          int64
	regionID         int64
	name             string
	parentID         *int64
	ownerDisplayName string
	from             time.Time
}

// householdLocationSensor is one sensor the caller reaches only through a
// household location share (M17-05): the owner's sensor currently placed in a
// shared location subtree, with the location window its readings and placement
// periods obey.
type householdLocationSensor struct {
	sensorID         int64
	boardID          int64
	shareID          int64
	ownerDisplayName string
	rootRegionIDs    []int64
	limit            ReadingLimit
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
