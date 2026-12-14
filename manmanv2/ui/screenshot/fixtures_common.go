package main

import (
	"time"

	"github.com/whale-net/everything/libs/go/htmxauth"
)

// fixtureNow anchors relative times ("12m ago") so captures are reproducible
// across runs up to the page's own clock.
var fixtureNow = time.Now()

// fixtureUser is the signed-in operator every fixture page renders for.
var fixtureUser = &htmxauth.UserInfo{Name: "Ada Hart", Email: "ada@example.com", Roles: htmxauth.AllRoles}
