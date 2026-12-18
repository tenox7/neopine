package msg

import (
	"reflect"
	"strings"
	"testing"
)

func TestHTMLStyles(t *testing.T) {
	for _, tc := range []struct{ html, styled, plain string }{
		{"<p>a <b>bold</b> and <i>it</i> <u>un</u></p>",
			"a \x01bold\x02 and \x03it\x04 \x05un\x06", "a *bold* and /it/ _un_"},
		{"<p><strong>Start:</strong> 11. 11.</p>", "\x01Start:\x02 11. 11.", "*Start:* 11. 11."},
		{"<b>one<br>two</b> three", "\x01one\x02\n\x01two\x02 three", "*one\ntwo* three"},
		{"<b><b>x</b> y</b>", "\x01x y\x02", "**x* y*"},
		{"<h1>Title</h1><p>text</p>", "\x01Title\x02\n=====\n\ntext", "Title\n=====\n\ntext"},
		{"<div style=\"display: none\">preview text</div><p>Hi</p>", "Hi", "Hi"},
		{"<span hidden>no</span>yes", "yes", "yes"},
		{"<p>a\x01b\x05c</p>", "abc", "abc"},
		{"<p><b> </b></p><p>x</p>", "x", "x"},
	} {
		if got, _ := HTMLToStyled(tc.html); got != tc.styled {
			t.Errorf("HTMLToStyled(%q) = %q, want %q", tc.html, got, tc.styled)
		}
		if got, _ := HTMLToText(tc.html); got != tc.plain {
			t.Errorf("HTMLToText(%q) = %q, want %q", tc.html, got, tc.plain)
		}
	}
}

func TestStyleRuns(t *testing.T) {
	got := StyleRuns("a \x01b \x03c\x02 d\x04")
	want := []Run{{"a ", 0, 0}, {"b ", Bold, 0}, {"c", Bold | Italic, 0}, {" d", Italic, 0}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("StyleRuns = %+v, want %+v", got, want)
	}
	if got := StyleRuns(""); len(got) != 1 || got[0].Text != "" {
		t.Errorf("StyleRuns(\"\") = %+v", got)
	}
	if got := StripStyle("\x01a\x02 \x05b\x06"); got != "a b" {
		t.Errorf("StripStyle = %q", got)
	}
}

func TestWrapCarriesStyle(t *testing.T) {
	got := WrapLine("x \x01bold words go on here\x02 end", 10)
	want := []string{"x \x01bold", "\x01words go", "\x01on here\x02", "end"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("WrapLine = %q, want %q", got, want)
	}
	got = WrapLine("> \x03quoted words go on here", 10)
	for _, l := range got[1:] {
		if !strings.HasPrefix(l, "> \x03") {
			t.Errorf("WrapLine quoted line %q: want \"> \\x03\" first", l)
		}
	}
	for _, l := range got {
		if Width(l) > 10 {
			t.Errorf("WrapLine line %q is wider than 10", l)
		}
	}
}

func TestPlainBodyThatIsHTML(t *testing.T) {
	raw := "From: a@example.com\r\nSubject: t\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" +
		"<p>Dear customer,</p><p>the <strong>server</strong> is down.</p>\r\n"
	p, err := Parse([]byte(raw), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !p.FromHTML || p.Text != "Dear customer,\n\nthe *server* is down." {
		t.Errorf("Text = %q, FromHTML %v", p.Text, p.FromHTML)
	}
	if p.Styled != "Dear customer,\n\nthe \x01server\x02 is down." {
		t.Errorf("Styled = %q", p.Styled)
	}
	raw = "From: a@example.com\r\nSubject: t\r\n\r\n<a@example.com> wrote:\r\n> hi\r\n"
	if p, _ = Parse([]byte(raw), Options{}); p.FromHTML || p.Styled != "" {
		t.Errorf("plain text taken as HTML: %q", p.Styled)
	}
}
