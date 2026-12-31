// Coverage for tracing blocking questions to their source and back: the
// list/detail count links, grouped question order, exact latest-opening and
// return links, safe stable anchors, degraded reads and post-swap targets.
package main

import (
	"regexp"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/ui/pages"
)

var (
	qnavBlockingLink = regexp.MustCompile(`<a href="([^"]+)"[^>]*data-krill="design-session-blocking-link"`)
	qnavQuestionRow  = regexp.MustCompile(`<li id="([^"]+)" tabindex="-1" data-krill="open-question-row" data-krill-question-id="([^"]+)"`)
	qnavOpeningLink  = regexp.MustCompile(`<a href="([^"]+)"[^>]*data-krill="open-question-opening-link"`)
	qnavReturnLink   = regexp.MustCompile(`(?s)<a\s[^>]*data-krill="revision-event-opened-back"[^>]*>Back to question</a>`)
	qnavAnchorTag    = regexp.MustCompile(`<a\s[^>]*>`)
	qnavAttr         = regexp.MustCompile(`([a-zA-Z0-9-]+)="([^"]*)"`)
	qnavSafeID       = regexp.MustCompile(`^open-question-[A-Za-z0-9_-]+$`)
)

func qnavAttrValue(tag, name string) string {
	for _, m := range qnavAttr.FindAllStringSubmatch(tag, -1) {
		if m[1] == name {
			return m[2]
		}
	}
	return ""
}

func TestDesignQuestionNavigation_ListBlockingCountLinksToQuestions(t *testing.T) {
	productID, sessionID := uuid.New(), uuid.New()
	summary := designSummary(sessionID, productID, "Which flag table?", store.StageInDraft, time.Now(), 2)
	mux := designReadMux(newDesignReadApp(
		fakeDesignSessions{
			byID:      map[uuid.UUID]store.DesignSession{sessionID: {ID: sessionID, ProductID: productID}},
			summaries: designSummaries(productID, summary),
		},
		fakeRevisionEvents{},
	))

	list := get(mux, designProductSessionsPath(productID))
	require.Equal(t, 200, list.Code, list.Body.String())
	row := pageSection(t, list.Body.String(), `data-krill-design-session-id="`+sessionID.String()+`"`, "</tr>")
	link := qnavBlockingLink.FindStringSubmatch(row)
	require.Len(t, link, 2, "the list's blocking count must be a link: %q", row)
	assert.Equal(t, designSessionPath(productID, sessionID)+"#open-questions", link[1])
	assert.Contains(t, row, `data-krill="design-session-blocking"`, "the link still carries the mapper-owned badge")

	detail := get(mux, designSessionPath(productID, sessionID))
	require.Equal(t, 200, detail.Code, detail.Body.String())
	assert.Contains(t, detail.Body.String(), `id="open-questions"`, "the list link target exists on the detail page")
}

func TestDesignQuestionNavigation_DetailCountAndGroupedOrder(t *testing.T) {
	productID, sessionID := uuid.New(), uuid.New()
	log := []store.RevisionEvent{
		func() store.RevisionEvent {
			ev := event(1, store.EventTypeDraft)
			ev.OpenQuestionsDelta.Opened = []store.OpenQuestionOpened{
				{QuestionID: "q-non-first", Text: "first non-blocking", Blocking: false},
				{QuestionID: "q-block-first", Text: "first blocker", Blocking: true},
				{QuestionID: "q-non-second", Text: "second non-blocking", Blocking: false},
				{QuestionID: "q-block-second", Text: "second blocker", Blocking: true},
			}
			return ev
		}(),
	}
	questions := []store.OpenQuestion{
		{QuestionID: "q-non-first", Text: "first non-blocking", Blocking: false, OpenedAtSeqNo: 1},
		{QuestionID: "q-block-first", Text: "first blocker", Blocking: true, OpenedAtSeqNo: 1},
		{QuestionID: "q-non-second", Text: "second non-blocking", Blocking: false, OpenedAtSeqNo: 1},
		{QuestionID: "q-block-second", Text: "second blocker", Blocking: true, OpenedAtSeqNo: 1},
	}
	body := renderTimeline(t, sessionID, productID, log, questions, nil, nil)

	got := parseRenderedOpenQuestions(t, body)
	require.Len(t, got, 4)
	assert.Equal(t, []string{"q-block-first", "q-block-second", "q-non-first", "q-non-second"},
		[]string{got[0].QuestionID, got[1].QuestionID, got[2].QuestionID, got[3].QuestionID},
		"blockers precede other questions and each group keeps its own order")

	links := qnavBlockingLink.FindAllStringSubmatch(body, -1)
	require.NotEmpty(t, links)
	assert.Equal(t, "#open-questions", links[0][1], "the detail count links to the questions region")
	assert.Contains(t, body, `aria-label="View 2 blocking questions"`)
}

func TestDesignQuestionNavigation_ReopenedUnchangedLinksLatestOpening(t *testing.T) {
	productID, sessionID := uuid.New(), uuid.New()
	opening := func(seq int) store.RevisionEvent {
		ev := event(seq, store.EventTypeDraft)
		ev.OpenQuestionsDelta.Opened = []store.OpenQuestionOpened{
			{QuestionID: "q-1", Text: "which store holds the flag?", Blocking: true},
		}
		return ev
	}
	resolving := event(2, store.EventTypeAnswer)
	resolving.OpenQuestionsDelta.Resolved = []string{"q-1"}
	log := []store.RevisionEvent{opening(1), resolving, opening(3), event(4, store.EventTypeRuling)}
	questions := []store.OpenQuestion{
		{QuestionID: "q-1", Text: "which store holds the flag?", Blocking: true, OpenedAtSeqNo: 3},
	}
	body := renderTimeline(t, sessionID, productID, log, questions, nil, nil)

	rail := detailRegion(t, body, regionOpenQuestion, "</section>")
	assert.Contains(t, rail, `id="open-question-q-1" tabindex="-1"`)
	railLink := qnavOpeningLink.FindStringSubmatch(rail)
	require.Len(t, railLink, 2, "the question links to its latest opening")
	assert.Equal(t, "#"+designRoundAnchor(3), railLink[1], "even when the reopened question is unchanged")
	assert.NotContains(t, rail, `href="#`+designRoundAnchor(1)+`"`)

	timeline := detailRegion(t, body, regionRevisionLog, "</section>")
	assert.Contains(t, timeline, `data-krill="revision-event-opened-state">Resolved</span>`)
	assert.Contains(t, timeline, `data-krill="revision-event-opened-state">Open</span>`)
	backs := qnavReturnLink.FindAllString(timeline, -1)
	require.Len(t, backs, 1, "only the latest open opening returns to the rail question")
	tag := qnavAnchorTag.FindString(backs[0])
	assert.Equal(t, "#open-question-q-1", qnavAttrValue(tag, "href"))
	assert.Equal(t, "q-1", qnavAttrValue(tag, "data-krill-question-id"))
}

func TestDesignQuestionNavigation_MultipleQuestionsFromOneRoundReturnUnambiguously(t *testing.T) {
	productID, sessionID := uuid.New(), uuid.New()
	ev := event(1, store.EventTypeDraft)
	ev.OpenQuestionsDelta.Opened = []store.OpenQuestionOpened{
		{QuestionID: "q-flag", Text: "Which flag table?", Blocking: true},
		{QuestionID: "q-rollback", Text: "Roll back or rollback?", Blocking: false},
	}
	questions := []store.OpenQuestion{
		{QuestionID: "q-flag", Text: "Which flag table?", Blocking: true, OpenedAtSeqNo: 1},
		{QuestionID: "q-rollback", Text: "Roll back or rollback?", Blocking: false, OpenedAtSeqNo: 1},
	}
	body := renderTimeline(t, sessionID, productID, []store.RevisionEvent{ev}, questions, nil, nil)

	rail := detailRegion(t, body, regionOpenQuestion, "</section>")
	rows := qnavQuestionRow.FindAllStringSubmatch(rail, -1)
	require.Len(t, rows, 2)
	ids := map[string]string{}
	for _, row := range rows {
		ids[row[2]] = row[1]
		assert.Contains(t, row[1], "open-question-")
	}
	// The source link sits outside the checkbox label, so following it cannot
	// toggle the operator's selection.
	labelBody := regexp.MustCompile(`(?s)<label[^>]*>(.*?)</label>`).FindStringSubmatch(rail)
	require.NotNil(t, labelBody, "operator questions carry a checkbox label")
	assert.NotContains(t, labelBody[1], `data-krill="open-question-opening-link"`)
	assert.Equal(t, "open-question-q-flag", ids["q-flag"])
	assert.Equal(t, "open-question-q-rollback", ids["q-rollback"])

	timeline := detailRegion(t, body, regionRevisionLog, "</section>")
	backs := qnavReturnLink.FindAllString(timeline, -1)
	require.Len(t, backs, 2, "each question opened in the round gets its own return link")
	seenTargets := map[string]bool{}
	seenLabels := map[string]bool{}
	for _, back := range backs {
		tag := qnavAnchorTag.FindString(back)
		href := qnavAttrValue(tag, "href")
		qid := qnavAttrValue(tag, "data-krill-question-id")
		label := qnavAttrValue(tag, "aria-label")
		assert.Equal(t, "#"+ids[qid], href)
		assert.Contains(t, label, qid, "the return link names its own question")
		assert.NotEmpty(t, qid)
		seenTargets[href] = true
		seenLabels[label] = true
	}
	assert.Len(t, seenTargets, 2, "two unambiguous return targets")
	assert.Len(t, seenLabels, 2, "two unambiguous link labels")

	for _, q := range questions {
		assert.Contains(t, rail, q.Text)
	}
}

func TestDesignQuestionNavigation_SafeStableIDsForArbitraryQuestionIDs(t *testing.T) {
	productID, sessionID := uuid.New(), uuid.New()
	rawID := `q:one/# two?`
	log := []store.RevisionEvent{func() store.RevisionEvent {
		ev := event(1, store.EventTypeDraft)
		ev.OpenQuestionsDelta.Opened = []store.OpenQuestionOpened{
			{QuestionID: rawID, Text: "needs a safe anchor", Blocking: true},
		}
		return ev
	}()}
	questions := []store.OpenQuestion{
		{QuestionID: rawID, Text: "needs a safe anchor", Blocking: true, OpenedAtSeqNo: 1},
	}
	render := func() string {
		return renderTimeline(t, sessionID, productID, log, questions, nil, nil)
	}

	first := render()
	rail := detailRegion(t, first, regionOpenQuestion, "</section>")
	rows := qnavQuestionRow.FindAllStringSubmatch(rail, -1)
	require.Len(t, rows, 1)
	anchor := rows[0][1]
	assert.Regexp(t, qnavSafeID, anchor, "question row id must be fragment-safe")
	assert.NotContains(t, anchor, rawID)
	assert.Equal(t, rawID, rows[0][2], "the data hook still names the raw question id")

	assert.NotContains(t, first, "about:invalid", "a colon in the id must not trip URL sanitization")
	assert.Contains(t, first, `href="#`+anchor+`"`)
	second := render()
	secondRail := detailRegion(t, second, regionOpenQuestion, "</section>")
	assert.Contains(t, secondRail, `id="`+anchor+`" tabindex="-1"`,
		"the safe anchor is stable across renders")
	timeline := detailRegion(t, first, regionRevisionLog, "</section>")
	backs := qnavReturnLink.FindAllString(timeline, -1)
	require.Len(t, backs, 1)
	tag := qnavAnchorTag.FindString(backs[0])
	assert.Equal(t, "#"+anchor, qnavAttrValue(tag, "href"))
}

func TestDesignQuestionNavigation_DegradedReadsStayHonest(t *testing.T) {
	productID, sessionID := uuid.New(), uuid.New()
	ev := event(1, store.EventTypeDraft)
	ev.OpenQuestionsDelta.Opened = []store.OpenQuestionOpened{
		{QuestionID: "q-1", Text: "still waiting?", Blocking: true},
	}
	questions := []store.OpenQuestion{
		{QuestionID: "q-1", Text: "still waiting?", Blocking: true, OpenedAtSeqNo: 1},
	}

	t.Run("failed questions read renders no dead return links or count link", func(t *testing.T) {
		body := renderTimeline(t, sessionID, productID, []store.RevisionEvent{ev}, questions, nil, errQuestionsUnavailable)
		rail := detailRegion(t, body, regionOpenQuestion, "</section>")
		assert.Contains(t, rail, `data-krill="open-questions-error"`)
		timeline := detailRegion(t, body, regionRevisionLog, "</section>")
		assert.NotContains(t, timeline, `data-krill="revision-event-opened-back"`,
			"no return link when the question rail did not render")
		assert.NotContains(t, body, `data-krill="design-session-blocking-link"`)
	})

	t.Run("failed log read renders no source links", func(t *testing.T) {
		body := renderTimeline(t, sessionID, productID, nil, questions, errLogUnavailable, nil)
		rail := detailRegion(t, body, regionOpenQuestion, "</section>")
		assert.Contains(t, rail, "still waiting?")
		assert.NotContains(t, rail, `data-krill="open-question-opening-link"`)
		assert.NotContains(t, body, `data-krill="revision-event-opened-back"`)
	})

	t.Run("opening sequence absent from the complete log yields no source link", func(t *testing.T) {
		questionsMissing := []store.OpenQuestion{
			{QuestionID: "q-1", Text: "still waiting?", Blocking: true, OpenedAtSeqNo: 7},
		}
		body := renderTimeline(t, sessionID, productID, []store.RevisionEvent{ev}, questionsMissing, nil, nil)
		rail := detailRegion(t, body, regionOpenQuestion, "</section>")
		assert.Contains(t, rail, `id="open-question-q-1" tabindex="-1"`)
		assert.NotContains(t, rail, `data-krill="open-question-opening-link"`)
	})

	t.Run("empty questions still leave the composer usable", func(t *testing.T) {
		body := renderTimeline(t, sessionID, productID, []store.RevisionEvent{event(1, store.EventTypeDraft)}, nil, nil, nil)
		assert.Contains(t, body, `data-krill="open-questions-empty"`)
		assert.Contains(t, body, `id="follow-up-form"`)
		assert.Contains(t, body, `name="follow_up"`)
		assert.NotContains(t, body, `data-krill="open-question-resolve"`)
	})
}

func TestDesignQuestionNavigation_PostSwapTargetsStayStable(t *testing.T) {
	productID, sessionID := uuid.New(), uuid.New()
	opening := event(1, store.EventTypeDraft)
	opening.OpenQuestionsDelta.Opened = []store.OpenQuestionOpened{
		{QuestionID: "q-block", Text: "Which flag table?", Blocking: true},
		{QuestionID: "q-other", Text: "Roll back or rollback?", Blocking: false},
	}
	re := fakeRevisionEvents{
		bySession: map[uuid.UUID][]store.RevisionEvent{sessionID: {opening}},
		openQuestions: map[uuid.UUID][]store.OpenQuestion{sessionID: {
			{QuestionID: "q-block", Text: "Which flag table?", Blocking: true, OpenedAtSeqNo: 1},
			{QuestionID: "q-other", Text: "Roll back or rollback?", Blocking: false, OpenedAtSeqNo: 1},
		}},
	}
	mux := designReadMux(newDesignReadApp(
		fakeDesignSessions{
			byID:      map[uuid.UUID]store.DesignSession{sessionID: {ID: sessionID, ProductID: productID}},
			summaries: designSummaries(productID, designSummary(sessionID, productID, "rollback", store.StageInDraft, time.Now(), 1)),
		},
		re,
	))
	before := get(mux, designSessionPath(productID, sessionID))
	require.Equal(t, 200, before.Code, before.Body.String())
	assert.Contains(t, before.Body.String(), `aria-label="View 1 blocking questions"`)

	answer := event(2, store.EventTypeAnswer)
	answer.OpenQuestionsDelta.Resolved = []string{"q-block"}
	re.bySession[sessionID] = append(re.bySession[sessionID], answer)
	re.openQuestions[sessionID] = []store.OpenQuestion{
		{QuestionID: "q-other", Text: "Roll back or rollback?", Blocking: false, OpenedAtSeqNo: 1},
	}

	after := hxGet(mux, designSessionPath(productID, sessionID))
	require.Equal(t, 200, after.Code, after.Body.String())
	fragment := after.Body.String()
	assert.Contains(t, fragment, `id="`+pages.DesignSessionRoundAnchor+`"`)
	assert.NotContains(t, fragment, "<main", "the swap is a fragment only")
	assert.NotContains(t, fragment, `id="open-question-q-block"`, "the answered question's target is gone")
	assert.Contains(t, fragment, `id="open-question-q-other" tabindex="-1"`,
		"the remaining question keeps its stable target after the swap")
	assert.Contains(t, fragment, `id="`+designRoundAnchor(2)+`" tabindex="-1"`,
		"the new round target is rendered in the swapped region")
	assert.NotContains(t, fragment, `aria-label="View 1 blocking questions"`,
		"the header count is re-derived inside the swap")
	assert.NotContains(t, fragment, `data-krill="design-session-blocking"`,
		"no blocking badge remains after the only blocker is resolved")
}

func TestDesignQuestionNavigation_UnknownOpeningSeqFallsBackToLatestLoggedOpening(t *testing.T) {
	productID, sessionID := uuid.New(), uuid.New()
	log := []store.RevisionEvent{
		func() store.RevisionEvent {
			ev := event(1, store.EventTypeDraft)
			ev.OpenQuestionsDelta.Opened = []store.OpenQuestionOpened{
				{QuestionID: "q-legacy", Text: "which table?", Blocking: true},
			}
			return ev
		}(),
	}
	questions := []store.OpenQuestion{
		{QuestionID: "q-legacy", Text: "which table?", Blocking: true, OpenedAtSeqNo: 0},
	}
	body := renderTimeline(t, sessionID, productID, log, questions, nil, nil)
	rail := detailRegion(t, body, regionOpenQuestion, "</section>")
	link := qnavOpeningLink.FindStringSubmatch(rail)
	require.Len(t, link, 2)
	assert.Equal(t, "#"+designRoundAnchor(1), link[1])
}

func TestDesignQuestionNavigation_NavigationLinksNeedNoTypedIDsOrCustomCSS(t *testing.T) {
	productID, sessionID := uuid.New(), uuid.New()
	ev := event(1, store.EventTypeDraft)
	ev.OpenQuestionsDelta.Opened = []store.OpenQuestionOpened{
		{QuestionID: "q-1", Text: "which table?", Blocking: true},
	}
	questions := []store.OpenQuestion{
		{QuestionID: "q-1", Text: "which table?", Blocking: true, OpenedAtSeqNo: 1},
	}
	body := renderTimeline(t, sessionID, productID, []store.RevisionEvent{ev}, questions, nil, nil)
	rail := detailRegion(t, body, regionOpenQuestion, "</section>")
	timeline := detailRegion(t, body, regionRevisionLog, "</section>")

	assert.NotContains(t, rail+timeline, "<style", "question navigation must not add custom CSS")
	assert.NotContains(t, rail+timeline, `style=`, "question navigation must use daisyUI classes")
	assert.NotContains(t, rail+timeline, `type="text"`, "no typed question or round identifiers")
	for _, forbidden := range []string{`name="question_id"`, `name="round_id"`, `name="question"`} {
		assert.NotContains(t, rail+timeline, forbidden)
	}
}

// Local sentinel errors so this file's degraded cases do not share a
// fixture with another test file.
var (
	errQuestionsUnavailable = errQNav("questions unavailable")
	errLogUnavailable       = errQNav("log unavailable")
)

type errQNav string

func (e errQNav) Error() string { return string(e) }
