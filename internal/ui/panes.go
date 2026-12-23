package ui

import (
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// The panes of the index. The index can show three things:
//
//	the folders (folder_pane, the \ key), in a column at the left,
//	the list of messages,
//	the preview (preview, the = key): the text of the selected message.
//
// The preview is below the list, or at its right (preview_side, the ~
// key). At the right the screen has three columns, as mail programs with
// windows have, and a message takes two lines of the list.
//
//	folders | messages        folders | messages | preview
//	        |---------                |          |
//	        | preview                 |          |
//
// The keys go to the list of messages, or to the folder pane
// (IndexScreen.inFolders): < goes to the folders, Return opens one and
// goes back.

const (
	folderPaneMin = 16 // columns of the folder pane: a fifth of the screen, in these limits
	folderPaneMax = 30
	// listMinCols: the list of messages is never narrower. A screen
	// that has no room for it beside the folder pane has no folder pane.
	listMinCols = 30
	// sideListMax: the list beside the preview is never wider: the
	// text of the message gets the rest.
	sideListMax = 56
	// sidePreviewMin, sideMinRows: a preview at the right is never
	// smaller. On a smaller screen it is below the list.
	sidePreviewMin = 30
	sideMinRows    = 6
	// folderPaneLow, listRowsMin, previewRowsMin: the mouse cannot make
	// the folder pane, the list above the preview, or the text of the
	// preview smaller.
	folderPaneLow  = 8
	listRowsMin    = 2
	previewRowsMin = 2
	// paneCountsEvery: the folder pane asks for the counts of its
	// folders again at most this often.
	paneCountsEvery = 5 * time.Second
)

// paneLayout is where the parts of the index are on the screen.
type paneLayout struct {
	fw     int  // the folder pane: its width; 0 = none. A line of one column follows it
	lx, lw int  // the list of messages: its first column and its width
	lrows  int  // the rows of the list
	per    int  // the rows of one message: 1, or 2 beside the preview
	side   bool // the preview is at the right of the list
	px, pw int  // the text of the preview: its first column and its width
	py, ph int  // the first row of the text and its rows; ph = 0: no preview. The bar of the preview is the row above
	gap    int  // 1: a line is at the left of the preview. The text keeps one column away from it, the bar does not
	sep    int  // 1: the preview is below the list, and a line is between them: the row lrows, above the bar
}

// layout divides w columns and h rows between the panes. The sizes are
// the ones the user chose with the mouse (folder_width, list_width,
// list_rows), as far as the screen has the room; else NeoPine chooses.
func (s *IndexScreen) layout(a *App, w, h int) paneLayout {
	g := &a.cfg.General
	l := paneLayout{lw: w, lrows: h, per: 1}
	if config.Bool(g.FolderPane, false) {
		want := min(folderPaneMax, max(folderPaneMin, w/5))
		if g.FolderWidth > 0 {
			want = max(folderPaneLow, g.FolderWidth)
		}
		// The list of messages keeps its columns: the pane gets what is
		// left. When that is too little, there is no pane.
		if fw := min(want, w-1-listMinCols); fw >= min(want, folderPaneMin) {
			l.fw, l.lx, l.lw = fw, fw+1, w-fw-1
		}
	}
	f := a.folder
	if !config.Bool(g.Preview, false) || f == nil || f.Count() == 0 {
		return l
	}
	if g.PreviewSide == "right" {
		lw := min(sideListMax, max(listMinCols, l.lw*2/5))
		if g.ListWidth > 0 {
			lw = g.ListWidth
		}
		lw = max(listMinCols, min(lw, l.lw-2-sidePreviewMin))
		if pw := l.lw - lw - 2; pw >= sidePreviewMin && h >= sideMinRows {
			l.side, l.per, l.gap = true, 2, 1
			l.px, l.pw, l.py, l.ph = l.lx+lw+2, pw, 1, h-1
			l.lw = lw
			return l
		}
	}
	if h >= previewMinRows {
		l.lrows = max(4, h*4/10)
		if g.ListRows > 0 {
			l.lrows = max(listRowsMin, min(g.ListRows, h-2-previewRowsMin))
		}
		// The list, a line, the bar of the preview, its text.
		l.sep = 1
		l.px, l.pw, l.py, l.ph = l.lx, l.lw, l.lrows+2, h-l.lrows-2
		if l.fw > 0 {
			l.gap, l.px, l.pw = 1, l.px+1, l.pw-1
		}
	}
	return l
}

// setLayout makes the screen know its panes for w columns and h rows.
func (s *IndexScreen) setLayout(a *App, w, h int) paneLayout {
	l := s.layout(a, w, h)
	s.lay, s.height, s.pvRows = l, l.lrows/l.per, l.ph
	if l.fw == 0 {
		s.inFolders = false
	}
	return l
}

// fit makes a line, with its colors, exactly w columns wide.
func fit(line string, w int) string {
	n := ansi.StringWidth(line)
	if n > w {
		line = ansi.Truncate(line, w, "")
		n = ansi.StringWidth(line)
	}
	if n < w {
		line += strings.Repeat(" ", w-n)
	}
	return line
}

func lineAt(lines []string, y int) string {
	if y < 0 || y >= len(lines) {
		return ""
	}
	return lines[y]
}

// panes puts the panes side by side: h lines.
func (s *IndexScreen) panes(a *App, l paneLayout, list []string, h int) []string {
	th := a.th
	line := th.Rule.Render(th.Border.Left)
	var folders, text []string
	if l.fw > 0 {
		folders = s.folderLines(a, l.fw, h)
	}
	rule := ""
	if l.ph > 0 {
		// The text first: the bar above it tells how far it is scrolled.
		text = s.previewLines(a, l.pw, l.ph)
		rule = s.previewRule(a, l.pw+l.gap)
		if l.gap > 0 {
			for i, t := range text {
				if t != "" {
					text[i] = " " + t
				}
			}
		}
	}
	out := make([]string, h)
	for y := range out {
		var b strings.Builder
		sep := l.sep > 0 && y == l.lrows // the line between the list and the preview below it
		if l.fw > 0 {
			b.WriteString(fit(lineAt(folders, y), l.fw))
			if sep {
				b.WriteString(th.Rule.Render(th.Border.MiddleLeft))
			} else {
				b.WriteString(line)
			}
		}
		switch {
		case l.side:
			b.WriteString(fit(lineAt(list, y), l.lw))
			b.WriteString(line)
			if y < l.py {
				b.WriteString(rule)
			} else {
				b.WriteString(lineAt(text, y-l.py))
			}
		case sep:
			b.WriteString(th.Rule.Render(strings.Repeat(th.Border.Top, l.lw)))
		case l.ph > 0 && y == l.py-1:
			b.WriteString(rule)
		case l.ph > 0 && y >= l.py:
			b.WriteString(lineAt(text, y-l.py))
		default:
			b.WriteString(lineAt(list, y))
		}
		out[y] = b.String()
	}
	return out
}

// --- the mouse moves the lines between the panes ---

// paneDrag is a line between two panes that the mouse can move.
type paneDrag int

const (
	dragNone    paneDrag = iota
	dragFolders          // the line at the right of the folder pane
	dragList             // the line between the list and the preview at its right
	dragRows             // the line between the list and the preview below it
	dragName             // the edge of the column of the sender's name in the list (index.go)
)

// grab tells which line is at a place of the screen. The bar of a
// preview below the list moves as the line above it.
func (l paneLayout) grab(x, y int) paneDrag {
	switch {
	case l.fw > 0 && x == l.fw:
		return dragFolders
	case l.side && l.ph > 0 && x == l.lx+l.lw:
		return dragList
	case l.sep > 0 && x >= l.lx && (y == l.lrows || y == l.lrows+1):
		return dragRows
	}
	return dragNone
}

// DragStart: the mouse button went down at x, y. It tells if a line
// between two panes is there: that line then follows the mouse. double
// (two quick clicks on a line) gives its panes the size NeoPine chooses.
func (s *IndexScreen) DragStart(a *App, x, y int, double bool) bool {
	if a.folder == nil {
		return false
	}
	d := s.lay.grab(x, y)
	if d == dragNone {
		// The edge of the name column. The click selects the message
		// too, as a click on any other place of its line. The second of
		// two quick clicks opens the message: it is not for the column.
		off, ok := s.nameEdge(a, x, y)
		if !ok || double {
			return false
		}
		s.Mouse(a, MouseEvent{X: x, Y: y, Kind: MouseClick})
		s.drag, s.dragMoved, s.dragOff = dragName, false, off
		return true
	}
	s.drag, s.dragMoved, s.dragOff = d, false, 0
	if d == dragRows {
		s.dragOff = y - s.lay.lrows // the bar is one row below the line
	}
	if !double {
		return true
	}
	s.drag = dragNone
	g := &a.cfg.General
	var size *int
	switch d {
	case dragFolders:
		size = &g.FolderWidth
	case dragList:
		size = &g.ListWidth
	case dragRows:
		size = &g.ListRows
	}
	if *size == 0 {
		return true
	}
	*size = 0
	if s.saveConfig(a) {
		a.Status("The pane has the size NeoPine chooses again")
	}
	return true
}

// Drag: the mouse moved to x, y with the button down. The line that was
// taken goes there, as far as the panes at its two sides keep their room.
func (s *IndexScreen) Drag(a *App, x, y int) {
	g := &a.cfg.General
	l := s.lay
	w, h := a.w, max(1, a.h-4)
	switch s.drag {
	case dragFolders:
		room := listMinCols
		if l.side {
			room += 2 + sidePreviewMin // the preview stays at the right
		}
		if n := max(folderPaneLow, min(x, w-1-room)); n != l.fw {
			g.FolderWidth, s.dragMoved = n, true
		}
	case dragList:
		if n := max(listMinCols, min(x-l.lx, w-l.lx-2-sidePreviewMin)); n != l.lw {
			g.ListWidth, s.dragMoved = n, true
		}
	case dragRows:
		if n := max(listRowsMin, min(y-s.dragOff, h-2-previewRowsMin)); n != l.lrows {
			g.ListRows, s.dragMoved = n, true
		}
	case dragName:
		if a.folder == nil || l.per != 1 {
			return
		}
		_, namex, cur, _ := indexCols(a, a.folder, l.lw)
		if n := nameClamp(x-s.dragOff-l.lx-namex, l.lw-namex); n != cur {
			g.NameWidth, s.dragMoved = n, true
		}
	default:
		return
	}
	s.setLayout(a, w, h)
}

// DragEnd: the button went up. The new size goes into the config.
func (s *IndexScreen) DragEnd(a *App) {
	d, moved := s.drag, s.drag != dragNone && s.dragMoved
	s.drag, s.dragMoved = dragNone, false
	if !moved || !s.saveConfig(a) {
		return
	}
	if d == dragName {
		a.Status("Name column: %d columns, saved. The ( and ) keys change it too", a.cfg.General.NameWidth)
		return
	}
	a.Status("New pane size saved. Two quick clicks on the line: the size NeoPine chooses")
}

// --- the folder pane ---

// syncFolders makes the folder pane, or drops it, and loads what it
// shows.
func (s *IndexScreen) syncFolders(a *App) tea.Cmd {
	if s.lay.fw == 0 {
		s.fl, s.inFolders = nil, false
		return nil
	}
	if s.fl == nil {
		s.fl = newFolderList(false)
		s.fl.pane = true
	}
	s.fl.h = max(1, a.h-4)
	if len(s.fl.rows) == 0 {
		s.fl.rebuild(a)
	}
	if !s.inFolders {
		// The keys are in the list of messages: the pane shows which
		// folder is open.
		s.fl.selectOpen(a)
	}
	return s.fl.Fetch(a)
}

// folderLines draws the folder pane.
func (s *IndexScreen) folderLines(a *App, w, h int) []string {
	if s.fl == nil {
		return nil
	}
	return s.fl.paneLines(a, w, h, s.inFolders)
}

// wanted is the folder the user looks at: the one that opens now, else
// the open one.
func (a *App) wanted() (*Account, string) {
	if o := a.opening; o != nil {
		return o.acct, o.name
	}
	if f := a.folder; f != nil {
		return f.acct, f.name
	}
	return nil, ""
}

// find gives the row of a folder; -1 = it is not in the list.
func (s *FolderList) find(ac *Account, name string) int {
	for i, r := range s.rows {
		if r.isFolder() && r.acct == ac && r.folder.Name == name {
			return i
		}
	}
	return -1
}

// selectOpen puts the selection on the open folder.
func (s *FolderList) selectOpen(a *App) {
	if i := s.find(a.wanted()); i >= 0 {
		s.sel = i
	}
}

// settle keeps the selected row on the screen. In the pane the wheel may
// scroll it away: only a new selection brings it back.
func (s *FolderList) settle() {
	if !s.pane {
		s.scroll()
		return
	}
	if s.sel != s.shown {
		s.scroll()
		s.shown = s.sel
	}
	s.top = max(0, min(s.top, len(s.rows)-s.h))
}

// refresh asks for the counts again when they may be old. The pane
// stays on the screen while new mail comes and mail moves.
func (s *FolderList) refresh() {
	if !s.stale || time.Since(s.askedAt) < paneCountsEvery {
		return
	}
	s.stale = false
	s.asked = map[string]bool{}
}

// paneLines draws the folders in a narrow column: the name of each
// account, and its folders with the count of new mail. focus: the keys
// go to the pane, and the selected folder has the bar. The open folder
// has the bar of a pane without the keys.
func (s *FolderList) paneLines(a *App, w, h int, focus bool) []string {
	th := a.th
	s.h = h
	if len(s.rows) == 0 {
		s.rebuild(a)
	}
	s.settle()
	wantAcct, wantName := a.wanted()
	out := make([]string, 0, h)
	for i := s.top; i < min(len(s.rows), s.top+h); i++ {
		r := s.rows[i]
		if r.header {
			name := r.acct.Name()
			switch {
			case r.acct.Connecting:
				name += " ..."
			case r.acct.Offline:
				name += " (offline)"
			case r.acct.Err != nil:
				name += " (error)"
			}
			out = append(out, th.Section.Render(" "+msg.Truncate(th.T(name), w-2, th.Icons.More)))
			continue
		}
		f := r.folder
		k := key(r.acct, f.Name)
		if of := a.folder; of != nil && of.acct == r.acct && of.name == f.Name {
			// The open folder: its counts are known. They stay when
			// another folder opens.
			unseen, _ := of.Counts()
			s.counts[k] = mail.Folder{Name: f.Name, Messages: of.Count(), Unseen: unseen}
		}
		// The bar is on the open folder, or on the one that opens now:
		// ] ] ] shows at once where it goes.
		open := r.acct == wantAcct && f.Name == wantName
		if c, ok := s.counts[k]; ok {
			f.Messages, f.Unseen = c.Messages, c.Unseen
		}
		icon := th.FolderIcon(f)
		if icon != "" {
			icon = msg.Pad(icon, 3)
		}
		name := f.Leaf()
		if f.NoSelect {
			name += f.Delim
		}
		count := ""
		if f.Unseen > 0 {
			count = strconv.Itoa(f.Unseen)
		}
		left := " " + strings.Repeat(" ", min(6, 2*f.Depth())) + icon + th.T(name)
		left = msg.Truncate(left, max(1, w-len(count)-2), th.Icons.More)
		line := left + strings.Repeat(" ", max(1, w-msg.Width(left)-len(count)-1)) + count + " "
		switch {
		case focus && i == s.sel:
			out = append(out, th.Selected.Render(msg.Pad(line, w)))
		case open:
			out = append(out, th.SelectedOff.Render(msg.Pad(line, w)))
		case f.Unseen > 0:
			out = append(out, th.Unseen.Render(line))
		default:
			out = append(out, line)
		}
	}
	return out
}

// folderKeys is the key menu while the keys go to the folder pane.
func folderPaneKeys() []Key {
	return []Key{
		K("?", "Help"), K("<", "FldrList"), K(">", "[Open]"), K("P", "PrevFldr"),
		K("N", "NextFldr"), K("-", "PrevPage"), K("Spc", "NextPage"), K("Tab", "Messages"),
		K("W", "WhereIs"), K("^R", "Refresh"), K("G", "GotoFldr"),
		K("M", "Main Menu"), K("C", "Compose"), K("L", "ListFldrs"),
		K("[", "PrevFldr"), K("]", "NextFldr"),
		K("=", "Preview"), K("\\", "FldrPane"), K("~", "Layout"), K("Q", "Quit"),
	}
}

// folderKey handles a key while the keys go to the folder pane. The pane
// only moves and opens: the commands that add, rename or delete a folder
// are in the folder list (L), and the commands for messages do nothing
// here (D must not delete a message the user does not look at).
func (s *IndexScreen) folderKey(a *App, k string, m tea.KeyPressMsg) (tea.Cmd, bool) {
	switch k {
	case "up", "p", "k", "ctrl+p", "down", "n", "j", "ctrl+n", "-", "pgup", "ctrl+y",
		"space", "pgdown", "ctrl+v", "home", "end", "w", "/", "ctrl+r":
		return s.fl.HandleKey(a, k, m)
	case "b":
		return s.fl.HandleKey(a, "pgup", m)
	case "+":
		return s.fl.HandleKey(a, "pgdown", m)
	case "enter", ">", "right", ".":
		return s.openSelected(a), true
	case "tab", "i", "f4":
		s.inFolders = false
	case "<", ",", "left", "esc":
		a.Pop()
		a.Push(newFolderList(false))
	case "g":
		s.inFolders = false
		return a.gotoFolder(), true
	case "[", "{":
		return s.stepFolder(a, -1), true
	case "]", "}":
		return s.stepFolder(a, 1), true
	case "=":
		s.togglePreview(a)
	case "\\":
		s.toggleFolders(a)
	case "~":
		s.toggleSide(a)
	case "q", "ctrl+c", "?", "ctrl+g", "f1", "m", "f2", "l", "f3", "c", "a":
		return nil, false // the commands of every screen (not S: in the index it is Move, as V)
	default:
		if len(k) == 1 || strings.HasPrefix(k, "ctrl+") {
			a.Error("Command %q is for messages: Tab goes back to them. L has the commands for folders", k)
		}
	}
	return nil, true
}

// openSelected opens the folder the pane has selected, and gives the
// keys back to the list of messages.
func (s *IndexScreen) openSelected(a *App) tea.Cmd {
	r := s.fl.current()
	if r == nil {
		return nil
	}
	if r.folder.NoSelect {
		a.Error("%q holds only folders, it has no messages", r.folder.Name)
		return nil
	}
	s.inFolders = false
	if f := a.folder; f != nil && f.acct == r.acct && f.name == r.folder.Name {
		return nil // it is open
	}
	a.Status("Opening %q...", r.folder.Name)
	return a.openCmd(r.acct, r.folder.Name, false, true)
}

// stepFolder opens the folder before (d = -1) or after (d = 1) the open
// one, in the order of the folder list: the [ and ] keys. The folder
// pane need not be on the screen. Keys in a row go on from the folder
// that opens now, so ] ] ] goes three folders down.
func (s *IndexScreen) stepFolder(a *App, d int) tea.Cmd {
	fl := s.fl
	if fl == nil {
		fl = newFolderList(false)
	}
	if len(fl.rows) == 0 {
		fl.rebuild(a)
	}
	ac, name := a.wanted()
	if a.opening == nil && s.stepFrom != nil && s.stepFrom == a.folder {
		// The folder of the last step did not open (the server said
		// no): go on from it, else the key would ask for it for ever.
		ac, name = s.stepAcct, s.stepName
	}
	i := fl.find(ac, name)
	switch {
	case i >= 0:
		i += d
	case d < 0:
		i = len(fl.rows) - 1 // the open folder is not in the list: start at an end
	default:
		i = 0
	}
	for ; i >= 0 && i < len(fl.rows); i += d {
		if r := fl.rows[i]; r.isFolder() && !r.folder.NoSelect {
			break
		}
	}
	if i < 0 {
		a.Status("Already on first folder")
		return nil
	}
	if i >= len(fl.rows) {
		a.Status("Already on last folder")
		return nil
	}
	r := fl.rows[i]
	if s.fl != nil && s.inFolders {
		s.fl.sel = i // the keys are in the pane: its bar goes with the step
	}
	s.stepFrom, s.stepAcct, s.stepName = a.folder, r.acct, r.folder.Name
	a.Status("Opening %q...", r.folder.Name)
	return a.openCmd(r.acct, r.folder.Name, false, true)
}

// folderMouse: the wheel scrolls the pane, a click opens a folder.
func (s *IndexScreen) folderMouse(a *App, ev MouseEvent) tea.Cmd {
	fl := s.fl
	if fl == nil {
		return nil
	}
	switch ev.Kind {
	case MouseWheelUp:
		fl.top = max(0, fl.top-3)
	case MouseWheelDown:
		fl.top = max(0, min(len(fl.rows)-fl.h, fl.top+3))
	case MouseClick, MouseDouble:
		i := fl.top + ev.Y
		if i < 0 || i >= len(fl.rows) || !fl.rows[i].isFolder() {
			return nil
		}
		fl.sel = i
		return s.openSelected(a)
	}
	return nil
}

// --- the keys that change the panes ---

func (s *IndexScreen) saveConfig(a *App) bool {
	if err := a.cfg.Save(); err != nil {
		a.Error("Cannot save the config: %v", err)
		return false
	}
	return true
}

// togglePreview turns the preview pane on or off (the = key), and keeps
// the choice in the config.
func (s *IndexScreen) togglePreview(a *App) {
	on := !config.Bool(a.cfg.General.Preview, false)
	a.cfg.General.Preview = &on
	if !s.saveConfig(a) {
		return
	}
	l := s.layout(a, a.w, max(1, a.h-4))
	empty := a.folder == nil || a.folder.Count() == 0
	switch {
	case !on:
		a.Status("Preview off")
	case l.ph == 0 && !empty:
		a.Status("Preview on. This screen is too small for it: it needs %d lines", previewMinRows+4)
	default:
		a.Status("Preview on: Space and - page its text, = turns it off, ~ moves it")
	}
}

// toggleFolders turns the folder pane on or off (the \ key).
func (s *IndexScreen) toggleFolders(a *App) {
	on := !config.Bool(a.cfg.General.FolderPane, false)
	a.cfg.General.FolderPane = &on
	if !s.saveConfig(a) {
		return
	}
	switch l := s.layout(a, a.w, max(1, a.h-4)); {
	case !on:
		s.inFolders = false
		a.Status("Folder pane off")
	case l.fw == 0:
		a.Status("Folder pane on. This screen is too narrow for it: it needs %d columns", folderPaneMin+1+listMinCols)
	default:
		a.Status("Folder pane on: < goes to it, Return opens a folder, \\ turns it off")
	}
}

// toggleSide moves the preview: below the list of messages, or at its
// right (the ~ key). It turns the preview on.
func (s *IndexScreen) toggleSide(a *App) {
	g := &a.cfg.General
	right := g.PreviewSide != "right"
	g.PreviewSide = "below"
	if right {
		g.PreviewSide = "right"
	}
	on := true
	g.Preview = &on
	if !s.saveConfig(a) {
		return
	}
	l := s.layout(a, a.w, max(1, a.h-4))
	empty := a.folder == nil || a.folder.Count() == 0
	switch {
	case !right:
		a.Status("Preview below the list: ~ puts it at the right")
	case l.side || empty:
		a.Status("Preview at the right: ~ puts it below the list")
	case l.ph > 0:
		a.Status("Preview at the right. This screen is too small for it: the preview is below")
	default:
		a.Status("Preview at the right. This screen is too small for it")
	}
}
