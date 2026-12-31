package pages

import (
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestFollowUpFormCarriesTickedIdsWhenQuestionsAreUnreadable verifies a degraded read cannot resubmit.
func TestFollowUpFormCarriesTickedIdsWhenQuestionsAreUnreadable(t *testing.T) {
	out := renderBody(t, DesignSessionRound(DesignSessionDetailPage{
		ID:             "22222222-3333-4444-5555-666666666666",
		QuestionsError: "This session's open questions could not be loaded.",
		CheckPath:      "/design/design-sessions/abc?check=answer",
		FollowUp:       "It should use the postgres flag table.",
		CheckedResolve: map[string]bool{"q-1": true, "q-2": true},
	}))
	assert.NotContains(t, out, `name="resolve"`)
	assert.NotContains(t, out, `name="workspace_intent"`)
	assert.Contains(t, out, "It should use the postgres flag table.")
	assert.Contains(t, out, "could not be loaded")
	assert.Contains(t, out, "Check this session")
}

// TestFollowUpFormCarriesNoCheckboxesOfItsOwn is the control for the one
// above: with a readable question list the form still renders NO resolve
// box. The rail owns them, and joins this form by reference through the
// `form` attribute -- so a second set here would be the same question
// answered twice, and an operator ticking one and not the other would have
// their answer silently disagree with themselves.
func TestFollowUpFormCarriesNoCheckboxesOfItsOwn(t *testing.T) {
	out := renderBody(t, FollowUpForm(DesignSessionDetailPage{
		ID:          "22222222-3333-4444-5555-666666666666",
		AnswersPath: "/design/design-sessions/abc/answers",
		OpenQuestions: []OpenQuestionRow{
			{QuestionID: "q-1", Blocking: "blocking", Text: "Which flag table?"},
		},
		CheckedResolve: map[string]bool{"q-1": true},
	}))

	assert.NotContains(t, out, `type="checkbox"`,
		"the rail owns the resolve boxes; a second set here would double-post them")
	assert.NotContains(t, out, "could not be reloaded")
	assert.Contains(t, out, `name="workspace_intent"`)
	assert.NotContains(t, out, `name="resolve"`, "no hidden question selections")
	// The form still carries its own id, which is the thing the rail's
	// boxes name: the association is by reference, so the id has to be there.
	assert.Contains(t, out, `id="`+FollowUpFormAnchor+`"`)
}

// TestOpenQuestionEntriesBelongToTheFollowUpForm is the other half of the
// reference: the rail's boxes name the form, carry each question's own id
// as their value, and keep a ticked question ticked -- all without any
// script, because `form` is an HTML association rather than a behaviour.
func TestOpenQuestionEntriesBelongToTheFollowUpForm(t *testing.T) {
	out := renderBody(t, designSessionQuestionList(DesignSessionDetailPage{
		CanAnswer: true,
		OpenQuestions: []OpenQuestionRow{
			{QuestionID: "q-1", Blocking: "blocking", Text: "Which flag table?"},
			{QuestionID: "q-2", Blocking: "non-blocking", Text: "Roll back or rollback?"},
		},
		CheckedResolve: map[string]bool{"q-1": true},
	}))

	assert.Equal(t, 2, strings.Count(out, `type="checkbox"`), "one box per open question")
	assert.Contains(t, out, `name="resolve"`)
	assert.Contains(t, out, `value="q-1"`)
	assert.Contains(t, out, `value="q-2"`)
	assert.Equal(t, 2, strings.Count(out, `form="`+FollowUpFormAnchor+`"`),
		"every box names the follow-up form, which is how it reaches the wire with no JavaScript")
	assert.Contains(t, out, "Which flag table?")
	assert.Contains(t, out, "Roll back or rollback?")

	// The ticked question stays ticked, and only it: read off each input's
	// own tag, because attribute serialisation order is not a contract.
	ticked := regexp.MustCompile(`<input[^>]*value="q-1"[^>]*>`).FindString(out)
	require.NotEmpty(t, ticked)
	assert.Contains(t, ticked, " checked")
	assert.NotContains(t, regexp.MustCompile(`<input[^>]*value="q-2"[^>]*>`).FindString(out), " checked",
		"an unticked question must not come back ticked")
}

// TestOpenQuestionListStatesItsOwnEmptiness: an empty read renders the
// shared empty state rather than a card with nothing in it, which reads to
// an operator as a rendering fault (NFR ca90dc03).
func TestOpenQuestionListStatesItsOwnEmptiness(t *testing.T) {
	out := renderBody(t, designSessionQuestionList(DesignSessionDetailPage{}))

	assert.Contains(t, out, `data-krill="open-questions-empty"`)
	assert.Contains(t, out, "No open questions.")
	assert.NotContains(t, out, `type="checkbox"`)
}

// TestFollowUpFormNamesSelectedQuestionsAndExplainsClosure pins the composer's
// pre-send review: a writer sees the text of ticked questions and that ticks
// close only those questions while text opens a non-blocking follow-up.
func TestFollowUpFormNamesSelectedQuestionsAndExplainsClosure(t *testing.T) {
	out := renderBody(t, DesignSessionRound(DesignSessionDetailPage{
		ID:          "22222222-3333-4444-5555-666666666666",
		AnswersPath: "/design/design-sessions/abc/answers",
		CanAnswer:   true,
		OpenQuestions: []OpenQuestionRow{
			{QuestionID: "q-1", Blocking: "blocking", Text: "Which flag table?"},
			{QuestionID: "q-2", Blocking: "non-blocking", Text: "Roll back or rollback?"},
		},
		CheckedResolve: map[string]bool{"q-1": true},
	}))

	assert.Contains(t, out, `data-krill="selected-question-review"`)
	assert.Contains(t, out, `data-krill="selected-question-texts"`)
	assert.Contains(t, out, "Which flag table?")
	assert.NotContains(t, sliceThrough(t, out, `data-krill="selected-question-texts"`, "</ul>"), "Roll back or rollback?",
		"only selected questions belong in the pre-send review")
	assert.Contains(t, out, "Only ticked questions are closed when you send.")
	assert.Contains(t, out, "Follow-up text opens a non-blocking follow-up question; it does not edit the spec.")
	assert.NotContains(t, out, `<script`, "the selected review must not require a script")
}

func sliceThrough(t *testing.T, body, marker, end string) string {
	t.Helper()
	i := strings.Index(body, marker)
	require.NotEqual(t, -1, i, "body must contain %q", marker)
	rest := body[i:]
	j := strings.Index(rest, end)
	require.NotEqual(t, -1, j, "body must contain %q after %q", end, marker)
	return rest[:j+len(end)]
}

// TestFollowUpFormPromptsSelectionWhenNoneTicked pins the unselected half of
// the pre-send review: an eligible writer is told where to choose what closes
// and still sees the closure/follow-up explanation without ticking anything.
func TestFollowUpFormPromptsSelectionWhenNoneTicked(t *testing.T) {
	out := renderBody(t, DesignSessionRound(DesignSessionDetailPage{
		ID:          "22222222-3333-4444-5555-666666666666",
		AnswersPath: "/design/design-sessions/abc/answers",
		CanAnswer:   true,
		OpenQuestions: []OpenQuestionRow{
			{QuestionID: "q-1", Blocking: "blocking", Text: "Which flag table?"},
		},
	}))

	assert.Contains(t, out, `data-krill="selected-question-review"`)
	assert.Contains(t, out, `data-krill="selected-questions-none"`)
	assert.Contains(t, out, "Tick questions in Open questions to choose what this answer closes.")
	assert.NotContains(t, out, `data-krill="selected-question-texts"`)
	assert.Contains(t, out, "Only ticked questions are closed when you send.")
	assert.Contains(t, out, "Follow-up text opens a non-blocking follow-up question; it does not edit the spec.")
}
