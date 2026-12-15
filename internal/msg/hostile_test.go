package msg

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// Hostile shapes too big for the fuzzer. Each must parse fast and show
// the text.

const hdr = "From: a@example.com\r\nSubject: t\r\nMIME-Version: 1.0\r\n"

func nested(typ string, depth int, leaf string) []byte {
	var b strings.Builder
	b.WriteString(hdr)
	for i := 0; i < depth; i++ {
		fmt.Fprintf(&b, "Content-Type: %s; boundary=b%d\r\n\r\n--b%d\r\n", typ, i, i)
	}
	b.WriteString(leaf)
	for i := depth - 1; i >= 0; i-- {
		fmt.Fprintf(&b, "\r\n--b%d--", i)
	}
	return []byte(b.String())
}

func parseFast(t *testing.T, raw []byte, limit time.Duration) *Parsed {
	t.Helper()
	start := time.Now()
	p, err := Parse(raw, Options{})
	if d := time.Since(start); d > limit {
		t.Errorf("Parse of %d bytes took %v, want < %v", len(raw), d, limit)
	}
	if err != nil || p == nil {
		t.Fatalf("Parse: %v", err)
	}
	return p
}

func TestDeepMultipart(t *testing.T) {
	// 10,000 deep was 15 s (each part read through every reader above it).
	p := parseFast(t, nested("multipart/mixed", 10000, "Content-Type: text/plain\r\n\r\nhello"), 2*time.Second)
	if !strings.Contains(p.Text, "hello") {
		t.Errorf("the deep text is not shown: %.200q", p.Text)
	}
	// Nested alternatives were 3^depth: 18 deep was 2.6 s, 25 hours.
	p = parseFast(t, nested("multipart/alternative", 25, "Content-Type: image/png\r\n\r\nx"), time.Second)
	if len(p.Parts) != 1 {
		t.Errorf("%d parts, want 1", len(p.Parts))
	}
}

func TestManyParts(t *testing.T) {
	var b strings.Builder
	b.WriteString(hdr + "Content-Type: multipart/alternative; boundary=b\r\n\r\n")
	for i := 0; i < 50000; i++ {
		fmt.Fprintf(&b, "--b\r\nContent-Type: text/plain\r\n\r\npart %d\r\n", i)
	}
	b.WriteString("--b--\r\n")
	p := parseFast(t, []byte(b.String()), 3*time.Second)
	if n := len(p.Parts); n > maxParts+1 {
		t.Errorf("%d parts, want at most %d", n, maxParts+1)
	}
	last := p.Parts[len(p.Parts)-1]
	if last.Err == nil || !strings.Contains(string(last.Body), "part 49999") {
		t.Errorf("the parts over the limit are not kept as raw text: %v", last.Err)
	}
}

func TestLongHeaderLine(t *testing.T) {
	// Over 1 MB of header was refused: the message did not show at all.
	raw := []byte("From: a@example.com\r\nSubject: " + strings.Repeat("x", 5<<20) + "\r\n\r\nbody\r\n")
	p := parseFast(t, raw, 2*time.Second)
	if p.Text != "body\n" || len(p.Subject) != 5<<20 {
		t.Errorf("Text %q, subject %d bytes", p.Text, len(p.Subject))
	}
}

func TestDeepHTML(t *testing.T) {
	// html.Parse refuses more than 512 levels: the raw HTML was shown,
	// with its escapes.
	src := strings.Repeat("<div><b>", 100000) + "deep \x1b[2J text" + strings.Repeat("</b></div>", 100000)
	start := time.Now()
	text, _ := HTMLToText(src)
	styled, _ := HTMLToStyled(src)
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("took %v", d)
	}
	for _, s := range []string{text, styled} {
		if s != "deep [2J text" {
			t.Errorf("got %.100q, want the text without tags and escapes", s)
		}
	}
}

func TestWrapLongLine(t *testing.T) {
	// WrapLine measured and copied the rest of the line for each line
	// out: 300 KB took 33 s, 1 MB minutes, in the viewer.
	for _, s := range []string{strings.Repeat("a", 1<<20), strings.Repeat("ab ", 1<<18), "> " + strings.Repeat("日本 ", 1<<17)} {
		start := time.Now()
		lines := WrapLine(s, 80)
		if d := time.Since(start); d > 2*time.Second {
			t.Errorf("WrapLine of %d bytes took %v", len(s), d)
		}
		for _, l := range lines {
			if Width(l) > 80 {
				t.Fatalf("line %q is wider than 80", l)
			}
		}
	}
	start := time.Now()
	for i := 0; i < 100; i++ {
		Truncate(strings.Repeat("x", 1<<20), 80, "...")
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("100 Truncate of 1 MB took %v", d)
	}
}
