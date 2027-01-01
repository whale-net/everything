package pages

import (
	"strconv"
	"strings"
)

// fmtFloat renders a parameter bound without trailing zeroes.
func fmtFloat(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// fmtMates joins mate model names for the shared-value hint.
func fmtMates(mates []string) string {
	return strings.Join(mates, ", ")
}

// modelsLayoutTheme defaults the document theme to light so the palette CSS
// always has a matching data-theme value.
func modelsLayoutTheme(theme string) string {
	if theme == "" {
		return "light"
	}
	return theme
}
