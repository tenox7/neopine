package backup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Size writes a number of bytes for people.
func Size(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	}
	return count(int(n), "byte", "bytes")
}

// Counting tells how far the count pass is.
func (t Total) Counting() string {
	return fmt.Sprintf("Counting: %s, %s", count(t.Folders, "folder", "folders"), count(t.Messages, "message", "messages"))
}

// Counted tells what the count pass found, in one line.
func (t Total) Counted() string {
	s := fmt.Sprintf("Counted %s in %s: ", count(t.Messages, "message", "messages"), count(t.Folders, "folder", "folders"))
	if t.Todo <= 0 {
		return s + "nothing to read"
	}
	return s + fmt.Sprintf("%d to read", t.Todo)
}

// Percent is how much of the work is done, 0 to 100. It is 100 only
// when all is done.
func (t Total) Percent() int {
	switch {
	case t.Todo <= 0 || t.Done <= 0:
		return 0
	case t.Done >= t.Todo:
		return 100
	}
	return min(99, int(int64(t.Done)*100/int64(t.Todo)))
}

// Rate is the speed so far, in messages a second; 0 = not known yet.
func (t Total) Rate() float64 {
	if t.Done <= 0 || t.Elapsed < rateAfter {
		return 0
	}
	return float64(t.Done) / t.Elapsed.Seconds()
}

// rateAfter: the speed of the first moments says little.
const rateAfter = 3 * time.Second

// Left is the time the rest takes at the speed so far. ok is false when
// the speed is not known yet.
func (t Total) Left() (d time.Duration, ok bool) {
	rate := t.Rate()
	if rate <= 0 || t.Done >= t.Todo {
		return 0, false
	}
	secs := float64(t.Todo-t.Done) / rate
	if secs > 1000*3600 {
		return 0, false
	}
	return time.Duration(secs * float64(time.Second)), true
}

// Line is the progress of the reading in words: how many messages, the
// speed, and the time left.
func (t Total) Line() string {
	s := fmt.Sprintf("%d of %s", t.Done, count(t.Todo, "message", "messages"))
	if rate := t.Rate(); rate > 0 {
		s += ", " + rateText(rate, " a second", " a minute")
	}
	if d, ok := t.Left(); ok {
		s += ", about " + Left(d) + " left"
	}
	return s
}

// Short is Line in few columns, for the one line of a terminal:
// "120/4000  52/s  1 min left".
func (t Total) Short() string {
	s := fmt.Sprintf("%d/%d", t.Done, t.Todo)
	if rate := t.Rate(); rate > 0 {
		s += "  " + rateText(rate, "/s", "/min")
	}
	if d, ok := t.Left(); ok {
		s += "  " + Left(d) + " left"
	}
	return s
}

// rateText writes a speed: in messages a second, or a minute when it is
// less than one a second.
func rateText(perSec float64, sec, minute string) string {
	// One decimal under 10, none from 10 on ("10.0" is never written).
	num := func(v float64) string {
		if v >= 9.95 {
			return fmt.Sprintf("%.0f", v)
		}
		return fmt.Sprintf("%.1f", v)
	}
	if perSec >= 0.995 {
		return num(perSec) + sec
	}
	return num(perSec*60) + minute
}

// Left writes a time that is left for people: "40 s", "12 min", "3 h 05 min".
func Left(d time.Duration) string {
	secs := int((d + time.Second/2) / time.Second)
	switch {
	case secs < 60:
		return fmt.Sprintf("%d s", max(1, secs))
	case secs < 3600:
		return fmt.Sprintf("%d min", (secs+30)/60)
	}
	mins := (secs + 30) / 60
	return fmt.Sprintf("%d h %02d min", mins/60, mins%60)
}

// Bar draws how much of the work is done as a line of width cells: full
// for the part that is done, empty for the rest.
func (t Total) Bar(width int, full, empty string) string {
	if width <= 0 {
		return ""
	}
	n := 0
	if t.Todo > 0 && t.Done > 0 {
		n = int(int64(min(t.Done, t.Todo)) * int64(width) / int64(t.Todo))
	}
	return strings.Repeat(full, n) + strings.Repeat(empty, width-n)
}

// Line is the result of a run in one line. err is what Run returned.
func (r *Result) Line(err error) string {
	did := fmt.Sprintf("%s (%s) in %s, format %s. Read: %s in %s of %s.",
		count(r.New, "new message", "new messages"), Size(r.Bytes), r.Dir, r.Format,
		count(r.Messages, "message", "messages"), count(r.Folders, "folder", "folders"), count(r.Accounts, "account", "accounts"))
	switch {
	case err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)):
		return "Backup stopped: " + did + " Run it again to go on."
	case err != nil:
		return fmt.Sprintf("Backup stopped (%v): %s", err, did)
	case len(r.Problems) > 0:
		return fmt.Sprintf("Backup NOT complete, %s: %s", count(r.Errors, "error", "errors"), did)
	}
	return "Backup done: " + did
}

// Line is the result of a check in one line.
func (c *Check) Line() string {
	did := fmt.Sprintf("%s in %s of %s in %s, format %s",
		count(c.Copies, "message", "messages"), count(c.Folders, "folder", "folders"), count(c.Accounts, "account", "accounts"), c.Dir, c.Format)
	extra := ""
	if c.Extra > 0 {
		extra = fmt.Sprintf(" (%s more than the backup wrote: the next backup counts them)", count(c.Extra, "message", "messages"))
	}
	if c.OK() {
		return "Backup good: " + did + "." + extra
	}
	return fmt.Sprintf("Backup NOT good: %d missing, %d changed, of %s.%s A full backup gets them again.", c.Missing, c.Changed, did, extra)
}

// Line tells about the last run in a few words.
func (l *LastRun) Line() string {
	what := count(l.New, "new message", "new messages")
	switch l.Status {
	case "stopped":
		what += ", stopped before the end"
	case "errors":
		what += ", " + count(l.Errors, "error", "errors")
	}
	return l.Time.Local().Format("2006-01-02 15:04") + ": " + what
}
