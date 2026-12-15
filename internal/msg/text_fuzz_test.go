package msg

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/rivo/uniseg"
)

var textSeeds = []string{
	"",
	"plain words that go on and on past the edge of the screen",
	"> > quoted text that is long enough to wrap around twice or more here",
	">>>>>>>>>>>>>>>>>>>>>>>>>>>>>>>>>>>> deep quote with words after it",
	"x \x01bold words go on here\x02 end \x03it\x04 \x05un\x06",
	"日本語のテキストはとても長いのでここで折り返す必要があります",
	"emoji 👩‍👩‍👧‍👦 family 🇵🇱 flag é combining ́lead",
	"RTL ‮evil‬ עברית العربية ‏⁦x⁩",
	"tabs\there\tand\x1b[31mesc\x07bell\x9b\xc2\x9bcsi\x00nul\x7fdel",
	"\xff\xfe invalid utf-8 \xe9t\xe9",
	"averyveryveryveryveryverylongwordwithoutanyspacesatallthatmustbecut",
	"   leading and trailing spaces   ",
	"a​b zero width space and ­ soft hyphen",
}

func FuzzText(f *testing.F) {
	for i, s := range textSeeds {
		f.Add(s, i*7-10)
	}
	f.Fuzz(func(t *testing.T, s string, width int) {
		width %= 200
		_ = Width(s)
		_ = QuoteDepth(s)
		checkWrap(t, s, width)
		for _, l := range Wrap(s, width) {
			if width >= 8 && Width(l) > width && fitsGraphemes(l, width) && !strings.Contains(l, "\n") {
				t.Fatalf("Wrap line %q wider than %d", l, width)
			}
		}
		for _, ell := range []string{"", "...", "…", "日本"} {
			tr := Truncate(s, width, ell)
			if Width(tr) > max(width, 0) {
				t.Fatalf("Truncate(%q, %d, %q) = %q: too wide", s, width, ell, tr)
			}
			if tr != s && !strings.HasPrefix(s, strings.TrimSuffix(tr, ell)) {
				t.Fatalf("Truncate(%q, %d, %q) = %q: not a prefix", s, width, ell, tr)
			}
		}
		if p := Pad(s, width); Width(p) > max(width, 0) {
			t.Fatalf("Pad(%q, %d) = %q is too wide", s, width, p)
		}
		if p := PadLeft(s, width); Width(p) > max(width, 0) {
			t.Fatalf("PadLeft(%q, %d) = %q is too wide", s, width, p)
		}
		sl := SanitizeLine(s)
		if !utf8.ValidString(sl) {
			t.Fatalf("SanitizeLine(%q) = %q: bad UTF-8", s, sl)
		}
		for _, r := range sl {
			if r == '\t' || isCtl(r) {
				t.Fatalf("SanitizeLine(%q) = %q: has %U", s, sl, r)
			}
		}
		if SanitizeLine(sl) != sl {
			t.Fatalf("SanitizeLine not stable on %q", s)
		}
		words := strings.Fields(s)
		for _, prefix := range []string{"", "> "} {
			lines := Fill(words, prefix, width)
			var got []string
			for _, l := range lines {
				if !strings.HasPrefix(l, prefix) {
					t.Fatalf("Fill line %q lacks prefix %q", l, prefix)
				}
				body := l[len(prefix):]
				if strings.Contains(body, " ") && Width(l) > width {
					t.Fatalf("Fill line %q wider than %d", l, width)
				}
				got = append(got, body)
			}
			if strings.Join(got, " ") != strings.Join(words, " ") {
				t.Fatalf("Fill lost words: %q", got)
			}
		}
	})
}

// fitsGraphemes reports whether every grapheme of s is at most width
// wide, so that s can be wrapped to width.
func fitsGraphemes(s string, width int) bool {
	g := uniseg.NewGraphemes(s)
	for g.Next() {
		if g.Width() > width {
			return false
		}
	}
	return true
}

// checkWrap checks WrapLine: lines fit, no text is lost but spaces at
// breaks, quote prefixes repeat.
func checkWrap(t *testing.T, s string, width int) {
	t.Helper()
	lines := WrapLine(s, width)
	if len(lines) == 0 {
		t.Fatalf("WrapLine(%q, %d) gave no lines", s, width)
	}
	if width < 8 || Width(s) <= width {
		if len(lines) != 1 || lines[0] != s {
			t.Fatalf("WrapLine(%q, %d) = %q, want it as is", s, width, lines)
		}
		return
	}
	prefix := quotePrefix(s)
	if Width(prefix) > width/3 {
		prefix = ""
	}
	var all strings.Builder
	for i, l := range lines {
		if Width(l) > width && fitsGraphemes(s, width) {
			t.Fatalf("WrapLine(%q, %d) line %q is %d wide", s, width, l, Width(l))
		}
		if i > 0 && prefix != "" {
			if !strings.HasPrefix(l, prefix) {
				t.Fatalf("WrapLine(%q, %d) line %q lacks prefix %q", s, width, l, prefix)
			}
			l = l[len(prefix):]
		}
		all.WriteString(l)
	}
	squeeze := func(s string) string { // bytewise: s may be bad UTF-8
		return strings.ReplaceAll(StripStyle(s), " ", "")
	}
	if got, want := squeeze(all.String()), squeeze(s); got != want {
		t.Fatalf("WrapLine(%q, %d) = %q: text changed", s, width, lines)
	}
}
