package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	leaflabapipb "github.com/whale-net/everything/leaflab/api/proto"
)

type releaseBoardFake struct {
	leaflabapipb.LeafLabAPIClient
	released []int64
	err      error
}

func (f *releaseBoardFake) ReleaseBoard(_ context.Context, in *leaflabapipb.ReleaseBoardRequest, _ ...grpc.CallOption) (*leaflabapipb.ReleaseBoardResponse, error) {
	f.released = append(f.released, in.GetBoardId())
	return &leaflabapipb.ReleaseBoardResponse{}, f.err
}

func TestHandleReleaseBoard(t *testing.T) {
	cases := []struct {
		name     string
		form     url.Values
		err      error
		calls    int
		location string
	}{
		{"released", url.Values{"confirm": {"1"}}, nil, 1, "/boards"},
		{"not confirmed", url.Values{}, nil, 0, "/boards/7?tab=edit&release_error="},
		{"refused", url.Values{"confirm": {"1"}}, status.Error(codes.PermissionDenied, "no"), 1,
			"/boards/7?tab=edit&release_error=" + url.QueryEscape("You do not own this board.")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := &releaseBoardFake{err: tc.err}
			req := httptest.NewRequest(http.MethodPost, "/boards/7/release", strings.NewReader(tc.form.Encode()))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			req.SetPathValue("board_id", "7")
			rec := httptest.NewRecorder()
			(&App{api: &LeafLabClient{api: f}}).handleReleaseBoard(rec, req)

			if len(f.released) != tc.calls {
				t.Fatalf("ReleaseBoard calls = %v, want %d", f.released, tc.calls)
			}
			got := rec.Header().Get("Location")
			if rec.Code != http.StatusSeeOther || !strings.HasPrefix(got, tc.location) {
				t.Fatalf("status %d, Location %q, want prefix %q", rec.Code, got, tc.location)
			}
		})
	}
}
