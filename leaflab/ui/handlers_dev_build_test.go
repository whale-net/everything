package main

import (
	"strings"
	"testing"
)

const (
	devBuildFlag  = ">Dev build</span>"
	devBuildLine  = "This build is not a published release."
	devBuildViews = "tab=overview tab=history tab=edit"
)

// The flag shows in the header on every tab and again beside the running
// build on Build history; the explanation appears once per page.
func TestBoardDevBuild_OwnerSeesFlag(t *testing.T) {
	for _, query := range strings.Fields(devBuildViews) {
		t.Run(query, func(t *testing.T) {
			f := newFirmwareAPIFake(true)
			f.status.DevBuild = true
			f.status.DevBuildCommit = "deadbeef-dirty"
			body := firmwarePage(t, f, query)
			want := 1
			if query == "tab=history" {
				want = 2
			}
			if n := strings.Count(body, devBuildFlag); n != want {
				t.Errorf("flag count = %d, want %d; body: %s", n, want, body)
			}
			if n := strings.Count(body, devBuildLine); n != 1 {
				t.Errorf("explanation count = %d, want 1", n)
			}
			assertContains(t, body, "badge-warning", "Source commit", "deadbeef-dirty")
		})
	}
}

func TestBoardDevBuild_NoCommitOrBuildNumber(t *testing.T) {
	for _, query := range strings.Fields(devBuildViews) {
		t.Run(query, func(t *testing.T) {
			f := newFirmwareAPIFake(true)
			f.status.DevBuild = true
			f.status.RunningBuild = 0
			body := firmwarePage(t, f, query)
			assertContains(t, body, devBuildFlag, devBuildLine)
			assertNotContains(t, body, "Source commit")
		})
	}
}

func TestBoardDevBuild_PublishedReleaseNotFlagged(t *testing.T) {
	for _, devOTA := range []bool{true, false} {
		for _, query := range strings.Fields(devBuildViews) {
			f := newFirmwareAPIFake(true)
			f.status.DevOta = devOTA
			assertNotContains(t, firmwarePage(t, f, query), devBuildFlag, devBuildLine)
		}
	}
}

func TestBoardDevBuild_NonOwnerSeesNothing(t *testing.T) {
	for _, query := range strings.Fields(devBuildViews) {
		f := newFirmwareAPIFake(false)
		f.status.DevBuild = true
		f.status.DevBuildCommit = "deadbeef-dirty"
		assertNotContains(t, firmwarePage(t, f, query), devBuildFlag, devBuildLine, "deadbeef-dirty")
		if len(f.statusReqs) != 0 {
			t.Errorf("%s: firmware status read for a non-owner", query)
		}
	}
}
