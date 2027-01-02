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

// modelPageFamilies returns an enclosure's families, falling back to one
// unnamed group when only a flat model list was supplied.
func modelPageFamilies(enclosure ModelPageEnclosure) []ModelPageFamily {
	if len(enclosure.Families) > 0 {
		return enclosure.Families
	}
	if len(enclosure.Models) == 0 {
		return nil
	}
	return []ModelPageFamily{{Models: enclosure.Models}}
}

// modelPageSiblingFamilies groups sibling parts by family in first-seen order.
func modelPageSiblingFamilies(parts []ModelPagePart) []ModelPageFamily {
	var out []ModelPageFamily
	index := map[string]int{}
	for _, part := range parts {
		i, ok := index[part.Family]
		if !ok {
			i = len(out)
			index[part.Family] = i
			out = append(out, ModelPageFamily{Name: part.Family})
		}
		out[i].Models = append(out[i].Models, part)
	}
	return out
}
