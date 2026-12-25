package ical

import (
	"errors"
	"strings"
	"time"
)

// The answers to an invitation (PARTSTAT of RFC 5545).
const (
	Accepted  = "ACCEPTED"
	Tentative = "TENTATIVE"
	Declined  = "DECLINED"
)

// Reply writes the answer of one attendee to an event of an invitation
// (METHOD:REPLY, RFC 5546 3.2.3): the event's UID, SEQUENCE,
// RECURRENCE-ID, times and ORGANIZER, and one ATTENDEE with the answer.
// The zones the event names go with it. name and email are the
// attendee: the line of the invitation with that address when there is
// one.
func (c *Calendar) Reply(ev *Event, name, email, partstat string, now time.Time) ([]byte, error) {
	switch partstat {
	case Accepted, Tentative, Declined:
	default:
		return nil, errors.New("not an answer: " + partstat)
	}
	if ev == nil || ev.comp == nil || ev.UID == "" {
		return nil, errors.New("the event has no UID: it cannot be answered")
	}
	if ev.Organizer == nil || ev.Organizer.Email == "" {
		return nil, errors.New("the invitation names no organizer to answer")
	}
	if strings.ContainsAny(email, " <>\",;:\r\n") || !strings.Contains(email, "@") {
		return nil, errors.New("not an address: " + email)
	}
	var b strings.Builder
	line := func(s string) { fold(&b, s) }
	line("BEGIN:VCALENDAR")
	line("VERSION:2.0")
	line("PRODID:-//NeoPine//NeoPine//EN")
	line("METHOD:REPLY")
	// The zones the copied times name (RFC 5545 3.6.5).
	ids := map[string]bool{}
	for _, n := range []string{"DTSTART", "DTEND", "RECURRENCE-ID"} {
		if p := ev.comp.Prop(n); p != nil && p.Params["TZID"] != "" {
			ids[p.Params["TZID"]] = true
		}
	}
	for _, z := range c.root.Subs {
		if z.Name == "VTIMEZONE" && ids[z.Prop("TZID").Text()] {
			writeComponent(&b, z, 0)
		}
	}
	line("BEGIN:VEVENT")
	for _, n := range []string{"UID", "SEQUENCE", "RECURRENCE-ID", "DTSTART", "DTEND", "DURATION", "SUMMARY"} {
		if p := ev.comp.Prop(n); p != nil {
			writeProp(&b, p)
		}
	}
	line("DTSTAMP:" + now.UTC().Format("20060102T150405Z"))
	writeProp(&b, ev.Organizer.prop)
	at := &Prop{Name: "ATTENDEE", Params: map[string]string{}, Value: "mailto:" + email}
	if me := ev.Attendee(email); me != nil {
		for k, v := range me.prop.Params {
			at.Params[k] = v
		}
		at.Value = me.prop.Value
	}
	delete(at.Params, "RSVP")
	at.Params["PARTSTAT"] = partstat
	if at.Params["CN"] == "" && name != "" {
		at.Params["CN"] = name
	}
	writeProp(&b, at, "PARTSTAT", "CN")
	line("END:VEVENT")
	line("END:VCALENDAR")
	return []byte(b.String()), nil
}

// writeComponent writes a component as it was read.
func writeComponent(b *strings.Builder, c *Component, depth int) {
	if depth >= maxDepth {
		return
	}
	fold(b, "BEGIN:"+c.Name)
	for _, p := range c.Props {
		writeProp(b, p)
	}
	for _, s := range c.Subs {
		writeComponent(b, s, depth+1)
	}
	fold(b, "END:"+c.Name)
}

// AnswerWord is the word of an answer, for a subject line and the screen.
func AnswerWord(partstat string) string {
	switch partstat {
	case Accepted:
		return "Accepted"
	case Tentative:
		return "Maybe"
	case Declined:
		return "Declined"
	case "DELEGATED":
		return "Delegated"
	case "NEEDS-ACTION", "":
		return "Not answered"
	}
	return strings.ToUpper(partstat[:1]) + strings.ToLower(partstat[1:])
}
