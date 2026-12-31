// Coverage for the complete discussion history: stable round anchors, round
// links and the newest-activity jump, represented-subject attribution, and
// per-opening open/resolved state derived from the log and the open-question
// read without inventing resolutions.
package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/ui/components"
)

func discussionEventOpening(seqNo int, et store.EventType, opened ...store.OpenQuestionOpened) store.RevisionEvent {
	ev := event(seqNo, et)
	ev.OpenQuestionsDelta.Opened = opened
	return ev
}

func discussionEventResolving(seqNo int, et store.EventType, resolved ...string) store.RevisionEvent {
	ev := event(seqNo, et)
	ev.OpenQuestionsDelta.Resolved = resolved
	return ev
}

func TestDiscussionHistory_CompleteOrderedRoundsAndUniqueAnchors(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	log := []store.RevisionEvent{
		discussionEventOpening(1, store.EventTypeDraft,
			store.OpenQuestionOpened{QuestionID: "q-1", Text: "which store?", Blocking: true}),
		event(2, store.EventTypeAnswer),
		event(3, store.EventTypeSignoff),
		event(4, store.EventTypeRuling),
	}
	questions := []store.OpenQuestion{
		{QuestionID: "q-1", Text: "which store?", Blocking: true, OpenedAtSeqNo: 1},
	}
	history := buildDiscussionHistory(log, questions, true, now)
	require.Len(t, history.Rounds, len(log), "one round per logged event")
	seen := map[string]bool{}
	for i, ev := range log {
		row := history.Rounds[i]
		assert.Equal(t, ev.SeqNo, row.SeqNo, "round %d keeps the log's order", i)
		assert.Equal(t, designRoundAnchor(ev.SeqNo), row.Anchor, "round %d has the stable session-local anchor", i)
		assert.False(t, seen[row.Anchor], "anchor %q must be unique", row.Anchor)
		seen[row.Anchor] = true
		assert.Equal(t, ev.ID.String(), row.ID)
		assert.Equal(t, string(ev.EventType), row.EventType)
		assert.Equal(t, subjectLabel(ev.Acting), row.Acting)
		assert.Equal(t, revisionEventSummary(ev), row.Summary)
	}
	assert.Equal(t, designRoundAnchor(4), history.NewestAnchor, "newest activity is the last round in log order")
	assert.Equal(t, 1, history.LatestOpeningSeq["q-1"])
	assert.Equal(t, designRoundAnchor(1), history.LatestOpeningAnchor["q-1"])
}

func TestDiscussionHistory_RepresentedSubjectComparesRealSubjects(t *testing.T) {
	alice := store.Subject{Iss: "https://idp.test", Sub: "alice", Kind: store.SubjectKindHuman}
	aliceOtherIssuer := store.Subject{Iss: "https://other-idp.test", Sub: "alice", Kind: store.SubjectKindHuman}
	aliceService := store.Subject{Iss: "https://idp.test", Sub: "alice", Kind: store.SubjectKindService}
	svc := store.Subject{Iss: "https://svc.test", Sub: "agent", Kind: store.SubjectKindService}

	t.Run("same subject does not render a represented identity", func(t *testing.T) {
		ev := event(1, store.EventTypeDraft)
		ev.Acting = alice
		ev.OnBehalfOf = alice
		rows := revisionEventRows([]store.RevisionEvent{ev}, time.Now())
		require.Len(t, rows, 1)
		assert.False(t, rows[0].OnBehalfOfDiffers)
	})

	t.Run("zero on-behalf-of does not render", func(t *testing.T) {
		ev := event(1, store.EventTypeDraft)
		ev.Acting = alice
		rows := revisionEventRows([]store.RevisionEvent{ev}, time.Now())
		require.Len(t, rows, 1)
		assert.False(t, rows[0].OnBehalfOfDiffers)
	})

	t.Run("different real subjects render even with matching sub", func(t *testing.T) {
		cases := []struct {
			name     string
			acting   store.Subject
			onBehalf store.Subject
		}{
			{"issuer differs", alice, aliceOtherIssuer},
			{"kind differs", alice, aliceService},
			{"actor differs", alice, svc},
		}
		for _, tc := range cases {
			ev := event(1, store.EventTypeDraft)
			ev.Acting = tc.acting
			ev.OnBehalfOf = tc.onBehalf
			rows := revisionEventRows([]store.RevisionEvent{ev}, time.Now())
			require.Len(t, rows, 1, tc.name)
			assert.True(t, rows[0].OnBehalfOfDiffers, tc.name)
			assert.Equal(t, subjectLabel(tc.onBehalf), rows[0].OnBehalfOf, tc.name)
		}
	})
}

func TestDiscussionHistory_ExplicitResolutionsOnly(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	first := discussionEventOpening(1, store.EventTypeDraft,
		store.OpenQuestionOpened{QuestionID: "q-1", Text: "which store?", Blocking: true},
		store.OpenQuestionOpened{QuestionID: "q-10", Text: "durability?", Blocking: false},
	)
	answer := discussionEventResolving(2, store.EventTypeAnswer, "q-10")
	answer.OpenQuestionsDelta.Opened = []store.OpenQuestionOpened{
		{QuestionID: "q-followup", Text: "answer text mentions resolved q-1", Blocking: false},
	}
	later := event(3, store.EventTypeRuling)

	questions := []store.OpenQuestion{
		{QuestionID: "q-1", Text: "which store?", Blocking: true, OpenedAtSeqNo: 1},
		{QuestionID: "q-followup", Text: "answer text mentions resolved q-1", Blocking: false, OpenedAtSeqNo: 2},
	}
	history := buildDiscussionHistory([]store.RevisionEvent{first, answer, later}, questions, true, now)

	assert.Empty(t, history.Rounds[0].ResolvedQuestions)
	assert.Equal(t, []string{"q-10"}, history.Rounds[1].ResolvedQuestions,
		"only the delta's own explicit resolution attaches to that round")
	assert.Empty(t, history.Rounds[2].ResolvedQuestions,
		"later activity does not acquire an unrelated resolution")

	require.Len(t, history.Rounds[0].OpenedQuestions, 2)
	assert.Equal(t, "open", history.Rounds[0].OpenedQuestions[0].State,
		"q-1 is still open: it is not resolved by an unrelated q-10 prefix")
	assert.Equal(t, "resolved", history.Rounds[0].OpenedQuestions[1].State,
		"q-10 was explicitly resolved by its own exact id")
	require.Len(t, history.Rounds[1].OpenedQuestions, 1)
	assert.Equal(t, "open", history.Rounds[1].OpenedQuestions[0].State,
		"answer follow-up text is just text, not a resolution")
	assert.Contains(t, history.Rounds[1].Summary, "resolved q-10")
	assert.NotContains(t, history.Rounds[2].Summary, "q-1")
}

func TestDiscussionHistory_ResolvedThenReopenedSameIdentifier(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	log := []store.RevisionEvent{
		discussionEventOpening(1, store.EventTypeDraft,
			store.OpenQuestionOpened{QuestionID: "q-1", Text: "first follow-up", Blocking: true}),
		discussionEventResolving(2, store.EventTypeAnswer, "q-1"),
		discussionEventOpening(3, store.EventTypeDraft,
			store.OpenQuestionOpened{QuestionID: "q-1", Text: "second follow-up", Blocking: false}),
	}
	questions := []store.OpenQuestion{
		{QuestionID: "q-1", Text: "second follow-up", Blocking: false, OpenedAtSeqNo: 3},
	}
	history := buildDiscussionHistory(log, questions, true, now)
	require.Len(t, history.Rounds, 3)
	require.Len(t, history.Rounds[0].OpenedQuestions, 1)
	require.Len(t, history.Rounds[2].OpenedQuestions, 1)
	assert.Equal(t, "resolved", history.Rounds[0].OpenedQuestions[0].State,
		"the first opening was explicitly resolved before reopening")
	assert.Equal(t, "open", history.Rounds[2].OpenedQuestions[0].State,
		"the latest opening is the currently open one")
	assert.Equal(t, []string{"q-1"}, history.Rounds[1].ResolvedQuestions)
	assert.Equal(t, 3, history.LatestOpeningSeq["q-1"],
		"the latest opening is the reopened occurrence")
	assert.Equal(t, designRoundAnchor(3), history.LatestOpeningAnchor["q-1"])
}

func TestDiscussionHistory_LinksStatesAndNewestJump(t *testing.T) {
	sessionID, productID := uuid.New(), uuid.New()
	log := []store.RevisionEvent{
		discussionEventOpening(1, store.EventTypeDraft,
			store.OpenQuestionOpened{QuestionID: "q-1", Text: "first follow-up", Blocking: true}),
		discussionEventResolving(2, store.EventTypeAnswer, "q-1"),
		discussionEventOpening(3, store.EventTypeDraft,
			store.OpenQuestionOpened{QuestionID: "q-1", Text: "second follow-up", Blocking: false}),
	}
	questions := []store.OpenQuestion{
		{QuestionID: "q-1", Text: "second follow-up", Blocking: false, OpenedAtSeqNo: 3},
	}
	body := renderTimeline(t, sessionID, productID, log, questions, nil, nil)
	region := detailRegion(t, body, regionRevisionLog, "</section>")

	// Stable ids and a link from every round, including an arbitrary older one.
	for seq := 1; seq <= 3; seq++ {
		anchor := designRoundAnchor(seq)
		assert.Contains(t, region, `id="`+anchor+`"`, "round %d is a stable fragment target", seq)
		assert.Contains(t, region, `href="#`+anchor+`"`, "round %d has a copyable link to itself", seq)
	}
	assert.Equal(t, 3, strings.Count(region, `id="design-round-`), "every round target is unique")

	// The newest-activity jump points at the last round in log order.
	assert.Contains(t, region, `data-krill="newest-activity-jump">Jump to newest activity</a>`)
	assert.Contains(t, region, `href="#`+designRoundAnchor(3)+`" class="btn btn-ghost btn-sm" data-krill="newest-activity-jump"`)

	// Visible sequence and exact time, plus visible opened follow-up text and states.
	assert.Contains(t, region, `data-krill="revision-event-link"`)
	assert.Contains(t, region, `data-krill="revision-event-exact">`)
	assert.Contains(t, region, "first follow-up")
	assert.Contains(t, region, "second follow-up")
	assert.Equal(t, 2, strings.Count(region, `data-krill="revision-event-opened-state"`),
		"each opening carries its current state badge")
	assert.Contains(t, region, `data-krill="revision-event-opened-state">Resolved</span>`)
	assert.Contains(t, region, `data-krill="revision-event-opened-state">Open</span>`)
	assert.Contains(t, region, `data-krill="revision-event-opened-back"`)

	// The rail question links directly to the latest opening round, even after reopening.
	rail := detailRegion(t, body, regionOpenQuestion, "</section>")
	assert.Contains(t, rail, `id="open-question-q-1"`, "the originating question is a focusable return target")
	assert.Contains(t, rail, `href="#`+designRoundAnchor(3)+`"`, "the question links to the reopened opening round")
	assert.Contains(t, rail, `data-krill="open-question-opening-link"`)
	assert.NotContains(t, rail, `href="#`+designRoundAnchor(1)+`"`, "it must not point at the superseded opening")
}

func TestDiscussionHistory_EmptyAndFailedReads(t *testing.T) {
	sessionID, productID := uuid.New(), uuid.New()
	opening := discussionEventOpening(1, store.EventTypeDraft,
		store.OpenQuestionOpened{QuestionID: "q-1", Text: "needs a decision", Blocking: true})
	questions := []store.OpenQuestion{
		{QuestionID: "q-1", Text: "needs a decision", Blocking: true, OpenedAtSeqNo: 1},
	}

	t.Run("empty reads render empty states without links", func(t *testing.T) {
		body := renderTimeline(t, sessionID, productID, nil, nil, nil, nil)
		region := detailRegion(t, body, regionRevisionLog, "</section>")
		assert.Contains(t, region, `data-krill="revision-events-empty"`)
		assert.NotContains(t, region, `data-krill="newest-activity-jump"`)
		assert.NotContains(t, region, `data-krill="revision-event-link"`)
		rail := detailRegion(t, body, regionOpenQuestion, "</section>")
		assert.Contains(t, rail, `data-krill="open-questions-empty"`)
	})

	t.Run("failed log keeps the question region and invents no resolution", func(t *testing.T) {
		body := renderTimeline(t, sessionID, productID, nil, questions,
			fmt.Errorf("log unavailable"), nil)
		region := detailRegion(t, body, regionRevisionLog, "</section>")
		assert.Contains(t, region, `data-krill="revision-events-error"`)
		assert.NotContains(t, region, `data-krill="newest-activity-jump"`)
		assert.NotContains(t, region, `data-krill="revision-event-timeline"`)
		rail := detailRegion(t, body, regionOpenQuestion, "</section>")
		assert.Contains(t, rail, "needs a decision")
		assert.NotContains(t, rail, `data-krill="open-question-opening-link"`,
			"no link to a round that did not render")
		assert.NotContains(t, body, `data-krill="revision-event-opened-state">Resolved</span>`)
	})

	t.Run("failed questions keep the timeline and do not invent resolution", func(t *testing.T) {
		body := renderTimeline(t, sessionID, productID, []store.RevisionEvent{opening}, nil, nil,
			fmt.Errorf("questions unavailable"))
		region := detailRegion(t, body, regionRevisionLog, "</section>")
		assert.Contains(t, region, `data-krill="revision-event-timeline"`)
		assert.Contains(t, region, `data-krill="revision-event-opened-state">Open</span>`,
			"the complete log's latest event is an unresolved opening")
		assert.NotContains(t, region, `data-krill="revision-event-opened-state">Resolved</span>`)
		rail := detailRegion(t, body, regionOpenQuestion, "</section>")
		assert.Contains(t, rail, `data-krill="open-questions-error"`)
	})
}

func TestDiscussionHistory_PostAnswerRerenderReflectsNewRoundAndState(t *testing.T) {
	sessionID, productID := uuid.New(), uuid.New()
	opening := discussionEventOpening(1, store.EventTypeDraft,
		store.OpenQuestionOpened{QuestionID: "q-1", Text: "which store?", Blocking: true})
	re := fakeRevisionEvents{
		bySession: map[uuid.UUID][]store.RevisionEvent{sessionID: {opening}},
		openQuestions: map[uuid.UUID][]store.OpenQuestion{sessionID: {
			{QuestionID: "q-1", Text: "which store?", Blocking: true, OpenedAtSeqNo: 1},
		}},
	}
	app := newDesignReadApp(
		fakeDesignSessions{
			byID:      map[uuid.UUID]store.DesignSession{sessionID: {ID: sessionID, ProductID: productID}},
			summaries: designSummaries(productID, designSummary(sessionID, productID, "rollback", store.StageInDraft, time.Now(), 1)),
		},
		re,
	)
	mux := designReadMux(app)

	before := get(mux, designSessionPath(productID, sessionID))
	require.Equal(t, http.StatusOK, before.Code, before.Body.String())
	assert.Contains(t, before.Body.String(), `data-krill="revision-event-opened-state">Open</span>`)
	assert.NotContains(t, before.Body.String(), designRoundAnchor(2))

	// Simulate the answer round the write path appends, then re-read the page.
	answer := discussionEventResolving(2, store.EventTypeAnswer, "q-1")
	re.bySession[sessionID] = append(re.bySession[sessionID], answer)
	re.openQuestions[sessionID] = nil

	after := hxGet(mux, designSessionPath(productID, sessionID))
	require.Equal(t, http.StatusOK, after.Code, after.Body.String())
	body := after.Body.String()
	assert.Contains(t, body, `id="`+designRoundAnchor(2)+`"`, "the re-rendered history includes the answer round")
	assert.Contains(t, body, `href="#`+designRoundAnchor(2)+`"`, "the newest-activity jump targets the new round")
	assert.NotContains(t, body, `>Open</span>`, "the resolved question is no longer shown open")
	assert.Contains(t, body, `data-krill="revision-event-opened-state">Resolved</span>`)
	assert.Contains(t, body, components.QuestionBlockingLabel("blocking"))
	assert.Contains(t, body, `data-krill="open-questions-empty"`,
		"the rail drops the question the answer closed")
}
