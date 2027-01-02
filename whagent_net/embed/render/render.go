// Package render turns an agent reply into HTML that is inert until the user
// acts: no script, no load or send on the reply's account, and only http,
// https and host-relative addresses as followable links.
package render

import (
	"bytes"
	"html"
	"net/url"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

// Options configures Markdown.
type Options struct {
	// Fences maps a fenced-block info string to the hook that renders its
	// block. A nil map renders every fence as plain code.
	Fences map[string]FenceHook
}

// FenceHook renders the text of one fenced block. Its return value is
// inserted as HTML, so the hook must escape any text it does not own.
type FenceHook func(text string) string

// Markdown renders source as safe HTML for a chat bubble.
func Markdown(source string, opts Options) string {
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithRendererOptions(
			// Priority 0 registers last, so it overrides goldmark's defaults.
			renderer.WithNodeRenderers(util.Prioritized(&nodeRenderer{opts: opts}, 0)),
		),
	)
	var buf bytes.Buffer
	if err := md.Convert([]byte(source), &buf); err != nil {
		return html.EscapeString(source)
	}
	return buf.String()
}

// nodeRenderer replaces the node renderers that could emit markup, loads or
// unsafe addresses. Every other node keeps goldmark's default output.
type nodeRenderer struct {
	opts Options
}

// RegisterFuncs implements renderer.NodeRenderer.
func (r *nodeRenderer) RegisterFuncs(reg renderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindLink, r.renderLink)
	reg.Register(ast.KindAutoLink, r.renderAutoLink)
	reg.Register(ast.KindImage, r.renderImage)
	reg.Register(ast.KindRawHTML, r.renderRawHTML)
	reg.Register(ast.KindHTMLBlock, r.renderHTMLBlock)
	reg.Register(ast.KindCodeBlock, r.renderCodeBlock)
	reg.Register(ast.KindFencedCodeBlock, r.renderFencedCodeBlock)
	reg.Register(extast.KindTaskCheckBox, r.renderTaskCheckBox)
}

// renderLink emits an anchor only for a followable address; otherwise the
// label stays as text and the address is shown after it.
func (r *nodeRenderer) renderLink(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	link := n.(*ast.Link)
	dest := string(link.Destination)
	addr, ok := followableAddress(dest)
	if !ok {
		if !entering {
			writeAddressText(w, dest)
		}
		return ast.WalkContinue, nil
	}
	if entering {
		writeAnchorOpen(w, addr)
	} else {
		_, _ = w.WriteString("</a>")
	}
	return ast.WalkContinue, nil
}

// renderAutoLink emits an anchor only for a followable address. An email
// autolink is never followable, so its label stays as text.
func (r *nodeRenderer) renderAutoLink(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	link := n.(*ast.AutoLink)
	label := link.Label(source)
	addr, ok := followableAddress(string(link.URL(source)))
	if !ok || link.AutoLinkType == ast.AutoLinkEmail {
		_, _ = w.Write(util.EscapeHTML(label))
		return ast.WalkSkipChildren, nil
	}
	writeAnchorOpen(w, addr)
	_, _ = w.Write(util.EscapeHTML(label))
	_, _ = w.WriteString("</a>")
	return ast.WalkSkipChildren, nil
}

// renderImage never loads an image: its alt text stays and the address is
// shown as text.
func (r *nodeRenderer) renderImage(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		writeAddressText(w, string(n.(*ast.Image).Destination))
	}
	return ast.WalkContinue, nil
}

// renderRawHTML shows raw inline HTML as escaped text.
func (r *nodeRenderer) renderRawHTML(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	raw := n.(*ast.RawHTML)
	for i := 0; i < raw.Segments.Len(); i++ {
		seg := raw.Segments.At(i)
		_, _ = w.Write(util.EscapeHTML(seg.Value(source)))
	}
	return ast.WalkSkipChildren, nil
}

// renderHTMLBlock shows a raw HTML block as escaped text.
func (r *nodeRenderer) renderHTMLBlock(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	_, _ = w.WriteString("<p>")
	_, _ = w.Write(util.EscapeHTML([]byte(blockText(source, n))))
	_, _ = w.WriteString("</p>\n")
	return ast.WalkSkipChildren, nil
}

// renderCodeBlock shows an indented code block as escaped code.
func (r *nodeRenderer) renderCodeBlock(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	writeCode(w, "", blockText(source, n))
	return ast.WalkSkipChildren, nil
}

// renderFencedCodeBlock hands the block to its info-string hook, or shows it
// as escaped code when no hook is registered.
func (r *nodeRenderer) renderFencedCodeBlock(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	fence := n.(*ast.FencedCodeBlock)
	text := blockText(source, n)
	if fence.Info != nil {
		info := string(fence.Info.Segment.Value(source))
		if hook := r.opts.Fences[info]; hook != nil {
			_, _ = w.WriteString(hook(text))
			return ast.WalkSkipChildren, nil
		}
	}
	writeCode(w, string(fence.Language(source)), text)
	return ast.WalkSkipChildren, nil
}

// renderTaskCheckBox writes the box as text; goldmark's default is an input.
func (r *nodeRenderer) renderTaskCheckBox(w util.BufWriter, source []byte, n ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	if n.(*extast.TaskCheckBox).IsChecked {
		_, _ = w.WriteString("[x] ")
	} else {
		_, _ = w.WriteString("[ ] ")
	}
	return ast.WalkContinue, nil
}

// followableAddress returns the cleaned address if it is http, https or
// host-relative. Browsers drop tabs and newlines and trim leading and
// trailing controls and spaces, so the same cleaning runs before the check.
func followableAddress(dest string) (string, bool) {
	clean := strings.Map(func(c rune) rune {
		if c == '\t' || c == '\n' || c == '\r' {
			return -1
		}
		return c
	}, dest)
	clean = strings.TrimFunc(clean, func(c rune) bool { return c <= ' ' })
	if clean == "" {
		return "", false
	}
	if strings.HasPrefix(clean, "/") {
		// "//" and "/\" are protocol-relative in browsers.
		if len(clean) > 1 && (clean[1] == '/' || clean[1] == '\\') {
			return "", false
		}
		return clean, true
	}
	u, err := url.Parse(clean)
	if err != nil || u.Host == "" {
		return "", false
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		return clean, true
	}
	return "", false
}

// writeAnchorOpen opens an anchor that carries no opener or referrer.
func writeAnchorOpen(w util.BufWriter, addr string) {
	_, _ = w.WriteString(`<a href="`)
	_, _ = w.Write(util.EscapeHTML(util.URLEscape([]byte(addr), false)))
	_, _ = w.WriteString(`" rel="nofollow noopener noreferrer">`)
}

// writeAddressText shows an address that is not followable as escaped code.
func writeAddressText(w util.BufWriter, addr string) {
	if addr == "" {
		return
	}
	_, _ = w.WriteString(" (<code>")
	_, _ = w.Write(util.EscapeHTML([]byte(addr)))
	_, _ = w.WriteString("</code>)")
}

// writeCode writes a code element, with a language class when one is given.
func writeCode(w util.BufWriter, lang string, text string) {
	_, _ = w.WriteString("<pre><code")
	if lang != "" {
		_, _ = w.WriteString(` class="language-`)
		_, _ = w.Write(util.EscapeHTML([]byte(lang)))
		_, _ = w.WriteString(`"`)
	}
	_, _ = w.WriteString(">")
	_, _ = w.Write(util.EscapeHTML([]byte(text)))
	_, _ = w.WriteString("</code></pre>\n")
}

// blockText joins a block's source lines, each keeping its newline.
func blockText(source []byte, n ast.Node) string {
	var buf bytes.Buffer
	lines := n.Lines()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		buf.Write(seg.Value(source))
	}
	return buf.String()
}
