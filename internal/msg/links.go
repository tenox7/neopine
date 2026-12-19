package msg

import (
	"strings"
	"unicode/utf8"
)

// LinkPart is the part of a link (URL) that one wrapped line shows.
type LinkPart struct {
	Text string // the part in this line
	URL  string // the whole link
	N    int    // the number of the link in its line, from 0
	Cut  bool   // the link has more parts, in other lines
}

// WrapLinks is WrapLine, and it gives the links of each line. A link
// longer than the width goes over two lines or more: each part has the
// whole URL. Links are found in the text without style marks. The second
// result is nil when the line has no link.
func WrapLinks(line string, width int) ([]string, [][]LinkPart) {
	out := WrapLine(line, width)
	plain := StripStyle(line)
	if !mayLink(plain) {
		return out, nil
	}
	spans := linkRE.FindAllStringIndex(plain, -1)
	if len(spans) == 0 {
		return out, nil
	}
	parts := make([][]LinkPart, len(out))
	prefix := quotePrefix(line)
	pos, first := 0, 0
	for i, l := range out {
		off, end, ok := placeLine(plain, pos, l, i > 0, prefix)
		if !ok {
			// Not found in the line: only the links this part shows whole.
			pl := StripStyle(l)
			for n, sp := range linkRE.FindAllStringIndex(pl, -1) {
				parts[i] = append(parts[i], LinkPart{Text: pl[sp[0]:sp[1]], URL: linkURL(pl[sp[0]:sp[1]]), N: len(spans) + n})
			}
			continue
		}
		pos = end
		for first < len(spans) && spans[first][1] <= off {
			first++
		}
		for n := first; n < len(spans) && spans[n][0] < end; n++ {
			sp := spans[n]
			lo, hi := max(sp[0], off), min(sp[1], end)
			if lo < hi {
				parts[i] = append(parts[i], LinkPart{Text: plain[lo:hi], URL: linkURL(plain[sp[0]:sp[1]]),
					N: n, Cut: lo > sp[0] || hi < sp[1]})
			}
		}
	}
	return out, parts
}

// placeLine finds a wrapped line in the text it was cut from: at pos, or
// after the spaces there (a break drops them). A line after the first can
// start with the quote prefix again.
func placeLine(plain string, pos int, l string, cont bool, prefix string) (off, end int, ok bool) {
	for pos < len(plain) && plain[pos] == ' ' {
		pos++
	}
	if cont && prefix != "" && strings.HasPrefix(l, prefix) {
		if t := strings.Trim(StripStyle(l[len(prefix):]), " "); strings.HasPrefix(plain[pos:], t) {
			return pos, pos + len(t), true
		}
	}
	if t := strings.Trim(StripStyle(l), " "); strings.HasPrefix(plain[pos:], t) {
		return pos, pos + len(t), true
	}
	return 0, 0, false
}

// mayLink is a fast check before the link search: most lines have no link.
func mayLink(s string) bool {
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case ':':
			if strings.HasPrefix(s[i:], "://") || (i >= 6 && strings.EqualFold(s[i-6:i], "mailto")) {
				return true
			}
		case '.':
			if i >= 3 && strings.EqualFold(s[i-3:i], "www") {
				return true
			}
		}
	}
	return false
}

// linkURL makes the URL of link text: "www.x" opens as "http://www.x".
func linkURL(s string) string {
	if strings.HasPrefix(strings.ToLower(s), "www.") {
		return "http://" + s
	}
	return s
}

// linkMore ends a web address that ShortLinks cut.
const linkMore = "..."

// ShortLinks cuts the web addresses that a line of text shows: an address
// keeps its start (the site) and the keep characters after it, then
// "...". A tracking address is longer than the screen is wide, and a
// person reads only where it goes.
//
// A cut address becomes a link (LinkOpen), so it opens whole: add gives
// the number of a URL, from 1 (0 = no number: the address stays whole).
// The text of a link the line has already (the text of an <a>) is cut
// too, and keeps its link. keep = 0 changes nothing.
func ShortLinks(line string, keep int, add func(url string) int) string {
	if keep <= 0 || !mayLink(line) {
		return line
	}
	var b strings.Builder
	link := 0 // the link that is open: the text of an <a>
	for i := 0; i < len(line); {
		if isMark(line[i]) {
			j := i
			switch line[i] {
			case linkOn:
				link, j = linkAt(line, i)
			case linkOff:
				link = 0
			}
			b.WriteString(line[i : j+1])
			i = j + 1
			continue
		}
		j := i
		for j < len(line) && !isMark(line[j]) {
			j++
		}
		text, last := line[i:j], 0
		for _, sp := range linkRE.FindAllStringIndex(text, -1) {
			whole := text[sp[0]:sp[1]]
			short := shortLink(whole, keep)
			if short == whole {
				continue
			}
			b.WriteString(text[last:sp[0]])
			last = sp[1]
			if link != 0 {
				b.WriteString(short)
				continue
			}
			open := LinkOpen(add(linkURL(whole)))
			if open == "" {
				b.WriteString(whole)
				continue
			}
			b.WriteString(open + short + LinkClose(1))
		}
		b.WriteString(text[last:])
		i = j
	}
	return b.String()
}

// shortLink cuts a web address after its site and keep more characters.
// The site stays whole: it says where the link goes. An address that
// would not get shorter stays as it is.
func shortLink(u string, keep int) string {
	start := 0
	switch {
	case hasPrefixFold(u, "mailto:"):
		// The address stays: only what follows it ("?subject=...") is cut.
		if start = strings.IndexByte(u, '?'); start < 0 {
			return u
		}
	default:
		// The scheme, if the address has one ("www.x/" has none). A "://"
		// later in the address is not the scheme.
		for _, p := range []string{"https://", "http://"} {
			if hasPrefixFold(u, p) {
				start = len(p)
				break
			}
		}
		i := strings.IndexAny(u[start:], "/?#")
		if i < 0 {
			return u
		}
		start += i
	}
	n := 0
	for i := range u[start:] {
		if n == keep {
			if utf8.RuneCountInString(u[start+i:]) <= len(linkMore) {
				return u
			}
			return u[:start+i] + linkMore
		}
		n++
	}
	return u
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}
