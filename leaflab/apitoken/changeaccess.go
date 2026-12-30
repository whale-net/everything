package apitoken

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/whale-net/everything/libs/go/auth"
)

// Credential is a stored credential together with its change access. Without
// change access a credential is read-only.
type Credential struct {
	auth.Credential
	HasChangeAccess bool
}

// ErrChangeAccessNotGrantable is returned by GrantChangeAccess when the id is
// not one of the owner's live agent credentials.
var ErrChangeAccessNotGrantable = errors.New("apitoken: change access cannot be granted to this credential")

// CanHoldChangeAccess reports whether a credential of this origin may ever
// have change access. Migration 033 enforces the same set.
func CanHoldChangeAccess(origin string) bool {
	return origin == OriginSignIn || origin == OriginTokensPage
}

// HasChangeAccess reads the credential's change access. It is read on every
// call, so a withdrawal applies to the next one.
func (s *Store) HasChangeAccess(ctx context.Context, id uuid.UUID) (bool, error) {
	var allowed bool
	err := s.pool.QueryRow(ctx,
		"SELECT change_access FROM "+TableName+" WHERE id = $1 AND revoked_at IS NULL", id).Scan(&allowed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return allowed, err
}

// ListWithChangeAccess is List with each credential's change access.
func (s *Store) ListWithChangeAccess(ctx context.Context, identity string) ([]Credential, error) {
	creds, err := s.List(ctx, identity)
	if err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, "SELECT id FROM "+TableName+" WHERE identity = $1 AND change_access", identity)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return nil, err
	}
	out := make([]Credential, len(creds))
	for i, c := range creds {
		out[i] = Credential{Credential: c, HasChangeAccess: slices.Contains(ids, c.ID)}
	}
	return out, nil
}

// GrantChangeAccess gives one of identity's live agent credentials change
// access. API tokens get it only when minted. Call it only for an owner signed
// in to the web UI, never on behalf of a token or agent.
func (s *Store) GrantChangeAccess(ctx context.Context, id uuid.UUID, identity string) error {
	tag, err := s.pool.Exec(ctx,
		"UPDATE "+TableName+" SET change_access = TRUE WHERE id = $1 AND identity = $2 AND origin = $3 AND revoked_at IS NULL",
		id, identity, OriginSignIn)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrChangeAccessNotGrantable
	}
	return nil
}

// WithdrawChangeAccess makes one of identity's credentials read-only. A foreign
// or unknown id is a no-op.
func (s *Store) WithdrawChangeAccess(ctx context.Context, id uuid.UUID, identity string) error {
	_, err := s.pool.Exec(ctx,
		"UPDATE "+TableName+" SET change_access = FALSE WHERE id = $1 AND identity = $2", id, identity)
	return err
}
