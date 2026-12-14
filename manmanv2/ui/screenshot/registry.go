package main

import (
	"fmt"
	"regexp"
	"sort"

	"github.com/a-h/templ"
)

// Fixture renders one operator page from canned view-models, paired with the
// wireframe screen it is compared against.
type Fixture struct {
	// Key is the page key passed on the command line, e.g. "games".
	Key string
	// Wireframe is the screen file under design/wireframes-spa/screens/.
	Wireframe string
	// Title is the browser title of the built page.
	Title string
	// Page returns the full page (workspace shell included) to render.
	Page func() templ.Component
	// Standalone marks a page entered from outside the workspace, which
	// renders on the auth layout instead of the workspace shell.
	Standalone bool
}

var (
	fixtures      = map[string]Fixture{}
	keyPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	wireframeName = regexp.MustCompile(`^[0-9]{2}-[a-z0-9-]+\.html$`)
)

// Register adds a fixture; call it from an init() in fixtures_<page>.go.
// It panics on an invalid or duplicate key so a bad fixture fails at startup.
func Register(f Fixture) {
	if err := validateFixture(f); err != nil {
		panic(err)
	}
	if _, dup := fixtures[f.Key]; dup {
		panic(fmt.Sprintf("screenshot: fixture %q registered twice", f.Key))
	}
	fixtures[f.Key] = f
}

func validateFixture(f Fixture) error {
	if !keyPattern.MatchString(f.Key) {
		return fmt.Errorf("screenshot: fixture key %q must match %s", f.Key, keyPattern)
	}
	if !wireframeName.MatchString(f.Wireframe) {
		return fmt.Errorf("screenshot: fixture %q wireframe %q must look like NN-name.html", f.Key, f.Wireframe)
	}
	if f.Page == nil {
		return fmt.Errorf("screenshot: fixture %q has no Page", f.Key)
	}
	return nil
}

// Lookup returns the fixture registered under key.
func Lookup(key string) (Fixture, bool) {
	f, ok := fixtures[key]
	return f, ok
}

// Keys lists registered page keys in sorted order.
func Keys() []string {
	keys := make([]string, 0, len(fixtures))
	for k := range fixtures {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
