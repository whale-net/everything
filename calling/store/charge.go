package store

import (
	"context"

	"github.com/google/uuid"
)

// SetTestCallCharge writes one part's charge. A nil Amount stores unknown.
func (s *Store) SetTestCallCharge(ctx context.Context, c Charge) error {
	return ErrNotImplemented
}

// ListTestCallCharges returns the stored parts of a call's cost.
func (s *Store) ListTestCallCharges(ctx context.Context, callID uuid.UUID) ([]Charge, error) {
	return nil, ErrNotImplemented
}
