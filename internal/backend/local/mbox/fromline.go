package mbox

import (
	"bytes"
	"regexp"
	"strings"
	"time"
)

// fromRE matches an mbox "From " line, in the forms c-client knows:
//
//	From user Wed Dec  2 05:53 1992
//	From user Wed Dec  2 05:53:22 PST 1992
//	From user Wed Dec  2 05:53:22 -0700 1992
//	From user Wed Dec  2 05:53:22 1992 -0700
//	From user Wed Dec  2 05:53:22 1992 remote from host
var fromRE = regexp.MustCompile(`^From (?:"[^"]*"|\S*)? *` +
	`((?:Mon|Tue|Wed|Thu|Fri|Sat|Sun),? +(?:Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) +\d{1,2} +\d{1,2}:\d\d(?::\d\d)?` +
	`(?: +(?:[A-Z]{1,5}|[+-]\d{4}))? +\d{4}(?: +(?:[A-Z]{1,5}|[+-]\d{4}))?)` +
	`(?: +remote from .*)? *\r?\n?$`)

// isFrom tells whether line starts a message in an mbox.
func isFrom(line []byte) bool {
	return bytes.HasPrefix(line, []byte("From ")) && fromRE.Match(line)
}

var fromLayouts = []string{
	"Mon Jan 2 15:04:05 2006",
	"Mon Jan 2 15:04 2006",
	"Mon Jan 2 15:04:05 MST 2006",
	"Mon Jan 2 15:04 MST 2006",
	"Mon Jan 2 15:04:05 -0700 2006",
	"Mon Jan 2 15:04 -0700 2006",
	"Mon Jan 2 15:04:05 2006 -0700",
	"Mon Jan 2 15:04 2006 -0700",
	"Mon Jan 2 15:04:05 2006 MST",
	"Mon Jan 2 15:04 2006 MST",
}

// fromDate reads the date of a "From " line; zero when it has none.
func fromDate(line []byte) time.Time {
	m := fromRE.FindSubmatch(line)
	if m == nil {
		return time.Time{}
	}
	s := strings.Join(strings.Fields(strings.Replace(string(m[1]), ",", " ", 1)), " ")
	for _, l := range fromLayouts {
		if t, err := time.ParseInLocation(l, s, time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}

// fromLine makes a "From " line: the envelope sender and the arrival time.
func fromLine(sender string, t time.Time) string {
	if sender == "" || strings.ContainsAny(sender, " \t\r\n") {
		sender = "MAILER-DAEMON"
	}
	return "From " + sender + " " + t.Format("Mon Jan _2 15:04:05 2006") + "\n"
}
