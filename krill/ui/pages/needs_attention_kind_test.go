package pages

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// needsAttentionKindPageData builds a Needs attention page whose filter bar
// carries the supplied kind select state, for the markup-level cases below.
func needsAttentionKindPageData(showKind bool, kinds []NeedsAttentionFilterOption) NeedsAttentionData {
	return NeedsAttentionData{
		Tab:       "notes",
		UpdatedAt: "2026-01-02T03:04:05Z",
		Filter: NeedsAttentionFilterBar{
			Path:       "/products/p/needs-attention",
			Milestones: []NeedsAttentionFilterOption{{Label: "All milestones", Selected: true}},
			ShowKind:   showKind,
			Kinds:      kinds,
		},
		Results: NeedsAttentionFilteredEmpty(NeedsAttentionEmptyData{
			Headline: "No open notes match these filters.",
			Detail:   "Filtering by kind deploy.",
		}),
	}
}

// TestNeedsAttentionKindSelectRendersOnTheNotesTab asserts the kind control's
// markup: its store wire name, its aria label, and one option per kind with the
// selected one marked.
func TestNeedsAttentionKindSelectRendersOnTheNotesTab(t *testing.T) {
	kinds := []NeedsAttentionFilterOption{
		{Label: "All kinds"},
		{Value: "scope-note", Label: "scope-note"},
		{Value: "comment", Label: "comment"},
		{Value: "deploy", Label: "deploy", Selected: true},
		{Value: "cheap-expensive-later", Label: "cheap-expensive-later"},
	}
	got := render(t, NeedsAttention(needsAttentionKindPageData(true, kinds)))

	assert.Contains(t, got, `name="kind"`,
		"the select submits the shared wire parameter")
	assert.Contains(t, got, `data-krill="needs-attention-kind-select"`)
	assert.Contains(t, got, `aria-label="Kind"`)
	for _, chunk := range strings.Split(got, "<option")[1:] {
		close := strings.Index(chunk, ">")
		require.GreaterOrEqual(t, close, 0)
		tag := chunk[:close]
		if strings.Contains(tag, `value="deploy"`) {
			assert.Contains(t, tag, "selected", "the chosen kind is marked selected")
		}
	}
	assert.Contains(t, got, `data-krill-kind-option="deploy"`)
	assert.Contains(t, got, "cheap-expensive-later",
		"the store's full note kind enumeration is offered")
}

// TestNeedsAttentionKindSelectIsAbsentWhenShowKindIsFalse keeps the control off
// every tab but Open notes.
func TestNeedsAttentionKindSelectIsAbsentWhenShowKindIsFalse(t *testing.T) {
	got := render(t, NeedsAttention(needsAttentionKindPageData(false, nil)))
	assert.NotContains(t, got, `data-krill="needs-attention-kind-select"`)
	assert.NotContains(t, got, `name="kind"`)
}
