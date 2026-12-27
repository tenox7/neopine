package ui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tenox7/neopine/internal/config"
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
	// pvMissed: the tick that marks the message of the preview as read
	// and shows its pictures came while another screen was on top.
	pvMissed bool
	pvSeq    int // counts the messages the preview showed: older ticks do nothing

	// The panes (panes.go).
	lay       paneLayout  // where the panes are on the screen
	fl        *FolderList // the folder pane; nil = none
	inFolders bool        // the keys go to the folder pane
	drag      paneDrag    // the line between two panes that follows the mouse now
	dragMoved bool        // the mouse moved it: the new size is saved when the button goes up
	dragOff   int         // rows (the name column: columns) from the line to the place the mouse took it

	// The last step to another folder with [ or ] (stepFolder).
	stepFrom *Folder  // the folder that was open then
	stepAcct *Account // the folder that was asked for
	stepName string
}

func newIndex() *IndexScreen { return &IndexScreen{} }

func (s *IndexScreen) Title() string { return "MESSAGE INDEX" }

func (s *IndexScreen) Info(a *App) string {
	f := a.folder
	if f == nil {
		return ""
	}
	name := f.name
	if f.filter != nil {
		name += "  Filter: " + msg.Truncate(f.filter.text, 20, "...")
	}
	if f.Count() == 0 {
		return fmt.Sprintf("Folder: %s  No Messages", name)
	}
	info := fmt.Sprintf("Folder: %s  Message %d of %d", name, f.cur+1, f.Count())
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
	if s.inFolders {
		return folderPaneKeys()
	}
	keys := []Key{
		K("?", "Help"), K("<", "FldrList"), K(">", "ViewMsg"), K("P", "PrevMsg"),
		K("N", "NextMsg"), K("-", "PrevPage"), K("Spc", "NextPage"), K("D", "Delete"),
		K("U", "Undelete"), K("R", "Reply"), K("F", "Forward"),
		K("M", "Main Menu"), K("C", "Compose"), K("V", "Move"), K("X", "Expunge"),
		K("*", "Flag"), K("^T", "Read/Unread"), K(":", "Mark"), K("W", "WhereIs"), K("$", "SortIndex"),
		K("H", threadKeyName(a.folder)),
		K("T", "TakeAddr"), K("E", "Export"), K("|", "Pipe"), K("G", "GotoFldr"),
		K("Tab", "NextNew"), K("[", "PrevFldr"), K("]", "NextFldr"),
		K("=", "Preview"), K("\\", "FldrPane"), K("~", "Layout"),
		K("(", "NarrowName"), K(")", "WidenName"), K("Q", "Quit"),
		K(spamKey, spamName(a.folder)), K("/", "Filter"),
		K(";", "MarkByWord"), K("^R", "CheckMail"), K(composeToKey, "ComposeTo"),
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

func (s *IndexScreen) HandleKey(a *App, k string, m tea.KeyPressMsg) (tea.Cmd, bool) {
	f := a.folder
	if f == nil {
		return nil, false
	}
	if s.inFolders && s.fl != nil {
		return s.folderKey(a, k, m)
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
	case "enter", ">", "right", ".":
		if f.Count() == 0 {
			a.Error("No messages in %q", f.name)
			return nil, true
		}
		if f.role == mail.RoleDrafts && k == "enter" {
			return a.resumeDraft(f, f.UIDAt(f.cur)), true
		}
		return a.viewMessage(f.cur), true
	case "<", ",", "left", "esc":
		if k == "esc" && a.endFilter(f) {
			break // Esc ends the filter first
		}
		if s.lay.fw > 0 && s.fl != nil {
			// The folders are on the screen: the keys go to them.
			s.inFolders = true
			break
		}
		a.Pop()
		a.Push(newFolderList(false))
	case "[", "{":
		return s.stepFolder(a, -1), true
	case "]", "}":
		return s.stepFolder(a, 1), true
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
		// Read or unread. One of them is unread: all become read. All
		// are read: all become unread. (Not from the message under the
		// cursor: with marked messages it is often not one of them.)
		uids := f.Targets()
		on := slices.ContainsFunc(uids, func(uid mail.UID) bool { return !f.Flags(uid).Has(mail.FlagSeen) })
		return a.setFlag(uids, mail.FlagSeen, on, false), true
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
	case "v", "s":
		// S is the key Pine has for this (Save): a second key for Move.
		// Setup is S on the other screens.
		return a.moveTo(f, f.Targets(), true), true
	case spamKey:
		return a.reportSpam(f, f.Targets()), true
	case "e":
		return a.export(f, f.UIDAt(f.cur)), true
	case "|":
		return a.pipe(f, f.UIDAt(f.cur)), true
	case "t":
		return a.takeAddr(f.EnvAt(f.cur)), true
	case composeToKey:
		return a.composeTo(f, f.UIDAt(f.cur)), true
	case "w", "ctrl+w":
		return a.whereIs(f, s), true
	case "/":
		return a.filterIndex(f), true
	case "h":
		return a.toggleThread(f), true
	case "$":
		return a.sortPrompt(f), true
	case "=":
		s.togglePreview(a)
	case "\\":
		s.toggleFolders(a)
	case "~":
		s.toggleSide(a)
	case "(", ")":
		s.sizeName(a, k == ")")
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
	l := s.lay
	if l.fw > 0 {
		// The folder pane, and the line at its right.
		if ev.X < l.fw {
			return s.folderMouse(a, ev)
		}
		if ev.X == l.fw {
			return nil
		}
	}
	ev.X -= l.lx
	if l.ph > 0 && (l.side && ev.X >= l.lw || !l.side && ev.Y >= l.lrows) {
		// In the preview: the wheel scrolls its text, a click opens a
		// link. Its bar, and the line at its left, do nothing.
		ev.X, ev.Y = ev.X+l.lx-l.px, ev.Y-l.py
		if s.pv == nil || ev.Y < 0 || ev.X < 0 {
			return nil
		}
		return s.pv.Mouse(a, ev)
	}
	per := max(1, l.per) // rows of one message
	switch ev.Kind {
	case MouseWheelUp:
		// The wheel moves the selected line, as the arrow keys do: the
		// user sees which message is selected, and the preview follows.
		s.move(a, f.cur-1)
	case MouseWheelDown:
		s.move(a, f.cur+1)
	case MouseClick, MouseDouble, MouseRightClick:
		i := s.top + ev.Y/per
		if i >= f.Count() || ev.Y >= s.height*per {
			return nil
		}
		s.inFolders = false // the keys go where the click was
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
	// The panes as the next View has them: the keys that change them and
	// a new screen size come before anything is drawn.
	s.setLayout(a, a.w, max(1, a.h-4))
	s.scroll(f)
	var uids []mail.UID
	if f.needsAll() && !f.sorted {
		uids = f.NeedAll()
	} else {
		uids = f.Need(s.top-s.height, s.top+2*s.height)
	}
	if f.filter != nil {
		uids = append(uids, f.needFolder()...) // a filter matches loaded headers
	}
	cmds := []tea.Cmd{s.syncPreview(a), s.previewPictures(a), s.syncFolders(a)}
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
	l := s.setLayout(a, w, h)
	if f == nil {
		return []string{"", "  No folder is open."}
	}
	list := s.listLines(a, f, l)
	if l.fw == 0 && l.ph == 0 {
		return list
	}
	return s.panes(a, l, list, h)
}

// listLines draws the list of messages in its pane.
func (s *IndexScreen) listLines(a *App, f *Folder, l paneLayout) []string {
	if f.Count() == 0 {
		return []string{"", "", centered(a.th.T(fmt.Sprintf("[Folder %q is empty]", f.name)), l.lw)}
	}
	s.scroll(f)
	// The bar of the selected message is weaker while the keys go to the
	// folder pane.
	sel := &a.th.Selected
	if s.inFolders {
		sel = &a.th.SelectedOff
	}
	lines := make([]string, 0, l.lrows)
	for i := s.top; i < min(f.Count(), s.top+s.height); i++ {
		var st *lipgloss.Style
		if i == f.cur {
			st = sel
		}
		if l.per == 2 {
			lines = append(lines, indexLines2(a, f, i, l.lw, st)...)
		} else {
			lines = append(lines, indexLine(a, f, i, l.lw, st))
		}
	}
	return lines
}

// indexMarks gives the four marks at the start of an index line.
func indexMarks(a *App, f *Folder, uid mail.UID, e *mail.Envelope, fl mail.Flags) (mark, toMe, status, flag string) {
	th := a.th
	mark, toMe, status, flag = " ", " ", " ", " "
	if f.marked[uid] {
		mark = th.Icons.Marked
	}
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
	if fl.Has(mail.FlagFlagged) {
		flag = th.Icons.Flagged
	}
	if e != nil && isToMe(a, e) {
		toMe = th.Icons.ToMe
	}
	return mark, toMe, status, flag
}

// indexLines2 formats a message in two lines, for the narrow list beside
// the preview: the marks, the sender and the date, then the subject.
func indexLines2(a *App, f *Folder, i, w int, sel *lipgloss.Style) []string {
	th := a.th
	uid := f.UIDAt(i)
	e := f.EnvAt(i)
	fl := f.Flags(uid)
	mark, toMe, status, flag := indexMarks(a, f, uid, e, fl)
	if f.foldedUnseen(uid) && !fl.Has(mail.FlagDeleted) {
		status = th.Icons.New // a collapsed thread hides unread mail
	}
	marks := mark + toMe + status + flag
	if e == nil {
		if sel != nil {
			return []string{sel.Render(msg.Pad(marks+" ...", w)), sel.Render(msg.Pad("", w))}
		}
		return []string{marks + " " + th.Dim.Render("..."), ""}
	}
	from := e.FromDisplay()
	if f.role == mail.RoleSent || f.role == mail.RoleDrafts || isFromMe(a, e) {
		if len(e.To) > 0 {
			from = "To: " + e.To[0].Display()
		}
	}
	from = msg.Pad(th.T(from), max(1, w-4-1-1-7-1))
	date := msg.PadLeft(indexDate(a, e.Date), 7)
	subj := th.T(e.Subject)
	if subj == "" {
		subj = "(no subject)"
	}
	if e.Attachment {
		subj = th.Icons.Attach + " " + subj
	}
	tree := f.treePrefix(uid, th.Icons)
	subj = msg.Truncate(tree+subj, max(0, w-6), th.Icons.More)
	if sel != nil {
		return []string{
			sel.Render(msg.Pad(marks+" "+from+" "+date, w)),
			sel.Render(msg.Pad("     "+subj, w)),
		}
	}
	base := lineStyle(th, fl)
	st := status
	if status == th.Icons.New {
		st = th.Accent.Render(status)
	}
	fg := flag
	if flag != " " {
		fg = th.Flagged.Render(flag)
	}
	return []string{
		mark + toMe + st + fg + " " + base.Render(from) + " " + th.Dim.Render(date),
		"     " + treeSubject(th, base, tree, subj),
	}
}

// lineStyle is the style of the name and the subject of a message in a
// list: deleted, flagged (new and flagged mail keeps what the new style
// adds to the flagged one), new, or normal.
func lineStyle(th *Theme, fl mail.Flags) lipgloss.Style {
	switch {
	case fl.Has(mail.FlagDeleted):
		return th.Deleted
	case fl.Has(mail.FlagFlagged) && !fl.Has(mail.FlagSeen):
		return th.Flagged.Inherit(th.Unseen)
	case fl.Has(mail.FlagFlagged):
		return th.Flagged
	case !fl.Has(mail.FlagSeen):
		return th.Unseen
	}
	return th.Normal
}

// treeSubject draws a subject that starts with the lines of the thread
// tree: the lines dim, the subject in its style.
func treeSubject(th *Theme, base lipgloss.Style, tree, subj string) string {
	if rest, ok := strings.CutPrefix(subj, tree); ok && tree != "" {
		return th.Dim.Render(tree) + base.Render(rest)
	}
	return base.Render(subj)
}

// The column of the sender's name in the one-line index. Names are
// short and subjects are long: the name gets 30 percent of the line and
// never more than nameColMax, the subject gets the rest. The user can
// give the name another size (name_width): the ( and ) keys, and the
// mouse on the size column between the name and the subject.
const (
	nameColMax  = 20 // the name when the user chose no size
	nameColMin  = 4  // the keys and the mouse do not make the name narrower
	subjColMin  = 10 // or the subject, while the line has the room
	nameColStep = 2  // columns for one ( or )
	// nameGrab: the mouse takes the edge of the name column here: the
	// space after the name, the size, the space before the subject.
	nameGrab = 1 + 7 + 1
)

// indexCols gives the columns of the one-line index in a list of w
// columns: the width of the message number (0: the index shows none,
// message_numbers), the first column of the sender's name, its width,
// and the width of the subject.
func indexCols(a *App, f *Folder, w int) (numw, namex, namew, subjw int) {
	namex = 4 + 1 + 7 + 1 // marks, date
	if config.Bool(a.cfg.General.MessageNumbers, false) {
		numw = len(fmt.Sprint(f.Count()))
		namex += numw + 1
	}
	rest := w - namex
	namew = min(nameColMax, max(8, rest*30/100))
	if n := a.cfg.General.NameWidth; n > 0 {
		namew = nameClamp(n, rest)
	}
	return numw, namex, namew, max(0, rest-namew-nameGrab)
}

// nameClamp keeps a size of the name column in its limits. rest: the
// columns of the line from the name on.
func nameClamp(n, rest int) int {
	return max(nameColMin, min(n, rest-nameGrab-subjColMin))
}

// sizeName makes the column of the sender's name narrower or wider (the
// ( and ) keys), and keeps the size in the config.
func (s *IndexScreen) sizeName(a *App, wider bool) {
	f := a.folder
	l := s.layout(a, a.w, max(1, a.h-4))
	if l.per != 1 {
		a.Status("The preview is at the right: the name has a line of its own. ~ puts the preview below")
		return
	}
	_, namex, cur, _ := indexCols(a, f, l.lw)
	n := cur - nameColStep
	if wider {
		n = cur + nameColStep
	}
	if n = nameClamp(n, l.lw-namex); n == cur {
		if wider {
			a.Status("The name column cannot be wider: the subject keeps %d columns", subjColMin)
		} else {
			a.Status("The name column cannot be narrower")
		}
		return
	}
	a.cfg.General.NameWidth = n
	if s.saveConfig(a) {
		a.Status("Name column: %d columns. ( makes it narrower, ) wider", n)
	}
}

// nameEdge tells if the place x, y of the body is where the mouse takes
// the edge of the name column, and how many columns it is from the edge.
func (s *IndexScreen) nameEdge(a *App, x, y int) (off int, ok bool) {
	f, l := a.folder, s.lay
	if f == nil || l.per != 1 || y < 0 || y >= min(s.height, f.Count()-s.top) {
		return 0, false
	}
	_, namex, namew, _ := indexCols(a, f, l.lw)
	edge := l.lx + namex + namew
	if x < edge || x >= edge+nameGrab || x >= l.lx+l.lw {
		return 0, false
	}
	return x - edge, true
}

// indexLine formats one index line: status, date, from, size, subject.
// With message_numbers the number is before the date (Pine's default
// index format).
func indexLine(a *App, f *Folder, i, w int, sel *lipgloss.Style) string {
	th := a.th
	uid := f.UIDAt(i)
	e := f.EnvAt(i)
	fl := f.Flags(uid)
	numw, _, fromw, subjw := indexCols(a, f, w)
	mark, toMe, status, flag := indexMarks(a, f, uid, e, fl)
	num := "" // the number and the space after it
	if numw > 0 {
		num = msg.PadLeft(fmt.Sprint(i+1), numw) + " "
	}

	if e == nil {
		line := fmt.Sprintf("%s%s%s%s %s  %s", mark, toMe, status, flag, num, th.Dim.Render("..."))
		if sel != nil {
			return sel.Render(msg.Pad(line, w))
		}
		return line
	}
	if f.foldedUnseen(uid) && !fl.Has(mail.FlagDeleted) {
		status = th.Icons.New // a collapsed thread hides unread mail
	}
	date := indexDate(a, e.Date)
	size := "(" + humanSize(e.Size) + ")"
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
	tree := f.treePrefix(uid, th.Icons)
	subj = msg.Truncate(tree+subj, subjw, th.Icons.More)

	base := lineStyle(th, fl)
	if sel != nil {
		plain := fmt.Sprintf("%s%s%s%s %s%s %s %s %s", mark, toMe, status, flag, num, msg.Pad(date, 7), from, msg.PadLeft(size, 7), subj)
		return sel.Render(msg.Pad(plain, w))
	}
	st := status
	if status == th.Icons.New {
		st = th.Accent.Render(status)
	}
	fg := flag
	if flag != " " {
		fg = th.Flagged.Render(flag)
	}
	line := mark + toMe + st + fg + " " + th.Dim.Render(num+msg.Pad(date, 7)) + " " +
		base.Render(from) + " " + th.Dim.Render(msg.PadLeft(size, 7)) + " " + treeSubject(th, base, tree, subj)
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

// indexDate is "Dec  8", the time today (modern look), or year and month
// ("2024/12") for mail of an earlier year that is old: a day with no
// year would look like a day of this year. At most 7 columns.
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
		return t.Format("2006/01")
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
