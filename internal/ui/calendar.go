package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/ical"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// Calendar invitations. A message with calendar data (msg.Calendar)
// shows a box under its header: what, when (in the reader's own time),
// where, who. An invitation (METHOD:REQUEST) can be answered: > and
// Return on its part, or a click on the line under the box, ask Accept,
// Maybe or Decline, and a mail with the answer (METHOD:REPLY, RFC 6047)
// goes to the organizer, with a copy in Sent. NeoPine has no calendar:
// nothing else is kept. The answers of this session show in the box
// (App.answers); the next time the box shows what the invitation says.

type inviteDoneMsg struct {
	uid, answer, to string
	sent            bool
	err             error
}

// mainEvent is the event to show: the one that is not a single time of
// a repeated event, else the first.
func mainEvent(c *ical.Calendar) *ical.Event {
	for _, ev := range c.Events {
		if !ev.Instance {
			return ev
		}
	}
	return c.Events[0]
}

// inviteHead adds the box of the calendar data under the header.
func (s *ViewerScreen) inviteHead(a *App, w int) {
	_, c := s.c.parsed.Calendar()
	if c == nil {
		return
	}
	ev := mainEvent(c)
	clean := func(v string) string { return msg.Truncate(msg.CleanLine(v), max(10, w-10), "...") }
	title := "Event"
	switch {
	case c.Method == "CANCEL" || ev.Status == "CANCELLED":
		title = "Cancelled event"
	case c.Method == "REQUEST":
		title = "Invitation"
	case c.Method == "REPLY":
		title = "Answer to an invitation"
	}
	summary := ev.Summary
	if strings.TrimSpace(summary) == "" {
		summary = "(no title)"
	}
	rows := []string{clean(summary), "When:  " + whenText(ev)}
	if ev.Repeat != "" {
		rows = append(rows, "Repeats: "+ev.Repeat)
	}
	if ev.Location != "" {
		rows = append(rows, "Where: "+clean(ev.Location))
	}
	if ev.Zone != "" {
		rows = append(rows, clean(fmt.Sprintf("The time zone %q is not known: the times are UTC", ev.Zone)))
	}
	if o := ev.Organizer; o != nil && c.Method != "REPLY" {
		rows = append(rows, "From:  "+clean(o.Who()))
	}
	switch c.Method {
	case "REPLY":
		for i, p := range ev.Attendees {
			if i == 5 {
				rows = append(rows, fmt.Sprintf("and %d more", len(ev.Attendees)-5))
				break
			}
			rows = append(rows, clean(p.Who()+": "+ical.AnswerWord(p.PartStat)))
		}
	case "REQUEST":
		if n := len(ev.Attendees); n > 0 {
			rows = append(rows, plural2(n, "Guests: 1", "Guests: %d"))
		}
		if ev.Status != "CANCELLED" {
			rows = append(rows, clean("You:   "+s.yourAnswer(a, ev)))
		}
	}
	s.box(a, title, rows, w)
	if c.Method == "REQUEST" && ev.Status != "CANCELLED" {
		s.lines = append(s.lines, vline{kind: lkInvite, text: "  " + msg.Truncate("[ Invitation: > and Return answer it ]", max(10, w-3), "...")})
	}
	s.lines = append(s.lines, vline{kind: lkBody})
}

// yourAnswer says what the user answered: in this session, or what the
// invitation says.
func (s *ViewerScreen) yourAnswer(a *App, ev *ical.Event) string {
	if ans := a.answers[ev.UID]; ans != "" {
		return ical.AnswerWord(ans) + " (sent now)"
	}
	ac := a.writableFor(s.f.acct)
	if s.f.acct != nil && !s.f.acct.readOnly() {
		ac = s.f.acct
	}
	if ac == nil {
		return "not answered"
	}
	me := ev.Attendee(ac.Cfg.Email)
	if me == nil {
		return "not on the guest list (" + ac.Cfg.Email + ")"
	}
	if me.PartStat == "NEEDS-ACTION" {
		return "not answered yet"
	}
	return ical.AnswerWord(me.PartStat)
}

// whenText says when an event is, in the reader's own time.
func whenText(ev *ical.Event) string {
	if ev.Start.IsZero() {
		return "not given"
	}
	day := func(t time.Time) string { return t.Format("Mon 2 Jan 2006") }
	if ev.AllDay {
		last := ev.End.AddDate(0, 0, -1)
		if ev.End.IsZero() || !last.After(ev.Start) {
			return day(ev.Start) + ", all day"
		}
		return day(ev.Start) + " to " + day(last) + ", all day"
	}
	start := ev.Start.Local()
	text := day(start) + ", " + start.Format("15:04")
	if !ev.End.IsZero() && ev.End.After(ev.Start) {
		end := ev.End.Local()
		if end.YearDay() == start.YearDay() && end.Year() == start.Year() {
			text += " to " + end.Format("15:04")
		} else {
			text += " to " + day(end) + ", " + end.Format("15:04")
		}
	}
	if !ev.Floating {
		text += " " + start.Format("MST")
	}
	return text
}

// answerInvite asks for the answer to an invitation and sends it. of is
// the account of the message.
func (a *App) answerInvite(c *ical.Calendar, of *Account) tea.Cmd {
	if c == nil {
		a.Error("The calendar data of this message cannot be read")
		return nil
	}
	ev := mainEvent(c)
	switch {
	case c.Method == "CANCEL" || ev.Status == "CANCELLED":
		a.Status("The event is cancelled: there is nothing to answer")
		return nil
	case c.Method != "REQUEST":
		a.Status("This is not an invitation: there is nothing to answer")
		return nil
	case ev.Organizer == nil || ev.Organizer.Email == "":
		a.Error("The invitation names no organizer to answer")
		return nil
	}
	ac := of
	if ac == nil || ac.readOnly() {
		ac = a.writableFor(of)
	}
	if ac == nil || ac.Sender == nil {
		a.Error("No account can send the answer")
		return nil
	}
	summary := msg.CleanLine(ev.Summary)
	org := ev.Organizer.Email
	q := fmt.Sprintf("Answer %q? The answer goes from %s to %s", msg.Truncate(summary, 40, "..."), ac.Cfg.Email, org)
	a.Choose(q, []Key{K("A", "Accept"), K("M", "Maybe"), K("D", "Decline")}, func(a *App, k string) tea.Cmd {
		ans := map[string]string{"a": ical.Accepted, "m": ical.Tentative, "d": ical.Declined}[k]
		if ans == "" {
			a.Status("Cancelled")
			return nil
		}
		return a.sendAnswer(c, ev, ac, ans)
	})
	if me := ev.Attendee(ac.Cfg.Email); me == nil {
		a.prompt.Note = fmt.Sprintf("%s is not on the guest list of this invitation: the organizer may not take the answer.", ac.Cfg.Email)
	}
	return nil
}

// sendAnswer sends the answer mail, and keeps a copy in Sent as for any
// mail the user sends.
func (a *App) sendAnswer(c *ical.Calendar, ev *ical.Event, ac *Account, ans string) tea.Cmd {
	me := ac.Address(a.cfg.General)
	data, err := c.Reply(ev, me.Name, me.Email, ans, time.Now())
	if err != nil {
		a.Error("%v", err)
		return nil
	}
	summary := msg.CleanLine(ev.Summary)
	who := me.Name
	if who == "" {
		who = me.Email
	}
	verb := map[string]string{ical.Accepted: "accepted", ical.Tentative: "answered maybe to", ical.Declined: "declined"}[ans]
	d := &msg.Draft{
		From:           me,
		To:             []mail.Address{{Name: msg.CleanLine(ev.Organizer.Name), Email: ev.Organizer.Email}},
		Subject:        ical.AnswerWord(ans) + ": " + summary,
		Body:           fmt.Sprintf("%s %s the invitation: %s\n", who, verb, summary),
		Calendar:       data,
		CalendarMethod: "REPLY",
		Headers:        map[string]string{"User-Agent": "NeoPine/" + Version},
	}
	fcc := ""
	if !ac.SavesSent() {
		fcc = ac.FolderFor(mail.RoleSent)
	}
	uid, to := ev.UID, ev.Organizer.Email
	a.Status("Sending the answer...")
	return func() tea.Msg {
		raw, err := d.Build()
		if err != nil {
			return inviteDoneMsg{uid: uid, answer: ans, to: to, err: err}
		}
		ctx, cancel := ctxT()
		defer cancel()
		sent, err := deliver(ctx, ac, d, raw, fcc)
		return inviteDoneMsg{uid: uid, answer: ans, to: to, sent: sent, err: err}
	}
}

// inviteDone: the answer went, or not.
func (a *App) inviteDone(m inviteDoneMsg) {
	if !m.sent {
		a.Error("The answer was not sent: %v", m.err)
		return
	}
	if a.answers == nil {
		a.answers = map[string]string{}
	}
	a.answers[m.uid] = m.answer
	for _, sc := range a.stack {
		if v, ok := sc.(*ViewerScreen); ok {
			v.rebuild()
		}
	}
	if m.err != nil {
		a.Error("Answer sent to %s, but: %v", m.to, m.err)
		return
	}
	a.Status("Answer sent to %s: %s", m.to, ical.AnswerWord(m.answer))
}
