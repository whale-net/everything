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
