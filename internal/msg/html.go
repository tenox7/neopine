package msg

import (
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var linkRE = regexp.MustCompile(`(?i)\b(?:https?://|mailto:|www\.)[^\s<>"'\x60]+[^\s<>"'\x60.,;:!?)\]}]`)

// FindLinks returns the URLs in plain text, in order, without repeats.
func FindLinks(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range linkRE.FindAllString(text, -1) {
		if strings.HasPrefix(strings.ToLower(l), "www.") {
			l = "http://" + l
		}
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	return out
}

// LinkSpans returns the byte ranges of URLs in a line, for highlighting.
func LinkSpans(line string) [][]int { return linkRE.FindAllStringIndex(line, -1) }

// HTMLToText renders HTML as plain text, the way a text browser would:
// paragraphs, lists, quotes and tables become text, links are numbered and
// listed at the end. Bold is *bold*, italic /italic/, underline _underline_,
// struck through ~~struck~~. Data tables become aligned columns.
func HTMLToText(src string) (string, []string) { return renderHTML(src, false) }

// HTMLToStyled is HTMLToText with bold, italic, underline and strike as style
// marks (see StyleRuns) for the screen.
func HTMLToStyled(src string) (string, []string) { return renderHTML(src, true) }

func renderHTML(src string, styled bool) (string, []string) {
	doc, err := html.Parse(strings.NewReader(src))
	return renderDoc(doc, err, src, styled)
}

// renderBoth is HTMLToText and HTMLToStyled with one parse.
func renderBoth(src string) (text, styled string, links []string) {
	doc, err := html.Parse(strings.NewReader(src))
	text, links = renderDoc(doc, err, src, false)
	styled, _ = renderDoc(doc, err, src, true)
	return text, styled, links
}

func renderDoc(doc *html.Node, err error, src string, styled bool) (string, []string) {
	r := &htmlRenderer{styled: styled}
	if err != nil {
		r.tokens(src)
	} else {
		r.walk(doc)
	}
	r.flushLine()
	text := strings.TrimRight(collapseBlank(r.out.String()), "\n")
	if len(r.links) > 0 {
		var b strings.Builder
		b.WriteString(text)
		b.WriteString("\n\nLinks:\n")
		for i, l := range r.links {
			fmt.Fprintf(&b, "[%d] %s\n", i+1, l)
		}
		text = b.String()
	}
	return text, r.links
}

// tokens renders HTML that html.Parse refuses (nested more than 512
// deep): the text and the line breaks, without styles and links.
func (r *htmlRenderer) tokens(src string) {
	z := html.NewTokenizer(strings.NewReader(src))
	skip := 0 // inside script, style, head
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return
		case html.TextToken:
			if skip == 0 {
				r.text(string(z.Text()))
			}
		case html.StartTagToken, html.EndTagToken:
			name, _ := z.TagName()
			switch atom.Lookup(name) {
			case atom.Script, atom.Style, atom.Head, atom.Title, atom.Noscript, atom.Template:
				if tt == html.StartTagToken {
					skip++
				} else if skip > 0 {
					skip--
				}
			case atom.Br:
				r.newline()
			case atom.P, atom.Div, atom.Tr, atom.Li, atom.Table, atom.Blockquote, atom.Pre, atom.Ul, atom.Ol,
				atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
				r.flushLine()
			}
		case html.SelfClosingTagToken:
			if name, _ := z.TagName(); atom.Lookup(name) == atom.Br {
				r.newline()
			}
		}
	}
}

type htmlRenderer struct {
	out     strings.Builder
	line    strings.Builder
	quote   int   // blockquote depth
	pre     int   // inside <pre>
	list    []int // ordered list counters, -1 for unordered
	links   []string
	linkIdx map[string]int
	space   bool // a space is pending
	content bool // line has text, not only style marks

	styled bool          // write style marks, not *bold* and /italic/
	nest   map[Style]int // open elements per style
	cur    Style         // style now
	start  Style         // style at the start of line
}

func (r *htmlRenderer) prefix() string {
	if r.quote == 0 {
		return ""
	}
	return strings.Repeat("> ", r.quote)
}

func (r *htmlRenderer) text(s string) {
	s = stripCtl(s)
	if r.pre > 0 {
		for i, part := range strings.Split(s, "\n") {
			if i > 0 {
				r.newline()
			}
			r.line.WriteString(part)
			r.content = r.content || part != ""
		}
		return
	}
	fields := strings.Fields(s)
	if len(fields) == 0 {
		if s != "" {
			r.space = true
		}
		return
	}
	if startsSpace(s) {
		r.space = true
	}
	for i, f := range fields {
		if i > 0 {
			r.space = true
		}
		if r.space && r.content {
			r.line.WriteByte(' ')
		}
		r.space = false
		r.line.WriteString(f)
		r.content = true
	}
	if endsSpace(s) {
		r.space = true
	}
}

func startsSpace(s string) bool { return s != "" && strings.ContainsRune(" \t\n\r\f", rune(s[0])) }
func endsSpace(s string) bool   { return s != "" && strings.ContainsRune(" \t\n\r\f", rune(s[len(s)-1])) }

// stripCtl drops control characters (see cleanText), so mail cannot
// fake style marks or send terminal escapes.
func stripCtl(s string) string { return cleanText(s) }

// flushLine ends the line. Its style marks are balanced: a style open at
// the end is closed, and opened again on the next line.
func (r *htmlRenderer) flushLine() {
	if !r.content {
		r.line.Reset()
		r.start = r.cur
		return
	}
	r.out.WriteString(r.prefix())
	r.out.WriteString(StyleOpen(r.start))
	r.out.WriteString(r.line.String())
	r.out.WriteString(StyleClose(r.cur))
	r.out.WriteByte('\n')
	r.line.Reset()
	r.space = false
	r.content = false
	r.start = r.cur
}

// styleOn and styleOff mark the start and end of a styled element.
func (r *htmlRenderer) styleOn(st Style) {
	if r.nest == nil {
		r.nest = map[Style]int{}
	}
	r.nest[st]++
	if r.nest[st] > 1 {
		return
	}
	if r.space && r.content {
		r.line.WriteByte(' ') // the space before a word is not styled
		r.space = false
	}
	r.line.WriteByte(styleOn[st])
	r.cur |= st
}

func (r *htmlRenderer) styleOff(st Style) {
	r.nest[st]--
	if r.nest[st] > 0 {
		return
	}
	r.line.WriteByte(styleOff[st])
	r.cur &^= st
}

// styleOf is the style of an element on the screen.
func (r *htmlRenderer) styleOf(n *html.Node) Style {
	if !r.styled {
		return 0
	}
	switch n.DataAtom {
	case atom.B, atom.Strong, atom.Th, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		return Bold
	case atom.I, atom.Em, atom.Cite, atom.Dfn, atom.Var:
		return Italic
	case atom.U, atom.Ins:
		return Underline
	case atom.S, atom.Strike, atom.Del:
		return Strike
	}
	return 0
}

// hidden reports an element the mail hides, such as preview text.
func hidden(n *html.Node) bool {
	for _, a := range n.Attr {
		switch a.Key {
		case "hidden":
			return true
		case "style":
			st := strings.ToLower(strings.ReplaceAll(a.Val, " ", ""))
			if strings.Contains(st, "display:none") || strings.Contains(st, "mso-hide:all") {
				return true
			}
		}
	}
	return false
}

func (r *htmlRenderer) newline() {
	if !r.content {
		r.line.Reset()
		r.start = r.cur
		r.out.WriteString(strings.TrimRight(r.prefix(), " "))
		r.out.WriteByte('\n')
		return
	}
	r.flushLine()
}

func (r *htmlRenderer) block() {
	r.flushLine()
	r.out.WriteString(strings.TrimRight(r.prefix(), " "))
	r.out.WriteByte('\n')
}

func (r *htmlRenderer) addLink(href string) int {
	href = cleanLine(href)
	if r.linkIdx == nil {
		r.linkIdx = map[string]int{}
	}
	if i, ok := r.linkIdx[href]; ok {
		return i
	}
	r.links = append(r.links, href)
	r.linkIdx[href] = len(r.links)
	return len(r.links)
}

func (r *htmlRenderer) walk(n *html.Node) {
	switch n.Type {
	case html.TextNode:
		r.text(n.Data)
		return
	case html.CommentNode, html.DoctypeNode:
		return
	case html.ElementNode:
	default:
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			r.walk(c)
		}
		return
	}

	if hidden(n) {
		return
	}
	switch n.DataAtom {
	case atom.Script, atom.Style, atom.Head, atom.Title, atom.Noscript, atom.Template:
		return
	case atom.Table:
		if r.table(n) {
			return
		}
	case atom.Br:
		r.newline()
		return
	case atom.Hr:
		r.flushLine()
		r.out.WriteString(r.prefix() + strings.Repeat("-", 40) + "\n")
		return
	case atom.Img:
		alt := strings.TrimSpace(attr(n, "alt"))
		if alt != "" {
			r.text("[" + alt + "]")
		}
		return
	}

	before, after := r.open(n)
	if before != "" {
		r.text(before)
	}
	st := r.styleOf(n)
	if st != 0 {
		r.styleOn(st)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		r.walk(c)
	}
	if after != "" {
		r.line.WriteString(after)
		r.content = true
	}
	if st != 0 {
		r.styleOff(st)
	}
	r.close(n)
}

// open handles the start of an element and returns text to wrap its content.
func (r *htmlRenderer) open(n *html.Node) (before, after string) {
	switch n.DataAtom {
	case atom.P, atom.Div, atom.Section, atom.Article, atom.Header, atom.Footer,
		atom.Table, atom.Center, atom.Address, atom.Form:
		r.flushLine()
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		r.block()
		if n.DataAtom == atom.H1 || n.DataAtom == atom.H2 {
			return "", ""
		}
	case atom.Blockquote:
		r.block()
		r.quote++
	case atom.Pre:
		r.block()
		r.pre++
	case atom.Ul:
		r.flushLine()
		r.list = append(r.list, -1)
	case atom.Ol:
		r.flushLine()
		r.list = append(r.list, 0)
	case atom.Li:
		r.flushLine()
		// Written as is: text() would drop the indent of a nested list.
		mark := strings.Repeat("  ", max(0, len(r.list)-1)) + "* "
		if k := len(r.list) - 1; k >= 0 && r.list[k] >= 0 {
			r.list[k]++
			mark = fmt.Sprintf("%s%d. ", mark[:len(mark)-2], r.list[k])
		}
		r.line.WriteString(mark)
		r.content, r.space = true, false
	case atom.Tr:
		r.flushLine()
	case atom.Td, atom.Th:
		r.space = true
	case atom.B, atom.Strong, atom.I, atom.Em, atom.U, atom.Ins, atom.S, atom.Strike, atom.Del:
		if r.styled || strings.TrimSpace(textOf(n)) == "" {
			return "", ""
		}
		m := map[atom.Atom]string{atom.B: "*", atom.Strong: "*", atom.I: "/", atom.Em: "/", atom.U: "_", atom.Ins: "_",
			atom.S: "~~", atom.Strike: "~~", atom.Del: "~~"}[n.DataAtom]
		return m, m
	case atom.A:
		href := strings.TrimSpace(attr(n, "href"))
		if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") {
			return "", ""
		}
		txt := strings.TrimSpace(textOf(n))
		if txt == href || "mailto:"+txt == href {
			r.addLink(href)
			return "", ""
		}
		return "", fmt.Sprintf("[%d]", r.addLink(href))
	}
	return "", ""
}

func (r *htmlRenderer) close(n *html.Node) {
	switch n.DataAtom {
	case atom.P, atom.Table, atom.Center:
		r.block()
	case atom.Div, atom.Section, atom.Article, atom.Header, atom.Footer, atom.Address, atom.Form, atom.Tr, atom.Li:
		r.flushLine()
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		line := StripStyle(r.line.String())
		r.flushLine()
		if n.DataAtom == atom.H1 || n.DataAtom == atom.H2 {
			ch := "="
			if n.DataAtom == atom.H2 {
				ch = "-"
			}
			r.out.WriteString(r.prefix() + strings.Repeat(ch, min(70, max(3, len([]rune(line))))) + "\n")
		}
		r.block()
	case atom.Blockquote:
		r.flushLine()
		r.quote--
		r.block()
	case atom.Pre:
		r.flushLine()
		r.pre--
		r.block()
	case atom.Ul, atom.Ol:
		r.flushLine()
		r.list = r.list[:len(r.list)-1]
		if len(r.list) == 0 {
			r.block()
		}
	}
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func textOf(n *html.Node) string {
	var b strings.Builder
	var f func(*html.Node)
	f = func(n *html.Node) {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			f(c)
		}
	}
	f(n)
	return b.String()
}

// collapseBlank squeezes runs of blank lines into one.
func collapseBlank(s string) string {
	lines := strings.Split(s, "\n")
	out := lines[:0]
	blank := 0
	for _, l := range lines {
		if strings.TrimSpace(strings.Trim(StripStyle(l), ">")) == "" {
			blank++
			if blank > 1 {
				continue
			}
		} else {
			blank = 0
		}
		out = append(out, strings.TrimRight(l, " "))
	}
	// Drop leading blank lines.
	for len(out) > 0 && strings.TrimSpace(out[0]) == "" {
		out = out[1:]
	}
	return strings.Join(out, "\n")
}
