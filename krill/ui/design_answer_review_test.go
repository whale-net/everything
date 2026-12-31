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
	"github.com/whale-net/everything/krill/ui/pages"
)

func answerReviewBaseQuestion(sessionID uuid.UUID) (reviewedQuestion, store.RevisionEvent) {
	rq := reviewedQuestion{
		SessionID:     sessionID,
		QuestionID:    "q-review",
		OpenedAtSeqNo: 1,
		Text:          "Which flag store should the rollback read?",
		Blocking:      true,
	}
	ev := store.RevisionEvent{
		ID: uuid.New(), SessionID: sessionID, SeqNo: 1, EventType: store.EventTypeDraft,
		OpenQuestionsDelta: store.OpenQuestionsDelta{Opened: []store.OpenQuestionOpened{{
			QuestionID: rq.QuestionID, Text: rq.Text, Blocking: rq.Blocking,
		}}},
	}
	return rq, ev
}

func answerReviewOpen(rq reviewedQuestion) store.OpenQuestion {
	return store.OpenQuestion{
		QuestionID: rq.QuestionID, Text: rq.Text, Blocking: rq.Blocking, OpenedAtSeqNo: rq.OpenedAtSeqNo,
	}
}

// TestDesignAnswerReview_CompareEachChange pins each way an opening can move
// away from what the writer reviewed, plus the unchanged control.
func TestDesignAnswerReview_CompareEachChange(t *testing.T) {
	sessionID := uuid.New()
	rq, opening := answerReviewBaseQuestion(sessionID)
	open := []store.OpenQuestion{answerReviewOpen(rq)}

	t.Run("fresh selection has no changes", func(t *testing.T) {
		assert.Empty(t, compareReviewedQuestions([]reviewedQuestion{rq}, open, []store.RevisionEvent{opening}))
	})

	t.Run("unrelated intervening event is not a change", func(t *testing.T) {
		unrelated := store.RevisionEvent{
			ID: uuid.New(), SessionID: sessionID, SeqNo: 2, EventType: store.EventTypeAnswer,
			OpenQuestionsDelta: store.OpenQuestionsDelta{Opened: []store.OpenQuestionOpened{
				{QuestionID: "q-other", Text: "unrelated", Blocking: false},
			}},
		}
		assert.Empty(t, compareReviewedQuestions([]reviewedQuestion{rq}, open, []store.RevisionEvent{opening, unrelated}))
	})

	t.Run("closed", func(t *testing.T) {
		changes := compareReviewedQuestions([]reviewedQuestion{rq}, nil, []store.RevisionEvent{opening})
		require.Len(t, changes, 1)
		assert.True(t, changes[0].Closed)
		assert.False(t, changes[0].Reopened)
		assert.False(t, changes[0].Rewritten)
		assert.False(t, changes[0].Reclassified)
	})

	t.Run("reopened even with identical text", func(t *testing.T) {
		reopened := store.RevisionEvent{
			ID: uuid.New(), SessionID: sessionID, SeqNo: 3, EventType: store.EventTypeAnswer,
			OpenQuestionsDelta: store.OpenQuestionsDelta{Opened: []store.OpenQuestionOpened{{
				QuestionID: rq.QuestionID, Text: rq.Text, Blocking: rq.Blocking,
			}}},
		}
		current := answerReviewOpen(rq)
		current.OpenedAtSeqNo = 3
		changes := compareReviewedQuestions([]reviewedQuestion{rq}, []store.OpenQuestion{current}, []store.RevisionEvent{opening, reopened})
		require.Len(t, changes, 1)
		assert.True(t, changes[0].Reopened)
		assert.False(t, changes[0].Rewritten, "identical text still counts as a reopened replacement")
		assert.False(t, changes[0].Reclassified)
	})

	t.Run("rewritten", func(t *testing.T) {
		current := answerReviewOpen(rq)
		current.Text = "Which env file should the rollback read?"
		changes := compareReviewedQuestions([]reviewedQuestion{rq}, []store.OpenQuestion{current}, []store.RevisionEvent{opening})
		require.Len(t, changes, 1)
		assert.True(t, changes[0].Rewritten)
		assert.False(t, changes[0].Reopened)
		assert.False(t, changes[0].Reclassified)
	})

	t.Run("reclassified", func(t *testing.T) {
		current := answerReviewOpen(rq)
		current.Blocking = false
		changes := compareReviewedQuestions([]reviewedQuestion{rq}, []store.OpenQuestion{current}, []store.RevisionEvent{opening})
		require.Len(t, changes, 1)
		assert.True(t, changes[0].Reclassified)
		assert.False(t, changes[0].Reopened)
		assert.False(t, changes[0].Rewritten)
	})

	t.Run("invalid immutable evidence", func(t *testing.T) {
		wrongText := rq
		wrongText.Text = "never opened with this text"
		changes := compareReviewedQuestions([]reviewedQuestion{wrongText}, open, []store.RevisionEvent{opening})
		require.Len(t, changes, 1)
		assert.True(t, changes[0].InvalidEvidence)
	})

	t.Run("mixed fresh and changed returns only the changed one", func(t *testing.T) {
		fresh := rq
		fresh.QuestionID = "q-fresh"
		fresh.OpenedAtSeqNo = 2
		freshEvent := store.RevisionEvent{
			ID: uuid.New(), SessionID: sessionID, SeqNo: 2, EventType: store.EventTypeDraft,
			OpenQuestionsDelta: store.OpenQuestionsDelta{Opened: []store.OpenQuestionOpened{{
				QuestionID: fresh.QuestionID, Text: fresh.Text, Blocking: fresh.Blocking,
			}}},
		}
		changes := compareReviewedQuestions(
			[]reviewedQuestion{rq, fresh},
			[]store.OpenQuestion{answerReviewOpen(fresh)},
			[]store.RevisionEvent{opening, freshEvent},
		)
		require.Len(t, changes, 1)
		assert.Equal(t, rq.QuestionID, changes[0].Reviewed.QuestionID)
		assert.True(t, changes[0].Closed)
	})
}

// TestDesignAnswerReview_RejectsChangedSelectionAsAMixedUnit drives the
// handler with one unaffected tick and one reopened question carrying the
// same text. The whole round must write nothing, the draft and only the
// unaffected tick must survive, and the reopened question must not be
// silently reticked under its replacement round.
func TestDesignAnswerReview_RejectsChangedSelectionAsAMixedUnit(t *testing.T) {
	for _, hx := range []bool{false, true} {
		name := "no-JS"
		if hx {
			name = "htmx"
		}
		t.Run(name, func(t *testing.T) {
			env := newDesignWriteEnv(t)
			acceptAnswerRounds(t, env)
			env.Events.mu.Lock()
			env.Events.bySession[env.SessionID] = append(env.Events.bySession[env.SessionID], store.RevisionEvent{
				ID: uuid.New(), SessionID: env.SessionID, SeqNo: 2, EventType: store.EventTypeAnswer,
				OpenQuestionsDelta: store.OpenQuestionsDelta{Opened: []store.OpenQuestionOpened{{
					QuestionID: testClosedQuestion, Text: testClosedQuestionText, Blocking: true,
				}}},
			})
			for i := range env.Events.openQuestions[env.SessionID] {
				if env.Events.openQuestions[env.SessionID][i].QuestionID == testClosedQuestion {
					env.Events.openQuestions[env.SessionID][i].OpenedAtSeqNo = 2
				}
			}
			env.Events.mu.Unlock()
			const followUp = "The reopened wording reads the same, so I will send it with the other tick."

			rec := env.postAnswer(url.Values{
				"follow_up": {followUp},
				"resolve":   {testClosedQuestion, testKeptQuestion},
			}, hx)
			body := rec.Body.String()
			require.Equal(t, http.StatusOK, rec.Code, body)
			assertFollowUpErrorShown(t, body)
			assert.Contains(t, body, "“"+testClosedQuestionText+"” was reopened")
			assert.Empty(t, answerWriteRequests(env.API), "a changed selection rejects the whole round")
			assertNoSuccessConfirmation(t, rec, hx)
			assert.Contains(t, body, ">"+followUp+"</textarea>", "the draft survives")

			assert.False(t, resolveBoxChecked(t, body, testClosedQuestion),
				"the reopened question must not be silently reticked as a replacement")
			assert.True(t, resolveBoxChecked(t, body, testKeptQuestion),
				"only the unaffected selection is retained")
			if hx {
				assert.Contains(t, body, `id="`+pages.DesignSessionRoundAnchor+`"`)
			} else {
				assertInShell(t, body)
			}
		})
	}
}

// TestDesignAnswerReview_RejectsRewrittenAndReclassifiedSelections covers
// the text and blocking changes independently, by their reviewed text.
func TestDesignAnswerReview_RejectsRewrittenAndReclassifiedSelections(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*store.OpenQuestion)
		want   string
	}{
		{
			name: "rewritten",
			mutate: func(q *store.OpenQuestion) {
				q.Text = "Which env file holds the flag?"
			},
			want: "“" + testClosedQuestionText + "” was rewritten",
		},
		{
			name: "reclassified",
			mutate: func(q *store.OpenQuestion) {
				q.Blocking = false
			},
			want: "changed from blocking to non-blocking",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := newDesignWriteEnv(t)
			acceptAnswerRounds(t, env)
			env.Events.mu.Lock()
			for i := range env.Events.openQuestions[env.SessionID] {
				if env.Events.openQuestions[env.SessionID][i].QuestionID == testClosedQuestion {
					tc.mutate(&env.Events.openQuestions[env.SessionID][i])
				}
			}
			env.Events.mu.Unlock()
			const followUp = "Please close the changed question."

			rec := env.postAnswer(url.Values{
				"follow_up": {followUp},
				"resolve":   {testClosedQuestion},
			}, false)
			body := rec.Body.String()
			require.Equal(t, http.StatusOK, rec.Code, body)
			assertFollowUpErrorShown(t, body)
			assert.Contains(t, body, tc.want)
			assert.Contains(t, body, testClosedQuestionText, "the affected question is identified by its reviewed text")
			assert.Empty(t, answerWriteRequests(env.API))
			assertNoSuccessConfirmation(t, rec, false)
			assert.Contains(t, body, ">"+followUp+"</textarea>")
			assert.False(t, resolveBoxChecked(t, body, testClosedQuestion),
				"an affected selection is not reticked for review")
		})
	}
}

// TestDesignAnswerReview_RejectsUnreviewedSelectionAndMissingSnapshot
// covers tampering with a selection id and a form token whose reviewed
// evidence is gone; both fail closed with zero writes.
func TestDesignAnswerReview_RejectsUnreviewedSelectionAndMissingSnapshot(t *testing.T) {
	t.Run("selection not on the reviewed page", func(t *testing.T) {
		env := newDesignWriteEnv(t)
		acceptAnswerRounds(t, env)
		env.Events.addOpening(env.SessionID, 2, store.OpenQuestion{
			QuestionID: "q-unreviewed", Text: "Was this question ever shown?", Blocking: false, OpenedAtSeqNo: 2,
		})
		const followUp = "Trying to close a question that was not rendered."

		rec := env.postAnswer(url.Values{
			"follow_up": {followUp},
			"resolve":   {"q-unreviewed", testKeptQuestion},
		}, false)
		body := rec.Body.String()
		require.Equal(t, http.StatusOK, rec.Code, body)
		assertFollowUpErrorShown(t, body)
		assert.Contains(t, body, "“Was this question ever shown?” was not part of the questions you reviewed")
		assert.Empty(t, answerWriteRequests(env.API))
		assertNoSuccessConfirmation(t, rec, false)
		assert.Contains(t, body, ">"+followUp+"</textarea>")
		assert.False(t, resolveBoxChecked(t, body, "q-unreviewed"))
		assert.True(t, resolveBoxChecked(t, body, testKeptQuestion), "the unaffected reviewed selection survives")
	})

	t.Run("missing server snapshot fails closed", func(t *testing.T) {
		env := newDesignWriteEnv(t)
		acceptAnswerRounds(t, env)
		designAnswerReviewSnapshots.Lock()
		delete(designAnswerReviewSnapshots.byToken, env.Intent)
		designAnswerReviewSnapshots.Unlock()
		const followUp = "The form token no longer has reviewed evidence."

		rec := env.postAnswer(url.Values{
			"follow_up": {followUp},
			"resolve":   {testClosedQuestion},
		}, false)
		body := rec.Body.String()
		require.Equal(t, http.StatusOK, rec.Code, body)
		assertFollowUpErrorShown(t, body)
		assert.Contains(t, body, "“"+testClosedQuestionText+"” was not part of the questions you reviewed")
		assert.Empty(t, answerWriteRequests(env.API))
		assertNoSuccessConfirmation(t, rec, false)
		assert.Contains(t, body, ">"+followUp+"</textarea>")
		assert.False(t, resolveBoxChecked(t, body, testClosedQuestion))
	})

	t.Run("duplicate selection rejected", func(t *testing.T) {
		env := newDesignWriteEnv(t)
		acceptAnswerRounds(t, env)

		rec := env.postAnswer(url.Values{
			"follow_up": {"Closing it twice."},
			"resolve":   {testClosedQuestion, testClosedQuestion},
		}, false)
		body := rec.Body.String()
		require.Equal(t, http.StatusOK, rec.Code, body)
		assertFollowUpErrorShown(t, body)
		assert.Contains(t, body, "selected more than once")
		assert.Empty(t, answerWriteRequests(env.API))
	})
}

// TestDesignAnswerReview_AcceptsUnrelatedEventAndZeroQuestionTextOnly keeps
// the refusal selective: an unrelated round does not stale a reviewed
// opening, and text alone still posts when no questions remain open.
func TestDesignAnswerReview_AcceptsUnrelatedEventAndZeroQuestionTextOnly(t *testing.T) {
	t.Run("unrelated intervening event still posts the reviewed selection", func(t *testing.T) {
		env := newDesignWriteEnv(t)
		acceptAnswerRounds(t, env)
		env.Events.mu.Lock()
		env.Events.bySession[env.SessionID] = append(env.Events.bySession[env.SessionID], store.RevisionEvent{
			ID: uuid.New(), SessionID: env.SessionID, SeqNo: 2, EventType: store.EventTypeAnswer,
			OpenQuestionsDelta: store.OpenQuestionsDelta{Opened: []store.OpenQuestionOpened{{
				QuestionID: "q-unrelated", Text: "a separate question", Blocking: false,
			}}},
		})
		env.Events.mu.Unlock()

		rec := env.postAnswer(url.Values{
			"follow_up": {"Still reviewed."},
			"resolve":   {testClosedQuestion},
		}, false)
		require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
		writes := answerWriteRequests(env.API)
		require.Len(t, writes, 1)
		round := decodeAnswerRound(t, writes[0].Body)
		assert.Equal(t, []string{testClosedQuestion}, round.OpenQuestionsDelta.Resolved)
	})

	t.Run("text only with zero open questions", func(t *testing.T) {
		for _, hx := range []bool{false, true} {
			env := newDesignWriteEnv(t)
			acceptAnswerRounds(t, env)
			env.Events.mu.Lock()
			env.Events.openQuestions[env.SessionID] = nil
			env.Events.mu.Unlock()
			require.Equal(t, http.StatusOK, env.getDetail(t, designSessionPath(env.ProductID, env.SessionID)).Code)

			rec := env.postAnswer(url.Values{"follow_up": {"No open questions remain, but this note should persist."}}, hx)
			if hx {
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				assert.Contains(t, rec.Body.String(), answerSuccessToast)
			} else {
				require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
			}
			writes := answerWriteRequests(env.API)
			require.Len(t, writes, 1)
			round := decodeAnswerRound(t, writes[0].Body)
			assert.Empty(t, round.OpenQuestionsDelta.Resolved)
			require.Len(t, round.OpenQuestionsDelta.Opened, 1)
			assert.False(t, round.OpenQuestionsDelta.Opened[0].Blocking)
			assert.False(t, strings.Contains(string(writes[0].Body), "propos"), "never a proposal")
		}
	})
}
