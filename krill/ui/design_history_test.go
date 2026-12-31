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
	assert.Contains(t, body,
		`href="#`+designRoundAnchor(2)+`" class="btn btn-ghost btn-sm" data-krill="newest-activity-jump"`,
		"the newest-activity jump targets the new round")
	assert.NotContains(t, body, `>Open</span>`, "the resolved question is no longer shown open")
	assert.Contains(t, body, `data-krill="revision-event-opened-state">Resolved</span>`)
	assert.Contains(t, body, components.QuestionBlockingLabel("blocking"))
	assert.Contains(t, body, `data-krill="open-questions-empty"`,
		"the rail drops the question the answer closed")
}

func TestDiscussionHistory_RenderedRoundsAreOrderedLinkableAndReturnFocusable(t *testing.T) {
	sessionID, productID := uuid.New(), uuid.New()
	log := []store.RevisionEvent{
		discussionEventOpening(1, store.EventTypeDraft,
			store.OpenQuestionOpened{QuestionID: "q-1", Text: "first follow-up", Blocking: true}),
		discussionEventResolving(2, store.EventTypeAnswer, "q-1"),
		discussionEventOpening(3, store.EventTypeDraft,
			store.OpenQuestionOpened{QuestionID: "q-1", Text: "second follow-up", Blocking: false}),
		event(4, store.EventTypeRuling),
	}
	log[1].EntityDeltas = []store.EntityDelta{{
		EntityID: uuid.New(), Change: store.EntityDeltaChangeUpdated, SummaryLine: "closed the first question",
	}}
	log[3].EntityDeltas = []store.EntityDelta{{
		EntityID: uuid.New(), Change: store.EntityDeltaChangeCreated, SummaryLine: "recorded the ruling",
	}}
	questions := []store.OpenQuestion{
		{QuestionID: "q-1", Text: "second follow-up", Blocking: false, OpenedAtSeqNo: 3},
	}

	body := renderTimeline(t, sessionID, productID, log, questions, nil, nil)
	region := detailRegion(t, body, regionRevisionLog, "</section>")

	got := parseRenderedEvents(t, body)
	require.Len(t, got, len(log), "one rendered round per logged event")
	for i, ev := range log {
		assert.Equal(t, ev.SeqNo, got[i].SeqNo, "round %d renders in log order", i)
		assert.Equal(t, ev.ID.String(), got[i].EventID)
		assert.Equal(t, string(ev.EventType), got[i].EventType)
		assert.Equal(t, revisionEventSummary(ev), got[i].Summary)
	}

	anchors := map[string]bool{}
	for _, ev := range log {
		anchor := designRoundAnchor(ev.SeqNo)
		require.False(t, anchors[anchor], "anchor %q must be unique", anchor)
		anchors[anchor] = true
		assert.Contains(t, region, `id="`+anchor+`" tabindex="-1"`, "round %d is a focusable fragment target", ev.SeqNo)
		assert.Contains(t, region, `data-krill-anchor="`+anchor+`"`)
		assert.Contains(t, region, `href="#`+anchor+`"`, "round %d links to itself", ev.SeqNo)
		assert.Contains(t, region, `>#`+fmt.Sprintf("%d", ev.SeqNo)+`</a>`, "the visible sequence is the round link")
	}
	assert.Equal(t, len(log), strings.Count(region, `id="design-round-`), "every anchor is rendered once")

	assert.Contains(t, region, `href="#`+designRoundAnchor(4)+`" class="btn btn-ghost btn-sm" data-krill="newest-activity-jump"`)
	assert.Contains(t, region, `href="#`+designRoundAnchor(1)+`"`, "an arbitrary older round is linkable")
	assert.Contains(t, region, `data-krill="revision-event-exact">`+formatTime(log[0].CreatedAt)+`</span>`)
	assert.Contains(t, region, "closed the first question")
	assert.Contains(t, region, "recorded the ruling")

	rail := detailRegion(t, body, regionOpenQuestion, "</section>")
	assert.Contains(t, rail, `id="open-question-q-1" tabindex="-1"`, "the rail question is a focusable return target")
	assert.Contains(t, rail, `href="#`+designRoundAnchor(3)+`"`, "the rail points at the latest opening")
	assert.NotContains(t, rail, `href="#`+designRoundAnchor(1)+`"`, "the resolved first opening is not offered as the current one")
	assert.Contains(t, region,
		`href="#open-question-q-1" class="link text-xs" data-krill="revision-event-opened-back"`,
		"the open round returns to its originating question")
	assert.Equal(t, 1, strings.Count(region, `data-krill="revision-event-opened-back"`),
		"only the currently-open opening carries the return link")
}

func TestDiscussionHistory_UnavailableAndUnknownReadsDoNotInventResolution(t *testing.T) {
	sessionID, productID := uuid.New(), uuid.New()
	opening := discussionEventOpening(1, store.EventTypeDraft,
		store.OpenQuestionOpened{QuestionID: "q-1", Text: "still waiting?", Blocking: true})

	t.Run("log resolution survives an unavailable question read", func(t *testing.T) {
		log := []store.RevisionEvent{opening, discussionEventResolving(2, store.EventTypeAnswer, "q-1")}
		body := renderTimeline(t, sessionID, productID, log, nil, nil, fmt.Errorf("questions unavailable"))
		region := detailRegion(t, body, regionRevisionLog, "</section>")
		assert.Contains(t, region, `data-krill="revision-event-opened-state">Resolved</span>`)
		assert.NotContains(t, region, `data-krill="revision-event-opened-state">Open</span>`)
		rail := detailRegion(t, body, regionOpenQuestion, "</section>")
		assert.Contains(t, rail, `data-krill="open-questions-error"`)
	})

	t.Run("an opening absent from the open set is unknown, not resolved", func(t *testing.T) {
		history := buildDiscussionHistory([]store.RevisionEvent{opening}, nil, true, time.Now())
		require.Len(t, history.Rounds, 1)
		require.Len(t, history.Rounds[0].OpenedQuestions, 1)
		assert.Equal(t, "unknown", history.Rounds[0].OpenedQuestions[0].State,
			"a missing open entry is a disagreement, not evidence of resolution")
		body := renderTimeline(t, sessionID, productID, []store.RevisionEvent{opening}, nil, nil, nil)
		region := detailRegion(t, body, regionRevisionLog, "</section>")
		assert.Contains(t, region, `data-krill="revision-event-opened-state">State unavailable</span>`)
		assert.NotContains(t, region, `data-krill="revision-event-opened-state">Resolved</span>`)
	})

	t.Run("both failed reads report both errors with no empty or linked states", func(t *testing.T) {
		body := renderTimeline(t, sessionID, productID, nil, nil,
			fmt.Errorf("log unavailable"), fmt.Errorf("questions unavailable"))
		region := detailRegion(t, body, regionRevisionLog, "</section>")
		assert.Contains(t, region, `data-krill="revision-events-error"`)
		assert.NotContains(t, region, `data-krill="revision-events-empty"`)
		assert.NotContains(t, region, `data-krill="newest-activity-jump"`)
		rail := detailRegion(t, body, regionOpenQuestion, "</section>")
		assert.Contains(t, rail, `data-krill="open-questions-error"`)
		assert.NotContains(t, rail, `data-krill="open-questions-empty"`)
		assert.NotContains(t, rail, `data-krill="open-question-opening-link"`)
	})
}

func TestDiscussionHistory_MultipleOpeningsWithoutResolutionMarkEarlierReopened(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	log := []store.RevisionEvent{
		discussionEventOpening(1, store.EventTypeDraft,
			store.OpenQuestionOpened{QuestionID: "q-1", Text: "first", Blocking: true}),
		event(2, store.EventTypeRuling),
		discussionEventOpening(3, store.EventTypeDraft,
			store.OpenQuestionOpened{QuestionID: "q-1", Text: "second", Blocking: false}),
	}
	questions := []store.OpenQuestion{
		{QuestionID: "q-1", Text: "second", Blocking: false, OpenedAtSeqNo: 3},
	}
	history := buildDiscussionHistory(log, questions, true, now)
	require.Len(t, history.Rounds, 3)
	require.Len(t, history.Rounds[0].OpenedQuestions, 1)
	require.Len(t, history.Rounds[2].OpenedQuestions, 1)
	assert.Equal(t, "reopened", history.Rounds[0].OpenedQuestions[0].State,
		"a later opening supersedes the earlier one even without a resolution")
	assert.Equal(t, "open", history.Rounds[2].OpenedQuestions[0].State)
	assert.Equal(t, 3, history.LatestOpeningSeq["q-1"])
	assert.Equal(t, designRoundAnchor(3), history.LatestOpeningAnchor["q-1"])

	body := renderTimeline(t, uuid.New(), uuid.New(), log, questions, nil, nil)
	region := detailRegion(t, body, regionRevisionLog, "</section>")
	assert.Contains(t, region, `data-krill="revision-event-opened-state">Reopened later</span>`)
	assert.Contains(t, region, `data-krill="revision-event-opened-state">Open</span>`)
}

func TestDiscussionHistory_RenderedAttributionShowsOnlyDistinctSubjects(t *testing.T) {
	sessionID, productID := uuid.New(), uuid.New()
	alice := store.Subject{Iss: "https://idp.test", Sub: "alice", Kind: store.SubjectKindHuman}
	aliceOtherIssuer := store.Subject{Iss: "https://other-idp.test", Sub: "alice", Kind: store.SubjectKindHuman}
	svc := store.Subject{Iss: "https://svc.test", Sub: "agent", Kind: store.SubjectKindService}

	same := event(1, store.EventTypeDraft)
	same.Acting, same.OnBehalfOf = alice, alice
	differing := event(2, store.EventTypeAnswer)
	differing.Acting, differing.OnBehalfOf = alice, aliceOtherIssuer
	service := event(3, store.EventTypeRuling)
	service.Acting, service.OnBehalfOf = svc, alice

	body := renderTimeline(t, sessionID, productID,
		[]store.RevisionEvent{same, differing, service}, nil, nil, nil)
	region := detailRegion(t, body, regionRevisionLog, "</section>")
	blocks := topLevelLIs(region)
	require.Len(t, blocks, 3)
	assert.NotContains(t, blocks[0], `data-krill="revision-event-on-behalf-of"`,
		"matching subjects do not render a second identity")
	assert.Contains(t, blocks[1],
		`data-krill="revision-event-on-behalf-of">on behalf of human alice@https://other-idp.test</span>`)
	assert.Contains(t, blocks[2],
		`data-krill="revision-event-on-behalf-of">on behalf of human alice@https://idp.test</span>`)
}
