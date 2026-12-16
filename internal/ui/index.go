package ui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// IndexScreen is Pine's MESSAGE INDEX: one line per message.
type IndexScreen struct {
	baseScreen
	top    int
	height int // rows of the list

	// The preview pane (preview.go).
	pv     *ViewerScreen // the message under the cursor; nil = none
	pvRows int           // rows of the preview; 0 = no preview
	pvSeq  int           // counts the messages the preview showed: older ticks do nothing
}

func newIndex() *IndexScreen { return &IndexScreen{} }

func (s *IndexScreen) Title() string { return "MESSAGE INDEX" }

func (s *IndexScreen) Info(a *App) string {
	f := a.folder
	if f == nil {
		return ""
	}
	if f.Count() == 0 {
		return fmt.Sprintf("Folder: %s  No Messages", f.name)
	}
	info := fmt.Sprintf("Folder: %s  Message %d of %d", f.name, f.cur+1, f.Count())
	if fl := f.Flags(f.UIDAt(f.cur)); fl != nil {
		switch {
		case fl.Has(mail.FlagDeleted):
			info += " DEL"
		case !fl.Has(mail.FlagSeen):
			info += " NEW"
		}
	}
	if n := len(f.marked); n > 0 {
		info += fmt.Sprintf(" (%d marked)", n)
	}
	return info
}

func (s *IndexScreen) Keys(a *App) []Key {
	keys := []Key{
		K("?", "Help"), K("<", "FldrList"), K(">", "ViewMsg"), K("P", "PrevMsg"),
		K("N", "NextMsg"), K("-", "PrevPage"), K("Spc", "NextPage"), K("D", "Delete"),
		K("U", "Undelete"), K("R", "Reply"), K("F", "Forward"),
		K("M", "Main Menu"), K("C", "Compose"), K("S", "Save"), K("X", "Expunge"),
		K("*", "Flag"), K(":", "Mark"), K("W", "WhereIs"), K("$", "SortIndex"),
		K("T", "TakeAddr"), K("E", "Export"), K("|", "Pipe"), K("G", "GotoFldr"),
		K("Tab", "NextNew"), K("=", "Preview"), K("Q", "Quit"),
	}
	if a.folder != nil && a.folder.role == mail.RoleDrafts {
		keys = append(keys, K("Ret", "Resume"))
	}
	nameUndo(a, keys)
	return append(keys, userKeys(a, "index")...)
}

func (s *IndexScreen) move(a *App, to int) {
	f := a.folder
	if f == nil || f.Count() == 0 {
		return
	}
	f.cur = min(max(0, to), f.Count()-1)
}

func (s *IndexScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	f := a.folder
	if f == nil {
		return nil, false
	}
	page := max(1, s.height-1)
	if s.previewKey(a, k) {
		return nil, true
	}
	switch k {
	case "up", "p", "k", "ctrl+p":
		s.move(a, f.cur-1)
	case "down", "n", "j", "ctrl+n":
		s.move(a, f.cur+1)
	case "-", "pgup", "ctrl+y", "b":
		s.move(a, f.cur-page)
		s.top = max(0, s.top-page)
	case "space", "pgdown", "ctrl+v", "+":
		s.move(a, f.cur+page)
		s.top = min(max(0, f.Count()-s.height), s.top+page)
	case "home", "ctrl+home", "g", "<home>":
		if k == "g" {
			return a.gotoFolder(), true
		}
		s.move(a, 0)
	case "end", "ctrl+end":
		s.move(a, f.Count()-1)
	case "tab":
		if i := f.NextUnseen(f.cur); i >= 0 {
			s.move(a, i)
		} else {
			a.Status("No more new messages")
		}
	case "enter", ">", "v", "right", ".":
		if f.Count() == 0 {
			a.Error("No messages in %q", f.name)
			return nil, true
		}
		if f.role == mail.RoleDrafts && k == "enter" {
			return a.resumeDraft(f, f.UIDAt(f.cur)), true
		}
		return a.viewMessage(f.cur), true
	case "<", ",", "left", "esc":
		a.Pop()
		a.Push(newFolderList(false))
	case "d", "delete":
		return a.deleteMsgs(f, f.Targets(), true), true
	case "u":
		if cmd, _, ok := a.undoKey(f, f.Targets()); ok {
			return cmd, true
		}
		return a.setFlag(f.Targets(), mail.FlagDeleted, false, true), true
	case "*":
		uid := f.UIDAt(f.cur)
		on := !f.Flags(uid).Has(mail.FlagFlagged)
		return a.setFlag(f.Targets(), mail.FlagFlagged, on, false), true
	case "ctrl+t", "alt+u":
		uid := f.UIDAt(f.cur)
		on := !f.Flags(uid).Has(mail.FlagSeen)
		return a.setFlag(f.Targets(), mail.FlagSeen, on, false), true
	case ":":
		uid := f.UIDAt(f.cur)
		if f.marked[uid] {
			delete(f.marked, uid)
		} else if uid != 0 {
			f.marked[uid] = true
		}
		s.move(a, f.cur+1)
	case ";":
		return a.selectMatching(f), true
	case "x":
		return a.expunge(), true
	case "r":
		return a.replyTo(f, f.UIDAt(f.cur)), true
	case "f":
		return a.forward(f, f.UIDAt(f.cur)), true
	case "s":
		return a.saveTo(f, f.Targets(), true), true
	case "e":
		return a.export(f, f.UIDAt(f.cur)), true
	case "|":
		return a.pipe(f, f.UIDAt(f.cur)), true
	case "t":
		return a.takeAddr(f.EnvAt(f.cur)), true
	case "w", "/", "ctrl+w":
		return a.whereIs(f, s), true
	case "$":
		return a.sortPrompt(f), true
	case "=":
		s.togglePreview(a)
	case "ctrl+r":
		if f.acct.Offline {
			a.Status("Trying %s again...", f.acct.Name())
			return a.connectCmd(f.acct), true
		}
		return a.openCmd(f.acct, f.name, true, false), true
	default:
		if cmd, ok := a.runUserCommand(k); ok {
			return cmd, true
		}
		return nil, false
	}
	return nil, true
}

func (s *IndexScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	f := a.folder
	if f == nil {
		return nil
	}
	if s.pvRows > 0 && ev.Y >= s.height {
		// In the preview: the wheel scrolls its text, a click opens a
		// link. The line between the two does nothing.
		if s.pv == nil || ev.Y == s.height {
			return nil
		}
		ev.Y -= s.height + 1
		return s.pv.Mouse(a, ev)
	}
	switch ev.Kind {
	case MouseWheelUp:
		s.top = max(0, s.top-3)
		if f.cur >= s.top+s.height {
			f.cur = s.top + s.height - 1
		}
		if f.cur > s.top+s.height-1 || f.cur < s.top {
			s.move(a, s.top)
		}
	case MouseWheelDown:
		s.top = min(max(0, f.Count()-s.height), s.top+3)
		if f.cur < s.top {
			s.move(a, s.top)
		}
	case MouseClick, MouseDouble, MouseRightClick:
		i := s.top + ev.Y
		if i >= f.Count() {
			return nil
		}
		s.move(a, i)
		if ev.Kind == MouseDouble {
			return a.viewMessage(i)
		}
		if ev.Kind == MouseRightClick {
			uid := f.UIDAt(i)
			if f.marked[uid] {
				delete(f.marked, uid)
			} else {
				f.marked[uid] = true
			}
		}
	}
	return nil
}

// Fetch loads the envelopes of the visible lines (and a page around).
func (s *IndexScreen) Fetch(a *App) tea.Cmd {
	f := a.folder
	if f == nil {
		return nil
	}
	// The rows as the next View has them: the = key and a new screen size
	// change the split before anything is drawn.
	s.height, s.pvRows = s.split(a, max(1, a.h-4))
	s.scroll(f)
	var uids []mail.UID
	if f.needsAll() && !f.sorted {
		uids = f.NeedAll()
	} else {
		uids = f.Need(s.top-s.height, s.top+2*s.height)
	}
	cmds := []tea.Cmd{s.syncPreview(a)}
	if len(uids) == 0 {
		return cmds[0]
	}
	for len(uids) > 0 {
		n := min(500, len(uids))
		cmds = append(cmds, a.envelopesCmd(f, uids[:n]))
		uids = uids[n:]
	}
	return tea.Batch(cmds...)
}

// scroll keeps the cursor on screen.
func (s *IndexScreen) scroll(f *Folder) {
	if s.height <= 0 {
		return
	}
	if f.cur < s.top {
		s.top = f.cur
	}
	if f.cur >= s.top+s.height {
		s.top = f.cur - s.height + 1
	}
	s.top = max(0, min(s.top, max(0, f.Count()-s.height)))
}

func (s *IndexScreen) View(a *App, w, h int) []string {
	f := a.folder
	total := h
	h, s.pvRows = s.split(a, h)
	s.height = h
	if f == nil {
		return []string{"", "  No folder is open."}
	}
	if f.Count() == 0 {
		return []string{"", "", centered(a.th.T(fmt.Sprintf("[Folder %q is empty]", f.name)), w)}
	}
	s.scroll(f)
	lines := make([]string, 0, h)
	for i := s.top; i < min(f.Count(), s.top+h); i++ {
		lines = append(lines, indexLine(a, f, i, w, i == f.cur))
	}
	if s.pvRows > 0 {
		for len(lines) < h {
			lines = append(lines, "")
		}
		// The text first: the line above it tells how far it is scrolled.
		text := s.previewLines(a, w, total-h-1)
		lines = append(lines, s.previewRule(a, w))
		lines = append(lines, text...)
	}
	return lines
}

// indexLine formats one index line: status, number, date, from, size,
// subject (Pine's default index format).
func indexLine(a *App, f *Folder, i, w int, selected bool) string {
	th := a.th
	uid := f.UIDAt(i)
	e := f.EnvAt(i)
	fl := f.Flags(uid)
	numw := len(fmt.Sprint(f.Count()))

	mark := " "
	if f.marked[uid] {
		mark = th.Icons.Marked
	}
	toMe := " "
	status := " "
	switch {
	case fl.Has(mail.FlagDeleted):
		status = th.Icons.Deleted
	case !fl.Has(mail.FlagSeen) && fl != nil:
		status = th.Icons.New
	case fl.Has(mail.FlagAnswered):
		status = th.Icons.Answered
	case fl.Has(mail.FlagForwarded):
		status = th.Icons.Forwarded
	}
	flag := " "
	if fl.Has(mail.FlagFlagged) {
		flag = th.Icons.Flagged
	}
	if e != nil && isToMe(a, e) {
		toMe = th.Icons.ToMe
	}
	num := msg.PadLeft(fmt.Sprint(i+1), numw)

	if e == nil {
		line := fmt.Sprintf("%s%s%s%s %s   %s", mark, toMe, status, flag, num, th.Dim.Render("..."))
		return styleRow(th, line, w, selected)
	}
	date := indexDate(a, e.Date)
	size := "(" + humanSize(e.Size) + ")"
	rest := w - (4 + numw + 1 + 7 + 1)
	fromw := max(8, rest*30/100)
	from := e.FromDisplay()
	if f.role == mail.RoleSent || f.role == mail.RoleDrafts || isFromMe(a, e) {
		if len(e.To) > 0 {
			from = "To: " + e.To[0].Display()
		}
	}
	from = msg.Pad(th.T(from), fromw)
	subj := th.T(e.Subject)
	if subj == "" {
		subj = "(no subject)"
	}
	if e.Attachment {
		subj = th.Icons.Attach + " " + subj
	}
	subjw := max(0, rest-fromw-1-8)
	subj = msg.Truncate(subj, subjw, th.Icons.More)

	base := th.Normal
	switch {
	case fl.Has(mail.FlagDeleted):
		base = th.Deleted
	case !fl.Has(mail.FlagSeen):
		base = th.Unseen
	}
	if selected {
		plain := fmt.Sprintf("%s%s%s%s %s %s %s %s %s", mark, toMe, status, flag, num, msg.Pad(date, 7), from, msg.PadLeft(size, 7), subj)
		return th.Selected.Render(msg.Pad(plain, w))
	}
	st := status
	if status == th.Icons.New {
		st = th.Accent.Render(status)
	}
	fg := flag
	if flag != " " {
		fg = th.Flagged.Render(flag)
	}
	line := mark + toMe + st + fg + " " + th.Dim.Render(num) + " " + th.Dim.Render(msg.Pad(date, 7)) + " " +
		base.Render(from) + " " + th.Dim.Render(msg.PadLeft(size, 7)) + " " + base.Render(subj)
	return line
}

func styleRow(th *Theme, line string, w int, selected bool) string {
	if selected {
		return th.Selected.Render(msg.Pad(line, w))
	}
	return line
}

func centered(s string, w int) string {
	return strings.Repeat(" ", max(0, (w-msg.Width(s))/2)) + s
}

func isToMe(a *App, e *mail.Envelope) bool {
	for _, list := range [][]mail.Address{e.To, e.Cc} {
		for _, ad := range list {
			for _, me := range a.myAddresses() {
				if strings.EqualFold(ad.Email, me) {
					return true
				}
			}
		}
	}
	return false
}

func isFromMe(a *App, e *mail.Envelope) bool {
	if len(e.From) == 0 {
		return false
	}
	for _, me := range a.myAddresses() {
		if strings.EqualFold(e.From[0].Email, me) {
			return true
		}
	}
	return false
}

// indexDate is "Dec  8" (or the time today, or the year if old).
func indexDate(a *App, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	if a.cfg.General.DateFormat != "" {
		return t.Local().Format(a.cfg.General.DateFormat)
	}
	t = t.Local()
	now := time.Now()
	switch {
	case a.th.Name == "modern" && t.YearDay() == now.YearDay() && t.Year() == now.Year():
		return t.Format("15:04")
	case t.Year() != now.Year() && now.Sub(t) > 300*24*time.Hour:
		return t.Format("Jan 06")
	}
	return t.Format("Jan _2")
}

func humanSize(n int64) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 10*1024:
		return fmt.Sprintf("%.1fK", float64(n)/1024)
	case n < 1024*1024:
		return fmt.Sprintf("%dK", n/1024)
	case n < 10*1024*1024:
		return fmt.Sprintf("%.1fM", float64(n)/1024/1024)
	}
	return fmt.Sprintf("%dM", n/1024/1024)
}

func (s *IndexScreen) Help() string { return helpIndex }
