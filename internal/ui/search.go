package ui

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// The search of all folders: F in the main menu and in the folder list.
//
// / in the index is the filter of one folder (filter.go). F asks every
// folder of every account that is online for the messages with a text in
// their header or text, and lists what it finds, the newest first, while
// it searches. Return on a message opens it in its own folder, where the
// commands work as always; < there comes back to the list.
//
// A search only reads. An IMAP account is searched on a connection of
// its own (as the Z key of the folder list), so the folder on the screen
// does not wait for it. Leaving the list stops the search.

const (
	searchMaxFolder = 500             // messages listed of one folder: the newest ones
	searchTimeout   = 5 * time.Minute // one folder
)

// searchOwnKinds are the backends that get a connection of their own for
// a search. The others (mail in files, the demo account) are searched on
// the account's store: they need no network, and a second store on the
// same files would hold locks the first one needs.
var searchOwnKinds = map[string]bool{"imap": true}

// searchHit is one message the search found.
type searchHit struct {
	acct   *Account
	folder string
	role   mail.Role
	env    *mail.Envelope
}

// searchRun is one search: what it found, and the folders it has left.
type searchRun struct {
	seq    int
	text   string
	ctx    context.Context
	cancel context.CancelFunc
	accts  []*searchAcct

	hits     []searchHit // the newest first
	folders  int         // folders to search
	done     int         // folders searched, or given up
	failed   int
	err      error    // the first one
	more     int      // messages found that are not listed (over searchMaxFolder in a folder)
	skipped  []string // accounts that are not online
	started  time.Time
	took     time.Duration
	finished bool
}

// searchAcct is the part of a run for one account. One command of the
// run works for an account at a time: only that command uses st.
type searchAcct struct {
	acct    *Account
	jobs    []string // folders; jobs[0] is searched now
	virtual map[string]bool
	own     bool       // searched on a store of its own
	st      mail.Store // that store, once it is connected
}

type searchHitsMsg struct {
	run    int
	sa     *searchAcct
	folder string
	envs   []*mail.Envelope
	found  int // messages the folder has with the text
	err    error
	fatal  bool // no connection: the other folders of the account are not searched
}

// hitCheckMsg: the header of a found message in its folder, as the
// folder has it now.
type hitCheckMsg struct {
	hit  searchHit
	envs []*mail.Envelope
	err  error
}

// searchPrompt asks for the text and starts the search.
func (a *App) searchPrompt() tea.Cmd {
	p := a.Input("Search all folders for: ", a.searchText, func(a *App, v string) tea.Cmd {
		v = strings.TrimSpace(v)
		if v == "" {
			return nil
		}
		return a.startSearch(v)
	})
	p.Note = "Finds the messages with this text in the sender, recipients, subject or text, in every folder of every account."
	return nil
}

// startSearch searches every folder for text. It shows the list at once
// and fills it while the folders answer.
func (a *App) startSearch(text string) tea.Cmd {
	a.stopSearch()
	a.searchText = text
	r := &searchRun{text: text, started: time.Now()}
	for _, ac := range a.accounts {
		if ac.Store == nil {
			continue
		}
		if !ac.Connected || ac.Offline {
			r.skipped = append(r.skipped, ac.Name())
			continue
		}
		sa := &searchAcct{acct: ac, own: searchOwnKinds[backend.Kind(ac.Cfg)], virtual: map[string]bool{}}
		var virtual []string
		for _, f := range sortFolders(ac.Folders) {
			switch {
			case f.NoSelect:
			case f.Role == mail.RoleAll || f.Role == mail.RoleFlagged:
				// Gmail's All Mail and Starred show the mail of the other
				// folders again: last, so their copies can be known.
				sa.virtual[f.Name] = true
				virtual = append(virtual, f.Name)
			default:
				sa.jobs = append(sa.jobs, f.Name)
			}
		}
		sa.jobs = append(sa.jobs, virtual...)
		if len(sa.jobs) > 0 {
			r.folders += len(sa.jobs)
			r.accts = append(r.accts, sa)
		}
	}
	a.searchSeq++
	r.seq = a.searchSeq
	r.ctx, r.cancel = context.WithCancel(context.Background())
	if s, ok := a.top().(*SearchScreen); ok {
		s.r, s.sel, s.top, s.moved = r, 0, 0, false
	} else {
		a.Push(&SearchScreen{r: r})
	}
	if len(r.accts) == 0 {
		r.cancel()
		r.finished = true
		a.Error("Nothing to search: no account is online")
		return nil
	}
	a.search = r
	var cmds []tea.Cmd
	for _, sa := range r.accts {
		cmds = append(cmds, a.searchStep(r, sa))
	}
	return tea.Batch(cmds...)
}

// stopSearch stops the search that runs, if one does. The commands that
// run close their connections.
func (a *App) stopSearch() {
	if r := a.search; r != nil {
		r.cancel()
		a.search = nil
	}
}

// searchStep searches the next folder of an account.
func (a *App) searchStep(r *searchRun, sa *searchAcct) tea.Cmd {
	ac := sa.acct
	if len(sa.jobs) > 0 && !(slices.Contains(a.accounts, ac) && ac.Connected) {
		// The account was removed or changed, or went away.
		r.done += len(sa.jobs)
		r.failed += len(sa.jobs)
		if r.err == nil {
			r.err = fmt.Errorf("%s: not connected", ac.Name())
		}
		sa.jobs = nil
	}
	if len(sa.jobs) == 0 {
		if r.allDone() {
			a.searchDone(r)
		}
		return sa.closeCmd()
	}
	folder := sa.jobs[0]
	last := len(sa.jobs) == 1
	st := ac.Store
	env := backend.Env{Credentials: a.creds, Debug: a.debugf}
	text := r.text
	return func() tea.Msg {
		m := searchHitsMsg{run: r.seq, sa: sa, folder: folder}
		if sa.own {
			if st, m.err = sa.ownStore(r.ctx, env); m.err != nil {
				m.fatal = true
				return m
			}
		}
		ctx, cancel := context.WithTimeout(r.ctx, searchTimeout)
		m.envs, m.found, m.err = searchFolder(ctx, st, folder, text)
		cancel()
		if last || r.ctx.Err() != nil {
			sa.closeOwn()
		}
		return m
	}
}

// searchFolder asks one folder for the messages with text, and gives the
// headers of the newest searchMaxFolder of them.
func searchFolder(ctx context.Context, st mail.Store, folder, text string) ([]*mail.Envelope, int, error) {
	uids, err := st.Search(ctx, folder, mail.Query{Text: text})
	if err != nil || len(uids) == 0 {
		return nil, 0, err
	}
	slices.Sort(uids)
	uids = slices.Compact(uids)
	found := len(uids)
	if len(uids) > searchMaxFolder {
		uids = uids[len(uids)-searchMaxFolder:]
	}
	envs, err := st.Envelopes(ctx, folder, uids)
	if err != nil {
		return nil, found, err
	}
	out := envs[:0:0]
	for _, e := range envs {
		if e != nil {
			out = append(out, e)
		}
	}
	return out, found, nil
}

// ownStore gives the account's own store for the run, connected.
func (sa *searchAcct) ownStore(ctx context.Context, env backend.Env) (mail.Store, error) {
	if sa.st != nil {
		return sa.st, nil
	}
	st, err := backend.NewStore(sa.acct.Cfg, env)
	if err != nil {
		return nil, err
	}
	// The search only reads: EXAMINE, not SELECT, so the server changes
	// nothing (\Recent stays for the programs that show new mail by it).
	if ex, ok := st.(mail.Examiner); ok {
		ex.Examine()
	}
	cctx, cancel := context.WithTimeout(ctx, netTimeout)
	defer cancel()
	if err := st.Connect(cctx); err != nil {
		st.Close()
		return nil, err
	}
	sa.st = st
	return st, nil
}

func (sa *searchAcct) closeOwn() {
	if sa.st != nil {
		sa.st.Close()
		sa.st = nil
	}
}

// closeCmd closes the own store, when one is still open, in a command.
// No command of the run works for the account any more.
func (sa *searchAcct) closeCmd() tea.Cmd {
	st := sa.st
	if st == nil {
		return nil
	}
	sa.st = nil
	return func() tea.Msg {
		st.Close()
		return nil
	}
}

func (r *searchRun) allDone() bool {
	for _, sa := range r.accts {
		if len(sa.jobs) > 0 {
			return false
		}
	}
	return true
}

// handleSearchHits takes the answer of one folder.
func (a *App) handleSearchHits(m searchHitsMsg) tea.Cmd {
	r := a.search
	if r == nil || r.seq != m.run {
		return m.sa.closeCmd() // a search that was stopped
	}
	s := a.searchScreen(r)
	if s == nil {
		// The list was left (M, a double click on the title bar...).
		a.stopSearch()
		return m.sa.closeCmd()
	}
	sa := m.sa
	if len(sa.jobs) == 0 || sa.jobs[0] != m.folder {
		return sa.closeCmd()
	}
	sa.jobs = sa.jobs[1:]
	r.done++
	if m.err != nil {
		r.failed++
		if r.err == nil {
			r.err = fmt.Errorf("%s: %s: %w", sa.acct.Name(), m.folder, m.err)
		}
		if m.fatal {
			r.done += len(sa.jobs)
			r.failed += len(sa.jobs)
			sa.jobs = nil
		}
	} else {
		var keep *searchHit
		if s.moved {
			keep = s.selected()
		}
		r.more += m.found - len(m.envs)
		r.add(sa, m.folder, m.envs)
		s.reselect(keep)
	}
	return a.searchStep(r, sa)
}

// add puts the messages of one folder into the list. A message of a
// folder that shows the mail of others (Gmail's All Mail) is listed only
// when no other folder of the account has it.
func (r *searchRun) add(sa *searchAcct, folder string, envs []*mail.Envelope) {
	ac := sa.acct
	role := mail.RoleNone
	if f, ok := ac.FolderInfo(folder); ok {
		role = f.Role
	}
	virtual := sa.virtual[folder]
	ids := map[string]bool{} // Message-IDs the account has in the list, outside such folders
	for _, h := range r.hits {
		if h.acct == ac && !sa.virtual[h.folder] && h.env.MessageID != "" {
			ids[h.env.MessageID] = true
		}
	}
	for _, e := range envs {
		if virtual && e.MessageID != "" && ids[e.MessageID] {
			continue
		}
		r.hits = append(r.hits, searchHit{acct: ac, folder: folder, role: role, env: e})
	}
	if !virtual {
		// Copies found before in such a folder go.
		mine := map[string]bool{}
		for _, e := range envs {
			if e.MessageID != "" {
				mine[e.MessageID] = true
			}
		}
		r.hits = slices.DeleteFunc(r.hits, func(h searchHit) bool {
			return h.acct == ac && sa.virtual[h.folder] && mine[h.env.MessageID]
		})
	}
	sort.SliceStable(r.hits, func(i, j int) bool {
		hi, hj := r.hits[i], r.hits[j]
		if !hi.env.Date.Equal(hj.env.Date) {
			return hi.env.Date.After(hj.env.Date)
		}
		if hi.folder != hj.folder {
			return hi.folder < hj.folder
		}
		return hi.env.UID > hj.env.UID
	})
}

// searchDone ends a run that has asked every folder.
func (a *App) searchDone(r *searchRun) {
	r.finished = true
	r.took = time.Since(r.started)
	if a.search == r {
		a.search = nil
	}
	r.cancel()
}

// searchScreen is the list of the run, when it is still on the stack.
func (a *App) searchScreen(r *searchRun) *SearchScreen {
	for _, s := range a.stack {
		if s, ok := s.(*SearchScreen); ok && s.r == r {
			return s
		}
	}
	return nil
}

// openHit shows a found message in its folder: at once when the folder
// is open, else when it has opened.
func (a *App) openHit(h searchHit) tea.Cmd {
	ac := h.acct
	if !slices.Contains(a.accounts, ac) || ac.Store == nil || !ac.Connected {
		a.Error("The account %q is not connected", ac.Name())
		return nil
	}
	if f := a.folder; f != nil && f.acct == ac && f.name == h.folder {
		return a.showHit(h)
	}
	a.hitWanted = &h
	a.Status("Opening %q...", h.folder)
	return a.openCmd(ac, h.folder, false, false)
}

// showHit shows a found message of the open folder, after a check that
// its UID still names that message.
func (a *App) showHit(h searchHit) tea.Cmd {
	f := a.folder
	uid := h.env.UID
	if f == nil || f.acct != h.acct || f.name != h.folder {
		return nil
	}
	if f.hidden[uid] {
		a.Error("The message waits to be moved out of %q: U in the index takes the move back", h.folder)
		return nil
	}
	if f.filter != nil && !f.passes(uid) && slices.Contains(f.state.UIDs, uid) {
		f.SetFilter("") // the filter of the index hides it
	}
	if f.show(uid) < 0 { // show: a collapsed thread opens
		a.Error("The message is not in %q any more", h.folder)
		return nil
	}
	ac, name := f.acct, f.name
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		envs, err := ac.Store.Envelopes(ctx, name, []mail.UID{uid})
		return hitCheckMsg{hit: h, envs: envs, err: err}
	}
}

func (a *App) handleHitCheck(m hitCheckMsg) tea.Cmd {
	h := m.hit
	f := a.folder
	_, ok := a.top().(*SearchScreen)
	if f == nil || f.acct != h.acct || f.name != h.folder || !ok {
		return nil // the user went on meanwhile
	}
	if m.err != nil {
		a.Error("Cannot open the message: %s", msg.SanitizeLine(m.err.Error()))
		return nil
	}
	if len(m.envs) == 0 || m.envs[0] == nil {
		a.Error("The message is not in %q any more", h.folder)
		return nil
	}
	if !sameMessage(h.env, m.envs[0]) {
		// The folder was made again since the search: the UID names
		// another message now.
		a.Error("%q changed since the search: F searches again", h.folder)
		return nil
	}
	i := f.show(h.env.UID)
	if i < 0 {
		a.Error("The message is not in %q any more", h.folder)
		return nil
	}
	return a.viewMessage(i)
}

// sameMessage tells whether two headers are of one message.
func sameMessage(x, y *mail.Envelope) bool {
	if x.MessageID != "" || y.MessageID != "" {
		return x.MessageID == y.MessageID
	}
	return x.Subject == y.Subject && x.Date.Equal(y.Date)
}

// --- the screen ---

// SearchScreen lists what a search found.
type SearchScreen struct {
	baseScreen
	r        *searchRun
	sel, top int
	moved    bool        // the user moved the cursor: it stays on its message while the list grows
	h        int         // rows for messages
	rows     map[int]int // body row -> hit
}

func (s *SearchScreen) Title() string { return "SEARCH" }

func (s *SearchScreen) Info(a *App) string {
	if s.r == nil {
		return ""
	}
	return fmt.Sprintf("%q  %s", msg.Truncate(s.r.text, 30, "..."), count(len(s.r.hits)))
}

func (s *SearchScreen) Keys(a *App) []Key {
	return []Key{
		K("?", "Help"), K("<", backName(a, s)), K(">", "[ViewMsg]"), K("P", "PrevMsg"),
		K("N", "NextMsg"), K("-", "PrevPage"), K("Spc", "NextPage"), K("F", "Search"),
		K("I", "Index"), K("L", "ListFldrs"), K("M", "Main Menu"), K("Q", "Quit"),
	}
}

// backName names the screen that < goes back to.
func backName(a *App, s Screen) string {
	for i := len(a.stack) - 1; i > 0; i-- {
		if a.stack[i] == s {
			switch a.stack[i-1].(type) {
			case *FolderList:
				return "FldrList"
			case *IndexScreen:
				return "MsgIndex"
			case *MainMenu:
				return "Main Menu"
			case *SearchScreen:
				return "Search"
			}
		}
	}
	return "Back"
}

// selected is the message under the cursor: its account, folder, UID.
func (s *SearchScreen) selected() *searchHit {
	if s.r == nil || s.sel < 0 || s.sel >= len(s.r.hits) {
		return nil
	}
	h := s.r.hits[s.sel]
	return &h
}

// reselect puts the cursor back on a message after the list changed.
func (s *SearchScreen) reselect(h *searchHit) {
	if h == nil {
		return
	}
	for i, x := range s.r.hits {
		if x.acct == h.acct && x.folder == h.folder && x.env.UID == h.env.UID {
			s.sel = i
			return
		}
	}
}

func (s *SearchScreen) move(d int) {
	n := len(s.r.hits)
	s.sel = max(0, min(n-1, s.sel+d))
	s.moved = true
}

func (s *SearchScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	page := max(1, s.h-1)
	switch k {
	case "up", "p", "k", "ctrl+p":
		s.move(-1)
	case "down", "n", "j", "ctrl+n", "tab":
		s.move(1)
	case "-", "pgup", "ctrl+y":
		s.move(-page)
	case "space", "pgdown", "ctrl+v":
		s.move(page)
	case "home":
		s.sel, s.moved = 0, true
	case "end":
		s.move(len(s.r.hits))
	case "enter", ">", "right", ".":
		return s.open(a), true
	case "<", ",", "left", "esc":
		if a.search == s.r {
			a.stopSearch()
			a.Status("Search stopped")
		}
		a.Pop()
	case "f":
		return a.searchPrompt(), true
	default:
		return nil, false
	}
	return nil, true
}

func (s *SearchScreen) open(a *App) tea.Cmd {
	h := s.selected()
	if h == nil {
		if s.r.finished {
			a.Error("No message found")
		} else {
			a.Error("Nothing found yet")
		}
		return nil
	}
	return a.openHit(*h)
}

func (s *SearchScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	i, ok := s.rows[ev.Y]
	switch {
	case ev.Kind == MouseWheelUp:
		s.move(-1)
	case ev.Kind == MouseWheelDown:
		s.move(1)
	case ok && (ev.Kind == MouseClick && s.sel == i || ev.Kind == MouseDouble):
		s.sel, s.moved = i, true
		return s.open(a)
	case ok && ev.Kind == MouseClick:
		s.sel, s.moved = i, true
	}
	return nil
}

// head is the lines above the list: how far the search is, and what
// went wrong.
func (r *searchRun) head() []string {
	n := len(r.hits)
	var out []string
	switch {
	case !r.finished:
		out = append(out, fmt.Sprintf("Searching for %q: %d of %d folders, %s found. < stops", r.text, r.done, r.folders, count(n)))
	case r.folders == 0:
		out = append(out, fmt.Sprintf("Nothing searched for %q: no account is online", r.text))
	case n == 0:
		out = append(out, fmt.Sprintf("No message has %q. %d folder%s searched in %s", r.text, r.folders, plural(r.folders), took(r.took)))
	default:
		folders := map[string]bool{}
		for _, h := range r.hits {
			folders[h.acct.Name()+"\x00"+h.folder] = true
		}
		out = append(out, fmt.Sprintf("%s with %q in %d folder%s. %d folder%s searched in %s",
			count(n), r.text, len(folders), plural(len(folders)), r.folders, plural(r.folders), took(r.took)))
	}
	if r.more > 0 {
		out = append(out, fmt.Sprintf("%d more found: the list has the newest %d of each folder", r.more, searchMaxFolder))
	}
	if r.failed > 0 && r.err != nil {
		out = append(out, fmt.Sprintf("%d folder%s not searched: %s", r.failed, plural(r.failed), msg.SanitizeLine(r.err.Error())))
	}
	if len(r.skipped) > 0 {
		out = append(out, "Not searched (not online): "+strings.Join(r.skipped, ", "))
	}
	return out
}

func took(d time.Duration) string {
	if d < time.Second {
		return "less than 1 s"
	}
	return fmt.Sprintf("%d s", int(d.Round(time.Second)/time.Second))
}

// multi tells whether the list names the account of each folder.
func (r *searchRun) multi() bool {
	return len(r.accts)+len(r.skipped) > 1
}

func (h searchHit) place(multi bool) string {
	if multi {
		return h.acct.Name() + ": " + h.folder
	}
	return h.folder
}

func (s *SearchScreen) View(a *App, w, h int) []string {
	th := a.th
	r := s.r
	lines := make([]string, 0, h)
	for i, l := range r.head() {
		l = msg.Truncate(th.T(l), w-1, th.Icons.More)
		if i > 0 {
			l = th.Dim.Render(l)
		}
		lines = append(lines, l)
	}
	lines = append(lines, "")
	s.rows = map[int]int{}
	s.h = max(1, h-len(lines))
	if s.sel >= len(r.hits) {
		s.sel = max(0, len(r.hits)-1)
	}
	if s.sel < s.top {
		s.top = s.sel
	}
	if s.sel >= s.top+s.h {
		s.top = s.sel - s.h + 1
	}
	multi := r.multi()
	// Columns: marks, date, folder, name, subject.
	placew := 6
	for _, x := range r.hits {
		placew = max(placew, msg.Width(th.T(x.place(multi))))
	}
	placew = min(placew, max(8, w/5))
	namew := min(20, max(8, w/5))
	for i := s.top; i < len(r.hits) && len(lines) < h; i++ {
		s.rows[len(lines)] = i
		lines = append(lines, s.line(a, r.hits[i], i == s.sel, w, placew, namew, multi))
	}
	return lines
}

// line is one found message: marks, date, folder, sender, subject.
func (s *SearchScreen) line(a *App, x searchHit, sel bool, w, placew, namew int, multi bool) string {
	th := a.th
	e := x.env
	fl := e.Flags
	if f := a.folder; f != nil && f.acct == x.acct && f.name == x.folder {
		if now := f.Flags(e.UID); now != nil {
			fl = now // the folder is open: its flags are newer
		}
	}
	status, flag := " ", " "
	switch {
	case fl.Has(mail.FlagDeleted):
		status = th.Icons.Deleted
	case !fl.Has(mail.FlagSeen):
		status = th.Icons.New
	}
	if fl.Has(mail.FlagFlagged) {
		flag = th.Icons.Flagged
	}
	from := e.FromDisplay()
	if x.role == mail.RoleSent || x.role == mail.RoleDrafts || isFromMe(a, e) {
		if len(e.To) > 0 {
			from = "To: " + e.To[0].Display()
		}
	}
	place := th.T(x.place(multi))
	if multi {
		place = msg.Truncate(place, placew, th.Icons.More) // the account first
	} else {
		place = cutLeft(place, placew, th.Icons.More) // the end of a path: "...golang-nuts"
	}
	place = msg.Pad(place, placew)
	from = msg.Pad(msg.Truncate(th.T(from), namew, th.Icons.More), namew)
	date := msg.Pad(indexDate(a, e.Date), 7)
	subjw := max(1, w-(1+msg.Width(status)+msg.Width(flag)+1+7+1+placew+1+namew+1))
	subj := th.T(e.Subject)
	if subj == "" {
		subj = "(no subject)"
	}
	if e.Attachment {
		subj = th.Icons.Attach + " " + subj
	}
	subj = msg.Truncate(subj, subjw, th.Icons.More)
	if sel {
		plain := " " + status + flag + " " + date + " " + place + " " + from + " " + subj
		return th.Selected.Render(msg.Pad(plain, w))
	}
	base := th.Normal
	switch {
	case fl.Has(mail.FlagDeleted):
		base = th.Deleted
	case !fl.Has(mail.FlagSeen):
		base = th.Unseen
	}
	st := status
	if status == th.Icons.New {
		st = th.Accent.Render(status)
	}
	if flag != " " {
		flag = th.Flagged.Render(flag)
	}
	return " " + st + flag + " " + th.Dim.Render(date) + " " + th.Dim.Render(place) + " " + base.Render(from) + " " + base.Render(subj)
}

// cutLeft keeps the end of a text that is wider than w cells, with more
// in front of it.
func cutLeft(text string, w int, more string) string {
	if msg.Width(text) <= w {
		return text
	}
	r := []rune(text)
	keep := w - msg.Width(more)
	i := len(r)
	for i > 0 && msg.Width(string(r[i-1:])) <= keep {
		i--
	}
	return more + string(r[i:])
}

func (s *SearchScreen) Help() string { return helpSearch }
