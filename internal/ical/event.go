package ical

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// maxEvents: the events of one calendar that are read.
const maxEvents = 100

// Calendar is the calendar data of a mail.
type Calendar struct {
	Method string // REQUEST (an invitation), CANCEL, REPLY, PUBLISH, ...; upper case
	Events []*Event
	root   *Component
}

// Event is a VEVENT.
type Event struct {
	UID      string
	Sequence int
	Summary  string
	Location string
	Status   string // CONFIRMED, TENTATIVE, CANCELLED; upper case
	Start    time.Time
	End      time.Time // zero when the event names none
	AllDay   bool      // Start and End are days (End is the day after)
	Floating bool      // no zone: the time is the reader's own
	Zone     string    // a TZID NeoPine does not know: the times are taken as UTC
	Repeat   string    // the RRULE in words; "" = once
	// Instance: the event is one time of a repeated event
	// (RECURRENCE-ID).
	Instance  bool
	Organizer *Person
	Attendees []Person
	comp      *Component
}

// Person is an ORGANIZER or ATTENDEE.
type Person struct {
	Name     string
	Email    string // "" when the value is not a mailto: address
	PartStat string // NEEDS-ACTION, ACCEPTED, TENTATIVE, DECLINED, DELEGATED; upper case
	Role     string
	RSVP     bool // the organizer asks for an answer
	prop     *Prop
}

// Read reads the calendar data of a mail.
func Read(data []byte) (*Calendar, error) {
	root, err := Parse(data)
	if err != nil {
		return nil, err
	}
	c := &Calendar{Method: strings.ToUpper(strings.TrimSpace(root.Prop("METHOD").Text())), root: root}
	zones := readZones(root)
	for _, sub := range root.Subs {
		if sub.Name != "VEVENT" {
			continue
		}
		if len(c.Events) == maxEvents {
			break
		}
		c.Events = append(c.Events, readEvent(sub, zones))
	}
	if len(c.Events) == 0 {
		return nil, errors.New("no event in the calendar data")
	}
	return c, nil
}

func readEvent(sub *Component, zones map[string]*zone) *Event {
	ev := &Event{
		UID:      sub.Prop("UID").Text(),
		Summary:  sub.Prop("SUMMARY").Text(),
		Location: sub.Prop("LOCATION").Text(),
		Status:   strings.ToUpper(strings.TrimSpace(sub.Prop("STATUS").Text())),
		Instance: sub.Prop("RECURRENCE-ID") != nil,
		comp:     sub,
	}
	ev.Sequence, _ = strconv.Atoi(strings.TrimSpace(sub.Prop("SEQUENCE").Text()))
	var ok bool
	if ev.Start, ev.AllDay, ok = readTime(sub.Prop("DTSTART"), zones, &ev.Zone); ok {
		ev.Floating = isFloating(sub.Prop("DTSTART"))
		if end, _, ok := readTime(sub.Prop("DTEND"), zones, &ev.Zone); ok && !end.Before(ev.Start) {
			ev.End = end
		} else if d, ok := parseDuration(sub.Prop("DURATION").Text()); ok && d >= 0 {
			ev.End = ev.Start.Add(d)
		} else if ev.AllDay {
			ev.End = ev.Start.AddDate(0, 0, 1)
		}
	}
	if rr := sub.Prop("RRULE"); rr != nil {
		ev.Repeat = repeatText(rr.Value)
	}
	if o := sub.Prop("ORGANIZER"); o != nil {
		p := person(o)
		ev.Organizer = &p
	}
	for _, at := range sub.All("ATTENDEE") {
		if len(ev.Attendees) == maxProps {
			break
		}
		ev.Attendees = append(ev.Attendees, person(at))
	}
	return ev
}

func person(p *Prop) Person {
	out := Person{Name: strings.TrimSpace(p.Params["CN"]), PartStat: strings.ToUpper(p.Params["PARTSTAT"]),
		Role: strings.ToUpper(p.Params["ROLE"]), RSVP: strings.EqualFold(p.Params["RSVP"], "TRUE"), prop: p}
	if out.PartStat == "" {
		out.PartStat = "NEEDS-ACTION"
	}
	v := strings.TrimSpace(p.Value)
	if len(v) > 7 && strings.EqualFold(v[:7], "mailto:") {
		out.Email = strings.TrimSpace(v[7:])
	}
	if strings.ContainsAny(out.Email, " <>\",;:") || !strings.Contains(out.Email, "@") {
		out.Email = ""
	}
	return out
}

// Who names a person: the name and the address, or one of them.
func (p *Person) Who() string {
	switch {
	case p == nil:
		return ""
	case p.Name != "" && p.Email != "" && !strings.EqualFold(p.Name, p.Email):
		return p.Name + " <" + p.Email + ">"
	case p.Name != "":
		return p.Name
	}
	return p.Email
}

// Attendee returns the attendee with the address, or nil.
func (e *Event) Attendee(email string) *Person {
	for i := range e.Attendees {
		if e.Attendees[i].Email != "" && strings.EqualFold(e.Attendees[i].Email, email) {
			return &e.Attendees[i]
		}
	}
	return nil
}

func isFloating(p *Prop) bool {
	v := strings.TrimSpace(p.Value)
	return p.Params["TZID"] == "" && !strings.HasSuffix(strings.ToUpper(v), "Z") && len(v) > 8
}

// readTime reads DTSTART or DTEND. zone gets a TZID NeoPine does not
// know.
func readTime(p *Prop, zones map[string]*zone, unknown *string) (t time.Time, allDay, ok bool) {
	if p == nil {
		return time.Time{}, false, false
	}
	c, utc, ok := parseCivil(p.Value)
	if !ok {
		return time.Time{}, false, false
	}
	v := strings.TrimSpace(p.Value)
	if len(v) == 8 || strings.EqualFold(p.Params["VALUE"], "DATE") {
		return time.Date(c.y, c.mo, c.d, 0, 0, 0, 0, time.Local), true, true
	}
	switch id := p.Params["TZID"]; {
	case utc:
		return c.in(time.UTC), false, true
	case id != "":
		at, known := location(id, zones)
		if !known && *unknown == "" {
			*unknown = id
		}
		return at(c), false, true
	}
	return c.in(time.Local), false, true // floating: the reader's own time
}

// parseCivil reads 20261230, 20261230T100000 or 20261230T100000Z.
func parseCivil(v string) (c civil, utc, ok bool) {
	v = strings.TrimSpace(v)
	if strings.HasSuffix(v, "Z") || strings.HasSuffix(v, "z") {
		utc, v = true, v[:len(v)-1]
	}
	num := func(s string, lo, hi int) (int, bool) {
		n, err := strconv.Atoi(s)
		return n, err == nil && n >= lo && n <= hi && !strings.ContainsAny(s, "+- ")
	}
	if len(v) != 8 && len(v) != 15 {
		return civil{}, false, false
	}
	var oks [6]bool
	var mo int
	c.y, oks[0] = num(v[0:4], 1, 9999)
	mo, oks[1] = num(v[4:6], 1, 12)
	c.mo = time.Month(mo)
	c.d, oks[2] = num(v[6:8], 1, 31)
	oks[3], oks[4], oks[5] = true, true, true
	if len(v) == 15 {
		if v[8] != 'T' && v[8] != 't' {
			return civil{}, false, false
		}
		c.h, oks[3] = num(v[9:11], 0, 23)
		c.mi, oks[4] = num(v[11:13], 0, 59)
		c.sec, oks[5] = num(v[13:15], 0, 60)
	}
	for _, o := range oks {
		if !o {
			return civil{}, false, false
		}
	}
	return c, utc, true
}

// parseDuration reads an RFC 5545 duration: P1D, PT1H30M, P2W, -PT15M.
func parseDuration(v string) (time.Duration, bool) {
	v = strings.ToUpper(strings.TrimSpace(v))
	neg := strings.HasPrefix(v, "-")
	v = strings.TrimLeft(v, "+-")
	if !strings.HasPrefix(v, "P") || len(v) < 3 || len(v) > 40 {
		return 0, false
	}
	var d time.Duration
	inTime, n, have := false, 0, false
	for _, r := range v[1:] {
		switch {
		case r >= '0' && r <= '9':
			if n > 100000 {
				return 0, false
			}
			n, have = n*10+int(r-'0'), true
		case r == 'T':
			inTime = true
		default:
			if !have {
				return 0, false
			}
			unit := map[rune]time.Duration{'W': 7 * 24 * time.Hour, 'D': 24 * time.Hour}
			if inTime {
				unit = map[rune]time.Duration{'H': time.Hour, 'M': time.Minute, 'S': time.Second}
			}
			u, ok := unit[r]
			if !ok {
				return 0, false
			}
			d += time.Duration(n) * u
			n, have = 0, false
		}
	}
	if have {
		return 0, false
	}
	if neg {
		d = -d
	}
	return d, true
}

// repeatText says an RRULE in words: "every week on Mon, Wed, 10 times".
func repeatText(v string) string {
	parts := ruleParts(v)
	unit := map[string]string{"DAILY": "day", "WEEKLY": "week", "MONTHLY": "month", "YEARLY": "year", "HOURLY": "hour", "MINUTELY": "minute", "SECONDLY": "second"}[parts["FREQ"]]
	if unit == "" {
		return "repeats"
	}
	text := "every " + unit
	if n, err := strconv.Atoi(parts["INTERVAL"]); err == nil && n > 1 && n < 1000 {
		text = fmt.Sprintf("every %d %ss", n, unit)
	}
	if days := parts["BYDAY"]; days != "" && len(days) < 100 {
		var names []string
		for _, d := range strings.Split(days, ",") {
			d = strings.TrimLeft(d, "+-0123456789")
			if wd, ok := weekdays[d]; ok {
				names = append(names, wd.String()[:3])
			}
		}
		if len(names) > 0 {
			text += " on " + strings.Join(names, ", ")
		}
	}
	if n, err := strconv.Atoi(parts["COUNT"]); err == nil && n > 0 && n < 100000 {
		text += fmt.Sprintf(", %d times", n)
	} else if c, _, ok := parseCivil(parts["UNTIL"]); ok {
		text += fmt.Sprintf(", until %d %s %d", c.d, c.mo.String()[:3], c.y)
	}
	return text
}
