package ui

import "github.com/whale-net/everything/libs/go/htmxui"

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
