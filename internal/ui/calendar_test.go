package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/ical"
	"github.com/tenox7/neopine/internal/msg"
)

// testInvite is calendar data as a calendar program writes it (the
// names are made up). The test account is one of the guests.
func testInvite(method, summary string) string {
	return "BEGIN:VCALENDAR\r\nPRODID:-//Example//Cal//EN\r\nVERSION:2.0\r\nMETHOD:" + method + "\r\n" +
		"BEGIN:VEVENT\r\n" +
		"DTSTART:20261230T090000Z\r\nDTEND:20261230T100000Z\r\nDTSTAMP:20261220T120000Z\r\n" +
		"ORGANIZER;CN=Bob Planner:mailto:bob@example.org\r\n" +
		"UID:plan-2027@example.org\r\n" +
		"ATTENDEE;PARTSTAT=NEEDS-ACTION;RSVP=TRUE;CN=You:mailto:you@neopine.example\r\n" +
		"ATTENDEE;PARTSTAT=ACCEPTED;CN=Carol:mailto:carol@example.org\r\n" +
		"LOCATION:Room 4\r\nSEQUENCE:1\r\nSUMMARY:" + summary + "\r\n" +
		"END:VEVENT\r\nEND:VCALENDAR\r\n"
}

// inviteMail is a mail with an invitation, as Google sends one: text and
// calendar data in a multipart/alternative.
func inviteMail(subject, cal string) string {
	return "From: Bob Planner <bob@example.org>\r\nTo: you@neopine.example\r\nSubject: " + subject + "\r\n" +
		"Message-ID: <" + strings.ReplaceAll(subject, " ", ".") + "@example.org>\r\nDate: Mon, 21 Dec 2026 10:00:00 +0000\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=\"b1\"\r\n\r\n" +
		"--b1\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nYou are invited.\r\n" +
		"--b1\r\nContent-Type: text/calendar; charset=utf-8; method=REQUEST\r\n\r\n" + cal +
		"--b1--\r\n"
}

// openInvite delivers a mail with calendar data and opens it.
func openInvite(t *testing.T, subject, cal string) (*testApp, *ViewerScreen, *recSender) {
	t.Helper()
	ta, rec := sendApp(t, "")
	ta.deliver(inviteMail(subject, cal))
	ta.subjectAt(subject)
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok {
		t.Fatalf("the viewer did not open: %T", ta.a.top())
	}
	ta.a.View()
	return ta, v, rec
}

func inviteScreen(ta *testApp, v *ViewerScreen) string {
	return ansi.Strip(strings.Join(v.View(ta.a, ta.a.w, 200), "\n"))
}

func inviteRow(v *ViewerScreen) int {
	for i, l := range v.lines {
		if l.kind == lkInvite {
			return i
		}
	}
	return -1
}

// An invitation shows a box; > and Return answer it, and the answer goes
// to the organizer with a copy in Sent.
func TestInvitation(t *testing.T) {
	ta, v, rec := openInvite(t, "Invitation: Planning", testInvite("REQUEST", "Planning meeting"))
	screen := inviteScreen(ta, v)
	when := whenText(&ical.Event{Start: time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC), End: time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)})
	for _, want := range []string{"Invitation", "Planning meeting", "When:  " + when, "Where: Room 4", "From:  Bob Planner <bob@example.org>", "Guests: 2", "You:   not answered yet", "[ Invitation: > and Return answer it ]"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("no %q on the screen:\n%s", want, screen)
		}
	}
	sent := folderCount(t, ta, "Sent")
	ta.key(">")
	as, ok := ta.a.top().(*AttachScreen)
	if !ok {
		t.Fatalf("> gave %T", ta.a.top())
	}
	as.sel = -1
	for i, p := range as.parts {
		if msg.IsCalendar(p) {
			as.sel = i
		}
	}
	if as.sel < 0 {
		t.Fatal("the attachment list has no calendar part")
	}
	ta.key("enter")
	p := ta.a.prompt
	if p == nil || !strings.Contains(p.Label, `Answer "Planning meeting"?`) || !strings.Contains(p.Label, "to bob@example.org") || p.Note != "" {
		t.Fatalf("question %+v", p)
	}
	ta.key("a")
	if rec.count() != 1 || rec.rcpts[0] != "bob@example.org" {
		t.Fatalf("sent %d to %q (status %q)", rec.count(), rec.rcpts, ta.a.status)
	}
	got, _ := msg.Parse(rec.raw, msg.Options{})
	if got.Subject != "Accepted: Planning meeting" || !strings.Contains(got.Text, "accepted the invitation: Planning meeting") {
		t.Fatalf("subject %q, text %q", got.Subject, got.Text)
	}
	part, c := got.Calendar()
	if c == nil || c.Method != "REPLY" || part.Params["method"] != "REPLY" || part.Type != "text/calendar" {
		t.Fatalf("calendar part %+v %+v", part, c)
	}
	if at := c.Events[0].Attendees; len(at) != 1 || at[0].Email != "you@neopine.example" || at[0].PartStat != ical.Accepted {
		t.Fatalf("answer %+v", at)
	}
	if n := folderCount(t, ta, "Sent"); n != sent+1 {
		t.Fatalf("Sent has %d, want %d", n, sent+1)
	}
	ta.wantStatus("Answer sent to bob@example.org: Accepted")
	ta.a.Pop()
	if screen := inviteScreen(ta, v); !strings.Contains(screen, "You:   Accepted (sent now)") {
		t.Fatalf("the box does not show the answer:\n%s", screen)
	}
}

// A click on the line under the box asks too; a failed send says so.
func TestInvitationClick(t *testing.T) {
	ta, v, rec := openInvite(t, "Invitation: Lunch", testInvite("REQUEST", "Lunch"))
	rec.err = errors.New("421 try later")
	row := inviteRow(v)
	if row < 0 {
		t.Fatal("no invitation line")
	}
	ta.msg(nil)
	ta.run(v.Mouse(ta.a, MouseEvent{Kind: MouseClick, Y: row - v.top}))
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Label, `Answer "Lunch"?`) {
		t.Fatalf("question %+v", ta.a.prompt)
	}
	ta.key("d")
	if !ta.a.statusErr || !strings.Contains(ta.a.status, "421 try later") || ta.a.answers["plan-2027@example.org"] != "" {
		t.Fatalf("status %q, answers %v", ta.a.status, ta.a.answers)
	}
	// Esc: nothing is sent.
	rec.err = nil
	ta.run(v.Mouse(ta.a, MouseEvent{Kind: MouseClick, Y: row - v.top}))
	ta.key("esc")
	if rec.count() != 0 {
		t.Fatalf("sent %d", rec.count())
	}
}

// A cancel and an answer show their box, with nothing to answer.
func TestCalendarOther(t *testing.T) {
	ta, v, _ := openInvite(t, "Cancelled: Planning", testInvite("CANCEL", "Planning meeting"))
	screen := inviteScreen(ta, v)
	if !strings.Contains(screen, "Cancelled event") || strings.Contains(screen, "answer it") || inviteRow(v) >= 0 {
		t.Fatalf("cancel:\n%s", screen)
	}
	reply := strings.Replace(testInvite("REPLY", "Planning meeting"), "ATTENDEE;PARTSTAT=ACCEPTED;CN=Carol:mailto:carol@example.org\r\n", "", 1)
	reply = strings.Replace(reply, "PARTSTAT=NEEDS-ACTION;RSVP=TRUE;CN=You", "PARTSTAT=DECLINED;CN=Dave", 1)
	ta2, v2, _ := openInvite(t, "Declined: Planning", reply)
	if screen := inviteScreen(ta2, v2); !strings.Contains(screen, "Answer to an invitation") || !strings.Contains(screen, "Dave <you@neopine.example>: Declined") {
		t.Fatalf("reply:\n%s", screen)
	}
	if cmd := ta2.a.answerInvite(mustRead(t, reply), ta2.ac); cmd != nil || !strings.Contains(ta2.a.status, "not an invitation") {
		t.Fatalf("status %q", ta2.a.status)
	}
}

func mustRead(t *testing.T, data string) *ical.Calendar {
	t.Helper()
	c, err := ical.Read([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// Text of the calendar data is cleaned: no escapes reach the terminal.
func TestInvitationHostile(t *testing.T) {
	ta, v, _ := openInvite(t, "Invitation: x", testInvite("REQUEST", "Evil\x1b]52;c;aGk=\x07 \x1b[2J title"))
	for _, l := range v.lines {
		if strings.ContainsAny(l.text, "\x1b\x07") {
			t.Fatalf("a control character on the screen: %q", l.text)
		}
	}
	if !strings.Contains(inviteScreen(ta, v), "Evil") {
		t.Fatal("the title is gone")
	}
}

func TestWhenText(t *testing.T) {
	loc := time.Local
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, loc) }
	for _, c := range []struct {
		ev   ical.Event
		want string
	}{
		{ical.Event{Start: day(2026, 12, 30), End: day(2026, 12, 31), AllDay: true}, "Wed 30 Dec 2026, all day"},
		{ical.Event{Start: day(2026, 12, 30), End: day(2027, 1, 2), AllDay: true}, "Wed 30 Dec 2026 to Fri 1 Jan 2027, all day"},
		{ical.Event{Start: day(2026, 12, 30).Add(10 * time.Hour), End: day(2026, 12, 30).Add(11 * time.Hour), Floating: true}, "Wed 30 Dec 2026, 10:00 to 11:00"},
		{ical.Event{Start: day(2026, 12, 30).Add(22 * time.Hour), End: day(2026, 12, 31).Add(1 * time.Hour), Floating: true}, "Wed 30 Dec 2026, 22:00 to Thu 31 Dec 2026, 01:00"},
		{ical.Event{}, "not given"},
	} {
		if got := whenText(&c.ev); got != c.want {
			t.Errorf("%+v: %q, want %q", c.ev, got, c.want)
		}
	}
}
