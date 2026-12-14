package main

import (
	"github.com/a-h/templ"

	"github.com/whale-net/everything/manmanv2/ui/components"
	"github.com/whale-net/everything/manmanv2/ui/pages"
)

// whagent link confirmation on the standalone auth layout. It has no
// wireframe of its own; 10-fleet.html is the reference for the top bar.
func init() {
	Register(Fixture{
		Key:        "whagent-link",
		Wireframe:  "10-fleet.html",
		Title:      "Link whagent-net identity",
		Standalone: true,
		Page: func() templ.Component {
			return pages.WhagentLinkConfirm(pages.WhagentLinkConfirmData{
				Layout:       components.PageMeta{Title: "Link whagent-net identity", User: fixtureUser},
				UserLabel:    "Ada Operator",
				SubjectLabel: "ada@whagent (https://whagent.example)",
				Token:        "fixture-token",
			})
		},
	})
}
