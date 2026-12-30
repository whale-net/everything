//go:build integration

package main

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/leaflab/enrolment"
)

func TestEnrolmentCodes_Integration(t *testing.T) {
	ctx := context.Background()
	pool := newLeafLabTestPool(t)
	user := migration016SeedUser(t, pool, "enrol-user")
	board := migration016SeedBoard(t, pool, "dev-enrol")
	now := time.Now()

	issue := func(kind string, boardID *int64) string {
		code, exp, err := enrolment.Issue(ctx, pool, kind, user, boardID, now)
		require.NoError(t, err)
		assert.WithinDuration(t, now.Add(15*time.Minute), exp, time.Second)
		return code
	}

	t.Run("stores only a hash", func(t *testing.T) {
		code := issue(enrolment.KindEnrol, nil)
		var n int
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT count(*) FROM enrolment_code WHERE code_hash LIKE '%' || $1 || '%'`,
			enrolment.Normalize(code)).Scan(&n))
		assert.Zero(t, n)
	})

	t.Run("valid code accepted, typed forms match, single use", func(t *testing.T) {
		code := issue(enrolment.KindEnrol, nil)
		c, err := enrolment.Validate(ctx, pool, "  "+code+" ", now.Add(time.Minute))
		require.NoError(t, err)
		assert.Equal(t, user, c.IssuerUserID)
		require.NoError(t, enrolment.Consume(ctx, pool, c.ID, now.Add(time.Minute)))

		_, err = enrolment.Validate(ctx, pool, code, now.Add(time.Minute))
		assert.ErrorIs(t, err, enrolment.ErrInvalidCode)
		assert.ErrorIs(t, enrolment.Consume(ctx, pool, c.ID, now.Add(time.Minute)), enrolment.ErrInvalidCode)
	})

	t.Run("TTL", func(t *testing.T) {
		code := issue(enrolment.KindEnrol, nil)
		_, err := enrolment.Validate(ctx, pool, code, now.Add(14*time.Minute+59*time.Second))
		require.NoError(t, err)
		_, err = enrolment.Validate(ctx, pool, code, now.Add(15*time.Minute+time.Second))
		assert.ErrorIs(t, err, enrolment.ErrInvalidCode)
	})

	t.Run("five failures lock out even the correct code", func(t *testing.T) {
		code := issue(enrolment.KindEnrol, nil)
		norm := enrolment.Normalize(code)
		wrong := norm[:5] + "AAAAA"
		if wrong == norm {
			wrong = norm[:5] + "BBBBB"
		}
		for i := 0; i < 5; i++ {
			_, err := enrolment.Validate(ctx, pool, wrong, now)
			assert.ErrorIs(t, err, enrolment.ErrInvalidCode)
		}
		_, err := enrolment.Validate(ctx, pool, code, now)
		assert.ErrorIs(t, err, enrolment.ErrInvalidCode)
	})

	t.Run("four failures leave the code usable", func(t *testing.T) {
		code := issue(enrolment.KindEnrol, nil)
		norm := enrolment.Normalize(code)
		wrong := norm[:5] + "AAAAA"
		if wrong == norm {
			wrong = norm[:5] + "BBBBB"
		}
		for i := 0; i < 4; i++ {
			_, _ = enrolment.Validate(ctx, pool, wrong, now)
		}
		_, err := enrolment.Validate(ctx, pool, code, now)
		assert.NoError(t, err)
	})

	t.Run("repair code carries its board; kind/board mismatch refused", func(t *testing.T) {
		code := issue(enrolment.KindRepair, &board)
		c, err := enrolment.Validate(ctx, pool, code, now)
		require.NoError(t, err)
		assert.Equal(t, enrolment.KindRepair, c.Kind)
		require.NotNil(t, c.BoardID)
		assert.Equal(t, board, *c.BoardID)

		_, _, err = enrolment.Issue(ctx, pool, enrolment.KindRepair, user, nil, now)
		assert.Error(t, err)
		_, _, err = enrolment.Issue(ctx, pool, enrolment.KindEnrol, user, &board, now)
		assert.Error(t, err)
	})

	t.Run("repository issues via the real path", func(t *testing.T) {
		repo := NewRepository(pool)
		issued, err := repo.CreateEnrolmentCode(ctx, enrolment.KindEnrol, user, nil)
		require.NoError(t, err)
		assert.True(t, issued.ExpiresAt.After(time.Now()))
		validated, err := enrolment.Validate(ctx, pool, issued.Code, time.Now())
		require.NoError(t, err)
		assert.Equal(t, validated.ID, issued.ID)
		assert.NoError(t, err)
	})
}
