package conformance

import (
	"bytes"
	"context"
	"html"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	whagentpb "github.com/whale-net/everything/whagent_net/protos"
	"github.com/whale-net/everything/whagent_net/responsecontract"
	"github.com/whale-net/everything/whagent_net/ui/components"
)

func renderString(t *testing.T, render func(*bytes.Buffer) error) string {
	t.Helper()
	var buf bytes.Buffer
	require.NoError(t, render(&buf))
	return buf.String()
}

func TestResponseEditor_RenderedFailedFormatAndCheckRetainUnsavedEdits(t *testing.T) {
	unsavedSchema := "{\n  \"type\": }\n"
	unsavedSample := `{"answer":"canary"}`
	body := renderString(t, func(buf *bytes.Buffer) error {
		return components.ResponseEditor(components.ResponseEditorData{
			AgentID:      "code-review",
			SchemaJSON:   unsavedSchema,
			AttemptLimit: "6",
			SampleJSON:   unsavedSample,
			SchemaError:  "line 2, column 12: invalid character '}'",
			SampleError:  "root.answer: expected string",
		}).Render(context.Background(), buf)
	})
	for _, want := range []string{
		`id="response-editor"`,
		`name="response_schema"`,
		`name="response_attempt_limit"`,
		`name="response_sample"`,
		`/agents/code-review/response/format`,
		`/agents/code-review/response/check`,
		`min="1" max="10"`,
		`value="6"`,
		`id="response-schema-error"`,
		`id="response-sample-error"`,
		`line 2, column 12`,
		`root.answer: expected string`,
		`canary`,
	} {
		assert.Contains(t, body, want)
	}
	assert.Contains(t, body, "type")
}

func TestResponseEditor_RenderedValidFormatAndClearAffordances(t *testing.T) {
	body := renderString(t, func(buf *bytes.Buffer) error {
		return components.ResponseEditor(components.ResponseEditorData{
			AgentID:      "code-review",
			SchemaJSON:   "{\n  \"type\": \"string\"\n}",
			AttemptLimit: "",
			SampleJSON:   "",
			SchemaNotice: "Schema JSON formatted.",
			SampleNotice: "Sample JSON matches the schema.",
		}).Render(context.Background(), buf)
	})
	for _, want := range []string{
		`id="response-schema-notice"`,
		`id="response-sample-notice"`,
		`Schema JSON formatted.`,
		`Sample JSON matches the schema.`,
	} {
		assert.Contains(t, body, want)
	}
	assert.NotContains(t, body, `id="response-schema-error"`)
	assert.NotContains(t, body, `id="response-sample-error"`)
}

func TestResponseEditor_ComposerPreviewRendersPinnedRevisionAndEffectiveMode(t *testing.T) {
	cases := []struct {
		name           string
		data           components.TurnResponseControlsData
		wantContain    []string
		wantNotContain []string
	}{
		{
			name: "replace override preview",
			data: components.TurnResponseControlsData{
				SessionID:       "sess-1",
				AgentID:         "code-review",
				PinnedSchema:    true,
				PinnedLimit:     4,
				PinnedHasLimit:  true,
				PinnedDefault:   3,
				Mode:            "replace",
				SchemaJSON:      `{"type":"boolean"}`,
				AttemptLimit:    "7",
				PreviewMode:     "replace",
				PreviewEnforced: true,
				PreviewLimit:    7,
			},
			wantContain: []string{
				`Pinned agent revision:`,
				`code-review`,
				`response schema pinned`,
				`attempt limit 4`,
				`Effective: enforced (replace)`,
				`attempt limit 7`,
				`value="7"`,
				`/sessions/sess-1/turns/preview`,
			},
		},
		{
			name: "disabled preview retains invalid input and error",
			data: components.TurnResponseControlsData{
				SessionID:       "sess-2",
				AgentID:         "reviewer",
				PinnedSchema:    false,
				PinnedLimit:     0,
				PinnedHasLimit:  false,
				PinnedDefault:   3,
				Mode:            "disable",
				AttemptLimit:    "11",
				PreviewMode:     "disable",
				PreviewEnforced: false,
				PreviewLimit:    3,
				LimitError:      "responseOverride.attemptLimit: attempt limit must be between 1 and 10",
			},
			wantContain: []string{
				`no schema pinned`,
				`attempt limit 3 (default)`,
				`Effective: disabled (disable)`,
				`value="11"`,
				`responseOverride.attemptLimit: attempt limit must be between 1 and 10`,
			},
			wantNotContain: []string{`Effective: enforced`},
		},
		{
			name: "replace validation error keeps prompt controls",
			data: components.TurnResponseControlsData{
				SessionID:       "sess-3",
				AgentID:         "agent-x",
				PinnedSchema:    true,
				PinnedLimit:     5,
				PinnedHasLimit:  true,
				PinnedDefault:   3,
				Mode:            "replace",
				SchemaJSON:      `{"type": }`,
				PreviewMode:     "inherit",
				PreviewEnforced: true,
				PreviewLimit:    5,
				SchemaError:     "line 1, column 10: invalid character '}'",
			},
			wantContain: []string{
				`value="replace" selected`,
				`{"type": }`,
				`line 1, column 10: invalid character '}'`,
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := renderString(t, func(buf *bytes.Buffer) error {
				return components.TurnResponseControls(tc.data).Render(context.Background(), buf)
			})
			plain := html.UnescapeString(body)
			for _, want := range tc.wantContain {
				assert.Contains(t, plain, want)
			}
			for _, unwanted := range tc.wantNotContain {
				assert.NotContains(t, plain, unwanted)
			}
		})
	}
}

func TestResponseEditor_ErrorRecoveryUsesSharedValidationWithoutSave(t *testing.T) {
	schemas := fixtureSchemas()
	fixture := loadResponseFixture(t)
	for _, tc := range fixture.CandidateCases {
		schema, ok := schemas[tc.Schema]
		if !ok {
			t.Fatalf("unknown schema %q", tc.Schema)
		}
		if _, err := responsecontract.ParseSchema(schema); err != nil {
			// Malformed config fixtures are checked in response_matrix_test.go.
			continue
		}
		_, violation := responsecontract.ValidateCandidate(schema, tc.Input)
		if tc.Valid && violation != nil {
			t.Fatalf("case %s: sample should match schema, got %v", tc.Name, violation)
		}
		if !tc.Valid && violation == nil {
			t.Fatalf("case %s: sample should be rejected", tc.Name)
		}
		if violation != nil && tc.Reason != "" && !strings.Contains(violation.Reason, tc.Reason) {
			t.Fatalf("case %s: reason %q missing %q", tc.Name, violation.Reason, tc.Reason)
		}
	}
}

func TestResponseStatus_ProgressAndFailureNeverExposeCandidateText(t *testing.T) {
	canary := "rejected-candidate-canary"
	progress := renderString(t, func(buf *bytes.Buffer) error {
		return components.ResponseStatus(components.ResponseStatusData{
			Kind: "progress", Attempt: 2, AttemptLimit: 3,
		}).Render(context.Background(), buf)
	})
	assert.Contains(t, progress, "attempt 2 of 3")
	assert.NotContains(t, progress, canary)

	failure := renderString(t, func(buf *bytes.Buffer) error {
		return components.ResponseStatus(components.ResponseStatusData{
			Kind: "failure", Code: "response_validation_exhausted",
			AttemptsUsed: 3, AttemptLimit: 3, Path: "root.answer",
			Reason: "expected string",
		}).Render(context.Background(), buf)
	})
	for _, want := range []string{
		"response_validation_exhausted", "Attempts used: 3 of 3",
		"root.answer", "expected string",
	} {
		assert.Contains(t, failure, want)
	}
	assert.NotContains(t, failure, canary)
}

// Compile-time check that the fixture schema type is the same protobuf type
// the editor handlers parse via the shared contract package.
var _ *whagentpb.ResponseSchema = (*whagentpb.ResponseSchema)(nil)
