package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

type folderRow struct {
	acct   *Account
	folder mail.Folder
	header bool
}

// FolderList is Pine's FOLDER LIST, with one collection per account.
type FolderList struct {
	baseScreen
	rows   []folderRow
	sel    int
	top    int
	h      int
	only   *Account // picker: one account only
	pick   func(a *App, name string) tea.Cmd
	asked  map[string]bool // STATUS requested
	counts map[string]mail.Folder

	// The folder pane of the index (panes.go).
	pane    bool      // it is the pane: narrow lines, only the keys that move
	shown   int       // the row that was put on the screen last: the wheel may scroll it away
	askedAt time.Time // when the counts were asked last
	stale   bool      // the counts may be old: ask again
}

func newFolderList(_ bool) *FolderList {
	return &FolderList{asked: map[string]bool{}, counts: map[string]mail.Folder{}, sel: -1}
}

// newFolderPicker lists one account's folders and hands the choice back.
func newFolderPicker(ac *Account, pick func(a *App, name string) tea.Cmd) *FolderList {
	fl := newFolderList(true)
	fl.only, fl.pick = ac, pick
	return fl
}

func (s *FolderList) Title() string {
	if s.pick != nil {
		return "SELECT FOLDER"
	}
	return "FOLDER LIST"
}

func (s *FolderList) Info(a *App) string { return folderInfo(a) }

func (s *FolderList) Keys(a *App) []Key {
	if s.pick != nil {
		return []Key{K("?", "Help"), K("<", "Cancel"), K("Ret", "[Select]"), K("P", "PrevFldr"), K("N", "NextFldr"), K("W", "WhereIs")}
	}
	return []Key{
		K("?", "Help"), K("<", "Main Menu"), K(">", "[ViewFldr]"), K("P", "PrevFldr"),
		K("N", "NextFldr"), K("-", "PrevPage"), K("Spc", "NextPage"), K("A", "Add"),
		K("D", "Delete"), K("R", "Rename"), K("W", "WhereIs"),
		K("^R", "Refresh"), K("I", "Index"), K("C", "Compose"), K("Q", "Quit"),
	}
}

func key(ac *Account, name string) string { return ac.Name() + "\x00" + name }

func (s *FolderList) rebuild(a *App) {
	var cur folderRow
	if s.sel >= 0 && s.sel < len(s.rows) {
		cur = s.rows[s.sel]
	}
	s.rows = s.rows[:0]
	for _, ac := range a.accounts {
		if s.only != nil && ac != s.only {
			continue
		}
		s.rows = append(s.rows, folderRow{acct: ac, header: true})
		for _, f := range sortFolders(ac.Folders) {
			s.rows = append(s.rows, folderRow{acct: ac, folder: f})
		}
	}
	// Keep the selection, else start on the open folder.
	s.sel = -1
	for i, r := range s.rows {
		if r.header {
			continue
		}
		if cur.acct != nil && r.acct == cur.acct && r.folder.Name == cur.folder.Name {
			s.sel = i
			break
		}
		if cur.acct == nil && a.folder != nil && r.acct == a.folder.acct && r.folder.Name == a.folder.name {
			s.sel = i
		}
	}
	if s.sel < 0 {
		s.sel = s.next(0, 1)
	}
	s.shown = -1
}

// next finds the next selectable row from i in direction d.
func (s *FolderList) next(i, d int) int {
	for ; i >= 0 && i < len(s.rows); i += d {
		if !s.rows[i].header {
			return i
		}
	}
	return -1
}

func (s *FolderList) move(d int) {
	if n := s.next(s.sel+d, d); n >= 0 {
		s.sel = n
	}
}

func (s *FolderList) current() *folderRow {
	if s.sel < 0 || s.sel >= len(s.rows) || s.rows[s.sel].header {
		return nil
	}
	return &s.rows[s.sel]
}

func (s *FolderList) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	page := max(1, s.h-1)
	switch k {
	case "up", "p", "k", "ctrl+p":
		s.move(-1)
	case "down", "n", "j", "ctrl+n", "tab":
		s.move(1)
	case "-", "pgup", "ctrl+y":
		for i := 0; i < page; i++ {
			s.move(-1)
		}
	case "space", "pgdown", "ctrl+v":
		for i := 0; i < page; i++ {
			s.move(1)
		}
	case "home":
		for i := 0; i < len(s.rows); i++ {
			s.move(-1)
		}
	case "end":
		for i := 0; i < len(s.rows); i++ {
			s.move(1)
		}
	case "enter", ">", "v", "right", ".":
		return s.choose(a), true
	case "<", ",", "left", "esc":
		a.Pop()
	case "w", "/":
		a.Input("Folder name to search for: ", "", func(a *App, v string) tea.Cmd {
			v = strings.ToLower(strings.TrimSpace(v))
			for k := 1; k <= len(s.rows); k++ {
				i := (s.sel + k) % len(s.rows)
				if !s.rows[i].header && strings.Contains(strings.ToLower(s.rows[i].folder.Name), v) {
					s.sel = i
					return nil
				}
			}
			a.Status("No folder matches %q", v)
			return nil
		})
	case "a":
		if s.pick != nil {
			return nil, false
		}
		return s.add(a), true
	case "d":
		if s.pick != nil {
			return nil, false
		}
		return s.del(a), true
	case "r":
		if s.pick != nil {
			return nil, false
		}
		return s.rename(a), true
	case "ctrl+r":
		s.asked = map[string]bool{}
		var cmds []tea.Cmd
		for _, ac := range a.accounts {
			if ac.Connected {
				cmds = append(cmds, a.foldersCmd(ac))
			}
		}
		a.Status("Refreshing folder list")
		return tea.Batch(cmds...), true
	default:
		return nil, false
	}
	return nil, true
}

func (s *FolderList) choose(a *App) tea.Cmd {
	r := s.current()
	if r == nil {
		return nil
	}
	if s.pick != nil {
		a.Pop()
		return s.pick(a, r.folder.Name)
	}
	if r.folder.NoSelect {
		a.Error("%q holds only folders, it has no messages", r.folder.Name)
		return nil
	}
	a.Status("Opening %q...", r.folder.Name)
	return a.openCmd(r.acct, r.folder.Name, false, true)
}

func (s *FolderList) add(a *App) tea.Cmd {
	ac := a.Account()
	if r := s.current(); r != nil {
		ac = r.acct
	}
	if ac == nil || a.refuse(ac) {
		return nil
	}
	a.Input(fmt.Sprintf("Name of new folder in <%s> : ", ac.Name()), "", func(a *App, v string) tea.Cmd {
		name := strings.TrimSpace(v)
		if name == "" {
			return nil
		}
		return a.op(fmt.Sprintf("Folder %q created", name), false, func(ctx context.Context) error {
			return ac.Store.CreateFolder(ctx, name)
		})
	})
	return nil
}

func (s *FolderList) del(a *App) tea.Cmd {
	r := s.current()
	if r == nil {
		return nil
	}
	ac, name := r.acct, r.folder.Name
	if a.refuse(ac) {
		return nil
	}
	if strings.EqualFold(name, "INBOX") {
		a.Error("Cannot delete INBOX")
		return nil
	}
	a.Status("Counting the messages in %q...", name)
	// Moves that wait go first: they name messages of a folder.
	return tea.Batch(a.startMoves(true), a.deleteFolder(ac, name))
}

func (s *FolderList) rename(a *App) tea.Cmd {
	r := s.current()
	if r == nil {
		return nil
	}
	ac, name := r.acct, r.folder.Name
	if a.refuse(ac) {
		return nil
	}
	a.Input(fmt.Sprintf("Rename %q to : ", name), name, func(a *App, v string) tea.Cmd {
		to := strings.TrimSpace(v)
		if to == "" || to == name {
			return nil
		}
		if len(a.moves) > 0 || a.moving > 0 {
			// The moves name the folder: they must be done first.
			a.Error("Mail is still moving. Nothing renamed: try again in a moment")
			return a.startMoves(true)
		}
		return a.op(fmt.Sprintf("Folder %q renamed to %q", name, to), false, func(ctx context.Context) error {
			return ac.Store.RenameFolder(ctx, name, to)
		})
	})
	return nil
}

func (s *FolderList) Update(a *App, m tea.Msg) tea.Cmd {
	switch m := m.(type) {
	case foldersMsg:
		// Counts that come with the list are newer than the ones kept.
		for _, f := range m.folders {
			if m.err == nil && f.Messages >= 0 {
				delete(s.counts, key(m.acct, f.Name))
			}
		}
		s.rebuild(a)
	case folderStatusMsg:
		if m.err == nil {
			s.counts[key(m.acct, m.f.Name)] = m.f
		}
	}
	return nil
}

type folderStatusMsg struct {
	acct *Account
	f    mail.Folder
	err  error
}

// scroll moves the visible rows (top) so the selected row shows. Fetch
// calls it too: it runs before View, and must see the rows View will show.
func (s *FolderList) scroll() {
	if s.sel < 0 || s.sel >= len(s.rows) {
		return
	}
	if s.sel < s.top {
		s.top = s.sel
	}
	if s.sel >= s.top+s.h {
		s.top = s.sel - s.h + 1
	}
	// Show the collection header of the first folder when near the top.
	if s.top > 0 && s.rows[s.top-1].header && s.sel < s.top+s.h-1 {
		s.top--
	}
}

// Fetch asks for message counts of the visible folders that lack them.
func (s *FolderList) Fetch(a *App) tea.Cmd {
	if len(s.rows) == 0 {
		s.rebuild(a)
	}
	if s.h == 0 {
		s.h = max(1, a.h-5)
	}
	s.settle()
	s.refresh()
	var cmds []tea.Cmd
	for i := s.top; i < min(len(s.rows), s.top+s.h); i++ {
		r := s.rows[i]
		k := key(r.acct, r.folder.Name)
		if r.header || r.folder.NoSelect || r.folder.Messages >= 0 || s.asked[k] || !r.acct.Connected {
			continue
		}
		s.asked[k] = true
		s.askedAt = time.Now()
		ac, name := r.acct, r.folder.Name
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := ctxT()
			defer cancel()
			f, err := ac.Store.Status(ctx, name)
			f.Name = name
			return folderStatusMsg{acct: ac, f: f, err: err}
		})
	}
	return tea.Batch(cmds...)
}

func (s *FolderList) Mouse(a *App, ev MouseEvent) tea.Cmd {
	switch ev.Kind {
	case MouseWheelUp:
		s.move(-1)
	case MouseWheelDown:
		s.move(1)
	case MouseClick, MouseDouble:
		i := s.top + ev.Y - 1
		if i >= 0 && i < len(s.rows) && !s.rows[i].header {
			if s.sel == i || ev.Kind == MouseDouble {
				s.sel = i
				return s.choose(a)
			}
			s.sel = i
		}
	}
	return nil
}

func (s *FolderList) View(a *App, w, h int) []string {
	th := a.th
	s.h = h - 1
	if len(s.rows) == 0 {
		s.rebuild(a)
	}
	s.scroll()
	out := []string{""}
	if len(s.rows) == 0 {
		return append(out, centered("[No accounts are configured. Use S A in the main menu.]", w))
	}
	for i := s.top; i < min(len(s.rows), s.top+s.h); i++ {
		r := s.rows[i]
		if r.header {
			state := ""
			switch {
			case r.acct.Connecting:
				state = "  connecting..."
			case r.acct.Err != nil:
				state = "  " + r.acct.Err.Error()
			case len(r.acct.Folders) == 0 && r.acct.Connected:
				state = "  (loading)"
			}
			title := " " + msg.Truncate(th.T(fmt.Sprintf("Folder-collection <%s>  (%s)%s", r.acct.Name(), r.acct.where(), state)), w-10, th.Icons.More) + " "
			side := max(2, (w-msg.Width(title))/2)
			out = append(out, th.Rule.Render(strings.Repeat(th.Border.Top, side))+th.Section.Render(title)+th.Rule.Render(strings.Repeat(th.Border.Top, max(0, w-side-msg.Width(title)))))
			continue
		}
		f := r.folder
		if c, ok := s.counts[key(r.acct, f.Name)]; ok {
			f.Messages, f.Unseen = c.Messages, c.Unseen
		}
		if of := a.folder; of != nil && of.acct == r.acct && of.name == f.Name {
			f.Messages = of.Count()
			f.Unseen, _ = of.Counts()
		}
		indent := strings.Repeat("  ", f.Depth())
		icon := th.FolderIcon(f)
		if icon != "" {
			icon = msg.Pad(icon, 3)
		}
		name := f.Leaf()
		if f.NoSelect {
			name += f.Delim
		}
		counts := ""
		if f.Messages >= 0 {
			counts = fmt.Sprintf("%d", f.Messages)
			if f.Unseen > 0 {
				counts = fmt.Sprintf("%d new / %d", f.Unseen, f.Messages)
			}
		}
		open := a.folder != nil && a.folder.acct == r.acct && a.folder.name == f.Name
		left := "    " + indent + icon + th.T(name)
		if open {
			left += " " + th.Icons.Bullet
		}
		left = msg.Truncate(left, w-len(counts)-2, th.Icons.More)
		pad := w - msg.Width(left) - msg.Width(counts) - 2
		line := left + strings.Repeat(" ", max(1, pad)) + counts + "  "
		switch {
		case i == s.sel:
			out = append(out, th.Selected.Render(msg.Pad(line, w)))
		case f.Unseen > 0:
			out = append(out, th.Unseen.Render(line))
		default:
			out = append(out, line)
		}
	}
	return out
}

func (s *FolderList) Help() string { return helpFolders }

// sortFolders puts INBOX first and the rest by name, keeping children
// under their parents.
func sortFolders(in []mail.Folder) []mail.Folder {
	out := append([]mail.Folder(nil), in...)
	sort.SliceStable(out, func(i, j int) bool {
		ii, jj := strings.EqualFold(out[i].Name, "INBOX"), strings.EqualFold(out[j].Name, "INBOX")
		if ii != jj {
			return ii
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out
}
