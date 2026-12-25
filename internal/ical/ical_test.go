package ical

import (
	"strings"
	"testing"
	"time"
)

// An invitation as Google Calendar writes one (the names are made up).
const googleInvite = "BEGIN:VCALENDAR\r\n" +
	"PRODID:-//Google Inc//Google Calendar 70.9054//EN\r\n" +
	"VERSION:2.0\r\n" +
	"CALSCALE:GREGORIAN\r\n" +
	"METHOD:REQUEST\r\n" +
	"BEGIN:VTIMEZONE\r\n" +
	"TZID:Europe/Warsaw\r\n" +
	"X-LIC-LOCATION:Europe/Warsaw\r\n" +
	"BEGIN:STANDARD\r\n" +
	"TZOFFSETFROM:+0200\r\n" +
	"TZOFFSETTO:+0100\r\n" +
	"TZNAME:CET\r\n" +
	"DTSTART:19701025T030000\r\n" +
	"RRULE:FREQ=YEARLY;BYMONTH=10;BYDAY=-1SU\r\n" +
	"END:STANDARD\r\n" +
	"END:VTIMEZONE\r\n" +
	"BEGIN:VEVENT\r\n" +
	"DTSTART;TZID=Europe/Warsaw:20261230T100000\r\n" +
	"DTEND;TZID=Europe/Warsaw:20261230T110000\r\n" +
	"DTSTAMP:20261220T120000Z\r\n" +
	"ORGANIZER;CN=Bob Planner:mailto:bob@example.org\r\n" +
	"UID:abc123@google.com\r\n" +
	"ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=\r\n" +
	" TRUE;CN=you@neopine.example;X-NUM-GUESTS=0:mailto:you@neopine.example\r\n" +
	"ATTENDEE;CUTYPE=INDIVIDUAL;ROLE=REQ-PARTICIPANT;PARTSTAT=ACCEPTED;RSVP=TRUE\r\n" +
	" ;CN=\"Carol, the Chair\";X-NUM-GUESTS=0:mailto:carol@example.org\r\n" +
	"CREATED:20261220T115900Z\r\n" +
	"DESCRIPTION:Plan for next year\\, part 1.\\nBring notes.\r\n" +
	"LOCATION:Room 4\\; second floor\r\n" +
	"SEQUENCE:2\r\n" +
	"STATUS:CONFIRMED\r\n" +
	"SUMMARY:Planning meeting\r\n" +
	"TRANSP:OPAQUE\r\n" +
	"END:VEVENT\r\n" +
	"END:VCALENDAR\r\n"

// An invitation as Outlook writes one: a Windows zone name with its
// VTIMEZONE, and a weekly repeat.
const outlookInvite = "BEGIN:VCALENDAR\n" +
	"METHOD:REQUEST\n" +
	"PRODID:Microsoft Exchange Server 2010\n" +
	"VERSION:2.0\n" +
	"BEGIN:VTIMEZONE\n" +
	"TZID:Pacific Standard Time (Custom)\n" +
	"BEGIN:STANDARD\n" +
	"DTSTART:16010101T020000\n" +
	"TZOFFSETFROM:-0700\n" +
	"TZOFFSETTO:-0800\n" +
	"RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=1SU;BYMONTH=11\n" +
	"END:STANDARD\n" +
	"BEGIN:DAYLIGHT\n" +
	"DTSTART:16010101T020000\n" +
	"TZOFFSETFROM:-0800\n" +
	"TZOFFSETTO:-0700\n" +
	"RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=2SU;BYMONTH=3\n" +
	"END:DAYLIGHT\n" +
	"END:VTIMEZONE\n" +
	"BEGIN:VEVENT\n" +
	"ORGANIZER;CN=Dana Boss:mailto:dana@example.com\n" +
	"ATTENDEE;ROLE=REQ-PARTICIPANT;PARTSTAT=NEEDS-ACTION;RSVP=TRUE;CN=You:mailto:YOU@neopine.example\n" +
	"RRULE:FREQ=WEEKLY;UNTIL=20270331T170000Z;INTERVAL=2;BYDAY=MO,WE;WKST=SU\n" +
	"UID:040000008200E00074C5B7101A82E008\n" +
	"SUMMARY;LANGUAGE=en-US:Standup\n" +
	"DTSTART;TZID=Pacific Standard Time (Custom):20260715T090000\n" +
	"DTEND;TZID=Pacific Standard Time (Custom):20260715T091500\n" +
	"LOCATION;LANGUAGE=en-US:Teams\n" +
	"SEQUENCE:0\n" +
	"END:VEVENT\n" +
	"END:VCALENDAR\n"

func TestReadGoogle(t *testing.T) {
	c, err := Read([]byte(googleInvite))
	if err != nil {
		t.Fatal(err)
	}
	if c.Method != "REQUEST" || len(c.Events) != 1 {
		t.Fatalf("method %q, %d events", c.Method, len(c.Events))
	}
	ev := c.Events[0]
	if ev.Summary != "Planning meeting" || ev.Location != "Room 4; second floor" || ev.UID != "abc123@google.com" || ev.Sequence != 2 {
		t.Fatalf("%+v", ev)
	}
	want := time.Date(2026, 12, 30, 9, 0, 0, 0, time.UTC) // 10:00 in Warsaw (CET)
	if !ev.Start.Equal(want) || !ev.End.Equal(want.Add(time.Hour)) || ev.AllDay || ev.Zone != "" {
		t.Fatalf("start %v end %v allday %v zone %q", ev.Start, ev.End, ev.AllDay, ev.Zone)
	}
	if ev.Organizer.Who() != "Bob Planner <bob@example.org>" {
		t.Fatalf("organizer %q", ev.Organizer.Who())
	}
	me := ev.Attendee("YOU@neopine.example")
	if me == nil || me.PartStat != "NEEDS-ACTION" || !me.RSVP {
		t.Fatalf("attendee %+v", me)
	}
	if carol := ev.Attendee("carol@example.org"); carol == nil || carol.Name != "Carol, the Chair" || carol.PartStat != Accepted {
		t.Fatalf("carol %+v", carol)
	}
}

func TestReadOutlook(t *testing.T) {
	c, err := Read([]byte(outlookInvite))
	if err != nil {
		t.Fatal(err)
	}
	ev := c.Events[0]
	// 9:00 in July: daylight time, UTC-7.
	if want := time.Date(2026, 7, 15, 16, 0, 0, 0, time.UTC); !ev.Start.Equal(want) || ev.Zone != "" {
		t.Fatalf("start %v (want %v), zone %q", ev.Start.UTC(), want, ev.Zone)
	}
	if ev.End.Sub(ev.Start) != 15*time.Minute {
		t.Fatalf("end %v", ev.End)
	}
	if ev.Repeat != "every 2 weeks on Mon, Wed, until 31 Mar 2027" {
		t.Fatalf("repeat %q", ev.Repeat)
	}
	// The same zone in January: standard time, UTC-8.
	z := readZones(c.root)["Pacific Standard Time (Custom)"]
	if off, _ := z.offsetAt(civil{2027, 1, 10, 9, 0, 0}); off != -8*3600 {
		t.Fatalf("January offset %d", off)
	}
	if off, _ := z.offsetAt(civil{2027, 3, 14, 3, 0, 0}); off != -7*3600 { // after the 2nd Sunday of March
		t.Fatalf("March offset %d", off)
	}
	if off, _ := z.offsetAt(civil{2027, 3, 13, 12, 0, 0}); off != -8*3600 {
		t.Fatalf("offset the day before %d", off)
	}
}

func TestReadTimes(t *testing.T) {
	cal := func(lines ...string) *Event {
		t.Helper()
		data := "BEGIN:VCALENDAR\nBEGIN:VEVENT\nUID:x\n" + strings.Join(lines, "\n") + "\nEND:VEVENT\nEND:VCALENDAR\n"
		c, err := Read([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		return c.Events[0]
	}
	ev := cal("DTSTART;VALUE=DATE:20261231", "DTEND;VALUE=DATE:20270102")
	if !ev.AllDay || ev.Start.Day() != 31 || ev.End.Day() != 2 {
		t.Fatalf("all day: %+v", ev)
	}
	ev = cal("DTSTART:20261231T230000Z", "DURATION:PT1H30M")
	if !ev.Start.Equal(time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)) || ev.End.Sub(ev.Start) != 90*time.Minute || ev.Floating {
		t.Fatalf("utc: %+v", ev)
	}
	ev = cal("DTSTART:20261231T230000")
	if !ev.Floating || ev.Start.Location() != time.Local {
		t.Fatalf("floating: %+v", ev)
	}
	ev = cal("DTSTART;TZID=/mozilla.org/20050126_1/Europe/Berlin:20260601T120000")
	if !ev.Start.Equal(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("mozilla zone: %v", ev.Start.UTC())
	}
	ev = cal("DTSTART;TZID=Tokyo Standard Time:20260601T120000") // no VTIMEZONE: the Windows name
	if !ev.Start.Equal(time.Date(2026, 6, 1, 3, 0, 0, 0, time.UTC)) {
		t.Fatalf("windows zone: %v", ev.Start.UTC())
	}
	ev = cal("DTSTART;TZID=Mars/Olympus:20260601T120000")
	if ev.Zone != "Mars/Olympus" || !ev.Start.Equal(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("unknown zone: %q %v", ev.Zone, ev.Start)
	}
	ev = cal("DTSTART:2026", "DTEND:x")
	if !ev.Start.IsZero() {
		t.Fatalf("broken time: %v", ev.Start)
	}
}

func TestReply(t *testing.T) {
	c, err := Read([]byte(googleInvite))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 25, 8, 0, 0, 0, time.UTC)
	raw, err := c.Reply(c.Events[0], "You", "you@neopine.example", Accepted, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(strings.TrimSuffix(string(raw), "\r\n"), "\r\n") {
		if len(l) > 75 {
			t.Errorf("line over 75 bytes: %q", l)
		}
	}
	back, err := Read(raw)
	if err != nil {
		t.Fatalf("%v\n%s", err, raw)
	}
	ev := back.Events[0]
	if back.Method != "REPLY" || ev.UID != "abc123@google.com" || ev.Sequence != 2 || ev.Summary != "Planning meeting" {
		t.Fatalf("%+v\n%s", ev, raw)
	}
	if len(ev.Attendees) != 1 || ev.Attendees[0].PartStat != Accepted || ev.Attendees[0].Email != "you@neopine.example" || ev.Attendees[0].RSVP {
		t.Fatalf("attendees %+v\n%s", ev.Attendees, raw)
	}
	if ev.Organizer.Email != "bob@example.org" || !ev.Start.Equal(c.Events[0].Start) {
		t.Fatalf("organizer %+v, start %v\n%s", ev.Organizer, ev.Start, raw)
	}
	if !strings.Contains(string(raw), "BEGIN:VTIMEZONE\r\nTZID:Europe/Warsaw") || !strings.Contains(string(raw), "DTSTAMP:20261225T080000Z") {
		t.Fatalf("no zone or stamp:\n%s", raw)
	}
	// An attendee the invitation does not name: the address and the name.
	raw, err = c.Reply(c.Events[0], "Other Me", "other@neopine.example", Declined, now)
	if err != nil {
		t.Fatal(err)
	}
	back, _ = Read(raw)
	if a := back.Events[0].Attendees; len(a) != 1 || a[0].Name != "Other Me" || a[0].PartStat != Declined {
		t.Fatalf("%+v", a)
	}
	if _, err := c.Reply(c.Events[0], "", "bad address", Accepted, now); err == nil {
		t.Fatal("a reply from a bad address")
	}
	if _, err := c.Reply(c.Events[0], "", "you@neopine.example", "MAYBE", now); err == nil {
		t.Fatal("a reply with a bad answer")
	}
}

func TestHostile(t *testing.T) {
	for name, data := range map[string]string{
		"big":       strings.Repeat("X", MaxSize+1),
		"deep":      "BEGIN:VCALENDAR\n" + strings.Repeat("BEGIN:X\n", 20),
		"many":      "BEGIN:VCALENDAR\n" + strings.Repeat("BEGIN:VEVENT\nEND:VEVENT\n", maxComponents),
		"no begin":  "UID:x\n",
		"other":     "BEGIN:VCARD\nEND:VCARD\n",
		"no events": "BEGIN:VCALENDAR\nEND:VCALENDAR\n",
	} {
		if _, err := Read([]byte(data)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// Broken lines are skipped, the rest is read.
	c, err := Read([]byte("BEGIN:VCALENDAR\nBEGIN:VEVENT\nno colon here\nX;A=\"open:1\nUID:ok\nSUMMARY:Hi\nEND:VEVENT\n"))
	if err != nil || c.Events[0].UID != "ok" || c.Events[0].Summary != "Hi" {
		t.Fatalf("%v %+v", err, c)
	}
}

func FuzzRead(f *testing.F) {
	f.Add([]byte(googleInvite))
	f.Add([]byte(outlookInvite))
	f.Fuzz(func(t *testing.T, data []byte) {
		c, err := Read(data)
		if err != nil {
			return
		}
		for _, ev := range c.Events {
			_ = ev.Organizer.Who()
			raw, err := c.Reply(ev, "N", "n@example.org", Tentative, time.Unix(0, 0))
			if err != nil {
				continue
			}
			back, err := Read(raw)
			if err != nil {
				t.Fatalf("the reply does not read back: %v\n%q", err, raw)
			}
			if back.Events[0].UID != ev.UID {
				t.Fatalf("UID %q, want %q", back.Events[0].UID, ev.UID)
			}
		}
	})
}
