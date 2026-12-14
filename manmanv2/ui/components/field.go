package components

import (
	"fmt"

	"github.com/a-h/templ"
)

// Field describes one form field rendered by the shared field components
// (TextField, NumberField, SelectField, TextareaField, ToggleField,
// RadioCards). Value is the typed value, re-rendered as-is so a draft
// rejected by validation keeps what the operator entered.
type Field struct {
	Label string
	Name  string
	// ID defaults to Name when empty.
	ID    string
	Value string
	// Hint is helper copy under the field; Error replaces it when set.
	Hint        string
	Error       string
	Placeholder string
	// InputType overrides TextField's "text" (e.g. "password", "url").
	InputType string
	Required  bool
	Disabled  bool
	// Mono renders the value in font-mono, for machine values.
	Mono bool
	// Min, Max and Step bound NumberField; empty means unbounded.
	Min  string
	Max  string
	Step string
}

// RadioCardOption is one choice in RadioCards.
type RadioCardOption struct {
	Value       string
	Label       string
	Description string
	Disabled    bool
}

func (f Field) id() string {
	if f.ID != "" {
		return f.ID
	}
	return f.Name
}

func (f Field) inputType() string {
	if f.InputType != "" {
		return f.InputType
	}
	return "text"
}

func (f Field) toggleValue() string {
	if f.Value != "" {
		return f.Value
	}
	return "on"
}

func (f Field) messageID() string { return f.id() + "-msg" }

func (f Field) optionID(i int) string { return fmt.Sprintf("%s-%d", f.id(), i) }

// controlClass is the daisyUI control class (input, select, ...) plus
// full width, the error modifier when invalid, and font-mono when asked.
func (f Field) controlClass(base string) string {
	c := base
	if base != "toggle" {
		c += " w-full"
	}
	if f.Error != "" {
		c += " " + base + "-error"
	}
	if f.Mono {
		c += " font-mono"
	}
	return c
}

// ariaAttrs ties the control to its hint/error line and flags it invalid.
func (f Field) ariaAttrs() templ.Attributes {
	a := templ.Attributes{}
	if f.Error != "" {
		a["aria-invalid"] = "true"
	}
	if f.Error != "" || f.Hint != "" {
		a["aria-describedby"] = f.messageID()
	}
	return a
}

func radioCardClass(selected bool) string {
	if selected {
		return "flex items-start gap-3 rounded-box border border-primary bg-primary/10 p-3 text-sm cursor-pointer"
	}
	return "flex items-start gap-3 rounded-box border border-base-300 p-3 text-sm cursor-pointer"
}

func textareaRows(rows int) string {
	if rows <= 0 {
		rows = 3
	}
	return fmt.Sprintf("%d", rows)
}
