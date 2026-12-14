package components

import (
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

// fieldBannedClasses mirrors the daisyUI-4-era classes
// //manmanv2/ui/pages:legacy_lint_test bans in templates.
var fieldBannedClasses = []string{
	"form-control", "label-text", "label-text-alt", "input-bordered",
	"select-bordered", "btn-xs", "input-xs", "uppercase",
}

var classAttrRe = regexp.MustCompile(`class="([^"]*)"`)

func assertNoBannedClasses(t *testing.T, html string) {
	t.Helper()
	for _, m := range classAttrRe.FindAllStringSubmatch(html, -1) {
		for _, tok := range strings.Fields(m[1]) {
			for _, b := range fieldBannedClasses {
				if tok == b {
					t.Errorf("banned class %q in %q", b, m[1])
				}
			}
		}
	}
}

// assertBefore fails unless a appears in html and b appears after it.
func assertBefore(t *testing.T, html, a, b string) {
	t.Helper()
	ia := strings.Index(html, a)
	if ia < 0 {
		t.Fatalf("missing %q in:\n%s", a, html)
	}
	ib := strings.Index(html[ia:], b)
	if ib < 0 {
		t.Fatalf("missing %q after %q in:\n%s", b, a, html)
	}
}

func TestFields_ErrorUnderFieldAndValueKept(t *testing.T) {
	cases := []struct {
		name    string
		c       templ.Component
		control string
		value   string
		errCls  string
	}{
		{"text", TextField(Field{Label: "Name", Name: "name", Value: "vanilla <x>", Error: "Name is taken"}), "<input", `value="vanilla &lt;x&gt;"`, "input-error"},
		{"number", NumberField(Field{Label: "Port", Name: "port", Value: "99999", Max: "65535", Error: "Port must be at most 65535"}), "<input", `value="99999"`, "input-error"},
		{"select", SelectField(Field{Label: "Every", Name: "every", Value: "60", Error: "Pick an interval"}, []SelectOption{{"15", "15 minutes"}, {"60", "60 minutes"}}), "<select", `<option value="60" selected>`, "select-error"},
		{"textarea", TextareaField(Field{Label: "Args", Name: "args", Value: "-name midgard", Error: "Args too long"}, 2), "<textarea", ">-name midgard</textarea>", "textarea-error"},
		{"toggle", ToggleField(Field{Label: "Enabled", Name: "enabled", Error: "Cannot enable"}, true), "<input", " checked", "toggle-error"},
		{"radio", RadioCards(Field{Label: "Type", Name: "vtype", Value: "named", Error: "Pick a type"}, []RadioCardOption{{Value: "bind", Label: "Bind"}, {Value: "named", Label: "Named"}}), "<input", `value="named" class="radio radio-sm mt-0.5" checked`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			html := renderComponent(t, tc.c)
			if !strings.Contains(html, tc.value) {
				t.Errorf("typed value %q not retained in:\n%s", tc.value, html)
			}
			if tc.errCls != "" && !strings.Contains(html, tc.errCls) {
				t.Errorf("control missing %q in:\n%s", tc.errCls, html)
			}
			if !strings.Contains(html, `aria-invalid="true"`) {
				t.Errorf("missing aria-invalid in:\n%s", html)
			}
			assertBefore(t, html, tc.control, `class="label text-error"`)
			if strings.Count(html, "text-error") != 1 {
				t.Errorf("want exactly one error line in:\n%s", html)
			}
			assertNoBannedClasses(t, html)
		})
	}
}

func TestFields_FieldsetLegendAndFullWidth(t *testing.T) {
	cases := map[string]struct {
		c       templ.Component
		control string
	}{
		"text":     {TextField(Field{Label: "Name", Name: "name"}), `class="input w-full"`},
		"number":   {NumberField(Field{Label: "Port", Name: "port"}), `class="input w-full"`},
		"select":   {SelectField(Field{Label: "Every", Name: "every"}, nil), `class="select w-full"`},
		"textarea": {TextareaField(Field{Label: "Args", Name: "args"}, 0), `class="textarea w-full"`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			html := renderComponent(t, tc.c)
			assertBefore(t, html, `class="fieldset"`, `class="fieldset-legend"`)
			if !strings.Contains(html, tc.control) {
				t.Errorf("missing %s in:\n%s", tc.control, html)
			}
			if strings.Contains(html, "aria-invalid") || strings.Contains(html, "text-error") {
				t.Errorf("valid field rendered as invalid:\n%s", html)
			}
		})
	}
}

func TestFields_HintShownUnlessError(t *testing.T) {
	hint := renderComponent(t, TextField(Field{Label: "Name", Name: "name", Hint: "Renaming moves where the data lives."}))
	assertBefore(t, hint, "<input", `<p id="name-msg" class="label">Renaming moves where the data lives.</p>`)
	if !strings.Contains(hint, `aria-describedby="name-msg"`) {
		t.Errorf("hint not tied to control:\n%s", hint)
	}

	both := renderComponent(t, TextField(Field{Label: "Name", Name: "name", Hint: "Renaming moves", Error: "Required"}))
	if strings.Contains(both, "Renaming moves") {
		t.Errorf("error should replace hint:\n%s", both)
	}
	if !strings.Contains(both, `<p id="name-msg" class="label text-error">Required</p>`) {
		t.Errorf("error line missing:\n%s", both)
	}
}

func TestNumberField_Bounds(t *testing.T) {
	html := renderComponent(t, NumberField(Field{Label: "Port", Name: "port", Min: "1", Max: "65535", Step: "1"}))
	for _, want := range []string{`type="number"`, `min="1"`, `max="65535"`, `step="1"`} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %s in:\n%s", want, html)
		}
	}
}

func TestRadioCards_OnlySelectedChecked(t *testing.T) {
	html := renderComponent(t, RadioCards(Field{Label: "Type", Name: "vtype", Value: "bind"}, []RadioCardOption{
		{Value: "bind", Label: "Bind", Description: "Folder on the host"},
		{Value: "named", Label: "Named"},
	}))
	if n := strings.Count(html, " checked"); n != 1 {
		t.Errorf("want one checked radio, got %d:\n%s", n, html)
	}
	assertBefore(t, html, `<fieldset class="fieldset"`, `<legend class="fieldset-legend">Type</legend>`)
	if !strings.Contains(html, "Folder on the host") {
		t.Errorf("description missing:\n%s", html)
	}
}

func TestLegacyFormWrappers_UseSharedFields(t *testing.T) {
	cases := map[string]templ.Component{
		"input":    FormInput("Name", "name", "text", "vanilla"),
		"select":   FormSelect("Every", "every", []SelectOption{{"60", "60 minutes"}}, "60"),
		"textarea": FormTextarea("Args", "args", "-name midgard", 2),
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			html := renderComponent(t, c)
			assertBefore(t, html, `class="fieldset"`, `class="fieldset-legend"`)
			if !strings.Contains(html, "w-full") {
				t.Errorf("control not full width:\n%s", html)
			}
			assertNoBannedClasses(t, html)
		})
	}
}
