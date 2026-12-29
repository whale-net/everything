// Package mcpurl holds the rules for krill's filtered /mcp URLs: which
// filters are valid, which spellings name the same URL, and which addresses
// a sign-in may name. The MCP server and the sign-in UI share it so the two
// can never disagree. It depends on neither the database nor MCP.
package mcpurl

import (
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// Persona slugs accepted in ?personas=, case-sensitive.
const (
	PersonaSpec   = "spec"
	PersonaDesign = "design"
	PersonaWork   = "work"
	PersonaOps    = "ops"
)

const (
	paramPersonas = "personas"
	paramMode     = "mode"
	modeReadOnly  = "readonly"
)

// slugs is sorted, which is what makes Personas and the canonical URL sorted.
var slugs = []string{PersonaDesign, PersonaOps, PersonaSpec, PersonaWork}

// Filter is a validated /mcp filter. It is comparable and always canonical:
// two Filters are equal exactly when they name the same URL. The zero value
// is the unfiltered endpoint.
type Filter struct {
	personas uint8 // bit i set means slugs[i] was named
	readOnly bool
}

// Personas returns the named slugs, sorted and without repeats, or nil when
// the URL names none, which means every tool.
func (f Filter) Personas() []string {
	var out []string
	for i, slug := range slugs {
		if f.personas&(1<<i) != 0 {
			out = append(out, slug)
		}
	}
	return out
}

// ReadOnly reports whether the URL asks for ?mode=readonly.
func (f Filter) ReadOnly() bool { return f.readOnly }

// Query returns the canonical raw query, empty for the unfiltered endpoint.
func (f Filter) Query() string {
	var parts []string
	if f.readOnly {
		parts = append(parts, paramMode+"="+modeReadOnly)
	}
	if personas := f.Personas(); len(personas) > 0 {
		parts = append(parts, paramPersonas+"="+strings.Join(personas, ","))
	}
	return strings.Join(parts, "&")
}

// FilterFor builds the filter for a chosen set of tool sets and read-only
// mode. No personas means every tool. Each element must be exactly one of the
// known slugs; anything else, including text that would split into more
// parameters, is refused and no filter is returned.
func FilterFor(personas []string, readOnly bool) (Filter, error) {
	var f Filter
	f.readOnly = readOnly
	for _, slug := range personas {
		i := slices.Index(slugs, slug)
		if i < 0 {
			return Filter{}, fmt.Errorf("unknown persona %q", slug)
		}
		f.personas |= 1 << i
	}
	return f, nil
}

// ParseFilter parses the raw query of a /mcp URL. An invalid query returns an
// error naming the invalid part, never a wider filter.
//
// It does not use url.ParseQuery, which accepts empty parameters.
func ParseFilter(rawQuery string) (Filter, error) {
	var f Filter
	if rawQuery == "" {
		return f, nil
	}
	seen := map[string]bool{}
	for _, pair := range strings.Split(rawQuery, "&") {
		if pair == "" {
			return Filter{}, errors.New("empty query parameter")
		}
		rawName, rawValue, _ := strings.Cut(pair, "=")
		name, err := url.QueryUnescape(rawName)
		if err != nil {
			return Filter{}, fmt.Errorf("malformed encoding in parameter name %q", rawName)
		}
		if name != paramPersonas && name != paramMode {
			return Filter{}, fmt.Errorf("unknown parameter %q", name)
		}
		if seen[name] {
			return Filter{}, fmt.Errorf("repeated parameter %q", name)
		}
		seen[name] = true
		value, err := url.QueryUnescape(rawValue)
		if err != nil {
			return Filter{}, fmt.Errorf("malformed encoding in the value of %q: %q", name, rawValue)
		}
		if value == "" {
			return Filter{}, fmt.Errorf("empty value for %q", name)
		}
		if name == paramMode {
			if value != modeReadOnly {
				return Filter{}, fmt.Errorf("unknown mode %q", value)
			}
			f.readOnly = true
			continue
		}
		for _, slug := range strings.Split(value, ",") {
			if slug == "" {
				return Filter{}, fmt.Errorf("empty persona in %q", name)
			}
			i := slices.Index(slugs, slug)
			if i < 0 {
				return Filter{}, fmt.Errorf("unknown persona %q", slug)
			}
			f.personas |= 1 << i
		}
	}
	return f, nil
}
