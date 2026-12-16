package msg

import (
	"fmt"
	"math"
	"strings"
	"testing"
)

// lineOf returns the line of text that holds s, or -2.
func lineOf(text, s string) int {
	for i, l := range strings.Split(text, "\n") {
		if strings.Contains(StripStyle(l), s) {
			return i
		}
	}
	return -2
}

func TestHTMLImages(t *testing.T) {
	src := `<html><body>
<img src="cid:top"><p>Hello <b>there</b></p>
<a href="https://shop.example/"><img src="HTTPS://img.example/Logo.PNG" alt="Shop logo" width="117" height="48px"></a>
<p>Text one</p>
<img src="//cdn.example/banner.jpg" width="100%">
<p>Text two</p>
<img src="https://track.example/open?id=123" width="1" height="1">
<img src="https://track.example/hidden.gif" style="display:none">
<img src="images/relative.png" alt="Relative">
<img alt="No source">
<p>Text three <img src="data:image/png;base64,AAAA" alt="inline"> end</p>
<p>Last</p>
</body></html>`
	text, styled, _, images := renderBoth(src)
	want := []Image{
		{Src: "cid:top"},
		{Src: "https://img.example/Logo.PNG", Alt: "Shop logo", W: 117, H: 48},
		{Src: "https://cdn.example/banner.jpg"},
		{Src: "data:image/png;base64,AAAA", Alt: "inline"},
	}
	if len(images) != len(want) {
		t.Fatalf("%d pictures, want %d: %+v", len(images), len(want), images)
	}
	for i, w := range want {
		g := images[i]
		if g.Src != w.Src || g.Alt != w.Alt || g.W != w.W || g.H != w.H {
			t.Errorf("picture %d: %+v, want %+v", i, g, w)
		}
	}
	for name, body := range map[string]string{"text": text, "styled": styled} {
		line := func(im Image) int {
			if name == "text" {
				return im.TextLine
			}
			return im.Line
		}
		for i, after := range []string{"", "[Shop logo]", "Text two", "[inline]"} {
			w := -1
			if after != "" {
				w = lineOf(body, after)
			}
			if i == 2 {
				w-- // no text of its own: after the blank line before "Text two"
			}
			if got := line(images[i]); got != w {
				t.Errorf("%s: picture %d comes after line %d, want %d (%q)\n%s", name, i, got, w, after, body)
			}
		}
	}
	if !images[1].Web() || images[0].Web() || images[3].Web() || images[0].CID() != "top" || images[1].CID() != "" {
		t.Errorf("Web or CID is wrong: %+v", images)
	}
	if strings.Contains(text, "track.example") {
		t.Errorf("the tracking pixel is in the text:\n%s", text)
	}
}

// The pictures of a data table come after the table; those of a layout
// table stay with their text.
func TestHTMLImagesTables(t *testing.T) {
	data := `<p>Order</p><table>
<tr><th>Item</th><th>Price</th></tr>
<tr><td><img src="https://img.example/1.jpg" alt="Disk">Disk</td><td>$25.00</td></tr>
<tr><td><img src="https://img.example/2.jpg" alt="Box">Box</td><td>$89.99</td></tr>
</table><p>After the table</p>`
	_, styled, _, images := renderBoth(data)
	if len(images) != 2 {
		t.Fatalf("data table: %d pictures: %+v\n%s", len(images), images, styled)
	}
	last, after := lineOf(styled, "$89.99"), lineOf(styled, "After the table")
	for i, im := range images {
		if im.Line < last || im.Line >= after {
			t.Errorf("data table: picture %d after line %d, want %d to %d\n%s", i, im.Line, last, after-1, styled)
		}
	}

	layout := `<table role="presentation"><tr>
<td><a href="https://shop.example/1"><img src="https://img.example/1.jpg" alt="Image of Disk"></a><br><a href="https://shop.example/1">Disk</a><br>$25.00</td>
<td><a href="https://shop.example/2"><img src="https://img.example/2.jpg" alt="Image of Box"></a><br><a href="https://shop.example/2">Box</a><br>$89.99</td>
</tr></table>`
	text, styled, _, images := renderBoth(layout)
	if len(images) != 2 {
		t.Fatalf("layout table: %d pictures: %+v\n%s", len(images), images, styled)
	}
	for i, alt := range []string{"[Image of Disk]", "[Image of Box]"} {
		if w := lineOf(styled, alt); images[i].Line != w {
			t.Errorf("layout table: picture %d after line %d, want %d\n%s", i, images[i].Line, w, styled)
		}
		if w := lineOf(text, alt); images[i].TextLine != w {
			t.Errorf("layout table, text: picture %d after line %d, want %d\n%s", i, images[i].TextLine, w, text)
		}
	}
}

func TestHTMLImagesMax(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&b, `<p>x<img src="https://img.example/%d.png"></p>`, i)
	}
	_, _, _, images := renderBoth(b.String())
	if len(images) != maxImages {
		t.Fatalf("%d pictures, want %d", len(images), maxImages)
	}
	if images[maxImages-1].Line != maxImages-1+maxImages-1 {
		t.Errorf("picture %d after line %d", maxImages-1, images[maxImages-1].Line)
	}
}

// A mail with pictures as parts (multipart/related): the HTML names them
// with cid: links. A note at the top moves the pictures down.
func TestParseImagesCID(t *testing.T) {
	raw := "From: a@example.org\r\nTo: b@example.org\r\nSubject: pictures\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=\"b1\"\r\n\r\n" +
		"--b1\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		"<p>Before</p><p><img src=\"cid:pic1@example.org\" alt=\"Picture one\"></p><p>After</p>\r\n" +
		"--b1\r\nContent-Type: image/png\r\nContent-ID: <pic1@example.org>\r\nContent-Transfer-Encoding: base64\r\n" +
		"Content-Disposition: inline; filename=\"one.png\"\r\n\r\niVBORw0KGgo=\r\n--b1--\r\n"
	p, _ := Parse([]byte(raw), Options{PreferHTML: true})
	if len(p.Images) != 1 || p.Images[0].CID() != "pic1@example.org" {
		t.Fatalf("pictures %+v", p.Images)
	}
	part := p.PartByCID(p.Images[0].CID())
	if part == nil || part.Type != "image/png" || len(part.Body) != 8 {
		t.Fatalf("the part of the picture: %+v", part)
	}
	if p.PartByCID("") != nil || p.PartByCID("other") != nil {
		t.Errorf("a part for a Content-ID that no part has")
	}
	at := lineOf(p.Styled, "[Picture one]")
	if p.Images[0].Line != at || p.Images[0].TextLine != lineOf(p.Text, "[Picture one]") {
		t.Fatalf("picture after line %d (text %d), want %d\n%s", p.Images[0].Line, p.Images[0].TextLine, at, p.Styled)
	}
	p.Note("[NeoPine: a note]")
	if w := lineOf(p.Styled, "[Picture one]"); p.Images[0].Line != w || w != at+2 {
		t.Errorf("after a note: picture after line %d, want %d", p.Images[0].Line, w)
	}
	if w := lineOf(p.Text, "[Picture one]"); p.Images[0].TextLine != w {
		t.Errorf("after a note, text: picture after line %d, want %d", p.Images[0].TextLine, w)
	}
	p.ImagesToEnd()
	if n := strings.Count(p.Styled, "\n"); p.Images[0].Line <= n || p.Images[0].TextLine <= n {
		t.Errorf("ImagesToEnd: lines %d and %d", p.Images[0].Line, p.Images[0].TextLine)
	}
}

// A picture that is the first thing of its line leads it.
func TestHTMLImagesLead(t *testing.T) {
	_, _, _, images := renderBoth(`<p>Text</p>
<p><img src="https://x.example/a.png" alt="A"> after</p>
<p>before <img src="https://x.example/b.png" alt="B"></p>
<p><b><img src="https://x.example/c.png" alt="C"></b></p>
<p><img src="https://x.example/d.png"></p>
<table><tr><th>H</th><th>I</th></tr><tr><td><img src="https://x.example/e.png" alt="E"></td><td>x</td></tr></table>`)
	want := map[string]bool{"a.png": true, "b.png": false, "c.png": true, "d.png": false, "e.png": false}
	if len(images) != len(want) {
		t.Fatalf("%d pictures, want %d", len(images), len(want))
	}
	for _, im := range images {
		name := im.Src[strings.LastIndex(im.Src, "/")+1:]
		if im.Lead != want[name] {
			t.Errorf("%s: Lead %v, want %v", name, im.Lead, want[name])
		}
	}
}

// TestTextImages: pictures in Markdown form in a plain text.
func TestTextImages(t *testing.T) {
	text := strings.Join([]string{
		"Daily digest",                                                                            // 0
		" ![](https://img.example/one.png)",                                                       // 1: alone, a space before it
		"![Alt text](HTTPS://img.example/Two.PNG \"title\")",                                      // 2: alone, a title
		"Text ![in](http://img.example/3.png) a line.",                                            // 3
		"![a](https://x.example/a.png)  ![b](<https://x.example/b.png>)",                          // 4: two, alone
		"![lead](https://x.example/l.png) and text",                                               // 5: first on its line
		"> ![quoted](https://x.example/q.png)",                                                    // 6: none
		">> ![quoted](https://x.example/q.png)",                                                   // 7: none
		"![cid](cid:part@example.org) ![rel](pic.png) ![data](data:image/png;base64,AAAA)",        // 8: none
		"![ftp](ftp://x.example/p.png) ![js](javascript:alert(1)) ![](https://)",                  // 9: none
		"[![badge](https://x.example/badge.svg)](https://x.example/link)",                         // 10: inside a link
		"![unclosed](https://x.example/u.png",                                                     // 11: none
		"![](https://x.example/sp ace.png)",                                                       // 12: none (a space in the address)
		"\\![](https://x.example/esc.png) !(https://x.example/n.png) [](https://x.example/n.png)", // 13: the first is found: the text is no Markdown
		"![ctl\x1b[31m](https://x.example/c.png)",                                                 // 14
	}, "\n")
	got := textImages(cleanText(text))
	type want struct {
		line        int
		src, alt    string
		lead, alone bool
	}
	wants := []want{
		{1, "https://img.example/one.png", "", true, true},
		{2, "https://img.example/Two.PNG", "Alt text", true, true},
		{3, "http://img.example/3.png", "in", false, false},
		{4, "https://x.example/a.png", "a", true, true},
		{4, "https://x.example/b.png", "b", false, true},
		{5, "https://x.example/l.png", "lead", true, false},
		{10, "https://x.example/badge.svg", "badge", false, false},
		{13, "https://x.example/esc.png", "", false, false},
		{14, "https://x.example/c.png", "ctl[31m", true, true},
	}
	if len(got) != len(wants) {
		t.Fatalf("%d pictures, want %d: %+v", len(got), len(wants), got)
	}
	for i, w := range wants {
		g := got[i]
		if g.TextLine != w.line || g.Line != w.line || g.Src != w.src || g.Alt != w.alt || g.Lead != w.lead || g.Alone != w.alone || !g.Web() {
			t.Errorf("picture %d: %+v, want %+v", i, g, w)
		}
	}
	// A text with no picture, and the most pictures of one text.
	if textImages("no pictures here ! [x] (y)") != nil || textImages("") != nil {
		t.Error("pictures in a text with none")
	}
	many := strings.Repeat("![](https://x.example/p.png) ", 3*maxImages) + "\n" + strings.Repeat("![](https://x.example/p.png)\n", maxImages)
	if n := len(textImages(many)); n != maxImages {
		t.Errorf("%d pictures of a text with too many, want %d", n, maxImages)
	}
}

// TestParseTextImages: the parser gives the pictures of a plain text
// body, and of the text half of a mail with both halves. The text itself
// stays as the mail has it.
func TestParseTextImages(t *testing.T) {
	plain := "Subject: x\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nHello\r\n![](https://img.example/a.png)\r\nBye\r\n"
	p, _ := Parse([]byte(plain), Options{})
	if len(p.Images) != 1 || p.Images[0].TextLine != 1 || !p.Images[0].Alone || p.Styled != "" || !strings.Contains(p.Text, "![](https://img.example/a.png)") {
		t.Fatalf("plain: %+v\n%q", p.Images, p.Text)
	}
	// A note before the text moves the picture down with its line.
	p.Note("[note]")
	if p.Images[0].TextLine != 3 || strings.Split(p.Text, "\n")[3] != "![](https://img.example/a.png)" {
		t.Fatalf("after a note: line %d of %q", p.Images[0].TextLine, p.Text)
	}
	// A filter changed the text: the picture is not tied to a line.
	p.ImagesToEnd()
	if p.Images[0].Alone || p.Images[0].Lead {
		t.Fatalf("after a filter: %+v", p.Images[0])
	}
	both := "Subject: x\r\nMIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/plain\r\n\r\n![](https://img.example/text.png)\r\n" +
		"--b\r\nContent-Type: text/html\r\n\r\n<p><img src=\"https://img.example/html.png\"></p>\r\n--b--\r\n"
	if p, _ := Parse([]byte(both), Options{}); len(p.Images) != 1 || p.Images[0].Src != "https://img.example/text.png" {
		t.Fatalf("prefer text: %+v", p.Images)
	}
	if p, _ := Parse([]byte(both), Options{PreferHTML: true}); len(p.Images) != 1 || p.Images[0].Src != "https://img.example/html.png" || p.Images[0].Alone {
		t.Fatalf("prefer HTML: %+v", p.Images)
	}
}

// FuzzTextImages: any text. Each picture found is on the web, is on the
// line it names, and that line is no quoted line.
func FuzzTextImages(f *testing.F) {
	f.Add("![](https://x.example/a.png)")
	f.Add(" ![a](http://x/b) ![c](<https://y/d> \"t\")\n> ![q](https://q/q)\n![](cid:x)")
	f.Add("![" + strings.Repeat("[", 500) + "](https://x/y)" + strings.Repeat("![](", 500))
	f.Add("![](https://x/\x00\x1b[2J)\r\n![\xff](https://\xff/)")
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 1<<16 {
			return
		}
		imgs := textImages(text)
		if len(imgs) > maxImages {
			t.Fatalf("%d pictures", len(imgs))
		}
		lines := strings.Split(text, "\n")
		last := -1
		for _, im := range imgs {
			if !im.Web() || im.CID() != "" {
				t.Fatalf("not on the web: %q", im.Src)
			}
			if im.TextLine < last || im.TextLine >= len(lines) || im.Line != im.TextLine {
				t.Fatalf("line %d of %d (the one before: %d)", im.TextLine, len(lines), last)
			}
			last = im.TextLine
			line := lines[im.TextLine]
			if QuoteDepth(line) > 0 || !strings.Contains(line, "![") {
				t.Fatalf("picture on the line %q", line)
			}
			if strings.ContainsAny(im.Src, " \t\r\n()<>\"\x00\x1b") || cleanLine(im.Src) != im.Src || cleanLine(im.Alt) != im.Alt {
				t.Fatalf("address %q, alt %q", im.Src, im.Alt)
			}
			if im.Alone && strings.TrimSpace(mdImage.ReplaceAllString(line, "")) != "" {
				t.Fatalf("alone on the line %q", line)
			}
		}
		// The parser takes the same text as a mail.
		p, _ := Parse([]byte("Subject: x\r\n\r\n"+text), Options{})
		for _, im := range p.Images {
			if n := strings.Count(p.Text, "\n"); im.TextLine > n && im.TextLine != math.MaxInt {
				t.Fatalf("picture at line %d of a text with %d lines", im.TextLine, n+1)
			}
		}
	})
}
