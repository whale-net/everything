package main

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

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

// answerReviewMutateOpen edits one open question row the way a concurrent
// writer or a changed read would, while leaving the immutable opening event
// untouched so a test can distinguish current state from reviewed evidence.
func answerReviewMutateOpen(t *testing.T, env *designWriteEnv, questionID string, mutate func(*store.OpenQuestion)) {
	t.Helper()
	env.Events.mu.Lock()
	defer env.Events.mu.Unlock()
	for i := range env.Events.openQuestions[env.SessionID] {
		if env.Events.openQuestions[env.SessionID][i].QuestionID == questionID {
			mutate(&env.Events.openQuestions[env.SessionID][i])
			return
		}
	}
	t.Fatalf("fixture has no open question %q", questionID)
}

// TestDesignAnswerReview_EachChangeRejectsWholeRoundInBothModes drives every
// way a reviewed opening can move away from the page the writer saw through
// the real form route, in both modes. Each case refuses the entire round
// with zero writes, names the affected question by its reviewed text and how
// it changed, keeps the draft, and never reticks the changed question.
func TestDesignAnswerReview_EachChangeRejectsWholeRoundInBothModes(t *testing.T) {
	cases := []struct {
		name        string
		mutate      func(t *testing.T, env *designWriteEnv)
		resolve     []string
		want        string
		keptTicked  string
		changedGone bool
	}{
		{
			name: "closed",
			mutate: func(t *testing.T, env *designWriteEnv) {
				env.Events.resolveOne(env.SessionID, testClosedQuestion)
			},
			resolve:     []string{testClosedQuestion},
			want:        closedQuestionRejectionFor(testClosedQuestionText),
			changedGone: true,
		},
		{
			name: "reopened with identical text",
			mutate: func(t *testing.T, env *designWriteEnv) {
				env.Events.applyAnswer(env.SessionID, store.RevisionEvent{
					ID: uuid.New(), SessionID: env.SessionID, SeqNo: 2, EventType: store.EventTypeAnswer,
					OpenQuestionsDelta: store.OpenQuestionsDelta{Opened: []store.OpenQuestionOpened{{
						QuestionID: testClosedQuestion, Text: testClosedQuestionText, Blocking: true,
					}}},
				})
			},
			resolve: []string{testClosedQuestion},
			want:    "“" + testClosedQuestionText + "” was reopened (now round #2)",
		},
		{
			name: "rewritten",
			mutate: func(t *testing.T, env *designWriteEnv) {
				answerReviewMutateOpen(t, env, testClosedQuestion, func(q *store.OpenQuestion) {
					q.Text = "which env file holds the flag?"
				})
			},
			resolve: []string{testClosedQuestion},
			want:    "“" + testClosedQuestionText + "” was rewritten",
		},
		{
			name: "reclassified",
			mutate: func(t *testing.T, env *designWriteEnv) {
				answerReviewMutateOpen(t, env, testClosedQuestion, func(q *store.OpenQuestion) {
					q.Blocking = false
				})
			},
			resolve: []string{testClosedQuestion},
			want:    "“" + testClosedQuestionText + "” changed from blocking to non-blocking",
		},
		{
			name: "mixed fresh and closed",
			mutate: func(t *testing.T, env *designWriteEnv) {
				env.Events.resolveOne(env.SessionID, testClosedQuestion)
			},
			resolve:     []string{testClosedQuestion, testKeptQuestion},
			want:        closedQuestionRejectionFor(testClosedQuestionText),
			keptTicked:  testKeptQuestion,
			changedGone: true,
		},
	}
	for _, tc := range cases {
		for _, hx := range []bool{false, true} {
			mode := "no-JS"
			if hx {
				mode = "htmx"
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				env := newDesignWriteEnv(t)
				acceptAnswerRounds(t, env)
				tc.mutate(t, env)
				const followUp = "Draft kept while the changed selection is reviewed."

				rec := env.postAnswer(url.Values{
					"follow_up": {followUp},
					"resolve":   tc.resolve,
				}, hx)
				body := rec.Body.String()
				require.Equal(t, http.StatusOK, rec.Code, body)
				assertFollowUpErrorShown(t, body)
				assert.Contains(t, body, tc.want)
				assert.Empty(t, answerWriteRequests(env.API), "a changed selection must write nothing")
				assertNoSuccessConfirmation(t, rec, hx)
				assert.Contains(t, body, ">"+followUp+"</textarea>", "the draft survives the refusal")
				if tc.changedGone {
					closedBox := regexp.MustCompile(`<input[^>]*value="` + regexp.QuoteMeta(testClosedQuestion) + `"[^>]*>`).FindString(body)
					assert.Empty(t, closedBox, "a closed question leaves the freshly read rail")
				} else {
					assert.False(t, resolveBoxChecked(t, body, testClosedQuestion),
						"a changed selection is never silently reticked")
				}
				if tc.keptTicked != "" {
					assert.True(t, resolveBoxChecked(t, body, tc.keptTicked),
						"only unaffected selections stay ticked")
				}
				if hx {
					assert.Contains(t, body, `id="`+pages.DesignSessionRoundAnchor+`"`)
				} else {
					assertInShell(t, body)
				}
			})
		}
	}
}

// TestDesignAnswerReview_MissingExpiredAndForeignEvidenceFailClosed covers
// server-side evidence that is unavailable, expired, unbacked by immutable
// history, or bound to a different session. All fail closed with zero writes.
func TestDesignAnswerReview_MissingExpiredAndForeignEvidenceFailClosed(t *testing.T) {
	t.Run("expired reviewed snapshot", func(t *testing.T) {
		env := newDesignWriteEnv(t)
		acceptAnswerRounds(t, env)
		designAnswerReviewSnapshots.Lock()
		snap := designAnswerReviewSnapshots.byToken[env.Intent]
		snap.at = time.Now().Add(-designAnswerReviewTTL - time.Minute)
		designAnswerReviewSnapshots.byToken[env.Intent] = snap
		designAnswerReviewSnapshots.Unlock()

		rec := env.postAnswer(url.Values{
			"follow_up": {"Expired evidence must not be trusted."},
			"resolve":   {testClosedQuestion},
		}, false)
		body := rec.Body.String()
		require.Equal(t, http.StatusOK, rec.Code, body)
		assertFollowUpErrorShown(t, body)
		assert.Contains(t, body, "“"+testClosedQuestionText+"” was not part of the questions you reviewed")
		assert.Empty(t, answerWriteRequests(env.API))
		assertNoSuccessConfirmation(t, rec, false)
		assert.False(t, resolveBoxChecked(t, body, testClosedQuestion))
	})

	t.Run("rendered question without immutable opening", func(t *testing.T) {
		env := newDesignWriteEnv(t)
		acceptAnswerRounds(t, env)
		env.Events.addOpen(env.SessionID, store.OpenQuestion{
			QuestionID: "q-unbacked", Text: "Was this ever opened?", Blocking: true, OpenedAtSeqNo: 7,
		})
		require.Equal(t, http.StatusOK, env.getDetail(t, designSessionPath(env.ProductID, env.SessionID)).Code)

		rec := env.postAnswer(url.Values{
			"follow_up": {"Unbacked evidence must not bind."},
			"resolve":   {"q-unbacked", testKeptQuestion},
		}, false)
		body := rec.Body.String()
		require.Equal(t, http.StatusOK, rec.Code, body)
		assertFollowUpErrorShown(t, body)
		assert.Contains(t, body, "“Was this ever opened?” was not part of the questions you reviewed")
		assert.Empty(t, answerWriteRequests(env.API))
		assertNoSuccessConfirmation(t, rec, false)
		assert.False(t, resolveBoxChecked(t, body, "q-unbacked"))
		assert.True(t, resolveBoxChecked(t, body, testKeptQuestion))
	})

	t.Run("snapshot bound to another session", func(t *testing.T) {
		env := newDesignWriteEnv(t)
		acceptAnswerRounds(t, env)
		reviewed, _ := answerReviewBaseQuestion(uuid.New())
		reviewed.QuestionID = testClosedQuestion
		reviewed.Text = testClosedQuestionText
		designAnswerReviewSnapshots.Lock()
		designAnswerReviewSnapshots.byToken[env.Intent] = reviewedQuestionSnapshot{
			at:        time.Now(),
			questions: map[string]reviewedQuestion{testClosedQuestion: reviewed},
		}
		designAnswerReviewSnapshots.Unlock()

		rec := env.postAnswer(url.Values{
			"follow_up": {"Foreign session evidence must not bind."},
			"resolve":   {testClosedQuestion},
		}, false)
		body := rec.Body.String()
		require.Equal(t, http.StatusOK, rec.Code, body)
		assertFollowUpErrorShown(t, body)
		assert.Contains(t, body, "“"+testClosedQuestionText+"” was not part of the questions you reviewed")
		assert.Empty(t, answerWriteRequests(env.API))
		assertNoSuccessConfirmation(t, rec, false)
	})
}

// TestDesignAnswerReview_LateRoleLossAndApprovalAreReadOnly starts from a
// rendered writer form, then changes eligibility before submit. Both modes
// refuse with zero writes, preserve no write controls, and a plain reload
// recovers the session as a read-only view.
func TestDesignAnswerReview_LateRoleLossAndApprovalAreReadOnly(t *testing.T) {
	for _, cause := range []string{"role loss", "late approval"} {
		for _, hx := range []bool{false, true} {
			mode := "no-JS"
			if hx {
				mode = "htmx"
			}
			t.Run(cause+"/"+mode, func(t *testing.T) {
				env := newDesignWriteEnv(t)
				acceptAnswerRounds(t, env)
				// The initial page was rendered while the writer was eligible.
				require.NotEmpty(t, env.Intent)
				switch cause {
				case "role loss":
					env.App.sessionRoles = func(*http.Request) ([]string, error) { return []string{"krill-reader"}, nil }
				case "late approval":
					env.Sessions.stage = store.StageApproved
					env.App.designSessions = env.Sessions
				}
				const followUp = "Saved draft while eligibility changed."

				rec := env.postAnswer(url.Values{
					"follow_up": {followUp},
					"resolve":   {testClosedQuestion},
				}, hx)
				body := rec.Body.String()
				require.Equal(t, http.StatusOK, rec.Code, body)
				assert.Empty(t, env.API.recorded(), "an ineligible late submission must not reach krill")
				assertNoSuccessConfirmation(t, rec, hx)
				assert.NotContains(t, body, `name="resolve"`)
				assert.NotContains(t, body, `name="follow_up"`)
				assert.NotContains(t, body, `name="workspace_intent"`)
				if cause == "late approval" {
					assert.Contains(t, body, "This session is not accepting answers. No answer was sent.")
				} else {
					assert.Contains(t, body, "Only a signed-in Swarm Operator can submit this form.")
				}
				if hx {
					assert.Contains(t, body, `id="`+pages.DesignSessionRoundAnchor+`"`)
				} else {
					assertInShell(t, body)
				}

				reloaded := env.getDetail(t, designSessionPath(env.ProductID, env.SessionID))
				require.Equal(t, http.StatusOK, reloaded.Code, reloaded.Body.String())
				readBody := reloaded.Body.String()
				assert.Contains(t, readBody, testClosedQuestionText, "the session stays readable")
				assert.NotContains(t, readBody, `name="resolve"`)
				assert.NotContains(t, readBody, `name="follow_up"`)
				assert.NotContains(t, readBody, `name="workspace_intent"`)
				if cause == "late approval" {
					assert.Contains(t, readBody, `data-krill="design-session-signed-off"`)
				}
			})
		}
	}
}

// TestDesignAnswerReview_AllValidPayloadShapesInBothModes pins
// selections-only, text-only, both and empty in both modes, including the
// exact wire delta and the zero writes for an empty round.
func TestDesignAnswerReview_AllValidPayloadShapesInBothModes(t *testing.T) {
	type wantRound struct {
		text     string
		resolved []string
	}
	cases := []struct {
		name  string
		form  url.Values
		empty bool
		want  wantRound
	}{
		{
			name: "selections only",
			form: url.Values{"follow_up": {"   "}, "resolve": {testClosedQuestion}},
			want: wantRound{resolved: []string{testClosedQuestion}},
		},
		{
			name: "text only",
			form: url.Values{"follow_up": {"Will the flag roll out gradually?"}},
			want: wantRound{text: "Will the flag roll out gradually?", resolved: []string{}},
		},
		{
			name: "both",
			form: url.Values{"follow_up": {"Close that wording question too."}, "resolve": {testKeptQuestion}},
			want: wantRound{text: "Close that wording question too.", resolved: []string{testKeptQuestion}},
		},
		{
			name:  "empty",
			form:  url.Values{"follow_up": {"   "}},
			empty: true,
		},
	}
	for _, tc := range cases {
		for _, hx := range []bool{false, true} {
			mode := "no-JS"
			if hx {
				mode = "htmx"
			}
			t.Run(tc.name+"/"+mode, func(t *testing.T) {
				env := newDesignWriteEnv(t)
				acceptAnswerRounds(t, env)
				rec := env.postAnswer(tc.form, hx)
				body := rec.Body.String()
				if tc.empty {
					require.Equal(t, http.StatusOK, rec.Code, body)
					assertFollowUpErrorShown(t, body)
					assert.Contains(t, body, "Write a follow-up, or tick an open question your answer closes.")
					assert.Contains(t, body, `id="`+pages.FollowUpFormAnchor+`"`)
					assert.Empty(t, env.API.recorded(), "an empty submission never reaches krill")
					assertNoSuccessConfirmation(t, rec, hx)
					if hx {
						assert.Contains(t, body, `id="`+pages.DesignSessionRoundAnchor+`"`)
					} else {
						assertInShell(t, body)
					}
					return
				}
				if hx {
					require.Equal(t, http.StatusOK, rec.Code, body)
					assert.Contains(t, body, answerSuccessToast)
				} else {
					require.Equal(t, http.StatusSeeOther, rec.Code, body)
				}
				writes := answerWriteRequests(env.API)
				require.Len(t, writes, 1)
				round := decodeAnswerRound(t, writes[0].Body)
				assert.Equal(t, "answer", round.EventType)
				assert.ElementsMatch(t, tc.want.resolved, round.OpenQuestionsDelta.Resolved)
				if tc.want.text == "" {
					assert.Empty(t, round.OpenQuestionsDelta.Opened)
				} else {
					require.Len(t, round.OpenQuestionsDelta.Opened, 1)
					assert.Equal(t, tc.want.text, round.OpenQuestionsDelta.Opened[0].Text)
					assert.False(t, round.OpenQuestionsDelta.Opened[0].Blocking)
				}
				assertEntityDeltasAlwaysEmpty(t, "answer body", writes[0].Body)
				assertNoForbiddenKeys(t, "answer body", writes[0].Body)
			})
		}
	}
}

// TestDesignAnswerReview_RetainedSelectionCanBeResubmittedAfterReview proves
// the refusal retains a fresh reviewable form: the unaffected tick can be
// resubmitted against the newly read state and posts once, while the
// reopened replacement is never silently included.
func TestDesignAnswerReview_RetainedSelectionCanBeResubmittedAfterReview(t *testing.T) {
	for _, hx := range []bool{false, true} {
		mode := "no-JS"
		if hx {
			mode = "htmx"
		}
		t.Run(mode, func(t *testing.T) {
			env := newDesignWriteEnv(t)
			acceptAnswerRounds(t, env)
			env.Events.applyAnswer(env.SessionID, store.RevisionEvent{
				ID: uuid.New(), SessionID: env.SessionID, SeqNo: 2, EventType: store.EventTypeAnswer,
				OpenQuestionsDelta: store.OpenQuestionsDelta{Opened: []store.OpenQuestionOpened{{
					QuestionID: testClosedQuestion, Text: testClosedQuestionText, Blocking: true,
				}}},
			})
			const followUp = "Review, then send only the unaffected selection."

			rec := env.postAnswer(url.Values{
				"follow_up": {followUp},
				"resolve":   {testClosedQuestion, testKeptQuestion},
			}, hx)
			body := rec.Body.String()
			require.Equal(t, http.StatusOK, rec.Code, body)
			assert.Empty(t, answerWriteRequests(env.API))
			assert.False(t, resolveBoxChecked(t, body, testClosedQuestion))
			assert.True(t, resolveBoxChecked(t, body, testKeptQuestion))
			tokenMatch := regexp.MustCompile(`name="workspace_intent" value="([^"]+)"`).FindStringSubmatch(body)
			require.Len(t, tokenMatch, 2, "the refusal renders a fresh review form")

			resubmission := url.Values{
				"workspace_intent": {tokenMatch[1]},
				"follow_up":        {followUp},
				"resolve":          {testKeptQuestion},
			}
			second := postWorkspaceForm(env.Mux, env.answerPath(), resubmission, hx, env.Cookie)
			if hx {
				require.Equal(t, http.StatusOK, second.Code, second.Body.String())
				assert.Contains(t, second.Body.String(), answerSuccessToast)
			} else {
				require.Equal(t, http.StatusSeeOther, second.Code, second.Body.String())
			}
			writes := answerWriteRequests(env.API)
			require.Len(t, writes, 1)
			round := decodeAnswerRound(t, writes[0].Body)
			assert.Equal(t, []string{testKeptQuestion}, round.OpenQuestionsDelta.Resolved)
			require.Len(t, round.OpenQuestionsDelta.Opened, 1)
			assert.Equal(t, followUp, round.OpenQuestionsDelta.Opened[0].Text)
		})
	}
}
