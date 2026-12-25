package msg

import (
	"strings"

	"github.com/tenox7/neopine/internal/ical"
)

// IsCalendar tells whether a part is calendar data (an invitation, its
// answer, a cancel): text/calendar, application/ics, or a name that ends
// in .ics.
func IsCalendar(p *Part) bool {
	switch p.Type {
	case "text/calendar", "application/ics", "text/x-vcalendar":
		return true
	}
	return strings.HasSuffix(strings.ToLower(p.Name()), ".ics")
}

// Calendar returns the first calendar part of the message that reads,
// and what it holds; nil when there is none.
func (p *Parsed) Calendar() (*Part, *ical.Calendar) {
	for _, part := range p.Parts {
		if !IsCalendar(part) || len(part.Body) > ical.MaxSize {
			continue
		}
		if c, err := ical.Read(part.Body); err == nil {
			return part, c
		}
	}
	return nil, nil
}

// CleanLine makes text from mail safe for one line of the screen: no
// control characters, escapes or line ends.
func CleanLine(s string) string { return cleanLine(s) }
