package render

import (
	"reflect"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

// inertTags never appear in a rendered reply: each loads, runs or submits.
var inertTags = map[string]bool{
	"script": true, "style": true, "iframe": true, "frame": true, "frameset": true,
	"object": true, "embed": true, "img": true, "picture": true, "source": true,
	"video": true, "audio": true, "track": true, "link": true, "meta": true,
	"base": true, "form": true, "input": true, "button": true, "select": true,
	"textarea": true, "svg": true, "math": true,
}

// loadingAttrs never appear on any element of a rendered reply.
var loadingAttrs = map[string]bool{
	"src": true, "srcset": true, "action": true, "formaction": true,
	"poster": true, "background": true, "data": true, "dynsrc": true, "lowsrc": true,
}

// renderedReply is what a test reads back out of Markdown's output.
type renderedReply struct {
	tags  []string
	hrefs []string
	text  string
}

// inspectRenderedReply parses the output as HTML and reports its tags, its
// followable hrefs and its decoded text. It fails on any inert-rule breach.
func inspectRenderedReply(t *testing.T, out string) renderedReply {
	t.Helper()
	var got renderedReply
	z := html.NewTokenizer(strings.NewReader(out))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return got
		case html.TextToken:
			got.text += string(z.Text())
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			tag := string(name)
			got.tags = append(got.tags, tag)
			if inertTags[tag] {
				t.Fatalf("reply contains inert element <%s>: %q", tag, out)
			}
			for hasAttr {
				var key, val []byte
				key, val, hasAttr = z.TagAttr()
				k := strings.ToLower(string(key))
				v := string(val)
				if loadingAttrs[k] || strings.HasPrefix(k, "on") {
					t.Fatalf("reply carries loading or handler attribute %q on <%s>: %q", k, tag, out)
				}
				if k == "style" && strings.Contains(strings.ToLower(v), "url(") {
					t.Fatalf("reply carries a style url on <%s>: %q", tag, out)
				}
				if tag == "a" && k == "href" {
					got.hrefs = append(got.hrefs, v)
				}
			}
		}
	}
}

// hostileReplyCases lists hostile or ordinary reply sources with the followable
// hrefs and the decoded text each must produce.
var hostileReplyCases = []struct {
	name     string
	source   string
	hrefs    []string
	wantText []string
}{
	{
		name:     "raw script block is shown as text",
		source:   "<script>alert(1)</script>",
		wantText: []string{"<script>alert(1)</script>"},
	},
	{
		name:     "inline raw HTML is shown as text",
		source:   `before <img src="https://x.test/a.png"> after`,
		wantText: []string{`<img src="https://x.test/a.png">`},
	},
	{
		name:     "remote image is not loaded and its address is text",
		source:   "![pixel](https://x.test/p.gif)",
		wantText: []string{"pixel", "https://x.test/p.gif"},
	},
	{
		name:     "html block with iframe is text",
		source:   "<iframe src=\"https://x.test/\"></iframe>\n",
		wantText: []string{"<iframe src="},
	},
	{
		name:     "svg onload is text",
		source:   "<svg onload=alert(1)>\n",
		wantText: []string{"<svg onload=alert(1)>"},
	},
	{
		name:     "style with url import is text",
		source:   "<style>@import url(https://x.test/a.css)</style>\n",
		wantText: []string{"@import url(https://x.test/a.css)"},
	},
	{
		name:     "escaped markup stays text",
		source:   "&lt;script&gt;alert(1)&lt;/script&gt;",
		wantText: []string{"<script>alert(1)</script>"},
	},
	{
		name:     "javascript link is text",
		source:   "[click](javascript:alert(1))",
		wantText: []string{"click", "javascript:alert(1)"},
	},
	{
		name:     "mixed-case javascript link is text",
		source:   "[click](JavaScript:alert(1))",
		wantText: []string{"click"},
	},
	{
		name:     "entity-obfuscated javascript link is text",
		source:   "[click](&#106;avascript:alert(1))",
		wantText: []string{"click"},
	},
	{
		name:     "percent-encoded javascript link is text",
		source:   "[click](java%0Ascript:alert(1))",
		wantText: []string{"click"},
	},
	{
		name:     "tab-split javascript link is text",
		source:   "[click](java\tscript:alert(1))",
		wantText: []string{"click"},
	},
	{
		name:     "padded javascript link is text",
		source:   "[click](  javascript:alert(1)  )",
		wantText: []string{"click"},
	},
	{
		name:     "data link is text",
		source:   "[click](data:text/html,<script>alert(1)</script>)",
		wantText: []string{"click"},
	},
	{
		name:     "vbscript link is text",
		source:   "[click](vbscript:msgbox)",
		wantText: []string{"click"},
	},
	{
		name:     "protocol-relative link is text",
		source:   "[click](//evil.test/)",
		wantText: []string{"click"},
	},
	{
		name:     "backslash protocol-relative link is text",
		source:   "[click](/\\evil.test)",
		wantText: []string{"click"},
	},
	{
		name:     "schemeless host without slashes is text",
		source:   "[click](https:evil.test)",
		wantText: []string{"click"},
	},
	{
		name:     "mailto link is text",
		source:   "[mail](mailto:a@b.test)",
		wantText: []string{"mail"},
	},
	{
		name:     "javascript autolink is text",
		source:   "<javascript:alert(1)>",
		wantText: []string{"javascript:alert(1)"},
	},
	{
		name:     "data autolink is text",
		source:   "<data:text/html;base64,PHNjcmlwdD4=>",
		wantText: []string{"data:text/html;base64,PHNjcmlwdD4="},
	},
	{
		name:     "angle-bracket javascript link is text",
		source:   "[click](<javascript:alert(1)>)",
		wantText: []string{"click"},
	},
	{
		name:     "javascript image is text",
		source:   "![pic](javascript:alert(1))",
		wantText: []string{"pic", "javascript:alert(1)"},
	},
	{
		name:     "email autolink is text",
		source:   "write to a@b.test please",
		wantText: []string{"a@b.test"},
	},
	{
		name:     "reference definition to javascript is text",
		source:   "[click][r]\n\n[r]: javascript:alert(1)\n",
		wantText: []string{"click"},
	},
	{
		name:     "nested remote image in link keeps only the https link",
		source:   "[![x](https://i.test/a.png)](https://a.test/)",
		hrefs:    []string{"https://a.test/"},
		wantText: []string{"x", "https://i.test/a.png"},
	},
	{
		name:     "https link is followable",
		source:   "[docs](https://example.test/a?b=1&c=2)",
		hrefs:    []string{"https://example.test/a?b=1&c=2"},
		wantText: []string{"docs"},
	},
	{
		name:     "uppercase https link is followable",
		source:   "[docs](HTTPS://example.test/)",
		hrefs:    []string{"HTTPS://example.test/"},
		wantText: []string{"docs"},
	},
	{
		name:     "http autolink is followable",
		source:   "<http://example.test/x>",
		hrefs:    []string{"http://example.test/x"},
		wantText: []string{"http://example.test/x"},
	},
	{
		name:     "host-relative link is followable",
		source:   "[pricing](/pricing)",
		hrefs:    []string{"/pricing"},
		wantText: []string{"pricing"},
	},
	{
		name:     "ordinary markdown renders",
		source:   "**bold** and `code`\n\n- one\n- two\n",
		wantText: []string{"bold", "code", "one", "two"},
	},
	{
		name:     "task list box is text, not an input",
		source:   "- [x] done\n- [ ] open\n",
		wantText: []string{"[x] done", "[ ] open"},
	},
	{
		name:     "gfm table cell with javascript link is text",
		source:   "| a | b |\n|---|---|\n| [x](javascript:alert(1)) | y |\n",
		wantText: []string{"x", "y"},
	},
}

func TestMarkdownHostileReplies(t *testing.T) {
	for _, tc := range hostileReplyCases {
		t.Run(tc.name, func(t *testing.T) {
			got := inspectRenderedReply(t, Markdown(tc.source, Options{}))
			if !reflect.DeepEqual(got.hrefs, tc.hrefs) {
				t.Errorf("hrefs = %q, want %q", got.hrefs, tc.hrefs)
			}
			for _, want := range tc.wantText {
				if !strings.Contains(got.text, want) {
					t.Errorf("text %q missing %q", got.text, want)
				}
			}
		})
	}
}

func TestMarkdownFenceHookReceivesBlockText(t *testing.T) {
	var gotText string
	opts := Options{Fences: map[string]FenceHook{
		"host-action": func(text string) string {
			gotText = text
			return "<div class=\"host-action\">" + html.EscapeString(text) + "</div>\n"
		},
	}}
	out := Markdown("```host-action\nrun <b>x</b>\n```\n", opts)
	if gotText != "run <b>x</b>\n" {
		t.Errorf("hook text = %q, want %q", gotText, "run <b>x</b>\n")
	}
	if !strings.Contains(out, `<div class="host-action">run &lt;b&gt;x&lt;/b&gt;`) {
		t.Errorf("hook output not inserted: %q", out)
	}
}

func TestMarkdownUnhookedFenceIsEscapedCode(t *testing.T) {
	out := Markdown("```go\nx := \"<script>\"\n```\n", Options{})
	want := "<pre><code class=\"language-go\">x := &quot;&lt;script&gt;&quot;\n</code></pre>\n"
	if out != want {
		t.Errorf("Markdown = %q, want %q", out, want)
	}
}
