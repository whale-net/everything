package main

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/ui/pages"
)

// reviewedQuestion is the exact opening a writer saw before submitting a
// selection. Selections are bound to this server-side snapshot, never to a
// browser claim about what is currently open.
type reviewedQuestion struct {
	SessionID     uuid.UUID
	QuestionID    string
	OpenedAtSeqNo int
	Text          string
	Blocking      bool
}

// reviewedQuestionChange describes one selected question that no longer
// matches the opening the writer reviewed.
type reviewedQuestionChange struct {
	Reviewed        reviewedQuestion
	Current         reviewedQuestion
	HasCurrent      bool
	InvalidEvidence bool
	Closed          bool
	Reopened        bool
	Rewritten       bool
	Reclassified    bool
}

// reviewedMissingQuestion names a submitted selection that had no matching
// reviewed opening.
type reviewedMissingQuestion struct {
	QuestionID string
	Duplicate  bool
}

type reviewedQuestionSnapshot struct {
	at        time.Time
	questions map[string]reviewedQuestion
}

const (
	designAnswerReviewTTL = 30 * time.Minute
	maxDesignAnswerReview = 16384
)

var designAnswerReviewSnapshots = struct {
	sync.Mutex
	byToken map[string]reviewedQuestionSnapshot
}{byToken: map[string]reviewedQuestionSnapshot{}}

// recordDesignAnswerReview captures the reviewed openings for the form token
// that is about to be rendered. The snapshot comes from the server-rendered
// page and is checked against its own latest opening rounds.
func recordDesignAnswerReview(token string, detail pages.DesignSessionDetailPage) {
	if token == "" {
		return
	}
	now := time.Now()
	snapshot := reviewedQuestionSnapshot{
		at:        now,
		questions: reviewedQuestionsFromPage(detail),
	}
	designAnswerReviewSnapshots.Lock()
	defer designAnswerReviewSnapshots.Unlock()
	if len(designAnswerReviewSnapshots.byToken) >= maxDesignAnswerReview {
		for key, old := range designAnswerReviewSnapshots.byToken {
			if now.Sub(old.at) >= designAnswerReviewTTL {
				delete(designAnswerReviewSnapshots.byToken, key)
			}
		}
		if _, exists := designAnswerReviewSnapshots.byToken[token]; !exists &&
			len(designAnswerReviewSnapshots.byToken) >= maxDesignAnswerReview {
			return
		}
	}
	designAnswerReviewSnapshots.byToken[token] = snapshot
}

// reviewedQuestionsForToken returns the reviewed openings bound to a form
// token, failing closed once the token is missing or expired.
func reviewedQuestionsForToken(token string, sessionID uuid.UUID) (map[string]reviewedQuestion, bool) {
	if token == "" {
		return nil, false
	}
	designAnswerReviewSnapshots.Lock()
	defer designAnswerReviewSnapshots.Unlock()
	snapshot, ok := designAnswerReviewSnapshots.byToken[token]
	if !ok {
		return nil, false
	}
	if time.Since(snapshot.at) >= designAnswerReviewTTL {
		delete(designAnswerReviewSnapshots.byToken, token)
		return nil, false
	}
	out := make(map[string]reviewedQuestion, len(snapshot.questions))
	for qid, q := range snapshot.questions {
		if q.SessionID == sessionID {
			out[qid] = q
		}
	}
	return out, true
}

// reviewedQuestionsFromPage binds each rendered open question row to the
// latest opening round in the server-read history. A row with no matching
// immutable opening is omitted so a selection of it fails closed later.
func reviewedQuestionsFromPage(detail pages.DesignSessionDetailPage) map[string]reviewedQuestion {
	out := make(map[string]reviewedQuestion)
	sessionID, err := uuid.Parse(detail.ID)
	if err != nil || detail.LogError != "" || detail.QuestionsError != "" {
		return out
	}
	for _, q := range detail.OpenQuestions {
		blocking := q.Blocking == "blocking"
		opening, ok := latestOpeningRow(detail.Events, q.QuestionID)
		if !ok || opening.seq != q.OpenedAtSeqNo || opening.text != q.Text || opening.blocking != blocking {
			continue
		}
		out[q.QuestionID] = reviewedQuestion{
			SessionID:     sessionID,
			QuestionID:    q.QuestionID,
			OpenedAtSeqNo: q.OpenedAtSeqNo,
			Text:          q.Text,
			Blocking:      blocking,
		}
	}
	return out
}

type openingSource struct {
	seq      int
	text     string
	blocking bool
}

func latestOpeningRow(events []pages.RevisionEventRow, questionID string) (openingSource, bool) {
	var best openingSource
	found := false
	for _, ev := range events {
		for _, opened := range ev.OpenedQuestions {
			if opened.QuestionID != questionID {
				continue
			}
			if !found || ev.SeqNo >= best.seq {
				best = openingSource{seq: ev.SeqNo, text: opened.Text, blocking: opened.Blocking == "blocking"}
				found = true
			}
		}
	}
	return best, found
}

func latestOpeningEvent(events []store.RevisionEvent, questionID string) (openingSource, bool) {
	var best openingSource
	found := false
	for _, ev := range events {
		for _, opened := range ev.OpenQuestionsDelta.Opened {
			if opened.QuestionID != questionID {
				continue
			}
			if !found || ev.SeqNo >= best.seq {
				best = openingSource{seq: ev.SeqNo, text: opened.Text, blocking: opened.Blocking}
				found = true
			}
		}
	}
	return best, found
}

func hasImmutableOpening(events []store.RevisionEvent, reviewed reviewedQuestion) bool {
	for _, ev := range events {
		if ev.SeqNo != reviewed.OpenedAtSeqNo {
			continue
		}
		if ev.SessionID != uuid.Nil && ev.SessionID != reviewed.SessionID {
			continue
		}
		for _, opened := range ev.OpenQuestionsDelta.Opened {
			if opened.QuestionID == reviewed.QuestionID &&
				opened.Text == reviewed.Text &&
				opened.Blocking == reviewed.Blocking {
				return true
			}
		}
	}
	return false
}

// compareReviewedQuestions checks every selected reviewed opening against
// the fresh open-question list and the latest opening source. Only questions
// that changed are returned, so an empty result means every selection still
// matches the opening the writer reviewed.
func compareReviewedQuestions(reviewed []reviewedQuestion, open []store.OpenQuestion, events []store.RevisionEvent) []reviewedQuestionChange {
	openByID := make(map[string]store.OpenQuestion, len(open))
	for _, q := range open {
		if _, exists := openByID[q.QuestionID]; !exists {
			openByID[q.QuestionID] = q
		}
	}

	var changes []reviewedQuestionChange
	for _, rq := range reviewed {
		change := reviewedQuestionChange{Reviewed: rq}
		if !hasImmutableOpening(events, rq) {
			change.InvalidEvidence = true
			changes = append(changes, change)
			continue
		}
		latest, hasLatest := latestOpeningEvent(events, rq.QuestionID)
		current, isOpen := openByID[rq.QuestionID]
		if !isOpen {
			change.Closed = true
			changes = append(changes, change)
			continue
		}
		change.HasCurrent = true
		change.Current = reviewedQuestion{
			SessionID:     rq.SessionID,
			QuestionID:    current.QuestionID,
			OpenedAtSeqNo: current.OpenedAtSeqNo,
			Text:          current.Text,
			Blocking:      current.Blocking,
		}
		if current.OpenedAtSeqNo != rq.OpenedAtSeqNo || (hasLatest && latest.seq != rq.OpenedAtSeqNo) {
			change.Reopened = true
		}
		if current.Text != rq.Text || (hasLatest && latest.text != rq.Text) {
			change.Rewritten = true
		}
		if current.Blocking != rq.Blocking || (hasLatest && latest.blocking != rq.Blocking) {
			change.Reclassified = true
		}
		if change.Reopened || change.Rewritten || change.Reclassified {
			changes = append(changes, change)
		}
	}
	return changes
}

// answerReviewRejectionMessage names each affected question by its reviewed
// text and says how it changed. The caller has already made zero writes.
func answerReviewRejectionMessage(changes []reviewedQuestionChange, missing []reviewedMissingQuestion, open []store.OpenQuestion) string {
	openText := make(map[string]string, len(open))
	for _, q := range open {
		openText[q.QuestionID] = q.Text
	}
	var parts []string
	seen := make(map[string]bool)
	add := func(sentence string) {
		if sentence == "" || seen[sentence] {
			return
		}
		seen[sentence] = true
		parts = append(parts, sentence)
	}

	for _, missing := range missing {
		if missing.Duplicate {
			add("A question was selected more than once")
			continue
		}
		if text := strings.TrimSpace(openText[missing.QuestionID]); text != "" {
			add(fmt.Sprintf("“%s” was not part of the questions you reviewed", text))
			continue
		}
		add("A selected question was not part of the questions you reviewed")
	}
	for _, change := range changes {
		add(describeReviewedQuestionChange(change))
	}
	if len(parts) == 0 {
		return "No answer was sent. Review the current questions before trying again."
	}
	return strings.Join(parts, "; ") + ". No answer was sent. " +
		"Review the current questions; your draft and unchanged selections are kept."
}

func describeReviewedQuestionChange(change reviewedQuestionChange) string {
	text := strings.TrimSpace(change.Reviewed.Text)
	if text == "" {
		text = strings.TrimSpace(change.Current.Text)
	}
	label := "A selected question"
	if text != "" {
		label = fmt.Sprintf("“%s”", text)
	}
	if change.InvalidEvidence {
		return label + " could not be verified against the round that opened it"
	}
	if change.Closed {
		return label + " was closed since you reviewed it"
	}
	var how []string
	if change.Reopened {
		if change.Current.OpenedAtSeqNo > 0 {
			how = append(how, fmt.Sprintf("was reopened (now round #%d)", change.Current.OpenedAtSeqNo))
		} else {
			how = append(how, "was reopened")
		}
	}
	if change.Rewritten {
		how = append(how, "was rewritten")
	}
	if change.Reclassified {
		how = append(how, fmt.Sprintf("changed from %s to %s",
			blockingTag(change.Reviewed.Blocking), blockingTag(change.Current.Blocking)))
	}
	if len(how) == 0 {
		return label + " changed since you reviewed it"
	}
	return label + " " + strings.Join(how, " and ")
}

// splitReviewedSelections resolves submitted ids against the reviewed
// snapshot, returning the reviewed openings in submission order plus any
// selections that could not be bound.
func splitReviewedSelections(resolved []string, snapshot map[string]reviewedQuestion, sessionID uuid.UUID) ([]reviewedQuestion, []reviewedMissingQuestion) {
	reviewed := make([]reviewedQuestion, 0, len(resolved))
	var missing []reviewedMissingQuestion
	seen := make(map[string]bool, len(resolved))
	for _, qid := range resolved {
		if seen[qid] {
			missing = append(missing, reviewedMissingQuestion{QuestionID: qid, Duplicate: true})
			continue
		}
		seen[qid] = true
		rq, ok := snapshot[qid]
		if !ok || rq.SessionID != sessionID {
			missing = append(missing, reviewedMissingQuestion{QuestionID: qid})
			continue
		}
		reviewed = append(reviewed, rq)
	}
	return reviewed, missing
}

func unaffectedReviewedSelections(resolved []string, snapshot map[string]reviewedQuestion, sessionID uuid.UUID, changes []reviewedQuestionChange, missing []reviewedMissingQuestion) []string {
	affected := make(map[string]bool)
	for _, change := range changes {
		affected[change.Reviewed.QuestionID] = true
	}
	for _, m := range missing {
		affected[m.QuestionID] = true
	}
	kept := make([]string, 0, len(resolved))
	seen := make(map[string]bool, len(resolved))
	for _, qid := range resolved {
		if seen[qid] || affected[qid] {
			continue
		}
		seen[qid] = true
		rq, ok := snapshot[qid]
		if !ok || rq.SessionID != sessionID {
			continue
		}
		kept = append(kept, qid)
	}
	return kept
}
