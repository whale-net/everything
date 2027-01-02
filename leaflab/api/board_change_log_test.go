package main

import (
	"context"
	"time"
)

// boardChangeStore methods on fakeRepository, backing in-memory tests.

func (f *fakeRepository) InsertBoardChange(_ context.Context, rec boardChangeRecord) (int64, error) {
	f.boardChanges = append(f.boardChanges, rec)
	n := int64(len(f.boardChanges))
	f.boardChanges[n-1].BoardChangeLogID = n
	if f.boardChanges[n-1].ChangedAt.IsZero() {
		f.boardChanges[n-1].ChangedAt = time.Unix(1700000000+n, 0).UTC()
	}
	return n, nil
}

func (f *fakeRepository) ListBoardChanges(_ context.Context, boardID int64, limit int) ([]boardChangeRecord, error) {
	var out []boardChangeRecord
	for i := len(f.boardChanges) - 1; i >= 0; i-- {
		if f.boardChanges[i].BoardID != boardID {
			continue
		}
		out = append(out, f.boardChanges[i])
		if limit > 0 && len(out) == limit {
			break
		}
	}
	return out, nil
}

func (f *fakeRepository) GetLatestBoardChange(_ context.Context, boardID int64) (boardChangeRecord, bool, error) {
	for i := len(f.boardChanges) - 1; i >= 0; i-- {
		if f.boardChanges[i].BoardID == boardID {
			return f.boardChanges[i], true, nil
		}
	}
	return boardChangeRecord{}, false, nil
}
