// Package mcpurl holds the rules for krill's filtered /mcp URLs: which
// filters are valid, which spellings name the same URL, and which addresses
// a sign-in may name. The MCP server and the sign-in UI share it so the two
// can never disagree. It depends on neither the database nor MCP.
package mcpurl

import "errors"

// Persona slugs accepted in ?personas=, case-sensitive.
const (
	PersonaSpec   = "spec"
	PersonaDesign = "design"
	PersonaWork   = "work"
	PersonaOps    = "ops"
)

// Filter is a validated /mcp filter. It is comparable and always canonical:
// two Filters are equal exactly when they name the same URL. The zero value
// is the unfiltered endpoint.
type Filter struct {
	personas uint8 // bit i set means slugs[i] was named
	readOnly bool
}

// ParseFilter parses the raw query of a /mcp URL. An invalid query returns an
// error naming the invalid part, never a wider filter.
func ParseFilter(rawQuery string) (Filter, error) {
	return Filter{}, errors.New("not implemented")
}
