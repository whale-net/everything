// Package speechtext turns a stored transcript reply into the plain text a
// speech model reads aloud, and splits long text into speakable parts.
//
// Text applies one rule shared by the api and the ui:
//   - Only assistant_message events (the bare type or "assistant_message:<n>"
//     in a tool loop) can be replies; every other event type is not.
//   - A message holding only tool calls, or nothing to say (empty or
//     formatting only), is not a reply. A message holding sources but no
//     text says "Sources are on screen." and the sources themselves are
//     never read.
//   - An accepted typed JSON result (events.EmbeddedResponseOutcome) says
//     "A result is on screen." and none of the JSON is read.
//   - Fenced and indented code blocks say "Code is on screen."; tables say
//     "A table is on screen."; surrounding text keeps its order.
//   - Formatting symbols are not spoken. Headings, paragraphs and list items
//     end with a pause (punctuation or a line break). Link text and inline
//     code are spoken, link addresses are not; bare URLs and autolinks say
//     "link"; image alt text is spoken; raw HTML is dropped.
//
// NextPart splits text at the last paragraph, then sentence, then word
// boundary within a code-point limit, cutting mid-word only when one word
// exceeds the limit. It never returns an empty or whitespace-only part.
package speechtext

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"

	"github.com/whale-net/everything/whagent_net/events"
)

const (
	codeNotice    = "Code is on screen."
	tableNotice   = "A table is on screen."
	resultNotice  = "A result is on screen."
	sourcesNotice = "Sources are on screen."
	linkNotice    = "link"
)

var speechMarkdown = goldmark.New(goldmark.WithExtensions(extension.GFM))

// transcriptMessagePayload is the wire shape of an assistant_message
// payload (worker/context.go's transcriptMessagePayload).
type transcriptMessagePayload struct {
	Role      string            `json:"role"`
	Content   string            `json:"content,omitempty"`
	ToolCalls []json.RawMessage `json:"tool_calls,omitempty"`
	Sources   []json.RawMessage `json:"sources,omitempty"`
}

// Text converts a transcript event payload into the text spoken for it.
// isReply is false for every event type other than an assistant message,
// for a message holding only tool calls, and for one with nothing to say.
func Text(eventType string, payload json.RawMessage) (text string, isReply bool, err error) {
	if !isAssistantMessageEvent(eventType) {
		return "", false, nil
	}

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return "", false, fmt.Errorf("decode assistant message payload: %w", err)
	}
	if fields == nil {
		return "", false, fmt.Errorf("assistant message payload must be a JSON object")
	}
	var msg transcriptMessagePayload
	if err := json.Unmarshal(payload, &msg); err != nil {
		return "", false, fmt.Errorf("decode assistant message payload: %w", err)
	}

	if outcome, ok := events.EmbeddedResponseOutcome(payload); ok && outcome.IsAccepted() {
		return resultNotice, true, nil
	}

	spoken := renderMarkdownSpeech(msg.Content)
	if spoken == "" {
		if len(msg.Sources) > 0 {
			return sourcesNotice, true, nil
		}
		return "", false, nil
	}
	return spoken, true, nil
}

func isAssistantMessageEvent(eventType string) bool {
	return eventType == events.EventTypeAssistantMessage ||
		strings.HasPrefix(eventType, events.EventTypeAssistantMessage+":")
}

func renderMarkdownSpeech(source string) string {
	if strings.TrimSpace(source) == "" {
		return ""
	}
	src := []byte(source)
	doc := speechMarkdown.Parser().Parse(text.NewReader(src))
	var b strings.Builder
	renderNode(&b, doc, src)
	return cleanSpeech(b.String())
}

func renderNode(b *strings.Builder, node ast.Node, source []byte) {
	switch n := node.(type) {
	case *ast.Document, *ast.Blockquote, *ast.List, *ast.Emphasis, *extast.Strikethrough:
		renderChildren(b, node, source)
	case *ast.Heading, *ast.Paragraph:
		renderChildren(b, node, source)
		ensureNewlines(b, 2)
	case *ast.TextBlock:
		renderChildren(b, node, source)
		ensureNewlines(b, 1)
	case *ast.ListItem:
		renderChildren(b, node, source)
		ensureNewlines(b, 1)
	case *ast.FencedCodeBlock, *ast.CodeBlock:
		if b.Len() > 0 {
			ensureNewlines(b, 2)
		}
		b.WriteString(codeNotice)
		ensureNewlines(b, 2)
	case *extast.Table:
		if b.Len() > 0 {
			ensureNewlines(b, 2)
		}
		b.WriteString(tableNotice)
		ensureNewlines(b, 2)
	case *ast.ThematicBreak:
		ensureNewlines(b, 2)
	case *ast.HTMLBlock, *ast.LinkReferenceDefinition:
		// Dropped: raw HTML is not spoken.
	case *extast.TableHeader, *extast.TableRow, *extast.TableCell:
		// Handled by the enclosing Table notice.
	case *ast.Text:
		b.Write(n.Value(source))
		if n.HardLineBreak() {
			b.WriteByte('\n')
		} else if n.SoftLineBreak() {
			b.WriteByte(' ')
		}
	case *ast.String:
		b.Write(n.Value)
	case *ast.CodeSpan:
		b.Write(n.Text(source))
	case *ast.Link:
		if n.ChildCount() == 0 {
			b.WriteString(linkNotice)
			return
		}
		renderChildren(b, node, source)
	case *ast.AutoLink:
		b.WriteString(linkNotice)
	case *ast.Image:
		renderChildren(b, node, source)
	case *ast.RawHTML, *extast.TaskCheckBox:
		// Dropped: formatting/HTML is not spoken.
	default:
		renderChildren(b, node, source)
	}
}

func renderChildren(b *strings.Builder, node ast.Node, source []byte) {
	for c := node.FirstChild(); c != nil; c = c.NextSibling() {
		renderNode(b, c, source)
	}
}

func ensureNewlines(b *strings.Builder, n int) {
	s := b.String()
	count := 0
	for i := len(s) - 1; i >= 0 && s[i] == '\n'; i-- {
		count++
	}
	for count < n {
		b.WriteByte('\n')
		count++
	}
}

func cleanSpeech(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	lines := strings.Split(trimmed, "\n")
	out := make([]string, 0, len(lines))
	prevEmpty := true
	for _, line := range lines {
		line = strings.Join(strings.Fields(line), " ")
		if line == "" {
			if !prevEmpty {
				out = append(out, "")
				prevEmpty = true
			}
			continue
		}
		out = append(out, line)
		prevEmpty = false
	}
	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n")
}

// NextPart returns the next speakable part of text starting at offset.
// offset and maxChars count Unicode code points. next is the offset for the
// following call; done reports that no speakable text remains.
func NextPart(text string, offset, maxChars int) (part string, next int, done bool, err error) {
	runes := []rune(text)
	effectiveEnd := len(runes)
	for effectiveEnd > 0 && unicode.IsSpace(runes[effectiveEnd-1]) {
		effectiveEnd--
	}
	if offset < 0 || offset >= effectiveEnd {
		return "", 0, false, fmt.Errorf("offset %d is out of range for text of %d code points", offset, effectiveEnd)
	}
	if maxChars <= 0 {
		return "", 0, false, fmt.Errorf("maxChars must be positive, got %d", maxChars)
	}

	start := offset
	for start < effectiveEnd && unicode.IsSpace(runes[start]) {
		start++
	}
	if start >= effectiveEnd {
		return "", len(runes), true, nil
	}

	end := start + maxChars
	if end >= effectiveEnd {
		part = strings.TrimRightFunc(string(runes[start:effectiveEnd]), unicode.IsSpace)
		return part, len(runes), true, nil
	}

	cut := chooseCut(runes, start, end)
	part = strings.TrimRightFunc(string(runes[start:cut]), unicode.IsSpace)
	if part == "" {
		cut = end
		part = strings.TrimRightFunc(string(runes[start:cut]), unicode.IsSpace)
	}

	if allWhitespace(runes[cut:]) {
		return part, len(runes), true, nil
	}
	return part, cut, false, nil
}

// chooseCut picks a boundary in runes[start:end]: last line break, then last
// sentence end, then last whitespace, else mid-word at end.
func chooseCut(runes []rune, start, end int) int {
	for i := end - 1; i >= start; i-- {
		if runes[i] == '\n' {
			return i + 1
		}
	}
	for i := end - 1; i >= start; i-- {
		if isSentenceEnd(runes, i) {
			return i + 1
		}
	}
	for i := end - 1; i >= start; i-- {
		if unicode.IsSpace(runes[i]) {
			if i > start {
				return i
			}
			break
		}
	}
	return end
}

func isSentenceEnd(runes []rune, i int) bool {
	switch runes[i] {
	case '。', '！', '？', '…':
		return true
	case '.', '!', '?':
		if i+1 >= len(runes) {
			return true
		}
		return unicode.IsSpace(runes[i+1])
	}
	return false
}

func allWhitespace(runes []rune) bool {
	for _, r := range runes {
		if !unicode.IsSpace(r) {
			return false
		}
	}
	return true
}
