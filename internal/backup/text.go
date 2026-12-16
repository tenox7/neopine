package backup

import (
	"context"
	"errors"
	"fmt"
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
