package render

import (
	"strings"
	"testing"
)

// Scaffold smoke check: the stub must never pass markup through.
func TestMarkdownScaffoldEscapesMarkup(t *testing.T) {
	got := Markdown("<script>alert(1)</script>", Options{})
	if strings.Contains(got, "<script") {
		t.Fatalf("Markdown passed a script tag through: %q", got)
	}
}
