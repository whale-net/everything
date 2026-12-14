package components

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
