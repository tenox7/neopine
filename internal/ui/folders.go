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
	acct   *Account // nil: the two rows for all accounts together
	folder mail.Folder
	header bool
	total  bool // the sums of the account's folders (sizes.go)
}

// isFolder: the row is a folder, not a title or a line of sums.
func (r folderRow) isFolder() bool { return !r.header && !r.total }

// FolderList is Pine's FOLDER LIST, with one collection per account.
type FolderList struct {
	baseScreen
	rows   []folderRow
	sel    int
	top    int
	h      int
	only   *Account // picker: one account only
	pick   func(a *App, name string) tea.Cmd
	asked  map[string]bool  // STATUS requested
	asking map[*Account]int // of them: no answer yet
	counts map[string]mail.Folder

	// The folder pane of the index (panes.go).
	pane    bool      // it is the pane: narrow lines, only the keys that move
	shown   int       // the row that was put on the screen last: the wheel may scroll it away
	askedAt time.Time // when the counts were asked last
	stale   bool      // the counts may be old: ask again
}

func newFolderList(_ bool) *FolderList {
	return &FolderList{asked: map[string]bool{}, asking: map[*Account]int{}, counts: map[string]mail.Folder{}, sel: -1}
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
		K("^R", "Refresh"), K("Z", "Sizes"), K("F", "Search"), K("I", "Index"), K("C", "Compose"), K("Q", "Quit"),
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
	s.addTotals()
	// Keep the selection, else start on the open folder.
	s.sel = -1
	for i, r := range s.rows {
		if !r.isFolder() {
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
		if s.rows[i].isFolder() {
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
	if s.sel < 0 || s.sel >= len(s.rows) || !s.rows[s.sel].isFolder() {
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
				if s.rows[i].isFolder() && strings.Contains(strings.ToLower(s.rows[i].folder.Name), v) {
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
	case "z":
		if s.pick != nil {
			return nil, false
		}
		return a.countSizes(), true
	case "f":
		if s.pick != nil {
			return nil, false
		}
		return a.searchPrompt(), true
	case "ctrl+r":
		s.asked = map[string]bool{}
		var cmds []tea.Cmd
		for _, ac := range a.accounts {
			ac.staleSizes()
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
		if m.from == s {
			s.asking[m.acct]--
		}
		if m.err == nil {
			s.counts[key(m.acct, m.f.Name)] = m.f
		}
	}
	return nil
}

type folderStatusMsg struct {
	from *FolderList // the list that asked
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
	// The rows of sums under the selected folder show with it: at the
	// end of the list no key would bring them onto the screen.
	end := s.sel
	for end+1 < len(s.rows) && (s.rows[end+1].total || s.rows[end+1].acct == nil) {
		end++
	}
	if s.sel < s.top {
		s.top = s.sel
	}
	if end >= s.top+s.h {
		s.top = min(s.sel, end-s.h+1)
	}
	// Show the collection header of the first folder when near the top.
	if s.top > 0 && s.rows[s.top-1].header && end < s.top+s.h-1 {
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
		if !r.isFolder() || r.folder.NoSelect || r.folder.Messages >= 0 || !r.acct.Connected {
			continue
		}
		if !s.asked[key(r.acct, r.folder.Name)] {
			cmds = append(cmds, s.statusCmd(r.acct, r.folder.Name))
		}
	}
	// The totals count the folders that are not on the screen too. They
	// are asked for one at a time, so no command of the user waits long.
	for _, ac := range a.accounts {
		if s.pane || s.pick != nil || !ac.Connected || s.asking[ac] > 0 {
			continue
		}
		for _, f := range ac.Folders {
			if !f.NoSelect && f.Messages < 0 && !s.asked[key(ac, f.Name)] {
				cmds = append(cmds, s.statusCmd(ac, f.Name))
				break
			}
		}
	}
	cmds = append(cmds, s.sizeCmds(a)...)
	return tea.Batch(cmds...)
}

// statusCmd asks the store for the counts of one folder.
func (s *FolderList) statusCmd(ac *Account, name string) tea.Cmd {
	s.asked[key(ac, name)] = true
	s.asking[ac]++
	s.askedAt = time.Now()
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		f, err := ac.Store.Status(ctx, name)
		f.Name = name
		return folderStatusMsg{from: s, acct: ac, f: f, err: err}
	}
}

func (s *FolderList) Mouse(a *App, ev MouseEvent) tea.Cmd {
	switch ev.Kind {
	case MouseWheelUp:
		s.move(-1)
	case MouseWheelDown:
		s.move(1)
	case MouseClick, MouseDouble:
		i := s.top + ev.Y - 1
		if i >= 0 && i < len(s.rows) && s.rows[i].isFolder() {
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
	sizes := s.showSizes(a, w)
	totals := map[*Account]folderTotal{}
	out := []string{""}
	if len(s.rows) == 0 {
		return append(out, centered("[No accounts are configured. Use S A in the main menu.]", w))
	}
	for i := s.top; i < min(len(s.rows), s.top+s.h); i++ {
		r := s.rows[i]
		if r.header {
			text := "All accounts"
			if r.acct != nil {
				state := ""
				switch {
				case r.acct.Connecting:
					state = "  connecting..."
				case r.acct.Err != nil:
					state = "  " + r.acct.Err.Error()
				case len(r.acct.Folders) == 0 && r.acct.Connected:
					state = "  (loading)"
				}
				text = fmt.Sprintf("Folder-collection <%s>  (%s)%s", r.acct.Name(), r.acct.where(), state)
			}
			title := " " + msg.Truncate(th.T(text), w-10, th.Icons.More) + " "
			side := max(2, (w-msg.Width(title))/2)
			out = append(out, th.Rule.Render(strings.Repeat(th.Border.Top, side))+th.Section.Render(title)+th.Rule.Render(strings.Repeat(th.Border.Top, max(0, w-side-msg.Width(title)))))
			continue
		}
		if r.total {
			out = append(out, s.totalLine(a, s.totalOf(a, r.acct, totals), sizes, w))
			continue
		}
		f := s.withCounts(a, r.acct, r.folder)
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
			counts = countsText(f.Messages, f.Unseen)
		}
		open := a.folder != nil && a.folder.acct == r.acct && a.folder.name == f.Name
		left := "    " + indent + icon + th.T(name)
		if open {
			left += " " + th.Icons.Bullet
		}
		size := ""
		if sizes {
			size = s.sizeOf(a, r)
		}
		line := s.rowLine(a, left, counts, size, sizes, w)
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

// withCounts gives the folder with the newest counts the list has.
func (s *FolderList) withCounts(a *App, ac *Account, f mail.Folder) mail.Folder {
	if c, ok := s.counts[key(ac, f.Name)]; ok {
		f.Messages, f.Unseen = c.Messages, c.Unseen
	}
	if of := a.folder; of != nil && of.acct == ac && of.name == f.Name {
		f.Messages = of.Count()
		f.Unseen, _ = of.Counts()
	}
	return f
}

// countsText: "42", or "3 new / 42".
func countsText(messages, unseen int) string {
	if unseen > 0 {
		return fmt.Sprintf("%d new / %d", unseen, messages)
	}
	return fmt.Sprintf("%d", messages)
}

// rowLine is one line of the list: the name at the left; at the right
// the counts and, when the list has that column, the size.
func (s *FolderList) rowLine(a *App, left, counts, size string, sizes bool, w int) string {
	right := counts
	if sizes {
		// A column of its own, so the counts stay in a column too.
		right = fmt.Sprintf("%s  %*s", counts, sizeCols, size)
	}
	left = msg.Truncate(left, w-len(right)-2, a.th.Icons.More)
	pad := w - msg.Width(left) - msg.Width(right) - 2
	return left + strings.Repeat(" ", max(1, pad)) + right + "  "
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
