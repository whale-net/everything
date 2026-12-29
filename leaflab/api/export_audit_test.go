package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExportAuditEntry_NoRawTokenFields(t *testing.T) {
	typ := reflect.TypeOf(ExportAuditEntry{})
	forbidden := []string{"token", "secret", "bearer", "password", "authorization"}
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		lower := strings.ToLower(name)
		for _, word := range forbidden {
			assert.NotContains(t, lower, word, "field %q must not store raw credentials", name)
		}
		if strings.Contains(lower, "credential") {
			assert.Equal(t, "CredentialID", name, "only credential identity may be stored")
		}
	}
}

func TestExportAuditInsertArgs_NullHandling(t *testing.T) {
	empty := ""
	args, err := exportAuditInsertArgs(ExportAuditEntry{
		ID:            &empty,
		OIDCSub:       &empty,
		CredentialID:  &empty,
		SelectionJSON: json.RawMessage("   \n\t  "),
		TimeZone:      &empty,
		Format:        &empty,
		Outcome:       "denied",
		ErrorCode:     &empty,
	})
	require.NoError(t, err)
	require.Len(t, args, 13)

	// Index 11 is Outcome; every other field must be nil (SQL NULL).
	for i, arg := range args {
		if i == 11 {
			assert.Equal(t, "denied", arg)
			continue
		}
		assert.Nil(t, arg, "arg[%d] must be nil when unknown or empty", i)
	}
}

func TestExportAuditInsertArgs_EmptyOutcomeRejected(t *testing.T) {
	for _, outcome := range []string{"", "   ", "\t\n"} {
		_, err := exportAuditInsertArgs(ExportAuditEntry{Outcome: outcome})
		require.Error(t, err, "outcome %q must be rejected", outcome)
	}
}

func TestExportAuditInsertArgs_PopulatedFields(t *testing.T) {
	id := "11111111-1111-1111-1111-111111111111"
	requestedAt := time.Date(2026, 12, 29, 6, 0, 0, 0, time.UTC)
	userID := int64(42)
	sub := "oidc-sub-42"
	credID := "22222222-2222-2222-2222-222222222222"
	selection := json.RawMessage(`  {"board_ids":[1,2]}  `)
	rangeStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rangeEnd := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	tz := "America/New_York"
	format := "parquet"
	rowCount := int64(1234)
	errCode := "invalid_range"

	args, err := exportAuditInsertArgs(ExportAuditEntry{
		ID:            &id,
		RequestedAt:   &requestedAt,
		UserID:        &userID,
		OIDCSub:       &sub,
		CredentialID:  &credID,
		SelectionJSON: selection,
		RangeStart:    &rangeStart,
		RangeEnd:      &rangeEnd,
		TimeZone:      &tz,
		Format:        &format,
		RowCount:      &rowCount,
		Outcome:       "error",
		ErrorCode:     &errCode,
	})
	require.NoError(t, err)
	require.Len(t, args, 13)

	assert.Equal(t, &id, args[0])
	assert.Equal(t, &requestedAt, args[1])
	assert.Equal(t, &userID, args[2])
	assert.Equal(t, &sub, args[3])
	assert.Equal(t, &credID, args[4])
	assert.Equal(t, []byte(`{"board_ids":[1,2]}`), args[5])
	assert.Equal(t, &rangeStart, args[6])
	assert.Equal(t, &rangeEnd, args[7])
	assert.Equal(t, &tz, args[8])
	assert.Equal(t, &format, args[9])
	assert.Equal(t, &rowCount, args[10])
	assert.Equal(t, "error", args[11])
	assert.Equal(t, &errCode, args[12])
}

func TestInsertExportAuditSQL_IdempotentAndNoTokenColumn(t *testing.T) {
	upper := strings.ToUpper(insertExportAuditSQL)
	assert.Contains(t, upper, "ON CONFLICT (ID) DO NOTHING")
	for _, word := range []string{"TOKEN", "SECRET", "BEARER", "PASSWORD", "AUTHORIZATION"} {
		assert.NotContains(t, upper, word)
	}
}
