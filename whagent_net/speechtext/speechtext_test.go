package speechtext

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

func messagePayload(t *testing.T, fields map[string]any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return raw
}

func TestText(t *testing.T) {
	tests := []struct {
		name      string
		eventType string
		payload   json.RawMessage
		wantText  string
		wantReply bool
		wantErr   bool
	}{
		{
			name:      "plain text reply",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"Hello there."}`),
			wantText:  "Hello there.",
			wantReply: true,
		},
		{
			name:      "text then code then text in order",
			eventType: "assistant_message",
			payload: messagePayload(t, map[string]any{
				"role":    "assistant",
				"content": "Before\n\n```go\nfmt.Println()\n```\n\nAfter",
			}),
			wantText:  "Before\n\nCode is on screen.\n\nAfter",
			wantReply: true,
		},
		{
			name:      "two code blocks",
			eventType: "assistant_message",
			payload: messagePayload(t, map[string]any{
				"role":    "assistant",
				"content": "```\na\n```\n\n```\nb\n```",
			}),
			wantText:  "Code is on screen.\n\nCode is on screen.",
			wantReply: true,
		},
		{
			name:      "indented code block",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"    indented code"}`),
			wantText:  "Code is on screen.",
			wantReply: true,
		},
		{
			name:      "table between paragraphs",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"Before\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\nAfter"}`),
			wantText:  "Before\n\nA table is on screen.\n\nAfter",
			wantReply: true,
		},
		{
			name:      "list holding a code block",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"- item\n  ` + "```" + `\n  code\n  ` + "```" + `"}`),
			wantText:  "item\n\nCode is on screen.",
			wantReply: true,
		},
		{
			name:      "link speaks text not address",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"[docs](https://x.example)"}`),
			wantText:  "docs",
			wantReply: true,
		},
		{
			name:      "inline code is spoken",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"Run ` + "`go test`" + ` now"}`),
			wantText:  "Run go test now",
			wantReply: true,
		},
		{
			name:      "formatting symbols are not spoken",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"**bold** _it_\n\n# h"}`),
			wantText:  "bold it\n\nh",
			wantReply: true,
		},
		{
			name:      "bare url speaks link",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"See https://example.com now"}`),
			wantText:  "See link now",
			wantReply: true,
		},
		{
			name:      "autolink speaks link",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"<https://example.com>"}`),
			wantText:  "link",
			wantReply: true,
		},
		{
			name:      "image alt text is spoken",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"![diagram alt](https://x/y.png)"}`),
			wantText:  "diagram alt",
			wantReply: true,
		},
		{
			name:      "raw inline html is dropped",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"before <b>raw</b> after"}`),
			wantText:  "before raw after",
			wantReply: true,
		},
		{
			name:      "raw html block is dropped",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"<div>\nsecret\n</div>"}`),
			wantText:  "",
			wantReply: false,
		},
		{
			name:      "sources are not read",
			eventType: "assistant_message",
			payload: messagePayload(t, map[string]any{
				"role":    "assistant",
				"content": "Hello",
				"sources": []map[string]string{{"url": "https://x.example", "title": "X"}},
			}),
			wantText:  "Hello",
			wantReply: true,
		},
		{
			name:      "sources with no text",
			eventType: "assistant_message",
			payload: messagePayload(t, map[string]any{
				"role":    "assistant",
				"sources": []map[string]string{{"url": "https://x.example", "title": "X"}},
			}),
			wantText:  "Sources are on screen.",
			wantReply: true,
		},
		{
			name:      "empty message is not a reply",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"   "}`),
			wantReply: false,
		},
		{
			name:      "formatting only is not a reply",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"---"}`),
			wantReply: false,
		},
		{
			name:      "tool calls only is not a reply",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","tool_calls":[{"id":"1","name":"search","arguments":"{}"}]}`),
			wantReply: false,
		},
		{
			name:      "text plus tool calls is a reply",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{"role":"assistant","content":"Working","tool_calls":[{"id":"1","name":"search","arguments":"{}"}]}`),
			wantText:  "Working",
			wantReply: true,
		},
		{
			name:      "tool loop message with text is a reply",
			eventType: "assistant_message:0",
			payload:   json.RawMessage(`{"role":"assistant","content":"Iterating"}`),
			wantText:  "Iterating",
			wantReply: true,
		},
		{
			name:      "tool loop message with only tool calls is not a reply",
			eventType: "assistant_message:1",
			payload:   json.RawMessage(`{"role":"assistant","tool_calls":[{"id":"1","name":"search","arguments":"{}"}]}`),
			wantReply: false,
		},
		{
			name:      "user message is not a reply",
			eventType: "user_message",
			payload:   json.RawMessage(`{"role":"user","content":"hello"}`),
			wantReply: false,
		},
		{
			name:      "tool call event is not a reply",
			eventType: "tool_call:0",
			payload:   json.RawMessage(`{"name":"search","arguments":"{}"}`),
			wantReply: false,
		},
		{
			name:      "tool result event is not a reply",
			eventType: "tool_result:0",
			payload:   json.RawMessage(`{"name":"search","content":"ok","is_error":false}`),
			wantReply: false,
		},
		{
			name:      "capped event is not a reply",
			eventType: "capped",
			payload:   json.RawMessage(`{"cap_kind":"turns"}`),
			wantReply: false,
		},
		{
			name:      "failure event is not a reply",
			eventType: "failure",
			payload:   json.RawMessage(`{"error_category":"provider","error_detail":"boom"}`),
			wantReply: false,
		},
		{
			name:      "response outcome event is not a reply",
			eventType: "response_outcome",
			payload:   json.RawMessage(`{"code":"response_validation_exhausted","attempts_used":1,"attempt_limit":3,"path":"$","reason":"nope"}`),
			wantReply: false,
		},
		{
			name:      "similar prefix is not an assistant message",
			eventType: "assistant_message_extra",
			payload:   json.RawMessage(`{"role":"assistant","content":"hi"}`),
			wantReply: false,
		},
		{
			name:      "accepted typed JSON result speaks only the notice",
			eventType: "assistant_message",
			payload: messagePayload(t, map[string]any{
				"role":             "assistant",
				"content":          `{"secret":"json value"}`,
				"response_outcome": map[string]any{"accepted_json": `{"ok":true}`},
			}),
			wantText:  "A result is on screen.",
			wantReply: true,
		},
		{
			name:      "malformed payload errors",
			eventType: "assistant_message",
			payload:   json.RawMessage(`{`),
			wantErr:   true,
		},
		{
			name:      "null payload errors",
			eventType: "assistant_message",
			payload:   json.RawMessage(`null`),
			wantErr:   true,
		},
		{
			name:      "array payload errors",
			eventType: "assistant_message",
			payload:   json.RawMessage(`[]`),
			wantErr:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotText, gotReply, err := Text(tt.eventType, tt.payload)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected error, got text %q reply %v", gotText, gotReply)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if gotText != tt.wantText {
				t.Errorf("text = %q, want %q", gotText, tt.wantText)
			}
			if gotReply != tt.wantReply {
				t.Errorf("isReply = %v, want %v", gotReply, tt.wantReply)
			}
		})
	}
}

func TestTextBlockPauses(t *testing.T) {
	cases := []struct {
		name    string
		content string
		blocks  []string
	}{
		{
			name:    "heading and paragraph",
			content: "# Heading\n\nBody text",
			blocks:  []string{"Heading", "Body text"},
		},
		{
			name:    "list items",
			content: "- first item\n- second item",
			blocks:  []string{"first item", "second item"},
		},
		{
			name:    "paragraphs",
			content: "First paragraph\n\nSecond paragraph",
			blocks:  []string{"First paragraph", "Second paragraph"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := json.Marshal(map[string]string{"role": "assistant", "content": tc.content})
			if err != nil {
				t.Fatalf("marshal payload: %v", err)
			}
			got, isReply, err := Text("assistant_message", raw)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !isReply {
				t.Fatal("expected a reply")
			}
			lines := strings.Split(got, "\n")
			var nonEmpty []string
			for _, line := range lines {
				if strings.TrimSpace(line) != "" {
					nonEmpty = append(nonEmpty, line)
				}
			}
			if strings.Join(nonEmpty, "|") != strings.Join(tc.blocks, "|") {
				t.Fatalf("blocks = %q, want %q", nonEmpty, tc.blocks)
			}
			if strings.Contains(got, tc.blocks[0]+tc.blocks[1]) {
				t.Fatalf("blocks ran together: %q", got)
			}
		})
	}
}

func TestTextFormattingRules(t *testing.T) {
	got, isReply, err := Text("assistant_message", json.RawMessage(`{"role":"assistant","content":"**bold** _it_\n\n# h"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !isReply {
		t.Fatal("expected a reply")
	}
	if strings.ContainsAny(got, "*_#") {
		t.Fatalf("formatting symbols leaked into %q", got)
	}
	if !strings.Contains(got, "\n") {
		t.Fatalf("heading and paragraph ran together: %q", got)
	}

	linkText, _, err := Text("assistant_message", json.RawMessage(`{"role":"assistant","content":"[docs](https://x.example)"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(linkText, "x.example") {
		t.Fatalf("link address leaked into %q", linkText)
	}

	resultText, _, err := Text("assistant_message", messagePayload(t, map[string]any{
		"role":             "assistant",
		"content":          `{"secret":"json value"}`,
		"response_outcome": map[string]any{"accepted_json": `{"ok":true}`},
	}))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, forbidden := range []string{"secret", "json value", "{", "}"} {
		if strings.Contains(resultText, forbidden) {
			t.Fatalf("JSON leaked into result notice %q", resultText)
		}
	}
}

func collectParts(t *testing.T, text string, offset, maxChars int) ([]string, []int) {
	t.Helper()
	var parts []string
	var offsets []int
	for i := 0; i < 100000; i++ {
		offsets = append(offsets, offset)
		part, next, done, err := NextPart(text, offset, maxChars)
		if err != nil {
			t.Fatalf("NextPart(text, %d, %d): %v", offset, maxChars, err)
		}
		if strings.TrimSpace(part) == "" {
			t.Fatalf("NextPart(text, %d, %d) returned empty/whitespace part %q", offset, maxChars, part)
		}
		if utf8.RuneCountInString(part) > maxChars {
			t.Fatalf("part %q exceeds limit %d code points", part, maxChars)
		}
		if next <= offset {
			t.Fatalf("NextPart(text, %d, %d) did not advance: next=%d", offset, maxChars, next)
		}
		parts = append(parts, part)
		if done {
			return parts, offsets
		}
		offset = next
	}
	t.Fatalf("NextPart did not terminate for limit %d", maxChars)
	return nil, nil
}

func stripWhitespace(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, s)
}

func TestNextPartJoinAndRestart(t *testing.T) {
	texts := []string{
		"Plain text with several words that should split cleanly across many parts. And another sentence follows here for good measure.",
		"Paragraph one has a few sentences. Does it split well? Yes!\n\nParagraph two has more text, including a verylongwordthatdefinitelyexceedssomesmalllimits and trailing words.",
		"Emoji 😀 start 🎉 mid 🚀 end with words between them. Emoji-only run: 😀😀😀😀😀😀😀😀😀😀.",
		"中文段落包含多个句子。这是第二句，用来测试中文切分！还有第三句？最后一句没有标点",
		"one\ntwo\nthree\n\nfour five six seven eight nine ten",
	}
	limits := []int{100, 1000, 10000, 17, 5}
	for ti, text := range texts {
		for _, limit := range limits {
			parts, offsets := collectParts(t, text, 0, limit)
			if got, want := stripWhitespace(strings.Join(parts, "")), stripWhitespace(text); got != want {
				t.Errorf("text %d limit %d: joined %q != original %q (parts %q)", ti, limit, got, want, parts)
			}
			for k := 1; k < len(offsets); k++ {
				rest, _ := collectParts(t, text, offsets[k], limit)
				if strings.Join(rest, "\x00") != strings.Join(parts[k:], "\x00") {
					t.Errorf("text %d limit %d: restart at offset %d gave %q, want %q", ti, limit, offsets[k], rest, parts[k:])
				}
			}
		}
	}
}

func TestNextPartBoundaries(t *testing.T) {
	t.Run("paragraph boundary", func(t *testing.T) {
		text := "First paragraph.\n\nSecond paragraph is here."
		part, next, done, err := NextPart(text, 0, 25)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if part != "First paragraph." {
			t.Fatalf("part = %q, want paragraph", part)
		}
		if done {
			t.Fatal("expected more parts")
		}
		if next >= len(text) {
			t.Fatalf("next = %d out of range", next)
		}
	})

	t.Run("sentence boundary", func(t *testing.T) {
		text := "One sentence. Another sentence follows here."
		part, _, _, err := NextPart(text, 0, 25)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if part != "One sentence." {
			t.Fatalf("part = %q, want sentence", part)
		}
	})

	t.Run("word boundary", func(t *testing.T) {
		text := "alpha beta gamma delta"
		part, _, _, err := NextPart(text, 0, 12)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if part != "alpha beta" {
			t.Fatalf("part = %q, want word boundary", part)
		}
	})

	t.Run("mid-word when a word exceeds limit", func(t *testing.T) {
		text := "supercalifragilistic"
		part, _, _, err := NextPart(text, 0, 5)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if part != "super" {
			t.Fatalf("part = %q, want mid-word cut", part)
		}
	})

	t.Run("CJK code points", func(t *testing.T) {
		text := "你好世界这是一个测试"
		part, _, _, err := NextPart(text, 0, 4)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if part != "你好世界" {
			t.Fatalf("part = %q, want 4 code points", part)
		}
	})

	t.Run("emoji code points", func(t *testing.T) {
		text := "😀😀😀😀😀"
		part, _, _, err := NextPart(text, 0, 2)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if part != "😀😀" {
			t.Fatalf("part = %q, want 2 code points", part)
		}
	})

	t.Run("offset errors", func(t *testing.T) {
		text := "hello world"
		for _, offset := range []int{-1, len([]rune(text)), len([]rune(text)) + 5} {
			if _, _, _, err := NextPart(text, offset, 10); err == nil {
				t.Errorf("offset %d: expected error", offset)
			}
		}
		if _, _, _, err := NextPart("", 0, 10); err == nil {
			t.Error("empty text: expected error")
		}
		if _, _, _, err := NextPart(text, 0, 0); err == nil {
			t.Error("zero limit: expected error")
		}
	})
}
