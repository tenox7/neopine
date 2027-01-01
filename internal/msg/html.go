package msg

import (
	"fmt"
	"math"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var linkRE = regexp.MustCompile(`(?i)\b(?:https?://|mailto:|www\.)[^\s<>"'\x60]+[^\s<>"'\x60.,;:!?)\]}]`)

// FindLinks returns the URLs in plain text, in order, without repeats.
func FindLinks(text string) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range linkRE.FindAllString(text, -1) {
		l = linkURL(l)
		if !seen[l] {
			seen[l] = true
			out = append(out, l)
		}
	}
	return out
}

// HTMLToText renders HTML as plain text, the way a text browser would:
// paragraphs, lists, quotes and tables become text, links are numbered and
// listed at the end. Bold is *bold*, italic /italic/, underline _underline_,
// struck through ~~struck~~. Data tables become aligned columns.
func HTMLToText(src string) (string, []string) { return renderHTML(src, false, true) }

// HTMLToStyled is HTMLToText for the screen: bold, italic, underline and
// strike are style marks (see StyleRuns), and the text of a link is the
// link (Run.Link): no numbers, no list at the end. A link the mail draws
// as a button has the Button style.
func HTMLToStyled(src string) (string, []string) { return renderHTML(src, true, false) }

// HTMLToStyledList is HTMLToStyled for a screen that cannot open a link:
// the links are numbered and listed at the end, as in HTMLToText, so the
// reader sees where they go.
func HTMLToStyledList(src string) (string, []string) { return renderHTML(src, true, true) }

func renderHTML(src string, styled, list bool) (string, []string) {
	doc, err := html.Parse(strings.NewReader(src))
	text, links, _ := renderDoc(doc, err, src, styled, list)
	return text, links
}

// renderBoth is HTMLToText and HTMLToStyled with one parse. It also gives
// the pictures of the HTML, with their lines in both texts.
func renderBoth(src string) (text, styled string, links []string, images []Image) {
	doc, err := html.Parse(strings.NewReader(src))
	text, links, plain := renderDoc(doc, err, src, false, true)
	styled, _, images = renderDoc(doc, err, src, true, false)
	for i := range images {
		images[i].TextLine = math.MaxInt
		if i < len(plain) {
			images[i].TextLine = plain[i].Line
		}
	}
	return text, styled, links, images
}

// renderDoc renders a parsed page. With list the links are numbers in the
// text and a list at its end; else (styled only) the text of a link is
// marked as the link.
func renderDoc(doc *html.Node, err error, src string, styled, list bool) (string, []string, []Image) {
	r := &htmlRenderer{styled: styled, marks: styled && !list}
	if err != nil {
		r.tokens(src)
	} else {
		r.walk(doc)
	}
	r.flushLine()
	r.placeAt(r.rawLines()-1, false)
	var text string
	if len(r.images) > 0 {
		var idx []int
		text, idx = collapseBlankIdx(r.out.String(), true)
		text = strings.TrimRight(text, "\n")
		lines := 0
		if text != "" {
			lines = strings.Count(text, "\n") + 1
		}
		finalLines(r.images, idx, lines)
	} else {
		text = strings.TrimRight(collapseBlank(r.out.String()), "\n")
	}
	if len(r.links) > 0 && !r.marks {
		var b strings.Builder
		b.WriteString(text)
		b.WriteString("\n\nLinks:\n")
		for i, l := range r.links {
			fmt.Fprintf(&b, "[%d] %s\n", i+1, l)
		}
		text = b.String()
	}
	return text, r.links, r.images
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

	images  []Image // the pictures, in the order of the HTML
	pending []int   // pictures of the line that is not written yet
	hold    int     // > 0: inside a data table, its pictures go after it
	nl      int     // lines written (rawLines)
	counted int     // bytes of out that nl counts

	styled bool          // write style marks, not *bold* and /italic/
	marks  bool          // styled: the text of a link is marked as the link (no numbers, no list)
	nest   map[Style]int // open elements per style
	cur    Style         // style now
	start  Style         // style at the start of line

	curLink   int // styled: the link that is open (its number, from 1)
	startLink int // the link open at the start of the line
	wrote     int // pieces of text written: a link with none gets a name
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
		r.wrote++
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
		r.wrote++
	}
	if endsSpace(s) {
		r.space = true
	}
}

// startsSpace and endsSpace use the white space of strings.Fields, which
// cuts the words: a no-break space (&nbsp;) after </b> is a space too.
func startsSpace(s string) bool {
	c, _ := utf8.DecodeRuneInString(s)
	return s != "" && unicode.IsSpace(c)
}

func endsSpace(s string) bool {
	c, _ := utf8.DecodeLastRuneInString(s)
	return s != "" && unicode.IsSpace(c)
}

// stripCtl drops control characters (see cleanText), so mail cannot
// fake style marks or send terminal escapes.
func stripCtl(s string) string { return cleanText(s) }

// flushLine ends the line. Its style marks are balanced: a style open at
// the end is closed, and opened again on the next line.
func (r *htmlRenderer) flushLine() {
	if !r.content {
		r.place(false)
		r.line.Reset()
		r.start, r.startLink = r.cur, r.curLink
		return
	}
	r.place(true)
	r.out.WriteString(r.prefix())
	r.out.WriteString(StyleOpen(r.start))
	r.out.WriteString(LinkOpen(r.startLink))
	r.out.WriteString(r.line.String())
	r.out.WriteString(StyleClose(r.cur))
	r.out.WriteString(LinkClose(r.curLink))
	r.out.WriteByte('\n')
	r.line.Reset()
	r.space = false
	r.content = false
	r.start, r.startLink = r.cur, r.curLink
}

// linkOn and linkOff mark the text of a link (styled text only).
func (r *htmlRenderer) linkOn(n int) {
	if r.space && r.content {
		r.line.WriteByte(' ') // the space before a link is not a part of it
		r.space = false
	}
	r.line.WriteString(LinkOpen(n))
	r.curLink = n
}

func (r *htmlRenderer) linkOff() {
	r.line.WriteString(LinkClose(r.curLink))
	r.curLink = 0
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
		r.place(false)
		r.line.Reset()
		r.start, r.startLink = r.cur, r.curLink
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
		lead := !r.content
		if alt != "" {
			r.text("[" + alt + "]")
		}
		r.image(n, lead)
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
	// On the screen the text of a link is the link. A link in a link is
	// not HTML: the outer one stays.
	link, button, href := 0, false, ""
	if r.marks && n.DataAtom == atom.A {
		if href = linkHref(n); href != "" {
			// Every link gets its number, as in the plain text.
			if k := r.addLink(href); r.curLink == 0 {
				link, button = k, isButton(n)
			}
		}
	}
	wrote := r.wrote
	if button {
		r.block() // a button has a line of its own
	}
	if link != 0 {
		r.linkOn(link)
	}
	if button {
		r.styleOn(Button)
		r.line.WriteByte(' ') // the room at its sides is a part of the button
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		r.walk(c)
	}
	if link != 0 && r.wrote == wrote {
		r.space = false    // white space in the link is not its text
		r.text(noTextLink) // a picture with no name, or nothing: still a link
	}
	if link != 0 {
		if host := otherSite(textOf(n), href); host != "" {
			r.text(" [-> " + host + "]") // the text names one site, the link opens another
		}
	}
	if button {
		r.space = false
		if r.content {
			r.line.WriteByte(' ')
		}
		r.styleOff(Button)
	}
	if link != 0 {
		r.linkOff()
	}
	if button {
		r.block()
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

// noTextLink stands for a link that has no text to show.
const noTextLink = "[link]"

// linkHref returns where an <a> goes: "" for none, a place in the page
// or a script.
func linkHref(n *html.Node) string {
	href := strings.TrimSpace(attr(n, "href"))
	if href == "" || strings.HasPrefix(href, "#") || strings.HasPrefix(strings.ToLower(href), "javascript:") {
		return ""
	}
	return href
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
		href := linkHref(n)
		if href == "" || r.marks {
			return "", "" // walk marks the text of the link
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
	s, _ = collapseBlankIdx(s, false)
	return s
}

// collapseBlankIdx is collapseBlank. With index, it also says where each
// line went: idx[i] is the line of the result that line i of s became, or
// for a line that was dropped the line before it (-1 = none).
func collapseBlankIdx(s string, index bool) (string, []int) {
	lines := strings.Split(s, "\n")
	var idx []int
	if index {
		idx = make([]int, len(lines))
	}
	out := lines[:0]
	blank := 0
	for i, l := range lines {
		if strings.TrimSpace(strings.Trim(StripStyle(l), ">")) == "" {
			blank++
			if blank > 1 {
				if index {
					idx[i] = len(out) - 1
				}
				continue
			}
		} else {
			blank = 0
		}
		if index {
			idx[i] = len(out)
		}
		out = append(out, strings.TrimRight(l, " "))
	}
	// Drop leading blank lines.
	drop := 0
	for len(out) > 0 && strings.TrimSpace(out[0]) == "" {
		out = out[1:]
		drop++
	}
	for i := range idx {
		idx[i] = max(-1, idx[i]-drop)
	}
	return strings.Join(out, "\n"), idx
}
