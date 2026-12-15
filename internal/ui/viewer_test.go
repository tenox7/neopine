package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/msg"
)

const (
	linkBody = "https://example.org/in/the/body"
	linkSig  = "https://github.com/someone/project/issues/1#issuecomment-7729765448"
	linkLong = "https://github.com/notifications/unsubscribe-auth/" +
		"AB6GEMX2ZBCKUWLMA3HT4BT56D6RFBFGORXXA2LDOOJIFJLWMFWHKZNKGE2DONJQGA2DAMJWUR2HS4DFVJZGK4DPONUXI33S" +
		"PGBKK5TBNR2WLKRWHE3TOMJRGEZTAMFEOR4XAZNFNFZXG5LFVJQXI5DSNFRHK5DFOOKIFJLWMFWHKZNEORZHKZNE" +
		"NZQW2ZN3ORUHEZLBMRPXAYLSORUWG2LQMFXHIX3BMN2GS5TJOR4YFJLWMFWHKZNEORZHKZNENZQW2ZNOO5QXIY3I"
)

// linkViewer opens a message with a link in the text, a link in the
// signature and a link longer than the screen is wide, as GitHub sends.
func linkViewer(t *testing.T) (*testApp, *ViewerScreen) {
	t.Helper()
	ta := newTestApp(t, "")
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
	return strings.TrimPrefix(ta.a.status, "Opening ")
}

// A click opens a link: in the text, in the signature, and when the
// message is scrolled.
func TestViewerLinkClick(t *testing.T) {
	ta, v := linkViewer(t)
	if got := ta.click(v, rowOf(t, v, linkBody), 6); got != linkBody {
		t.Errorf("link in the text, at the top: opened %q", got)
	}
	ta.key("end")
	ta.a.View()
	if v.top == 0 {
		t.Fatal("the message did not scroll")
	}
	if got := ta.click(v, rowOf(t, v, linkSig), 10); got != linkSig {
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

// A link longer than the screen wraps: every part opens the whole link.
func TestViewerLongLink(t *testing.T) {
	ta, v := linkViewer(t)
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
	ta, v := linkViewer(t)
	want := []string{linkBody, linkSig, linkLong}
	if len(v.allLinks) != len(want) {
		t.Fatalf("links %q, want %q", v.allLinks, want)
	}
	for i, u := range want {
		ta.key("tab")
		ta.a.View()
		if v.linkSel != i || v.allLinks[i] != u {
			t.Fatalf("Tab %d: link %d %q, want %q", i+1, v.linkSel, v.allLinks[v.linkSel], u)
		}
		row := rowOf(t, v, u[:min(40, len(u))])
		if row < v.top || row >= v.top+v.height {
			t.Errorf("Tab %d: the link is on line %d, the screen shows %d to %d", i+1, row, v.top, v.top+v.height-1)
		}
	}
}
