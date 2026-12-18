package msg

import (
	"strings"
	"testing"
)

// runsOf gives the runs of every line of styled text.
func runsOf(styled string) []Run {
	var out []Run
	for _, l := range strings.Split(styled, "\n") {
		out = append(out, StyleRuns(l)...)
	}
	return out
}

// linkText joins the text of the runs of link n.
func linkText(styled string, n int) string {
	var parts []string
	for _, r := range runsOf(styled) {
		if r.Link == n && r.Text != "" {
			parts = append(parts, r.Text)
		}
	}
	return strings.Join(parts, "|")
}

// On the screen the text of a link is the link: no number after it and
// no list at the end. The plain text (reply, filters) keeps both.
func TestStyledLinks(t *testing.T) {
	const a, b = "https://click.example.com/ls/click?upn=u001.rFcAmKXL", "https://example.com/privacy"
	src := `<p>Need a hand? Contact <a href="` + a + `">Example <b>Support</b></a>.</p>` +
		`<p><a href="` + b + `">Privacy</a> &middot; <a href="` + a + `">Help</a> <a href="#top">top</a> <a name="x">name</a></p>`
	styled, links := HTMLToStyled(src)
	if len(links) != 2 || links[0] != a || links[1] != b {
		t.Fatalf("links %q", links)
	}
	if got := StripStyle(styled); got != "Need a hand? Contact Example Support.\n\nPrivacy · Help top name" {
		t.Errorf("styled text %q", got)
	}
	if got := linkText(styled, 1); got != "Example |Support|Help" {
		t.Errorf("the text of link 1 is %q", got)
	}
	if got := linkText(styled, 2); got != "Privacy" {
		t.Errorf("the text of link 2 is %q", got)
	}
	for _, r := range runsOf(styled) {
		if r.Link == 0 && strings.Contains("Example Support Privacy Help", strings.TrimSpace(r.Text)) && strings.TrimSpace(r.Text) != "" {
			t.Errorf("%q is not a link", r.Text)
		}
		if r.Link != 0 && (strings.Contains(r.Text, "top") || strings.Contains(r.Text, "name") || strings.Contains(r.Text, "Contact")) {
			t.Errorf("%q is a link", r.Text)
		}
		if r.Text == "Support" && r.Style != Bold {
			t.Errorf("Support has style %d", r.Style)
		}
	}
	text, tl := HTMLToText(src)
	if want := "Need a hand? Contact Example *Support*[1].\n\nPrivacy[2] · Help[1] top name\n\nLinks:\n[1] " + a + "\n[2] " + b + "\n"; text != want {
		t.Errorf("plain text %q, want %q", text, want)
	}
	if len(tl) != 2 || tl[0] != a {
		t.Errorf("plain links %q", tl)
	}
}

// A screen that opens no links gets styles, numbers and the list.
func TestStyledList(t *testing.T) {
	const src = `<p>Read <a href="https://example.com/a">the <b>news</b></a> and <a class="btn" href="https://example.com/b">Go</a></p>`
	styled, links := HTMLToStyledList(src)
	if len(links) != 2 || HasLink(styled) || StyleAfter(0, styled)&Button != 0 {
		t.Fatalf("links %q, styled %q", links, styled)
	}
	if want := "Read the news[1] and Go[2]\n\nLinks:\n[1] https://example.com/a\n[2] https://example.com/b\n"; StripStyle(styled) != want {
		t.Errorf("styled %q, want %q", StripStyle(styled), want)
	}
	if !strings.Contains(styled, StyleOpen(Bold)+"news"+StyleClose(Bold)) {
		t.Errorf("no bold: %q", styled)
	}
	for _, r := range runsOf(styled) {
		if r.Link != 0 || r.Style&Button != 0 {
			t.Errorf("a marked link or a button: %+v", r)
		}
	}
}

// A link over two lines, and a link that the screen wraps: each line has
// the link, and no line leaves it open.
func TestStyledLinkLines(t *testing.T) {
	styled, links := HTMLToStyled(`<p>go <a href="https://example.com/a">one<br>two <i>three</i></a> end</p>`)
	if len(links) != 1 {
		t.Fatalf("links %q", links)
	}
	lines := strings.Split(styled, "\n")
	if len(lines) != 2 || StripStyle(styled) != "go one\ntwo three end" {
		t.Fatalf("styled %q", styled)
	}
	for _, l := range lines {
		if LinkAfter(0, l) != 0 || StyleAfter(0, l) != 0 {
			t.Errorf("line %q leaves a link or a style open", l)
		}
	}
	if got := linkText(styled, 1); got != "one|two |three" {
		t.Errorf("link text %q", got)
	}
	long := `<a href="https://example.com/long">` + strings.Repeat("word ", 30) + `</a> after`
	styled, _ = HTMLToStyled(long)
	wrapped := WrapLine(styled, 40)
	if len(wrapped) < 4 {
		t.Fatalf("%d lines", len(wrapped))
	}
	for i, l := range wrapped[:len(wrapped)-1] {
		runs := StyleRuns(l)
		if len(runs) == 0 || runs[0].Link != 1 || Width(l) > 40 {
			t.Errorf("line %d: %+v, width %d", i, runs, Width(l))
		}
	}
	last := StyleRuns(wrapped[len(wrapped)-1])
	if r := last[len(last)-1]; r.Link != 0 || !strings.HasSuffix(r.Text, "after") {
		t.Errorf("the text after the link: %+v", last)
	}
}

func TestLinkMarks(t *testing.T) {
	for _, n := range []int{1, 7, 8, 9, 63, 64, 100, 4095, 4096, 99999} {
		m := LinkOpen(n)
		if got := LinkAfter(0, m+"x"); got != n {
			t.Errorf("link %d read back as %d", n, got)
		}
		if Width(m) != 0 || StripStyle(m+"x"+LinkClose(n)) != "x" {
			t.Errorf("link %d: the marks have width %d, text %q", n, Width(m), StripStyle(m+"x"+LinkClose(n)))
		}
		if strings.ContainsAny(m, " \t\n\r\v\f\x1b") || cleanText(m) != "" {
			t.Errorf("link %d: mark %q", n, m)
		}
		if runs := StyleRuns("a" + m + "b" + LinkClose(n) + "c"); len(runs) != 3 || runs[0].Link != 0 || runs[1].Link != n || runs[2].Link != 0 {
			t.Errorf("link %d: runs %+v", n, runs)
		}
	}
	if LinkOpen(0) != "" || LinkOpen(-1) != "" || LinkOpen(maxLink) != "" || LinkClose(0) != "" {
		t.Error("a mark for no link")
	}
	// Mail cannot write the marks itself.
	styled, links := HTMLToStyled("<p>a&#14;&#17;b&#15;c&#24;d&#25;</p>")
	if styled != "abcd" || len(links) != 0 {
		t.Errorf("marks from the mail: %q %q", styled, links)
	}
}

// A link with nothing to show still shows as a link; a picture gives its
// name.
func TestStyledLinkNoText(t *testing.T) {
	styled, links := HTMLToStyled(`<a href="https://example.com/a"><img src="x.png"></a> ` +
		`<a href="https://example.com/b"><img alt="LinkedIn" src="y.png"></a> <a href="https://example.com/c"> </a>`)
	if len(links) != 3 {
		t.Fatalf("links %q", links)
	}
	if got := StripStyle(styled); got != "[link] [LinkedIn] [link]" {
		t.Errorf("styled %q", got)
	}
	for n, want := range []string{"[link]", "[LinkedIn]", "[link]"} {
		if got := linkText(styled, n+1); got != want {
			t.Errorf("link %d has the text %q, want %q", n+1, got, want)
		}
	}
}

func hasButton(styled, text string) bool {
	for _, r := range runsOf(styled) {
		if r.Style&Button != 0 && r.Link != 0 && strings.Contains(r.Text, text) {
			return true
		}
	}
	return false
}

// What mail draws as a button is a button on the screen: a line of its
// own, room at its sides. A plain link is not.
func TestStyledButtons(t *testing.T) {
	const href = `href="https://example.com/go"`
	buttons := map[string]string{
		// MJML (mj-button), as the sign-in mail of a web service has it.
		"mjml": `<table role="presentation"><tr><td align="center" bgcolor="#141413" role="presentation" style="border:1px solid #141413;border-radius:10px;background:#141413;" valign="middle">` +
			`<p style="display: inline-block; background: #141413; color: #ffffff; margin: 0;"><a ` + href + ` style="text-decoration: none; color: white; display: inline-block; padding: 13px 35px;">Go now</a></p></td></tr></table>`,
		"own background":      `<a ` + href + ` style="background-color:#1a82e2;color:#fff;padding:12px 18px;text-decoration:none">Go now</a>`,
		"own border":          `<a ` + href + ` style="border:1px solid #333;display:inline-block">Go now</a>`,
		"cell has background": `<table><tr><td bgcolor="#1a82e2" style="border-radius:6px;padding:12px 18px"><a ` + href + ` style="color:#ffffff;text-decoration:none;">Go now</a></td></tr></table>`,
		"cell style":          `<table><tr><td style="background-color: rgb(0, 120, 60)"><span><a ` + href + ` style="display:block">Go <b>now</b></a></span></td></tr></table>`,
		"class":               `<a class="btn btn-primary" ` + href + `>Go now</a>`,
		"role":                `<a role="button" ` + href + `>Go now</a>`,
	}
	for name, src := range buttons {
		styled, links := HTMLToStyled("<p>Before the button.</p>" + src + "<p>After it.</p>")
		if len(links) != 1 || !hasButton(styled, "Go") || !hasButton(styled, "now") {
			t.Errorf("%s: no button: %q", name, styled)
			continue
		}
		if got := StripStyle(styled); got != "Before the button.\n\n Go now \n\nAfter it." {
			t.Errorf("%s: styled text %q", name, got)
		}
		// The room at the right is a part of the button.
		var b strings.Builder
		for _, r := range runsOf(styled) {
			if r.Style&Button != 0 {
				b.WriteString(r.Text)
			}
		}
		if b.String() != " Go now " {
			t.Errorf("%s: the button is %q", name, b.String())
		}
		if text, _ := HTMLToText(src); !strings.HasPrefix(text, "Go ") || !strings.Contains(text, "[1]") || strings.Contains(text, " Go") {
			t.Errorf("%s: plain text %q", name, text)
		}
	}
	plain := map[string]string{
		"plain link":          `<a ` + href + ` style="color: inherit;">Go now</a>`,
		"no underline":        `<a ` + href + ` style="text-decoration:none">Go now</a>`,
		"white cell":          `<table><tr><td bgcolor="#ffffff"><a ` + href + ` style="text-decoration:none">Go now</a></td></tr></table>`,
		"not alone in a cell": `<table><tr><td bgcolor="#1a82e2">Read this, then <a ` + href + ` style="text-decoration:none">Go now</a></td></tr></table>`,
		"row has background":  `<table><tr bgcolor="#1a82e2"><td><a ` + href + ` style="text-decoration:none">Go now</a></td></tr></table>`,
		"padding 0":           `<a ` + href + ` style="background:transparent;padding:0">Go now</a>`,
		"picture":             `<a ` + href + ` style="background:#000;padding:4px"><img alt="Go now" src="x.png"></a>`,
		"a paragraph":         `<a class="button" ` + href + `>` + strings.Repeat("Go now and then ", 5) + `</a>`,
	}
	for name, src := range plain {
		styled, links := HTMLToStyled(src)
		if len(links) != 1 || hasButton(styled, "Go") {
			t.Errorf("%s: a button: %q", name, styled)
		}
		if linkText(styled, 1) == "" {
			t.Errorf("%s: no link: %q", name, styled)
		}
	}
}

// A link whose text is a web address of one site, and that opens another
// site, says so: the screen does not show where a link goes.
func TestStyledLinkOtherSite(t *testing.T) {
	cases := []struct{ text, href, want string }{
		{"https://www.example.com/login", "https://evil.example.net/login", "evil.example.net"},
		{"www.example.com", "http://EVIL.example.net", "evil.example.net"},
		{"example.com/account", "https://example.com.evil.example.org/x", "example.com.evil.example.org"},
		{"example.co.uk", "https://other.co.uk/", "other.co.uk"},
		{"https://www.example.com/a", "https://example.com/b", ""},
		{"https://example.com/a", "https://click.mail.example.com/ls/click?upn=1", ""},
		{"www.example.co.uk", "https://shop.example.co.uk/", ""},
		{"Sign in", "https://evil.example.net/", ""},
		{"Visit example.com today", "https://evil.example.net/", ""},
		{"https://example.com/", "mailto:you@example.net", ""},
		{"README.md", "https://example.net/readme", ""},
		{"v1.2", "https://example.net/v1.2", ""},
	}
	for _, c := range cases {
		if got := otherSite(c.text, c.href); got != c.want {
			t.Errorf("otherSite(%q, %q) = %q, want %q", c.text, c.href, got, c.want)
		}
	}
	styled, links := HTMLToStyled(`<p>Log in at <a href="https://evil.example.net/login">www.example.com/login</a> now.</p>`)
	if len(links) != 1 || StripStyle(styled) != "Log in at www.example.com/login [-> evil.example.net] now." {
		t.Errorf("styled %q", StripStyle(styled))
	}
	if got := linkText(styled, 1); got != "www.example.com/login [-> evil.example.net]" {
		t.Errorf("the link is %q", got)
	}
}

// A link in a cell of a data table: each line of the cell closes it.
func TestStyledLinkInTable(t *testing.T) {
	styled, links := HTMLToStyled(`<table><tr><th>Item</th><th>Price</th></tr>` +
		`<tr><td><a href="https://example.com/1">A thing with a name that is long enough to wrap in its column of the table, and more</a></td><td>1.00</td></tr>` +
		`<tr><td><a href="https://example.com/2">Other</a></td><td>22.00</td></tr></table>`)
	if len(links) != 2 {
		t.Fatalf("links %q", links)
	}
	for _, l := range strings.Split(styled, "\n") {
		if LinkAfter(0, l) != 0 {
			t.Errorf("line leaves the link open: %q", l)
		}
		for _, r := range StyleRuns(l) {
			if r.Link != 0 && (strings.Contains(r.Text, "1.00") || strings.Contains(r.Text, "22.00")) {
				t.Errorf("the price is in the link: %q", l)
			}
		}
	}
	if !strings.Contains(linkText(styled, 1), "A thing") || linkText(styled, 2) != "Other" {
		t.Errorf("link texts %q, %q", linkText(styled, 1), linkText(styled, 2))
	}
}
