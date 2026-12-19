package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/msg"
)

const (
	linkBody = "https://example.org/in/the/body"
	linkSig  = "https://github.com/someone/project/issues/1#issuecomment-7729765448"
	linkLong = "https://github.com/notifications/unsubscribe-auth/" +
		"AB6GEMX2ZBCKUWLMA3HT4BT56D6RFBFGORXXA2LDOOJIFJLWMFWHKZNKGE2DONJQGA2DAMJWUR2HS4DFVJZGK4DPONUXI33S" +
		"PGBKK5TBNR2WLKRWHE3TOMJRGEZTAMFEOR4XAZNFNFZXG5LFVJQXI5DSNFRHK5DFOOKIFJLWMFWHKZNEORZHKZNE" +
		"NZQW2ZN3ORUHEZLBMRPXAYLSORUWG2LQMFXHIX3BMN2GS5TJOR4YFJLWMFWHKZNEORZHKZNENZQW2ZNOO5QXIY3I"

	// The links as the screen shows them with link_length = 20 (the
	// default): the site and 20 characters more. linkBody is short: whole.
	shownSig  = "https://github.com/someone/project/iss..."
	shownLong = "https://github.com/notifications/unsub..."
)

// linkViewer opens a message with a link in the text, a link in the
// signature and a link longer than the screen is wide, as GitHub sends.
// general: lines for the config ("link_length = 0": the links show whole).
func linkViewer(t *testing.T, general string) (*testApp, *ViewerScreen) {
	t.Helper()
	ta := newTestApp(t, general)
	var body strings.Builder
	body.WriteString("See " + linkBody + " first.\r\n")
	for i := 0; i < 40; i++ {
		body.WriteString("A line of text to make the message longer than the screen.\r\n")
	}
	body.WriteString("-- \r\nReply to this email directly or view it on GitHub:\r\n" + linkSig + "\r\n")
	body.WriteString("Unsubscribe from this thread: " + linkLong + "\r\nYou are receiving this because you were mentioned.\r\n")
	raw := "From: Notifier <notifications@example.org>\r\nTo: you@neopine.example\r\nSubject: links\r\n" +
		"Message-ID: <links@example.org>\r\nDate: Tue, 15 Dec 2026 10:00:00 +0000\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" + body.String()
	if err := ta.ac.Store.Append(context.Background(), "INBOX", []byte(raw), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	ta.run(ta.a.openCmd(ta.ac, "INBOX", true, false))
	f := ta.a.folder
	f.cur = -1
	for i := 0; i < f.Count(); i++ {
		if e := f.EnvAt(i); e != nil && e.Subject == "links" {
			f.cur = i
		}
	}
	if f.cur < 0 {
		t.Fatal("the test message is not in the index")
	}
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok {
		t.Fatalf("the viewer did not open: %T", ta.a.top())
	}
	ta.a.View()
	return ta, v
}

// rowOf returns the first line of the viewer that holds the text.
func rowOf(t *testing.T, v *ViewerScreen, text string) int {
	t.Helper()
	for i, l := range v.lines {
		if strings.Contains(msg.StripStyle(l.text), text) {
			return i
		}
	}
	t.Fatalf("no line with %q", text)
	return -1
}

// click clicks a cell of a viewer line and returns the link that opens.
// The command is not run: no browser starts.
func (ta *testApp) click(v *ViewerScreen, row, x int) string {
	ta.t.Helper()
	if row < v.top || row >= v.top+v.height {
		ta.t.Fatalf("line %d is not on the screen (top %d, height %d)", row, v.top, v.height)
	}
	ta.a.status = ""
	v.Mouse(ta.a, MouseEvent{X: x, Y: row - v.top, Kind: MouseClick})
	got := strings.TrimPrefix(ta.a.status, "Opening ")
	// The status line shows only the start of a link longer than the
	// screen is wide: the link of the line that starts so is the one.
	if start, cut := strings.CutSuffix(got, "..."); cut {
		for _, sp := range v.links[row] {
			if strings.HasPrefix(sp.url, start) && x >= sp.x0 && x < sp.x1 {
				return sp.url
			}
		}
	}
	return got
}

// A click opens a link: in the text, in the signature, and when the
// message is scrolled.
func TestViewerLinkClick(t *testing.T) {
	for _, tt := range []struct{ name, general, sig string }{
		{"cut", "", shownSig},
		{"whole", "link_length = 0\n", linkSig},
	} {
		t.Run(tt.name, func(t *testing.T) { testViewerLinkClick(t, tt.general, tt.sig) })
	}
}

// sig: the link of the signature as the screen shows it.
func testViewerLinkClick(t *testing.T, general, sig string) {
	ta, v := linkViewer(t, general)
	if got := ta.click(v, rowOf(t, v, linkBody), 6); got != linkBody {
		t.Errorf("link in the text, at the top: opened %q", got)
	}
	ta.key("end")
	ta.a.View()
	if v.top == 0 {
		t.Fatal("the message did not scroll")
	}
	if got := ta.click(v, rowOf(t, v, sig), 10); got != linkSig {
		t.Errorf("link in the signature, scrolled: opened %q", got)
	}
	// A click next to a link opens nothing.
	if got := ta.click(v, rowOf(t, v, "Reply to this email"), 10); got != "" {
		t.Errorf("a click on plain text opened %q", got)
	}
	// Scrolled so that the first link is on a middle row.
	v.top = 0
	ta.key("down")
	ta.key("down")
	ta.a.View()
	if got := ta.click(v, rowOf(t, v, linkBody), 6); got != linkBody {
		t.Errorf("link in the text, scrolled by 2: opened %q", got)
	}
}

// link_length = 0: a link longer than the screen wraps, and every part
// opens the whole link.
func TestViewerLongLink(t *testing.T) {
	ta, v := linkViewer(t, "link_length = 0\n")
	ta.key("end")
	ta.a.View()
	first := rowOf(t, v, "Unsubscribe from this thread")
	last := rowOf(t, v, "You are receiving") - 1
	if last-first < 2 {
		t.Fatalf("the long link is on %d lines, want 3 or more", last-first+1)
	}
	for row := first; row <= last; row++ {
		x := 3
		if row == first {
			x = len("Unsubscribe from this thread: ") + 3
		}
		if got := ta.click(v, row, x); got != linkLong {
			t.Errorf("line %d of the long link opened %q", row-first+1, got)
		}
	}
	// The text before the link on its first line is not a link.
	if got := ta.click(v, first, 3); got != "" {
		t.Errorf("a click before the long link opened %q", got)
	}
	// The terminal gets the whole link for each part (OSC 8).
	for row := first; row <= last; row++ {
		if line := v.renderLine(ta.a, row, ""); !strings.Contains(line, "\x1b]8;") || !strings.Contains(line, linkLong) {
			t.Errorf("line %d of the long link has no hyperlink to the whole link: %q", row-first+1, line)
		}
	}
}

// Tab goes to each link once, shows it on the screen, and Enter opens it.
func TestViewerLinkTab(t *testing.T) {
	ta, v := linkViewer(t, "")
	want := []string{linkBody, linkSig, linkLong}
	shown := []string{linkBody, shownSig, shownLong}
	if len(v.allLinks) != len(want) {
		t.Fatalf("links %q, want %q", v.allLinks, want)
	}
	for i, u := range want {
		ta.key("tab")
		ta.a.View()
		if v.linkSel != i || v.allLinks[i] != u {
			t.Fatalf("Tab %d: link %d %q, want %q", i+1, v.linkSel, v.allLinks[v.linkSel], u)
		}
		row := rowOf(t, v, shown[i])
		if row < v.top || row >= v.top+v.height {
			t.Errorf("Tab %d: the link is on line %d, the screen shows %d to %d", i+1, row, v.top, v.top+v.height-1)
		}
	}
}

// A long web address in plain text shows its site and link_length more
// characters. The cut text is the link: a click, Tab and the terminal
// (OSC 8) get the whole address.
func TestViewerShortLink(t *testing.T) {
	ta, v := linkViewer(t, "")
	ta.key("end")
	ta.a.View()
	row := rowOf(t, v, "Unsubscribe from this thread")
	const before = "Unsubscribe from this thread: "
	if got, want := msg.StripStyle(v.lines[row].text), before+shownLong; got != want {
		t.Fatalf("the line of the long link is %q, want %q", got, want)
	}
	if next := msg.StripStyle(v.lines[row+1].text); !strings.HasPrefix(next, "You are receiving") {
		t.Errorf("the line after the long link is %q: the link is not on one line", next)
	}
	for _, l := range v.lines {
		if strings.Contains(l.text, linkLong[len(linkLong)-20:]) {
			t.Errorf("the screen shows the end of the long link: %q", l.text)
		}
	}
	// A click on the first and the last cell of the cut text opens the
	// whole link; a click before and after it opens nothing.
	x0 := len(before)
	for _, x := range []int{x0, x0 + len(shownLong) - 1} {
		if got := ta.click(v, row, x); got != linkLong {
			t.Errorf("a click at column %d opened %q", x, got)
		}
	}
	for _, x := range []int{x0 - 1, x0 + len(shownLong)} {
		if got := ta.click(v, row, x); got != "" {
			t.Errorf("a click at column %d, next to the link, opened %q", x, got)
		}
	}
	line := v.renderLine(ta.a, row, "")
	if !strings.Contains(line, "\x1b]8;") || !strings.Contains(line, linkLong) {
		t.Errorf("the terminal does not get the whole link: %q", line)
	}
	// Tab selects it and Return opens it whole.
	for i := 0; i < 3; i++ {
		ta.key("tab")
	}
	if v.linkSel != 2 || v.allLinks[v.linkSel] != linkLong {
		t.Fatalf("Tab 3 selected link %d of %q", v.linkSel, v.allLinks)
	}
	if sel := v.renderLine(ta.a, row, linkLong); sel == line {
		t.Error("the selected link is drawn as before")
	}
	// A link that is short already is not changed.
	if got := msg.StripStyle(v.lines[rowOf(t, v, linkBody)].text); got != "See "+linkBody+" first." {
		t.Errorf("the short link shows as %q", got)
	}
}

// Setup, link-length: the message on the screen follows the new value at
// once, and keeps its place.
func TestViewerLinkLength(t *testing.T) {
	ta, v := linkViewer(t, "")
	ta.key("end")
	ta.a.View()
	lines := len(v.lines)
	top := msg.StripStyle(v.lines[v.top].text)
	set := func(val string) {
		t.Helper()
		for _, o := range options {
			if o.name != "link-length" {
				continue
			}
			if err := o.set(ta.a.cfg, val); err != nil {
				t.Fatalf("link-length = %q: %v", val, err)
			}
			ta.a.View()
			return
		}
		t.Fatal("Setup has no link-length option")
	}
	set("0")
	if len(v.lines) <= lines {
		t.Fatalf("link-length = 0: %d lines, as before", len(v.lines))
	}
	rowOf(t, v, linkSig)
	if got := msg.StripStyle(v.lines[v.top].text); got != top {
		t.Errorf("the top line is %q, was %q", got, top)
	}
	set("5")
	if got := msg.StripStyle(v.lines[rowOf(t, v, "Unsubscribe")].text); !strings.HasSuffix(got, ": https://github.com/noti...") {
		t.Errorf("link-length = 5: %q", got)
	}
	set("") // the default
	if len(v.lines) != lines {
		t.Errorf("the default again: %d lines, want %d", len(v.lines), lines)
	}
	rowOf(t, v, shownLong)
	for _, bad := range []string{"-1", "x", "2001"} {
		for _, o := range options {
			if o.name == "link-length" && o.set(ta.a.cfg, bad) == nil {
				t.Errorf("link-length took %q", bad)
			}
		}
	}
}

// HTML mail: a link whose text is its long address, and a long address
// in the text that is no link, show cut too. Each opens whole.
func TestViewerHTMLShortLink(t *testing.T) {
	const (
		href  = "https://www.example.com/track/" + "0123456789abcdef0123456789abcdef0123456789abcdef"
		plain = "https://docs.example.net/paste/" + "fedcba9876543210fedcba9876543210fedcba9876543210"
	)
	ta := newTestApp(t, "")
	raw := "From: Example <no-reply@mail.example.com>\r\nTo: you@neopine.example\r\nSubject: html long links\r\n" +
		"Message-ID: <htmllong@example.org>\r\nDate: Tue, 15 Dec 2026 10:00:00 +0000\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" +
		`<html><body><p>Open <a href="` + href + `">` + href + `</a> now.</p><p>Or paste ` + plain + ` there.</p></body></html>`
	if err := ta.ac.Store.Append(context.Background(), "INBOX", []byte(raw), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	ta.run(ta.a.openCmd(ta.ac, "INBOX", true, false))
	f := ta.a.folder
	f.cur = -1
	for i := 0; i < f.Count(); i++ {
		if e := f.EnvAt(i); e != nil && e.Subject == "html long links" {
			f.cur = i
		}
	}
	if f.cur < 0 {
		t.Fatal("the test message is not in the index")
	}
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok {
		t.Fatalf("the viewer did not open: %T", ta.a.top())
	}
	ta.a.View()
	for _, tt := range []struct{ line, shown, url string }{
		{"Open https://www.example.com/track/0123456789abc... now.", "https://www.example.com/track/0123456789abc...", href},
		{"Or paste https://docs.example.net/paste/fedcba9876543... there.", "https://docs.example.net/paste/fedcba9876543...", plain},
	} {
		row := rowOf(t, v, tt.shown)
		if got := msg.StripStyle(v.lines[row].text); got != tt.line {
			t.Errorf("the line is %q, want %q", got, tt.line)
		}
		x := colOf(t, v, row, tt.shown)
		for _, at := range []int{x, x + len(tt.shown) - 1} {
			if got := ta.click(v, row, at); got != tt.url {
				t.Errorf("%q: a click at column %d opened %q", tt.shown, at, got)
			}
		}
		if got := ta.click(v, row, x+len(tt.shown)+1); got != "" {
			t.Errorf("%q: a click after it opened %q", tt.shown, got)
		}
		if line := v.renderLine(ta.a, row, ""); !strings.Contains(line, tt.url) {
			t.Errorf("%q: the terminal does not get the whole link: %q", tt.shown, line)
		}
	}
	// The message itself keeps its links: the layout adds to a copy.
	if l := v.c.parsed.Links; len(l) != 1 || l[0] != href {
		t.Errorf("the links of the message are %q", l)
	}
}

const (
	hrefSignIn  = "https://www.example.com/magic-link#0123456789abcdef"
	hrefSupport = "https://click.mail.example.com/ls/click?upn=u001." +
		"rFcAmKXLOm9u6wL-2FEWnVUJ_LnYP5bqLYxS2uNGwSmIh9igevPgFlxSkIoeO610MRicAktyIn2t1ErEiI3i" +
		"rFcAmKXLOm9u6wL-2FEWnVUJ_LnYP5bqLYxS2uNGwSmIh9igevPgFlxSkIoeO610MRicAktyIn2t1ErEiI3i"
	hrefHelp  = "https://www.example.com/help"
	hrefEvil  = "https://evil.example.net/login"
	hrefWraps = "https://www.example.com/wraps"
)

// htmlLinkViewer opens an HTML message as a web service sends it: a
// button, links in the text, a link with a long tracking address.
func htmlLinkViewer(t *testing.T, general string) (*testApp, *ViewerScreen) {
	t.Helper()
	ta := newTestApp(t, general)
	body := `<html><body><div style="font-size:28px">Sign in to Example</div>` +
		`<div>Click the button below to finish signing in.</div>` +
		`<table role="presentation"><tr><td align="center" bgcolor="#141413" style="border-radius:10px;background:#141413;">` +
		`<p style="display:inline-block;background:#141413;color:#ffffff;margin:0"><a href="` + hrefSignIn + `" style="text-decoration:none;color:white;display:inline-block;padding:13px 35px;">Sign in</a></p></td></tr></table>` +
		`<div>If you didn't request this email, you can safely ignore it.<br>Need a hand? Contact <a href="` + hrefSupport + `">Example <b>Support</b></a>.</div>` +
		`<div><a href="` + hrefHelp + `">Help</a> &middot; <a href="` + hrefSupport + `">Support again</a></div>` +
		`<p>Log in at <a href="` + hrefEvil + `">www.example.com/login</a> now.</p>` +
		`<p>Start of a line, then <a href="` + hrefWraps + `">a link with a text of many words, so many that the line must wrap at the edge of the screen and go on</a>.</p>` +
		`</body></html>`
	raw := "From: Example <no-reply@mail.example.com>\r\nTo: you@neopine.example\r\nSubject: html links\r\n" +
		"Message-ID: <htmllinks@example.org>\r\nDate: Tue, 15 Dec 2026 10:00:00 +0000\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: text/html; charset=utf-8\r\n\r\n" + body
	if err := ta.ac.Store.Append(context.Background(), "INBOX", []byte(raw), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	ta.run(ta.a.openCmd(ta.ac, "INBOX", true, false))
	f := ta.a.folder
	f.cur = -1
	for i := 0; i < f.Count(); i++ {
		if e := f.EnvAt(i); e != nil && e.Subject == "html links" {
			f.cur = i
		}
	}
	if f.cur < 0 {
		t.Fatal("the test message is not in the index")
	}
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok {
		t.Fatalf("the viewer did not open: %T", ta.a.top())
	}
	ta.a.View()
	return ta, v
}

// colOf returns the column of text in a line of the viewer.
func colOf(t *testing.T, v *ViewerScreen, row int, text string) int {
	t.Helper()
	plain := msg.StripStyle(v.lines[row].text)
	i := strings.Index(plain, text)
	if i < 0 {
		t.Fatalf("line %d %q has no %q", row, plain, text)
	}
	return msg.Width(plain[:i])
}

// In HTML mail the text of a link is the link: a click on it opens the
// link. The screen has no numbers and no list of long addresses.
func TestViewerHTMLLinks(t *testing.T) {
	ta, v := htmlLinkViewer(t, "")
	a := ta.a
	var text []string
	for _, l := range v.lines {
		text = append(text, msg.StripStyle(l.text))
	}
	all := strings.Join(text, "\n")
	for _, no := range []string{"Links:", "[1]", "[2]", "click.mail.example.com", "magic-link"} {
		if strings.Contains(all, no) {
			t.Errorf("the screen has %q:\n%s", no, all)
		}
	}
	// The plain text, for a reply, keeps the numbers and the list.
	if p := v.c.parsed; !strings.Contains(p.Text, "Sign in[1]") || !strings.Contains(p.Text, "Links:\n[1] "+hrefSignIn) {
		t.Errorf("the plain text:\n%s", p.Text)
	}
	if want := []string{hrefSignIn, hrefSupport, hrefHelp, hrefEvil, hrefWraps}; !slices.Equal(v.allLinks, want) {
		t.Fatalf("links %q", v.allLinks)
	}
	// The button: a line of its own, drawn as a button, and it opens.
	row := rowOf(t, v, " Sign in ")
	if got := msg.StripStyle(v.lines[row].text); got != " Sign in " {
		t.Errorf("the button line is %q", got)
	}
	button := a.th.Button.Render("x")
	button = button[:strings.Index(button, "x")]
	if line := v.renderLine(a, row, ""); !strings.Contains(line, button) || !strings.Contains(line, "\x1b]8;id=n1;"+hrefSignIn) {
		t.Errorf("the button is drawn as %q", line)
	}
	for _, x := range []int{0, 4, 8} {
		if got := ta.click(v, row, x); got != hrefSignIn {
			t.Errorf("a click on the button at %d opened %q", x, got)
		}
	}
	if got := ta.click(v, row, 9); got != "" {
		t.Errorf("a click after the button opened %q", got)
	}
	// A link in a sentence, with a bold word in it.
	row = rowOf(t, v, "Need a hand")
	for _, word := range []string{"Example", "Support"} {
		if got := ta.click(v, row, colOf(t, v, row, word)+2); got != hrefSupport {
			t.Errorf("a click on %q opened %q", word, got)
		}
	}
	for _, word := range []string{"Need", "Contact"} {
		if got := ta.click(v, row, colOf(t, v, row, word)+1); got != "" {
			t.Errorf("a click on %q opened %q", word, got)
		}
	}
	if line := v.renderLine(a, row, ""); !strings.Contains(line, "\x1b]8;id=n2;"+hrefSupport) || strings.Contains(line, a.th.Button.Render("Support")) {
		t.Errorf("the link is drawn as %q", line)
	}
	// Two links on a line; the second goes where an earlier link went.
	row = rowOf(t, v, "Help · Support again")
	if got := ta.click(v, row, 1); got != hrefHelp {
		t.Errorf("Help opened %q", got)
	}
	if got := ta.click(v, row, colOf(t, v, row, "again")); got != hrefSupport {
		t.Errorf("Support again opened %q", got)
	}
	if got := ta.click(v, row, colOf(t, v, row, "·")); got != "" {
		t.Errorf("the dot between the links opened %q", got)
	}
	// Text that names one site and opens another: the screen says so,
	// and the address in the text does not open on its own.
	row = rowOf(t, v, "Log in at")
	if got := msg.StripStyle(v.lines[row].text); got != "Log in at www.example.com/login [-> evil.example.net] now." {
		t.Errorf("the line is %q", got)
	}
	if got := ta.click(v, row, colOf(t, v, row, "www.example.com")+3); got != hrefEvil {
		t.Errorf("the address in the link opened %q", got)
	}
	if len(v.links[row]) != 1 {
		t.Errorf("the line has the links %+v", v.links[row])
	}
	// A link that wraps: each line opens it, and the terminal joins them.
	first := rowOf(t, v, "Start of a line")
	if got := ta.click(v, first, 2); got != "" {
		t.Errorf("the text before the link opened %q", got)
	}
	if got := ta.click(v, first, colOf(t, v, first, "a link with")+3); got != hrefWraps {
		t.Errorf("the first line of the link opened %q", got)
	}
	if got := ta.click(v, first+1, 2); got != hrefWraps {
		t.Errorf("the second line of the link opened %q", got)
	}
	for _, r := range []int{first, first + 1} {
		if line := v.renderLine(a, r, ""); !strings.Contains(line, "\x1b]8;id=n5;"+hrefWraps) {
			t.Errorf("line %d of the link is drawn as %q", r-first+1, line)
		}
	}
}

// Tab goes through the links of HTML mail, Return opens the one that is
// selected, and the status line shows a long address cut to one line.
func TestViewerHTMLLinkTab(t *testing.T) {
	ta, v := htmlLinkViewer(t, "")
	a := ta.a
	rows := []string{" Sign in ", "Need a hand", "Help · Support again", "Log in at", "Start of a line"}
	for i, u := range v.allLinks {
		ta.key("tab")
		ta.a.View()
		if v.linkSel != i {
			t.Fatalf("Tab %d selected link %d", i+1, v.linkSel)
		}
		row := rowOf(t, v, rows[i])
		if row < v.top || row >= v.top+v.height {
			t.Errorf("Tab %d: the link is on line %d, the screen shows %d to %d", i+1, row, v.top, v.top+v.height-1)
		}
		if on, off := v.renderLine(a, row, u), v.renderLine(a, row, ""); on == off {
			t.Errorf("Tab %d: the selected link looks as the others: %q", i+1, on)
		}
		if !strings.HasPrefix(a.status, fmt.Sprintf("Link %d of 5: https://", i+1)) || !strings.HasSuffix(a.status, "(Enter opens)") || msg.Width(a.status) > a.w-2 {
			t.Errorf("Tab %d: status %q", i+1, a.status)
		}
	}
	if !strings.Contains(a.status, hrefWraps) {
		t.Errorf("a short address is cut: %q", a.status)
	}
	ta.key("tab") // around
	ta.key("tab")
	if v.linkSel != 1 || !strings.Contains(a.status, "...") || strings.Contains(a.status, hrefSupport) {
		t.Fatalf("link %d, status %q", v.linkSel, a.status)
	}
	if cmd, ok := v.HandleKey(a, "enter", tea.KeyPressMsg{Code: tea.KeyEnter}); !ok || cmd == nil || !strings.HasPrefix(a.status, "Opening https://click.mail.example.com/") || msg.Width(a.status) > a.w-2 {
		t.Fatalf("Return on the selected link: %v, status %q", cmd != nil, a.status)
	}
}

// The looks without color: a button is reverse video; the vt look sends
// no hyperlinks to the terminal, and the links still open.
func TestViewerHTMLLinksClassic(t *testing.T) {
	for _, ui := range []string{"alpine", "vt"} {
		ta, v := htmlLinkViewer(t, "")
		a := ta.a
		a.th = a.newTheme(ui)
		v.rebuild()
		a.View()
		row := rowOf(t, v, " Sign in ")
		line := v.renderLine(a, row, "")
		if !a.th.Button.GetReverse() || a.th.Color {
			t.Fatalf("%s: the button style is not reverse video", ui)
		}
		if osc := strings.Contains(line, "\x1b]8;"); osc != (ui == "alpine") {
			t.Errorf("%s: hyperlink %v: %q", ui, osc, line)
		}
		if got := ta.click(v, row, 3); got != hrefSignIn {
			t.Errorf("%s: the button opened %q", ui, got)
		}
		row = rowOf(t, v, "Need a hand")
		if got := ta.click(v, row, colOf(t, v, row, "Support")); got != hrefSupport {
			t.Errorf("%s: the link opened %q", ui, got)
		}
	}
}
