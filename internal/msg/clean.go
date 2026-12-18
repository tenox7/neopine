package msg

import (
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
)

// Mail text is untrusted: it can hold terminal escapes, fake style marks
// (\x01-\x08, \x0e-\x19) and bytes that are not UTF-8. These helpers clean it once,
// when a message is parsed.

// cleanText cleans the body text of a message. Bytes that are not UTF-8
// are read as Windows-1252 (raw Latin-1 mail). Control characters go,
// except newline and tab; CR, FF and VT become spaces.
func cleanText(s string) string { return clean(s, true) }

// cleanLine cleans a header value: as cleanText, but tab and newline
// become spaces too, so a value stays on one line.
func cleanLine(s string) string { return clean(s, false) }

func clean(s string, nl bool) string {
	if utf8.ValidString(s) && !strings.ContainsFunc(s, func(r rune) bool { return badRune(r, nl) }) {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		r, n := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && n == 1 {
			r = charmap.Windows1252.DecodeByte(s[i])
		}
		i += n
		switch {
		case r == '\r', r == '\f', r == '\v', !nl && (r == '\t' || r == '\n'):
			b.WriteByte(' ')
		case badRune(r, nl):
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// badRune reports a control character: C0 (but tab and newline when nl),
// DEL and C1.
func badRune(r rune, nl bool) bool {
	if nl && (r == '\n' || r == '\t') {
		return false
	}
	return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0)
}

// maxName is the longest file name most file systems take, in bytes.
const maxName = 255

// cleanName makes an attachment name safe to show and to use as a file
// name: no folders (RFC 2183: the name is a last path element only), no
// control or bidi characters (they hide the real extension), at most
// maxName bytes. "." and ".." give "".
func cleanName(s string) string {
	s = cleanLine(s)
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	s = strings.Map(func(r rune) rune {
		if isBidi(r) {
			return -1
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if s == "." || s == ".." {
		return ""
	}
	if len(s) > maxName {
		ext := ""
		if i := strings.LastIndexByte(s, '.'); i > 0 && len(s)-i <= 32 {
			ext = s[i:]
		}
		s = cutBytes(s[:len(s)-len(ext)], maxName-len(ext)) + ext
	}
	return s
}

// cutBytes cuts s to at most n bytes, on a rune boundary.
func cutBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// isBidi reports a character that changes the text direction.
func isBidi(r rune) bool {
	return r == 0x061c || r == 0x200e || r == 0x200f || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)
}
