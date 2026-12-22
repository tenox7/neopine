package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// Folder sizes in the folder list.
//
// A store that has the size of a folder at hand (mail.FolderSizer with
// QuickSize: files on the disk, an IMAP server with STATUS=SIZE) is asked
// for each folder the list shows. Any other IMAP server must tell the
// size of every message of a folder: only the Z key does that, and on a
// connection of its own, so the mail on the screen never waits for it.

const (
	sizeFresh    = time.Minute      // a size a store has at hand is asked for again when it is older
	sizeFreshAll = 10 * time.Minute // the same, for a folder that is not on the screen (it is in the totals)
	sizeTimeout  = 15 * time.Minute // the Z key: one folder
	sizeCols     = 7                // "999 MB", "1.3 GB"
)

// folderSize is what is known about the size of one folder.
type folderSize struct {
	bytes int64
	ok    bool      // bytes is a size the store gave
	at    time.Time // when the store was asked last
}

type folderSizeMsg struct {
	run   int // the press of Z it belongs to; 0: the folder list asked
	acct  *Account
	name  string
	bytes int64
	err   error
	fatal bool // no connection for the account: its other folders get no size either
}

// sizeRun is one press of Z: the folders it still has to ask for.
type sizeRun struct {
	seq    int
	ctx    context.Context
	cancel context.CancelFunc
	jobs   []sizeJob // jobs[0] is asked for now; the folders of an account are together

	total, done, failed int
	bytes               int64
	err                 error // the first one

	// own is the store the run made for ownAcct. Only the commands of
	// the run use the two, and one command runs at a time.
	own     mail.Store
	ownAcct *Account
}

type sizeJob struct {
	acct *Account
	name string
	own  bool // on a store of the run's own
}

// sizeText is a size as the folder list shows it: "12 KB", "4.2 MB",
// "42 MB", "1.3 GB". At most sizeCols characters up to 999 TB.
func sizeText(n int64) string {
	if n <= 0 {
		return "0 KB"
	}
	v := float64(n) / 1024
	if v < 999.5 {
		return fmt.Sprintf("%.0f KB", max(1, v))
	}
	for _, unit := range []string{"MB", "GB"} {
		if v /= 1024; v < 999.5 {
			return oneDecimal(v, unit)
		}
	}
	return oneDecimal(v/1024, "TB")
}

// oneDecimal: "4.2 MB" under 10, "42 MB" from 10.
func oneDecimal(v float64, unit string) string {
	if v < 9.95 {
		return fmt.Sprintf("%.1f %s", v, unit)
	}
	return fmt.Sprintf("%.0f %s", v, unit)
}

// quickSize tells whether the account's store has the sizes at hand.
func (ac *Account) quickSize() bool {
	fs, ok := ac.Store.(mail.FolderSizer)
	return ok && ac.Connected && fs.QuickSize()
}

func (ac *Account) setSize(name string, n int64, err error) {
	if ac.sizes == nil {
		ac.sizes = map[string]folderSize{}
	}
	fs := ac.sizes[name] // after an error the old size stays
	fs.at = time.Now()
	if err == nil {
		fs.bytes, fs.ok = n, true
	}
	ac.sizes[name] = fs
}

// pruneSizes forgets the folders that are gone: a folder that is made
// again with an old name must not show the old size.
func (ac *Account) pruneSizes() {
	for name := range ac.sizes {
		if _, ok := ac.FolderInfo(name); !ok {
			delete(ac.sizes, name)
		}
	}
}

// staleSizes makes the folder list ask again for the sizes it shows.
func (ac *Account) staleSizes() {
	for name, fs := range ac.sizes {
		fs.at = time.Time{}
		ac.sizes[name] = fs
	}
}

// askSize asks the store of an account with quickSize for one folder.
// nil: the size is newer than fresh, or the answer is on its way.
func (a *App) askSize(ac *Account, name string, fresh time.Duration) tea.Cmd {
	if a.sizing != nil || ac.sizeAsked[name] {
		return nil // Z asks for all of them
	}
	if have, ok := ac.sizes[name]; ok && time.Since(have.at) < fresh {
		return nil
	}
	fs, ok := ac.Store.(mail.FolderSizer)
	if !ok {
		return nil
	}
	if ac.sizeAsked == nil {
		ac.sizeAsked = map[string]bool{}
	}
	ac.sizeAsked[name] = true
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		n, err := fs.FolderSize(ctx, name)
		return folderSizeMsg{acct: ac, name: name, bytes: n, err: err}
	}
}

// countSizes is the Z key of the folder list: the size of every folder of
// every account that is online, one folder after the other. Z while it
// runs stops it.
func (a *App) countSizes() tea.Cmd {
	if r := a.sizing; r != nil {
		a.stopSizes()
		a.Status("Stopped: %d of %d folders have a size", r.done-r.failed, r.total)
		return nil
	}
	r := &sizeRun{}
	for _, ac := range a.accounts {
		if _, ok := ac.Store.(mail.FolderSizer); !ok || !ac.Connected || ac.Offline {
			continue
		}
		own := !ac.quickSize()
		for _, f := range sortFolders(ac.Folders) {
			if !f.NoSelect {
				r.jobs = append(r.jobs, sizeJob{acct: ac, name: f.Name, own: own})
			}
		}
	}
	if len(r.jobs) == 0 {
		a.Error("No folder sizes: no account is online")
		return nil
	}
	a.sizeSeq++
	r.seq, r.total = a.sizeSeq, len(r.jobs)
	r.ctx, r.cancel = context.WithCancel(context.Background())
	a.sizing = r
	a.Status("Counting the sizes of %d folders. Z stops", r.total)
	return a.sizeStep(r)
}

// stopSizes ends the run of Z, if one is on. The command that runs
// closes the run's own connection.
func (a *App) stopSizes() {
	if r := a.sizing; r != nil {
		r.cancel()
		a.sizing = nil
	}
}

// sizeStep asks for the first folder the run has left.
func (a *App) sizeStep(r *sizeRun) tea.Cmd {
	// An account that was removed or changed meanwhile has a closed
	// store: a call would open it again.
	for len(r.jobs) > 0 && !(slices.Contains(a.accounts, r.jobs[0].acct) && r.jobs[0].acct.Connected) {
		r.jobs = r.jobs[1:]
		r.done++
		r.failed++
	}
	if len(r.jobs) == 0 {
		a.sizesDone(r)
		return nil
	}
	j := r.jobs[0]
	last := len(r.jobs) == 1 || r.jobs[1].acct != j.acct
	st := j.acct.Store
	env := backend.Env{Credentials: a.creds, Debug: a.debugf}
	return func() tea.Msg {
		m := folderSizeMsg{run: r.seq, acct: j.acct, name: j.name}
		if j.own {
			if st, m.err = r.ownStore(j.acct, env); m.err != nil {
				m.fatal = true
				return m
			}
		}
		ctx, cancel := context.WithTimeout(r.ctx, sizeTimeout)
		m.bytes, m.err = st.(mail.FolderSizer).FolderSize(ctx, j.name)
		cancel()
		if last || r.ctx.Err() != nil {
			r.closeOwn()
		}
		return m
	}
}

// ownStore gives the run's own store for the account, connected.
func (r *sizeRun) ownStore(ac *Account, env backend.Env) (mail.Store, error) {
	if r.own != nil && r.ownAcct == ac {
		return r.own, nil
	}
	r.closeOwn()
	st, err := backend.NewStore(ac.Cfg, env)
	if err != nil {
		return nil, err
	}
	if _, ok := st.(mail.FolderSizer); !ok {
		return nil, mail.ErrNotSupported
	}
	ctx, cancel := context.WithTimeout(r.ctx, netTimeout)
	defer cancel()
	if err := st.Connect(ctx); err != nil {
		st.Close()
		return nil, err
	}
	r.own, r.ownAcct = st, ac
	return st, nil
}

func (r *sizeRun) closeOwn() {
	if r.own != nil {
		r.own.Close()
		r.own, r.ownAcct = nil, nil
	}
}

func (a *App) handleFolderSize(m folderSizeMsg) tea.Cmd {
	if m.run == 0 {
		delete(m.acct.sizeAsked, m.name)
		m.acct.setSize(m.name, m.bytes, m.err)
		return nil
	}
	r := a.sizing
	if r == nil || r.seq != m.run || len(r.jobs) == 0 {
		return nil // a run that was stopped
	}
	m.acct.setSize(m.name, m.bytes, m.err)
	r.jobs = r.jobs[1:]
	r.done++
	if m.err == nil {
		r.bytes += m.bytes
	} else {
		r.failed++
		if r.err == nil {
			r.err = fmt.Errorf("%s: %w", m.acct.Name(), m.err)
		}
		for m.fatal && len(r.jobs) > 0 && r.jobs[0].acct == m.acct {
			r.jobs = r.jobs[1:]
			r.done++
			r.failed++
		}
	}
	if len(r.jobs) > 0 && a.onFolderList() {
		a.Status("Folder sizes: %d of %d folders. Z stops", r.done, r.total)
	}
	return a.sizeStep(r)
}

// sizesDone ends a run that has asked for every folder.
func (a *App) sizesDone(r *sizeRun) {
	a.stopSizes()
	if !a.onFolderList() {
		return // the sizes are there when the user comes back
	}
	switch got := r.total - r.failed; {
	case got == 0:
		a.Error("No folder sizes: %v", r.err)
	case r.failed > 0:
		a.Error("Folder sizes: %s in %d folders. %d gave no size: %v", sizeText(r.bytes), got, r.failed, r.err)
	default:
		a.Status("Folder sizes: %s in %d folders", sizeText(r.bytes), got)
	}
}

// onFolderList tells whether the user looks at the folder list.
func (a *App) onFolderList() bool {
	_, ok := a.top().(*FolderList)
	return ok
}

// sizeCmds asks for the sizes of the folders on the screen, where the
// store has them at hand.
func (s *FolderList) sizeCmds(a *App) []tea.Cmd {
	if s.pane {
		return nil // the pane has no room for them
	}
	var cmds []tea.Cmd
	for i := s.top; i < min(len(s.rows), s.top+s.h); i++ {
		r := s.rows[i]
		if !r.isFolder() || r.folder.NoSelect || !r.acct.quickSize() {
			continue
		}
		if cmd := a.askSize(r.acct, r.folder.Name, sizeFresh); cmd != nil {
			cmds = append(cmds, cmd)
		}
	}
	if s.pick != nil {
		return cmds // no totals
	}
	// The totals count the folders that are not on the screen too. They
	// are asked for one at a time, so no command of the user waits long.
	for _, ac := range a.accounts {
		if !ac.quickSize() || len(ac.sizeAsked) > 0 {
			continue
		}
		for _, f := range ac.Folders {
			if f.NoSelect {
				continue
			}
			if cmd := a.askSize(ac, f.Name, sizeFreshAll); cmd != nil {
				cmds = append(cmds, cmd)
				break
			}
		}
	}
	return cmds
}

// folderTotal is the sums of the folders of one account, or of all.
type folderTotal struct {
	folders          int // that can hold mail
	counted          int // of them: the count of messages is known
	messages, unseen int
	sized            int // of them: the size is known
	bytes            int64
}

// addTotals gives each account with folders a row of sums under them,
// and the list a row for all accounts when it has more than one.
// Not in the pane of the index and not in the picker.
func (s *FolderList) addTotals() {
	if s.pane || s.pick != nil {
		return
	}
	rows := make([]folderRow, 0, len(s.rows)+8)
	accts := 0
	for i, r := range s.rows {
		rows = append(rows, r)
		last := i+1 == len(s.rows) || s.rows[i+1].header
		if last && r.isFolder() {
			rows = append(rows, folderRow{acct: r.acct, total: true})
			accts++
		}
	}
	if accts > 1 {
		rows = append(rows, folderRow{header: true}, folderRow{total: true})
	}
	s.rows = rows
}

// totalOf sums the folders of an account; nil: of all accounts. done
// keeps the sums of the accounts for one draw of the screen.
func (s *FolderList) totalOf(a *App, ac *Account, done map[*Account]folderTotal) folderTotal {
	if t, ok := done[ac]; ok {
		return t
	}
	var t folderTotal
	if ac == nil {
		for _, one := range a.accounts {
			o := s.totalOf(a, one, done)
			t.folders += o.folders
			t.counted += o.counted
			t.messages += o.messages
			t.unseen += o.unseen
			t.sized += o.sized
			t.bytes += o.bytes
		}
		return t
	}
	for _, f := range ac.Folders {
		if f.NoSelect {
			continue
		}
		t.folders++
		if f = s.withCounts(a, ac, f); f.Messages >= 0 {
			t.counted++
			t.messages += f.Messages
			t.unseen += max(0, f.Unseen)
		}
		if fs, ok := ac.sizes[f.Name]; ok && fs.ok {
			t.sized++
			t.bytes += fs.bytes
		}
	}
	done[ac] = t
	return t
}

// totalLine is the row of sums. A sum of only a part of the folders
// would look like the whole: the counts show when every folder has
// them, and the row says how many folders the size is of.
func (s *FolderList) totalLine(a *App, t folderTotal, sizes bool, w int) string {
	left := "    "
	if a.th.Emoji {
		left += msg.Pad("", 3) // under the names, not under the icons
	}
	if left += fmt.Sprintf("Total: %d folders", t.folders); t.folders == 1 {
		left = strings.TrimSuffix(left, "s")
	}
	counts, size := "", ""
	if t.folders > 0 && t.counted == t.folders {
		counts = countsText(t.messages, t.unseen)
	}
	if sizes && t.sized > 0 {
		size = sizeText(t.bytes)
		if t.sized < t.folders {
			left += fmt.Sprintf(", %d with a size", t.sized)
		}
	}
	return s.rowLine(a, left, counts, size, sizes, w)
}

// showSizes tells whether the list has the column of sizes: when a size
// is known, or will come.
func (s *FolderList) showSizes(a *App, w int) bool {
	if s.pane || w < 50 {
		return false
	}
	if a.sizing != nil {
		return true
	}
	for _, ac := range a.accounts {
		if s.only != nil && ac != s.only {
			continue
		}
		if len(ac.sizes) > 0 || ac.quickSize() {
			return true
		}
	}
	return false
}

// sizeOf is the size column of one folder: "" when it is not known.
func (s *FolderList) sizeOf(a *App, r folderRow) string {
	if run := a.sizing; run != nil && len(run.jobs) > 0 && run.jobs[0].acct == r.acct && run.jobs[0].name == r.folder.Name {
		return "..."
	}
	if fs, ok := r.acct.sizes[r.folder.Name]; ok && fs.ok {
		return sizeText(fs.bytes)
	}
	return ""
}
