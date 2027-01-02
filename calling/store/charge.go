package store

import (
	"context"
	"fmt"

	"github.com/google/uuid"
)

// SetTestCallCharge writes one part's charge. A nil Amount stores unknown.
// A reported amount is never overwritten by an unknown one.
func (s *Store) SetTestCallCharge(ctx context.Context, c Charge) error {
	status := "unknown"
	currency, source := c.Currency, c.Source
	if c.Amount != nil {
		status = "reported"
	} else {
		currency, source = nil, nil
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO test_call_charge (call_id, part, status, amount, currency, source)
		VALUES ($1, $2, $3, $4::text::numeric, $5, $6)
		ON CONFLICT (call_id, part) DO UPDATE SET
			status = EXCLUDED.status,
			amount = EXCLUDED.amount,
			currency = EXCLUDED.currency,
			source = EXCLUDED.source
		WHERE test_call_charge.status <> 'reported' OR EXCLUDED.status = 'reported'`,
		c.CallID, string(c.Part), status, c.Amount, currency, source)
	if err != nil {
		return fmt.Errorf("calling/store: set charge: %w", err)
	}
	return nil
}

// ListTestCallCharges returns the stored parts of a call's cost. A part with
// no reported amount has a nil Amount.
func (s *Store) ListTestCallCharges(ctx context.Context, callID uuid.UUID) ([]Charge, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT part, amount::text, currency, source
		FROM test_call_charge WHERE call_id = $1 ORDER BY part`, callID)
	if err != nil {
		return nil, fmt.Errorf("calling/store: list charges: %w", err)
	}
	defer rows.Close()

	var out []Charge
	for rows.Next() {
		c := Charge{CallID: callID}
		var part string
		if err := rows.Scan(&part, &c.Amount, &c.Currency, &c.Source); err != nil {
			return nil, fmt.Errorf("calling/store: scan charge: %w", err)
		}
		c.Part = ChargePart(part)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("calling/store: list charges: %w", err)
	}
	return out, nil
}
