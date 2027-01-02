package ui

import (
	"time"

	"github.com/whale-net/everything/calling/store"
	"github.com/whale-net/everything/libs/go/htmxui"
)

// testerRow is one tester entry as the page shows it. It never holds a phone
// number.
type testerRow struct {
	ID             string
	Identity       string
	AgreedAt       string
	WordingVersion string
	AddedBy        string
	EndedAt        string
}

// callRow is one test call as the page shows it. Fields that are unknown stay
// empty here and render as "unknown", never blank or zero.
type callRow struct {
	ID            string
	Tester        string
	RoundName     string
	StateLabel    string
	StateBadge    htmxui.BadgeVariant
	RequestedAt   string
	RingingAt     string
	PickedUpAt    string
	EndedAt       string
	Outcome       string
	Reason        string
	SessionClosed bool
	TwilioSID     string
	TwilioStatus  string
}

// orUnknown renders an unknown value as "unknown", never blank.
func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}

// pageData is everything the operator page renders.
type pageData struct {
	Layout          LayoutData
	CallingStopped  bool
	WordingVersions []string
	TestersCurrent  []testerRow
	TestersEnded    []testerRow
	StartKey        string
	Calls           []callRow
	// Unconfirmed are the calls StopAll could not confirm as ended.
	Unconfirmed []string
	Error       string
	Notice      string
}

// timeLabel formats a stored time in UTC, or "" when it is unknown. The page
// reads an empty field as "unknown".
func timeLabel(t *time.Time) string {
	if t == nil || t.IsZero() {
		return ""
	}
	return t.UTC().Format("2006-01-02 15:04:05 UTC")
}

// stringValue reads an optional stored text field, "" when unknown.
func stringValue(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// outcomeValue reads an optional stored outcome, "" when unknown.
func outcomeValue(o *store.Outcome) string {
	if o == nil || *o == store.OutcomeUnknown {
		return ""
	}
	return string(*o)
}

// callStateView maps a stored call state to what the operator sees: live, may
// still be live, or ended. The last two carry different badges so they never
// read alike.
func callStateView(state store.CallState) (string, htmxui.BadgeVariant) {
	switch state {
	case store.CallStateEnded:
		return "ended", htmxui.BadgeNeutral
	case store.CallStateMayStillBeLive:
		return "may still be live", htmxui.BadgeWarning
	case store.CallStateRequested, store.CallStateDialling, store.CallStateRinging, store.CallStateLive:
		return "live", htmxui.BadgeInfo
	default:
		return "unknown", htmxui.BadgeNeutral
	}
}

// testersSplit splits entries into the current list and the ended list, each
// keeping the order the store returned.
func testersSplit(entries []store.TesterEntry) (current, ended []testerRow) {
	for _, e := range entries {
		row := testerRow{
			ID:             e.ID.String(),
			Identity:       e.Tester.Sub,
			AgreedAt:       timeLabel(&e.AgreedAt),
			WordingVersion: e.WordingVersion,
			AddedBy:        e.AddedBy.Sub,
			EndedAt:        timeLabel(e.EndedAt),
		}
		if e.EndedAt == nil {
			current = append(current, row)
		} else {
			ended = append(ended, row)
		}
	}
	return current, ended
}

// callRows turns stored call records into the rows the page shows.
func callRows(calls []store.TestCall) []callRow {
	rows := make([]callRow, 0, len(calls))
	for _, c := range calls {
		state, badge := callStateView(c.State)
		rows = append(rows, callRow{
			ID:            c.ID.String(),
			Tester:        c.ActedFor.Sub,
			RoundName:     c.RoundName,
			StateLabel:    state,
			StateBadge:    badge,
			RequestedAt:   timeLabel(&c.RequestedAt),
			RingingAt:     timeLabel(c.RingingAt),
			PickedUpAt:    timeLabel(c.PickedUpAt),
			EndedAt:       timeLabel(c.EndedAt),
			Outcome:       outcomeValue(c.Outcome),
			Reason:        stringValue(c.Reason),
			SessionClosed: c.SessionClosed,
			TwilioSID:     stringValue(c.TwilioCallSID),
			TwilioStatus:  stringValue(c.TwilioStatus),
		})
	}
	return rows
}
