package msg

import (
	"bytes"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// SearchText gives the text of a raw message as a reader sees it, for a
// search in mail that is on this computer (an IMAP server searches its
// own): every field of the header with its encoded words decoded
// (RFC 2047), the name of each part, and each text part decoded from
// base64 or quoted-printable and its charset, HTML as text. Runs of
// white space are one space, so a name cut by a line end is found.
func SearchText(raw []byte) string {
	e := readEntity(raw)
	var b strings.Builder
	fields := e.header.Fields()
	for fields.Next() {
		b.WriteString(fields.Key())
		b.WriteString(": ")
		b.WriteString(decodeWord(fields.Value()))
		b.WriteByte('\n')
	}
	r := &reader{}
	root := r.part(e, "", 0)
	r.useSpare(root, Options{})
	var p Parsed
	p.collect(root)
	for _, part := range p.Parts {
		if n := part.Name(); n != "" {
			b.WriteString(n)
			b.WriteByte('\n')
		}
		if !part.IsText() {
			continue
		}
		if part.Type == "text/html" {
			htmlWords(&b, part.Body)
		} else {
			b.Write(part.Body)
		}
		b.WriteByte('\n')
	}
	return oneSpace(b.String())
}

// HasText tells whether the phrase is in the SearchText of raw, in any
// case and with any white space between its words. An empty phrase is
// in every message.
func HasText(raw []byte, phrase string) bool {
	phrase = oneSpace(strings.TrimSpace(phrase))
	if phrase == "" {
		return true
	}
	return strings.Contains(strings.ToLower(SearchText(raw)), strings.ToLower(phrase))
}

// oneSpace makes each run of white space one space.
func oneSpace(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for i := 0; i < len(s); {
		c, n := utf8.DecodeRuneInString(s[i:])
		if c == utf8.RuneError && n == 1 {
			b.WriteByte(s[i])
			i++
			space = false
			continue
		}
		i += n
		if unicode.IsSpace(c) {
			if !space {
				b.WriteByte(' ')
			}
			space = true
			continue
		}
		space = false
		b.WriteRune(c)
	}
	return b.String()
}

// htmlWords writes the text of HTML, for a search: the words of the text
// and of the alt of pictures. A tag that is not inline parts words (a
// space); inline tags (b, a, span ...) do not, as on the screen. No layout:
// HTMLToText is several times slower, and a search reads every message.
func htmlWords(b *strings.Builder, src []byte) {
	z := html.NewTokenizer(bytes.NewReader(src))
	skip := 0 // inside script, style, title
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			b.WriteByte(' ')
			return
		case html.TextToken:
			if skip == 0 {
				b.WriteString(cleanText(string(z.Text())))
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, attrs := z.TagName()
			a := atom.Lookup(name)
			switch a {
			case atom.Script, atom.Style, atom.Title:
				if tt == html.StartTagToken {
					skip++
				} else if tt == html.EndTagToken && skip > 0 {
					skip--
				}
				continue
			}
			if !inlineTag[a] {
				b.WriteByte(' ')
			}
			for attrs {
				var k, v []byte
				k, v, attrs = z.TagAttr()
				if a == atom.Img && string(k) == "alt" {
					b.WriteByte(' ')
					b.WriteString(cleanText(string(v)))
					b.WriteByte(' ')
				}
			}
		}
	}
}

var inlineTag = map[atom.Atom]bool{
	atom.A: true, atom.Abbr: true, atom.B: true, atom.Bdi: true, atom.Bdo: true,
	atom.Cite: true, atom.Code: true, atom.Del: true, atom.Dfn: true, atom.Em: true,
	atom.Font: true, atom.I: true, atom.Ins: true, atom.Kbd: true, atom.Mark: true,
	atom.Q: true, atom.S: true, atom.Samp: true, atom.Small: true, atom.Span: true,
	atom.Strike: true, atom.Strong: true, atom.Sub: true, atom.Sup: true, atom.Time: true,
	atom.Tt: true, atom.U: true, atom.Var: true, atom.Wbr: true,
}
