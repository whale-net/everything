package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	manmanpb "github.com/whale-net/everything/manmanv2/protos"
	"github.com/whale-net/everything/manmanv2/ui/components"
)

// Test plan #2 (UI half): every save outcome re-renders the posted draft
// unchanged, in the matching editor state.
func TestMapEditorSaveResult_KeepsPostedDraft(t *testing.T) {
	invalid, err := status.New(codes.InvalidArgument, "invalid").WithDetails(&errdetails.BadRequest{
		FieldViolations: []*errdetails.BadRequest_FieldViolation{
			{Field: "patches[0].patch_content", Description: "not valid JSON"},
		},
	})
	require.NoError(t, err)

	savedAt := time.Date(2026, 12, 1, 10, 30, 0, 0, time.UTC)
	conflict, err := status.New(codes.FailedPrecondition, "stale").WithDetails(&manmanpb.ScopeConflict{
		CurrentVersion: 9,
		SavedBy:        "alice",
		SavedAt:        savedAt.Unix(),
		CurrentContent: &manmanpb.ScopeConflict_PatchScope{PatchScope: &manmanpb.ConfigurationPatchScope{}},
	})
	require.NoError(t, err)

	cases := []struct {
		name      string
		err       error
		state     components.EditorState
		errs      []components.FieldError
		saveError string
		conflict  bool
	}{
		{name: "ok", err: nil, state: components.EditorClean},
		{name: "invalid argument field violations", err: invalid.Err(), state: components.EditorInvalid,
			errs: []components.FieldError{{Field: "patches[0].patch_content", Message: "not valid JSON"}}},
		{name: "invalid argument without details", err: status.Error(codes.InvalidArgument, "bad label"),
			state: components.EditorInvalid, errs: []components.FieldError{{Message: "bad label"}}},
		{name: "failed precondition scope conflict", err: conflict.Err(), state: components.EditorConflict, conflict: true},
		{name: "failed precondition rule rejection", err: status.Error(codes.FailedPrecondition, "action used by volume saves"),
			state: components.EditorInvalid, errs: []components.FieldError{{Message: "action used by volume saves"}}},
		{name: "unavailable", err: status.Error(codes.Unavailable, "conn refused"), state: components.EditorSaveFailed, saveError: saveUnreachableMessage},
		{name: "deadline exceeded status", err: status.Error(codes.DeadlineExceeded, "slow"), state: components.EditorSaveFailed, saveError: saveUnreachableMessage},
		{name: "context timeout", err: fmt.Errorf("save: %w", context.DeadlineExceeded), state: components.EditorSaveFailed, saveError: saveUnreachableMessage},
		{name: "internal", err: status.Error(codes.Internal, "db exploded"), state: components.EditorSaveFailed, saveError: "db exploded"},
		{name: "non-status error", err: errors.New("boom"), state: components.EditorSaveFailed, saveError: "boom"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			draft := url.Values{
				"expected_version": {"7"},
				"patch_content":    {"  {\"a\": 1}\n  "},
				"label":            {"first", "second"},
			}
			want := url.Values{}
			for k, v := range draft {
				want[k] = append([]string(nil), v...)
			}
			// Stale per-state fields on base must be cleared, not leaked.
			base := components.EditorFrameData{
				Scope:     "config:12:patches:3",
				Version:   7,
				State:     components.EditorDirty,
				Changes:   2,
				Errors:    []components.FieldError{{Message: "stale"}},
				Warnings:  []string{"stale"},
				SaveError: "stale",
				Conflict:  &components.EditorConflictInfo{SavedBy: "stale"},
			}
			var rendered any
			res := mapEditorSaveResult(base, draft, tc.err, func(v any) string {
				rendered = v
				return "current-content"
			})

			assert.Equal(t, want, res.Draft, "posted draft must be kept unchanged")
			assert.Equal(t, tc.state, res.Frame.State)
			assert.Equal(t, "config:12:patches:3", res.Frame.Scope)
			assert.Equal(t, int64(7), res.Frame.Version, "draft's expected version must be kept")
			assert.Equal(t, tc.errs, res.Frame.Errors)
			assert.Nil(t, res.Frame.Warnings)
			assert.Equal(t, tc.saveError, res.Frame.SaveError)
			if tc.state == components.EditorClean {
				assert.Equal(t, 0, res.Frame.Changes)
			} else {
				assert.True(t, res.Frame.IsDirty(), "failed outcome must stay dirty")
			}
			if tc.conflict {
				require.NotNil(t, res.Frame.Conflict)
				assert.Equal(t, int64(9), res.Frame.Conflict.CurrentVersion)
				assert.Equal(t, "alice", res.Frame.Conflict.SavedBy)
				assert.Equal(t, savedAt, res.Frame.Conflict.SavedAt)
				assert.Equal(t, "current-content", res.Frame.Conflict.CurrentContent)
				assert.IsType(t, &manmanpb.ConfigurationPatchScope{}, rendered)
			} else {
				assert.Nil(t, res.Frame.Conflict)
			}
		})
	}
}
