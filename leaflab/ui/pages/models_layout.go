package pages

// modelsLayoutTheme defaults the document theme to light so the palette CSS
// always has a matching data-theme value.
func modelsLayoutTheme(theme string) string {
	if theme == "" {
		return "light"
	}
	return theme
}
