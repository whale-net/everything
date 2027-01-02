// The Open notes tab's kind filter (FR 6340d7f1): the tab offers a Kind select
// beside the milestone select, a chosen kind narrows the tab's rows and its
// count together, and the choice is kept in the page address so paging,
// Refresh, polling and copied links all open on the same table.
package main

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/store"
)

// TestNeedsAttentionKindSelectIsTheStoreEnumeration pins the select's options:
// "All kinds" (the nil filter) then every store note kind, valued by the
// store's wire strings.
func TestNeedsAttentionKindSelectIsTheStoreEnumeration(t *testing.T) {
	f := newNeedsAttentionFilterFixture(t)

	body := fetch(t, f.mux, f.path(needsAttentionTabNotes)).Body.String()
	opts := selectOptions(t, body, `data-krill="needs-attention-kind-select"`)

	require.Len(t, opts, 5, "All kinds plus the store's four note kinds")
	assert.Equal(t, "All kinds", opts[0].Label)
	assert.Empty(t, opts[0].Value, "All kinds is the read's empty kind")
	assert.True(t, opts[0].Selected, "an unfiltered request selects All kinds")
	for i, want := range []string{
		string(store.NoteKindScopeNote),
		string(store.NoteKindComment),
		string(store.NoteKindDeploy),
		string(store.NoteKindCheapExpensiveLater),
	} {
		assert.Equal(t, want, opts[i+1].Value)
		assert.Equal(t, want, opts[i+1].Label)
		assert.False(t, opts[i+1].Selected)
	}
}

// TestNeedsAttentionKindSelectIsOfferedOnTheNotesTabAlone keeps the kind
// control on the queue whose rows carry a kind, and leaves the other three
// tabs without it.
func TestNeedsAttentionKindSelectIsOfferedOnTheNotesTabAlone(t *testing.T) {
	f := newNeedsAttentionFilterFixture(t)

	notes := fetch(t, f.mux, f.path(needsAttentionTabNotes)).Body.String()
	assert.Contains(t, notes, `data-krill="needs-attention-kind-select"`)

	for _, tab := range []string{needsAttentionTabEscalated, needsAttentionTabClaimed, needsAttentionTabCancelled} {
		t.Run(tab, func(t *testing.T) {
			body := fetch(t, f.mux, f.path(tab)).Body.String()
			assert.NotContains(t, body, `data-krill="needs-attention-kind-select"`)
			assert.Contains(t, body, `data-krill="needs-attention-milestone-select"`,
				"the milestone select is every tab's")
		})
	}
}

// TestNeedsAttentionKindFilterNarrowsNotesReadAndCount proves the selected
// kind reaches both the list and the count, so the badge and footer total
// describe the same filtered set as the rows.
func TestNeedsAttentionKindFilterNarrowsNotesReadAndCount(t *testing.T) {
	f := newNeedsAttentionFilterFixture(t)
	f.tasks.notes = []store.OpenNoteRow{
		{NoteID: uuid.New(), Kind: store.NoteKindDeploy, Body: "deploy one"},
		{NoteID: uuid.New(), Kind: store.NoteKindDeploy, Body: "deploy two"},
	}
	f.tasks.counts = map[string]int{needsAttentionTabNotes: 2}

	body := fetch(t, f.mux, f.filterPath(needsAttentionTabNotes, url.Values{
		needsAttentionKindParam: {string(store.NoteKindDeploy)},
	})).Body.String()

	require.Len(t, f.tasks.listKinds, 1, "the notes tab is read once")
	assert.Equal(t, store.NoteKindDeploy, f.tasks.listKinds[0],
		"the kind selects the store's own ListOpenNotesParams.Kind narrowing")

	reads := f.tasks.countKinds[needsAttentionTabNotes]
	require.NotEmpty(t, reads)
	filtered := 0
	for _, kind := range reads {
		if kind == store.NoteKindDeploy {
			filtered++
		}
	}
	assert.Equal(t, 1, filtered, "the notes count carries the same kind filter as the rows")
	assert.Equal(t, 2, needsAttentionBadge(t, body, needsAttentionTabNotes),
		"the tab badge is the kind-filtered count read")
	assert.Contains(t, body, `data-krill="paging-summary">Showing 2 of 2 tasks<`,
		"the footer total is the same kind-filtered count read")
}

// TestNeedsAttentionKindFilterIsEchoedInTheAddress keeps the choice in the
// URL: the selected option is marked, every tab link and the filter form carry
// the kind, and Refresh re-requests the same filtered page.
func TestNeedsAttentionKindFilterIsEchoedInTheAddress(t *testing.T) {
	f := newNeedsAttentionFilterFixture(t)

	target := f.filterPath(needsAttentionTabNotes, url.Values{
		needsAttentionKindParam: {string(store.NoteKindDeploy)},
	})
	body := fetch(t, f.mux, target).Body.String()

	kinds := selectOptions(t, body, `data-krill="needs-attention-kind-select"`)
	assert.False(t, optionOf(t, kinds, "").Selected, "a filtered request does not select All kinds")
	assert.True(t, optionOf(t, kinds, string(store.NoteKindDeploy)).Selected)

	for _, tab := range needsAttentionTabOrder {
		t.Run(tab, func(t *testing.T) {
			q := url.Values{
				needsAttentionTabParam:  {tab},
				needsAttentionKindParam: {string(store.NoteKindDeploy)},
			}
			want := productHref(f.pid, needsAttentionSuffix) + "?" + q.Encode()
			want = strings.ReplaceAll(want, "&", "&amp;")
			assert.Contains(t, body, `href="`+want+`"`,
				"the %s tab's link keeps the kind filter in force", tab)
		})
	}
	assert.Contains(t, body, `name="`+needsAttentionKindParam+`"`, "the filter form submits the kind")
	assert.Contains(t, body, `hx-get="`+strings.ReplaceAll(target, "&", "&amp;")+`"`,
		"Refresh re-requests the filtered page")

	// A poll or results-only swap uses the operator's request URI too.
	f.tasks.listKinds = nil
	rec := fetchHX(t, f.mux, target, "ops-results")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, f.tasks.listKinds, 1)
	assert.Equal(t, store.NoteKindDeploy, f.tasks.listKinds[0],
		"the results swap is read under the same kind filter")
}

// TestNeedsAttentionKindFilteredEmptyNamesTheKind: a kind filter that matched
// nothing says which filter was in force rather than claiming the queue is
// empty.
func TestNeedsAttentionKindFilteredEmptyNamesTheKind(t *testing.T) {
	f := newNeedsAttentionFilterFixture(t)
	f.tasks.notes = nil

	filtered := fetch(t, f.mux, f.filterPath(needsAttentionTabNotes, url.Values{
		needsAttentionKindParam: {string(store.NoteKindDeploy)},
	})).Body.String()
	assert.Contains(t, filtered, `data-krill="needs-attention-empty"`)
	assert.Contains(t, filtered, "No open notes match these filters.")
	assert.Contains(t, filtered, "kind deploy")

	unfiltered := fetch(t, f.mux, f.path(needsAttentionTabNotes)).Body.String()
	assert.Contains(t, unfiltered, "No open notes.")
	assert.NotContains(t, unfiltered, `data-krill="needs-attention-empty"`)
}

// TestNeedsAttentionUnknownKindIsRejected refuses a kind outside the store's
// enumeration the way a malformed reason is refused: 400, and no read.
func TestNeedsAttentionUnknownKindIsRejected(t *testing.T) {
	f := newNeedsAttentionFilterFixture(t)

	rec := fetch(t, f.mux, f.filterPath(needsAttentionTabNotes, url.Values{
		needsAttentionKindParam: {"bogus"},
	}))
	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, f.tasks.listKinds, "a refused kind reads nothing")
}

// TestNeedsAttentionNotesPagingTotalBindsTheKindFilter: the paging footer's
// total and the rows share the kind filter, and Next keeps the kind in its
// address.
func TestNeedsAttentionNotesPagingTotalBindsTheKindFilter(t *testing.T) {
	f, tasks := newNeedsAttentionPagingFixture(t)

	body := fetch(t, f.mux, f.filterPath(needsAttentionTabNotes, url.Values{
		needsAttentionMilestoneParam: {needsAttentionFilterMilestone.String()},
		needsAttentionKindParam:      {string(store.NoteKindDeploy)},
	})).Body.String()

	assert.Contains(t, body, `data-krill="paging-summary">Showing 2 of 2 tasks<`,
		"the kind filter narrows the total to the rows it left")
	assert.Equal(t, 2, needsAttentionBadge(t, body, needsAttentionTabNotes))
	assert.NotContains(t, body, "note three", "the scope-note is outside the deploy kind filter")
	assertFooterTotalIsTheCountForTheSameSet(t, f, tasks, needsAttentionTabNotes)

	// With a page size smaller than the filtered set, Next carries the kind.
	next := fetch(t, f.mux, f.filterPath(needsAttentionTabNotes, url.Values{
		needsAttentionMilestoneParam: {needsAttentionFilterMilestone.String()},
		needsAttentionKindParam:      {string(store.NoteKindDeploy)},
		opsPageSizeParam:             {"1"},
	})).Body.String()
	nextHref := pagingNextHref(t, next)
	u, err := url.Parse(nextHref)
	require.NoError(t, err)
	assert.Equal(t, string(store.NoteKindDeploy), u.Query().Get(needsAttentionKindParam),
		"Next keeps the kind filter")
}
