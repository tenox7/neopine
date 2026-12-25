package ical

import (
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // Windows and Plan 9 have no zone files of their own
)

// A time with TZID=X: X is an IANA name (Google, Apple), a Windows name
// (Outlook), or a name the data defines in a VTIMEZONE. The order:
// the IANA name, the VTIMEZONE, the Windows name. A zone NeoPine cannot
// read gives UTC, and the event says so (Event.Zone).

// civil is a wall time with no zone.
type civil struct {
	y             int
	mo            time.Month
	d, h, mi, sec int
}

func (c civil) in(loc *time.Location) time.Time {
	return time.Date(c.y, c.mo, c.d, c.h, c.mi, c.sec, 0, loc)
}

// less compares two wall times.
func (c civil) less(o civil) bool {
	return c.in(time.UTC).Before(o.in(time.UTC))
}

// zone is a VTIMEZONE.
type zone struct {
	rules []zoneRule
}

// zoneRule is a STANDARD or DAYLIGHT part: from its start on, the
// offset is to.
type zoneRule struct {
	start    civil
	from, to int // seconds east of UTC
	name     string
	// yearly: RRULE:FREQ=YEARLY;BYMONTH=m;BYDAY=nDD (n < 0: from the end).
	yearly bool
	month  time.Month
	nth    int
	day    time.Weekday
	until  int // the last year of the rule; 0 = none
	rdates []civil
}

var weekdays = map[string]time.Weekday{"SU": time.Sunday, "MO": time.Monday, "TU": time.Tuesday, "WE": time.Wednesday, "TH": time.Thursday, "FR": time.Friday, "SA": time.Saturday}

// readZones reads the VTIMEZONEs of a calendar, by TZID.
func readZones(root *Component) map[string]*zone {
	out := map[string]*zone{}
	for _, c := range root.Subs {
		if c.Name != "VTIMEZONE" {
			continue
		}
		id := c.Prop("TZID").Text()
		if id == "" {
			continue
		}
		z := &zone{}
		for _, r := range c.Subs {
			if r.Name != "STANDARD" && r.Name != "DAYLIGHT" {
				continue
			}
			start, _, ok := parseCivil(r.Prop("DTSTART").Text())
			from, ok1 := parseOffset(r.Prop("TZOFFSETFROM").Text())
			to, ok2 := parseOffset(r.Prop("TZOFFSETTO").Text())
			if !ok || !ok2 {
				continue
			}
			if !ok1 {
				from = to
			}
			zr := zoneRule{start: start, from: from, to: to, name: r.Prop("TZNAME").Text()}
			if rr := r.Prop("RRULE"); rr != nil {
				zr.readRule(rr.Value)
			}
			for _, rd := range r.All("RDATE") {
				for _, v := range strings.Split(rd.Value, ",") {
					if c, _, ok := parseCivil(v); ok {
						zr.rdates = append(zr.rdates, c)
					}
				}
			}
			if len(z.rules) < 50 {
				z.rules = append(z.rules, zr)
			}
		}
		if len(z.rules) > 0 {
			out[id] = z
		}
	}
	return out
}

func (zr *zoneRule) readRule(v string) {
	parts := ruleParts(v)
	if parts["FREQ"] != "YEARLY" {
		return
	}
	m, err := strconv.Atoi(parts["BYMONTH"])
	if err != nil || m < 1 || m > 12 {
		return
	}
	day := parts["BYDAY"]
	if len(day) < 2 {
		return
	}
	wd, ok := weekdays[day[len(day)-2:]]
	if !ok {
		return
	}
	nth := 1
	if n := day[:len(day)-2]; n != "" {
		if nth, err = strconv.Atoi(n); err != nil || nth == 0 || nth < -5 || nth > 5 {
			return
		}
	}
	zr.yearly, zr.month, zr.nth, zr.day = true, time.Month(m), nth, wd
	if u := parts["UNTIL"]; len(u) >= 4 {
		zr.until, _ = strconv.Atoi(u[:4])
	}
}

// ruleParts splits an RRULE value: FREQ=WEEKLY;COUNT=3.
func ruleParts(v string) map[string]string {
	out := map[string]string{}
	for _, kv := range strings.Split(v, ";") {
		if k, val, ok := strings.Cut(kv, "="); ok {
			out[strings.ToUpper(strings.TrimSpace(k))] = strings.ToUpper(strings.TrimSpace(val))
		}
	}
	return out
}

// onsetIn returns when the rule starts in year y, as a wall time.
func (zr *zoneRule) onsetIn(y int) (civil, bool) {
	if !zr.yearly || y < zr.start.y || (zr.until != 0 && y > zr.until) {
		return civil{}, false
	}
	var d int
	if zr.nth > 0 {
		first := time.Date(y, zr.month, 1, 0, 0, 0, 0, time.UTC)
		d = 1 + (int(zr.day)-int(first.Weekday())+7)%7 + 7*(zr.nth-1)
	} else {
		last := time.Date(y, zr.month+1, 0, 0, 0, 0, 0, time.UTC)
		d = last.Day() - (int(last.Weekday())-int(zr.day)+7)%7 + 7*(zr.nth+1)
	}
	if d < 1 || d > time.Date(y, zr.month+1, 0, 0, 0, 0, 0, time.UTC).Day() {
		return civil{}, false
	}
	return civil{y, zr.month, d, zr.start.h, zr.start.mi, zr.start.sec}, true
}

// offsetAt returns the offset of the zone at a wall time: the rule that
// started last before it.
func (z *zone) offsetAt(c civil) (int, string) {
	var best *zoneRule
	var bestAt civil
	consider := func(zr *zoneRule, at civil) {
		if c.less(at) {
			return
		}
		if best == nil || bestAt.less(at) {
			best, bestAt = zr, at
		}
	}
	for i := range z.rules {
		zr := &z.rules[i]
		consider(zr, zr.start)
		for _, rd := range zr.rdates {
			consider(zr, rd)
		}
		for y := c.y - 1; y <= c.y; y++ {
			if at, ok := zr.onsetIn(y); ok {
				consider(zr, at)
			}
		}
	}
	if best == nil {
		// Before every rule: the offset before the first one.
		first := &z.rules[0]
		for i := range z.rules {
			if z.rules[i].start.less(first.start) {
				first = &z.rules[i]
			}
		}
		return first.from, ""
	}
	return best.to, best.name
}

// parseOffset reads +HHMM or -HHMMSS.
func parseOffset(v string) (int, bool) {
	v = strings.TrimSpace(v)
	if len(v) != 5 && len(v) != 7 || (v[0] != '+' && v[0] != '-') {
		return 0, false
	}
	n := 0
	for i, part := range []string{v[1:3], v[3:5], v[5:]} {
		if part == "" {
			continue
		}
		x, err := strconv.Atoi(part)
		if err != nil || x < 0 || x > 59 {
			return 0, false
		}
		n += x * []int{3600, 60, 1}[i]
	}
	if n > 18*3600 {
		return 0, false
	}
	if v[0] == '-' {
		n = -n
	}
	return n, true
}

// location finds a zone by its TZID. ok is false when NeoPine does not
// know it.
func location(id string, zones map[string]*zone) (func(civil) time.Time, bool) {
	if loc := ianaZone(id); loc != nil {
		return func(c civil) time.Time { return c.in(loc) }, true
	}
	if z := zones[id]; z != nil {
		return func(c civil) time.Time {
			off, name := z.offsetAt(c)
			if name == "" {
				name = id
			}
			return c.in(time.FixedZone(name, off))
		}, true
	}
	if loc := ianaZone(windowsZones[strings.TrimSpace(id)]); loc != nil {
		return func(c civil) time.Time { return c.in(loc) }, true
	}
	return func(c civil) time.Time { return c.in(time.UTC) }, false
}

// ianaZone loads an IANA zone by name, also from an old Mozilla TZID
// ("/mozilla.org/20050126_1/Europe/Berlin").
func ianaZone(id string) *time.Location {
	id = strings.Trim(strings.TrimSpace(id), `"/`)
	if id == "" || strings.EqualFold(id, "local") || len(id) > 100 || strings.Contains(id, "..") {
		return nil
	}
	parts := strings.Split(id, "/")
	for k := range parts {
		name := strings.Join(parts[k:], "/")
		if !strings.Contains(name, "/") && name != "UTC" && name != "GMT" {
			break
		}
		if loc, err := time.LoadLocation(name); err == nil {
			return loc
		}
	}
	return nil
}

// windowsZones: Outlook's names of the common zones, to IANA names (from
// the CLDR table windowsZones, territory 001).
var windowsZones = map[string]string{
	"Dateline Standard Time":          "Etc/GMT+12",
	"UTC-11":                          "Etc/GMT+11",
	"Hawaiian Standard Time":          "Pacific/Honolulu",
	"Alaskan Standard Time":           "America/Anchorage",
	"Pacific Standard Time":           "America/Los_Angeles",
	"US Mountain Standard Time":       "America/Phoenix",
	"Mountain Standard Time":          "America/Denver",
	"Central Standard Time":           "America/Chicago",
	"Central Standard Time (Mexico)":  "America/Mexico_City",
	"Canada Central Standard Time":    "America/Regina",
	"Central America Standard Time":   "America/Guatemala",
	"SA Pacific Standard Time":        "America/Bogota",
	"Eastern Standard Time":           "America/New_York",
	"US Eastern Standard Time":        "America/Indiana/Indianapolis",
	"Atlantic Standard Time":          "America/Halifax",
	"Newfoundland Standard Time":      "America/St_Johns",
	"E. South America Standard Time":  "America/Sao_Paulo",
	"Argentina Standard Time":         "America/Argentina/Buenos_Aires",
	"Pacific SA Standard Time":        "America/Santiago",
	"UTC":                             "Etc/UTC",
	"GMT Standard Time":               "Europe/London",
	"Greenwich Standard Time":         "Atlantic/Reykjavik",
	"W. Europe Standard Time":         "Europe/Berlin",
	"Central Europe Standard Time":    "Europe/Budapest",
	"Central European Standard Time":  "Europe/Warsaw",
	"Romance Standard Time":           "Europe/Paris",
	"GTB Standard Time":               "Europe/Bucharest",
	"FLE Standard Time":               "Europe/Kiev",
	"E. Europe Standard Time":         "Europe/Chisinau",
	"Turkey Standard Time":            "Europe/Istanbul",
	"Russian Standard Time":           "Europe/Moscow",
	"Israel Standard Time":            "Asia/Jerusalem",
	"Egypt Standard Time":             "Africa/Cairo",
	"South Africa Standard Time":      "Africa/Johannesburg",
	"Arab Standard Time":              "Asia/Riyadh",
	"Arabian Standard Time":           "Asia/Dubai",
	"Iran Standard Time":              "Asia/Tehran",
	"Pakistan Standard Time":          "Asia/Karachi",
	"India Standard Time":             "Asia/Kolkata",
	"Bangladesh Standard Time":        "Asia/Dhaka",
	"SE Asia Standard Time":           "Asia/Bangkok",
	"China Standard Time":             "Asia/Shanghai",
	"Singapore Standard Time":         "Asia/Singapore",
	"Taipei Standard Time":            "Asia/Taipei",
	"Tokyo Standard Time":             "Asia/Tokyo",
	"Korea Standard Time":             "Asia/Seoul",
	"W. Australia Standard Time":      "Australia/Perth",
	"Cen. Australia Standard Time":    "Australia/Adelaide",
	"E. Australia Standard Time":      "Australia/Brisbane",
	"AUS Eastern Standard Time":       "Australia/Sydney",
	"New Zealand Standard Time":       "Pacific/Auckland",
	"Central Pacific Standard Time":   "Pacific/Guadalcanal",
	"Mid-Atlantic Standard Time":      "Etc/GMT+2",
	"Azores Standard Time":            "Atlantic/Azores",
	"Morocco Standard Time":           "Africa/Casablanca",
	"W. Central Africa Standard Time": "Africa/Lagos",
	"E. Africa Standard Time":         "Africa/Nairobi",
}
