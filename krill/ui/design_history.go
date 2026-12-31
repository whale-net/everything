// Discussion-history assembly for a design session: stable round anchors,
// per-round opening states, and the latest opening round for each question.
package main

import (
	"fmt"
	"time"

	"github.com/whale-net/everything/krill/store"
	"github.com/whale-net/everything/krill/ui/pages"
)

// designRoundAnchor is the round's stable, session-local fragment id.
func designRoundAnchor(seqNo int) string {
	return fmt.Sprintf("design-round-%d", seqNo)
}

// discussionHistory is the complete ordered timeline plus the lookups the
// timeline and the open-questions rail share.
type discussionHistory struct {
	Rounds              []pages.RevisionEventRow
	LatestOpeningSeq    map[string]int
	LatestOpeningAnchor map[string]string
	NewestAnchor        string
}

// buildDiscussionHistory renders every logged round in agent-visible order
// and resolves each opening's current state from the log and the open-question
// read. questionsOK false means ListOpenQuestions failed, so a missing open
// entry is never treated as evidence of resolution.
func buildDiscussionHistory(events []store.RevisionEvent, questions []store.OpenQuestion, questionsOK bool, now time.Time) discussionHistory {
	rows := revisionEventRows(events, now)
	openSet := make(map[string]store.OpenQuestion, len(questions))
	if questionsOK {
		for _, q := range questions {
			openSet[q.QuestionID] = q
		}
	}

	latestSeq := make(map[string]int)
	latestAnchor := make(map[string]string)
	for i := range events {
		if rows[i].Anchor == "" {
			rows[i].Anchor = designRoundAnchor(events[i].SeqNo)
		}
		for j := range rows[i].OpenedQuestions {
			qid := rows[i].OpenedQuestions[j].QuestionID
			state := openingState(events, i, qid, openSet, questionsOK)
			rows[i].OpenedQuestions[j].State = state
			if state == "open" && questionsOK {
				if _, open := openSet[qid]; open {
					if rows[i].QuestionReturnTargets == nil {
						rows[i].QuestionReturnTargets = make(map[string]bool)
					}
					rows[i].QuestionReturnTargets[qid] = true
				}
			}
			latestSeq[qid] = rows[i].SeqNo
			latestAnchor[qid] = rows[i].Anchor
		}
	}

	h := discussionHistory{
		Rounds:              rows,
		LatestOpeningSeq:    latestSeq,
		LatestOpeningAnchor: latestAnchor,
	}
	if len(rows) > 0 {
		h.NewestAnchor = rows[len(rows)-1].Anchor
	}
	return h
}

// openingState determines one opening occurrence's current state. A resolution
// counts only when a later round's delta explicitly resolves the exact id
// before any reopening; a later reopening supersedes the older opening.
func openingState(events []store.RevisionEvent, at int, qid string, openSet map[string]store.OpenQuestion, questionsOK bool) string {
	nextOpen := -1
	for k := at + 1; k < len(events); k++ {
		if eventOpensQuestion(events[k], qid) {
			nextOpen = k
			break
		}
	}
	end := len(events)
	if nextOpen >= 0 {
		end = nextOpen
	}
	for k := at + 1; k < end; k++ {
		if eventResolvesQuestion(events[k], qid) {
			return "resolved"
		}
	}
	if nextOpen >= 0 {
		return "reopened"
	}
	if questionsOK {
		if _, ok := openSet[qid]; ok {
			return "open"
		}
		return "unknown"
	}
	// The complete log's latest event for this id is its opening, and no
	// open-question read is available to contradict it.
	return "open"
}

// eventOpensQuestion reports whether one round's delta opens qid.
func eventOpensQuestion(ev store.RevisionEvent, qid string) bool {
	for _, q := range ev.OpenQuestionsDelta.Opened {
		if q.QuestionID == qid {
			return true
		}
	}
	return false
}

// eventResolvesQuestion reports whether one round's delta explicitly resolves qid.
func eventResolvesQuestion(ev store.RevisionEvent, qid string) bool {
	for _, resolved := range ev.OpenQuestionsDelta.Resolved {
		if resolved == qid {
			return true
		}
	}
	return false
}
