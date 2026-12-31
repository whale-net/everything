package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/ui/pages"
)

func TestMilestoneDetailSelectedView(t *testing.T) {
	mux := detailCardMux(t, nil)
	path := "/products/" + milestoneDetailProductID.String() + "/milestones/" + detailPartialID.String()
	for _, view := range []struct {
		query, tab string
	}{
		{"", "overview"},
		{"?tab=unknown", "overview"},
		{"?tab=delivery", "delivery"},
	} {
		t.Run(view.tab+view.query, func(t *testing.T) {
			full := fetch(t, mux, path+view.query)
			require.Equal(t, http.StatusOK, full.Code)
			assert.Contains(t, full.Body.String(), "<html")
			assert.NotEmpty(t, full.Header().Get("Set-Cookie"))
			assert.Contains(t, full.Header().Values("Vary"), "HX-Request")

			req := httptest.NewRequest(http.MethodGet, path+view.query, nil)
			req.Header.Set("HX-Request", "true")
			swap := httptest.NewRecorder()
			mux.ServeHTTP(swap, req)
			require.Equal(t, http.StatusOK, swap.Code)
			assert.Empty(t, swap.Header().Values("Set-Cookie"))
			root := topLevelElement(t, swap.Body.String())
			id, _ := attrOfNode(root, "id")
			require.Equal(t, pages.MilestoneDetailAnchor, id)
			assert.Contains(t, full.Body.String(), swap.Body.String(), "the shell composes exactly the same region")

			markup := swap.Body.String()
			for _, tab := range []struct{ key, href string }{
				{"overview", path}, {"delivery", path + "?tab=delivery"},
			} {
				href := `href="` + tab.href + `"`
				opening := regionBetween(t, markup, `id="milestone-view-`+tab.key+`"`, ">")
				assert.Contains(t, opening, href)
				assert.Contains(t, opening, `hx-get="`+tab.href+`"`)
				assert.Contains(t, opening, `hx-target="#`+pages.MilestoneDetailAnchor+`"`)
				assert.Contains(t, opening, `hx-swap="outerHTML"`)
				assert.Contains(t, opening, `hx-push-url="true"`)
				assert.Contains(t, opening, `hx-indicator="this"`)
				assert.Equal(t, tab.key == view.tab, strings.Contains(opening, `aria-current="true"`))
			}
			if view.tab == "delivery" {
				assert.Contains(t, markup, `data-krill="milestone-delivery-card"`)
			} else {
				assert.NotContains(t, markup, `data-krill="milestone-delivery-card"`)
			}
			assert.Contains(t, markup, `data-krill="milestone-detail-rail"`)
		})
	}
}

func TestMilestoneDetailNavigatesToBothCutsAndBack(t *testing.T) {
	mux, _ := cardMux(t, cardProgress, nil)
	prefix := "/products/" + cardProductID.String()
	parent := prefix + "/milestones/" + cardMilestoneID.String()
	parentPage := fetch(t, mux, parent)
	require.Equal(t, http.StatusOK, parentPage.Code)

	for _, child := range []struct {
		id   uuid.UUID
		name string
	}{
		{cardPebbleOneID, "P0 Console reads"},
		{cardPebbleTwoID, "P2b Task detail"},
	} {
		t.Run(child.name, func(t *testing.T) {
			path := prefix + "/milestones/" + child.id.String()
			row := regionBetween(t, parentPage.Body.String(), `data-krill-milepebble-id="`+child.id.String()+`"`, "</tr>")
			require.Contains(t, row, `href="`+path+`"`)
			assert.Contains(t, row, `data-krill="milestone-milepebble-name">`+child.name+`</a>`)

			for _, query := range []string{"", "?tab=delivery"} {
				rec := fetch(t, mux, path+query)
				require.Equal(t, http.StatusOK, rec.Code)
				markup := rec.Body.String()
				assert.Contains(t, markup, `data-krill="page-title">`+child.name+`</h1>`)
				assert.Contains(t, markup, `href="`+parent+query+`">M13 Milestones table</a>`)
				for _, suffix := range []string{"/tasks", "/board"} {
					assert.Contains(t, markup, `href="`+prefix+suffix+`?container_id=`+child.id.String()+`&amp;scope=milepebble"`)
				}
				link := path + "/status-history" + query
				assert.Contains(t, markup, `href="`+link+`"`)
				history := fetch(t, mux, link)
				require.Equal(t, http.StatusOK, history.Code)
				assert.Contains(t, history.Body.String(), `href="`+path+query+`"`)
			}
		})
	}
}

func TestMilestoneDetailSwapErrorsStayInTheirRegion(t *testing.T) {
	ok := milestoneDetailMux(t, milestoneDetailListing, nil)
	outage := milestoneDetailMux(t, milestoneDetailListing, assert.AnError)
	prefix := "/products/" + milestoneDetailProductID.String() + "/milestones/"
	for _, tc := range []struct {
		mux     *http.ServeMux
		path    string
		problem string
	}{
		{ok, prefix + "wrong-format", "That link does not name a milestone"},
		{ok, prefix + otherDetailProductID.String(), "No milestone or milepebble with that id belongs to this product."},
		{ok, "/products/" + otherDetailProductID.String() + "/milestones/" + milestoneDetailContainerID.String(), "No product in your scope matches that id."},
		{outage, prefix + milestoneDetailContainerID.String(), "milestones could not be read"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path+"?tab=delivery", nil)
		req.Header.Set("HX-Request", "true")
		rec := httptest.NewRecorder()
		tc.mux.ServeHTTP(rec, req)
		require.Equal(t, http.StatusOK, rec.Code)
		assert.Empty(t, rec.Header().Values("Set-Cookie"))
		root := topLevelElement(t, rec.Body.String())
		id, _ := attrOfNode(root, "id")
		assert.Equal(t, pages.MilestoneDetailAnchor, id)
		assert.Contains(t, textOf(root), tc.problem)
		assert.NotContains(t, rec.Body.String(), `data-krill="milestone-open-tasks"`)
	}
}
