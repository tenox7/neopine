package ui

import (
	"errors"
	"fmt"
	"github.com/tenox7/neopine/internal/msg"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/backend/local"
	_ "github.com/tenox7/neopine/internal/backend/local/mbox" // the copies are mbox files
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// Removing mail for good. Every way to do it (X, the remove model, Gmail,
// quit, empty Trash, delete folder) goes through two steps:
//
//   - confirmRemove asks. Above confirm_count messages one key is not
//     enough: the user types the count.
//   - purge first saves a copy of the messages (keep_removed, an mbox file
//     in DataDir()/removed, kept keep_removed_days), then removes them, then
//     writes a line to removed.log. If the copy fails, nothing is removed.

// purgeJob is one removal for good.
type purgeJob struct {
	acct   *Account
	folder string
	uids   []mail.UID
	all    bool // the store can only expunge every \Deleted message: copy and remove them all
	flag   bool // flag \Deleted first (remove model, Gmail, empty Trash)
	delete bool // delete the folder after the copy (uids: all its messages)
	whole  bool // uids is the whole folder: a plain EXPUNGE is fine (empty Trash)
	why    string
	quit   bool // part of quitting: errors go to stderr after exit
}

// purgeResult is what runPurge did.
type purgeResult struct {
	n        int    // messages removed
	copyPath string // where the copy is, "" without one
	err      error
	needAll  bool // the store can only expunge every \Deleted message: nothing was copied or removed
	allCount int  // then: the \Deleted messages in the folder now
	allSame  bool // and they are just the messages asked for
}

type purgeDoneMsg struct {
	job purgeJob
	purgeResult
	then func(a *App) tea.Cmd
}

// removeNote says what happens to removed mail.
func (a *App) removeNote() string {
	g := a.cfg.General
	switch {
	case !config.Bool(g.KeepRemoved, true):
		return "This cannot be undone."
	case g.KeepRemovedDays < 0:
		return "A copy is kept."
	}
	return fmt.Sprintf("A copy is kept %d days.", g.KeepRemovedDays)
}

// confirmRemove asks before n messages are removed for good from where.
// note comes before the question. no runs on No or a wrong count; ^C
// runs neither.
func (a *App) confirmRemove(n int, where, note string, yes, no func(a *App) tea.Cmd) {
	// The whole question goes above the prompt line: it is too long for it.
	q := fmt.Sprintf("Remove %s for good from %s? %s", count(n), where, a.removeNote())
	if note != "" {
		q = note + " " + q
	}
	nope := func(a *App, why string) tea.Cmd {
		a.Status("%s", why)
		if no != nil {
			return no(a)
		}
		return nil
	}
	if n > a.cfg.General.ConfirmCount {
		p := a.Input(fmt.Sprintf("Type %d to remove them (Return keeps them): ", n), "", func(a *App, v string) tea.Cmd {
			if strings.TrimSpace(v) != strconv.Itoa(n) {
				return nope(a, fmt.Sprintf("Nothing removed: you did not type %d", n))
			}
			return yes(a)
		})
		p.Note = q
		return
	}
	a.Choose(fmt.Sprintf("Remove %s for good?", them(n)), []Key{K("Y", "Yes"), K("N", "No")}, func(a *App, k string) tea.Cmd {
		if k != "y" {
			return nope(a, "Nothing removed")
		}
		return yes(a)
	})
	a.prompt.Note = q
	a.prompt.Default = "n"
}

// purge runs a removal in the background; then runs after it worked.
func (a *App) purge(j purgeJob, then func(a *App) tea.Cmd) tea.Cmd {
	keep := config.Bool(a.cfg.General.KeepRemoved, true)
	send := a.send
	if a.purgeSync {
		d := purgeDoneMsg{job: j, then: then, purgeResult: runPurge(j, keep, func(string) {})}
		return func() tea.Msg { return d }
	}
	return func() tea.Msg {
		return purgeDoneMsg{job: j, then: then, purgeResult: runPurge(j, keep, func(text string) {
			if send != nil {
				send(statusMsg{text: text})
			}
		})}
	}
}

func runPurge(j purgeJob, keep bool, progress func(string)) purgeResult {
	ac, st := j.acct, j.acct.Store
	uids := j.uids
	fail := func(err error) purgeResult { return purgeResult{err: fmt.Errorf("nothing removed: %w", err)} }
	if j.all {
		ctx, cancel := ctxT()
		var err error
		uids, err = st.Search(ctx, j.folder, mail.Query{Deleted: true})
		cancel()
		if err != nil {
			return fail(err)
		}
	}
	if len(uids) == 0 && !j.delete {
		return purgeResult{}
	}
	if !j.all && !j.whole && !j.delete {
		// A server that can only expunge every \Deleted message: ask first,
		// before a copy is made of mail that may stay.
		if r, done := expungeAllFirst(j, st, uids); done {
			return r
		}
	}
	var log []string
	var r purgeResult
	if keep && len(uids) > 0 {
		var err error
		r.copyPath, log, err = saveCopy(ac, j.folder, uids, progress)
		if err != nil {
			return fail(fmt.Errorf("cannot save a copy: %w", err))
		}
	} else {
		log = envelopeLog(ac, j.folder, uids)
	}
	ctx, cancel := ctxT()
	defer cancel()
	var err error
	switch {
	case j.delete:
		err = st.DeleteFolder(ctx, j.folder)
	default:
		if j.flag {
			if err = st.SetFlags(ctx, j.folder, uids, []mail.Flag{mail.FlagDeleted}, true); err != nil {
				break
			}
		}
		if j.all {
			err = st.Expunge(ctx, j.folder, nil)
		} else {
			err = st.Expunge(ctx, j.folder, uids)
			if errors.Is(err, mail.ErrExpungeAll) && j.whole {
				err = st.Expunge(ctx, j.folder, nil)
			}
		}
	}
	if errors.Is(err, mail.ErrExpungeAll) {
		// A store without ExpungeChecker: the copy is made, nothing removed.
		all, serr := st.Search(ctx, j.folder, mail.Query{Deleted: true})
		if serr != nil {
			r.err = err
			return r
		}
		r.needAll, r.allCount, r.allSame = true, len(all), sameUIDs(all, uids)
		return r
	}
	if err != nil {
		r.err = err
		return r
	}
	writeRemovedLog(ac, j, len(uids), r.copyPath, log)
	r.n = len(uids)
	return r
}

// expungeAllFirst: when the store can only expunge every \Deleted message,
// it flags the messages (j.flag), counts the \Deleted ones and returns
// done, with nothing copied or removed. The UI then asks again.
func expungeAllFirst(j purgeJob, st mail.Store, uids []mail.UID) (purgeResult, bool) {
	ec, ok := st.(mail.ExpungeChecker)
	if !ok {
		return purgeResult{}, false
	}
	ctx, cancel := ctxT()
	defer cancel()
	only, err := ec.ExpungeAllOnly(ctx)
	if err == nil && only && j.flag {
		err = st.SetFlags(ctx, j.folder, uids, []mail.Flag{mail.FlagDeleted}, true)
	}
	if err != nil {
		return purgeResult{err: fmt.Errorf("nothing removed: %w", err)}, true
	}
	if !only {
		return purgeResult{}, false
	}
	all, err := st.Search(ctx, j.folder, mail.Query{Deleted: true})
	if err != nil {
		return purgeResult{err: fmt.Errorf("nothing removed: %w", err)}, true
	}
	return purgeResult{needAll: true, allCount: len(all), allSame: sameUIDs(all, uids)}, true
}

func sameUIDs(a, b []mail.UID) bool {
	if len(a) != len(b) {
		return false
	}
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// removedDir holds the copies of removed mail and removed.log.
func removedDir() string { return filepath.Join(config.DataDir(), "removed") }

// fileSafe makes a name usable as one path element.
func fileSafe(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, s)
	if s == "" || s == "." || s == ".." {
		s = "_"
	}
	return s
}

// saveCopy appends the messages to the mbox file of the day for this
// account and folder, and returns its path and log lines.
func saveCopy(ac *Account, folder string, uids []mail.UID, progress func(string)) (string, []string, error) {
	dir := filepath.Join(removedDir(), fileSafe(ac.Name()))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", nil, err
	}
	path := filepath.Join(dir, fileSafe(folder)+"-"+time.Now().Format("2006-01-02")+".mbox")
	f := local.Lookup("mbox")
	if f == nil {
		return "", nil, errors.New("no mbox support")
	}
	if _, err := os.Stat(path); os.IsNotExist(err) {
		if err := f.Create(path); err != nil {
			return "", nil, err
		}
	}
	tmp := filepath.Join(config.CacheDir(), "local")
	if err := os.MkdirAll(tmp, 0o700); err != nil {
		return "", nil, err
	}
	box, err := f.Open(path, local.Options{TempDir: tmp})
	if err != nil {
		return "", nil, err
	}
	var log []string
	last := time.Now()
	for i, uid := range uids {
		if time.Since(last) > 500*time.Millisecond {
			progress(fmt.Sprintf("Saving a copy before removing: %d of %d", i, len(uids)))
			last = time.Now()
		}
		ctx, cancel := ctxT()
		m, err := ac.Store.Fetch(ctx, folder, uid)
		cancel()
		if errors.Is(err, mail.ErrNotFound) {
			continue // gone already: nothing to remove
		}
		if err != nil {
			box.Close()
			return "", nil, err
		}
		fl, date := mail.Flags{}, time.Now()
		if e := m.Envelope; e != nil {
			fl = e.Flags.Clone()
			delete(fl, mail.FlagDeleted) // restored mail is not marked deleted
			if !e.Date.IsZero() {
				date = e.Date
			}
			log = append(log, logLine(e))
		}
		if fl == nil {
			fl = mail.Flags{}
		}
		if err := box.Append(m.Raw, fl, date); err != nil {
			box.Close()
			return "", nil, err
		}
	}
	if err := box.Close(); err != nil {
		return "", nil, err
	}
	return path, log, nil
}

// envelopeLog gets log lines when no copy is made.
func envelopeLog(ac *Account, folder string, uids []mail.UID) []string {
	ctx, cancel := ctxT()
	defer cancel()
	envs, err := ac.Store.Envelopes(ctx, folder, uids)
	if err != nil {
		return []string{"  (headers not read: " + err.Error() + ")"}
	}
	var out []string
	for _, e := range envs {
		out = append(out, logLine(e))
	}
	return out
}

func logLine(e *mail.Envelope) string {
	// Server envelopes are not cleaned: a newline must not make a fake line.
	c := msg.SanitizeLine
	return fmt.Sprintf("  %s | %s | %s | %s", e.Date.Format("2006-01-02"), c(e.FromDisplay()), c(e.Subject), c(e.MessageID))
}

// writeRemovedLog adds the removal to removed.log. A log that cannot be
// written does not stop the removal: the copy is the safety.
func writeRemovedLog(ac *Account, j purgeJob, n int, copyPath string, lines []string) {
	if err := os.MkdirAll(removedDir(), 0o700); err != nil {
		return
	}
	f, err := os.OpenFile(filepath.Join(removedDir(), "removed.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	what := fmt.Sprintf("removed %d", n)
	if j.delete {
		what = fmt.Sprintf("deleted the folder and its %d messages", n)
	}
	if copyPath == "" {
		copyPath = "none"
	}
	fmt.Fprintf(f, "%s %s %q: %s (%s), copy: %s\n", time.Now().Format("2006-01-02 15:04:05"), ac.Name(), j.folder, what, j.why, copyPath)
	for _, l := range lines {
		fmt.Fprintln(f, l)
	}
}

// pruneRemoved deletes copies older than keep_removed_days.
func pruneRemoved(days int) {
	if days < 0 {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -days)
	dirs, _ := os.ReadDir(removedDir())
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		sub := filepath.Join(removedDir(), d.Name())
		files, _ := os.ReadDir(sub)
		for _, f := range files {
			if !strings.HasSuffix(f.Name(), ".mbox") {
				continue
			}
			if info, err := f.Info(); err == nil && info.ModTime().Before(cutoff) {
				os.Remove(filepath.Join(sub, f.Name()))
			}
		}
	}
}

// handlePurgeDone reports a removal and goes on.
func (a *App) handlePurgeDone(m purgeDoneMsg) tea.Cmd {
	j := m.job
	if m.err != nil {
		a.syncOffline()
		if j.quit {
			// Nothing was removed; say so after NeoPine ends, and go on quitting.
			a.closeErrs.Store(j.acct.Name()+" "+j.folder, m.err)
			return m.then(a)
		}
		a.Error("%q: %v", j.folder, m.err)
		return a.afterPurge(j)
	}
	if m.needAll && m.allCount == 0 {
		a.Status("Nothing removed: no message in %q is marked deleted now", j.folder)
		if m.then != nil {
			return m.then(a)
		}
		return a.afterPurge(j)
	}
	if m.needAll {
		if j.quit {
			// Never widen a removal while quitting: they stay marked.
			a.closeErrs.Store(j.acct.Name()+" "+j.folder, fmt.Errorf("nothing removed (open the folder and press X): %w", mail.ErrExpungeAll))
			return m.then(a)
		}
		return a.confirmExpungeAll(j, m.allCount, m.allSame, m.then)
	}
	a.forgetMarks(j.acct, j.folder, j.uids, j.all || j.delete)
	text := fmt.Sprintf("%s removed for good from %q", capital(count(m.n)), j.folder)
	if j.delete {
		text = fmt.Sprintf("Folder %q deleted with its %s", j.folder, count(m.n))
	}
	if m.copyPath != "" {
		text += ". Copy: " + m.copyPath
	}
	a.Status("%s", text)
	if m.then != nil {
		return m.then(a)
	}
	return a.afterPurge(j)
}

func (a *App) afterPurge(j purgeJob) tea.Cmd {
	var cmds []tea.Cmd
	if a.folder != nil && a.folder.acct == j.acct && (a.folder.name == j.folder || j.delete) {
		if !j.delete {
			cmds = append(cmds, a.openCmd(a.folder.acct, a.folder.name, true, false))
		}
	}
	if j.acct.Store != nil {
		cmds = append(cmds, a.foldersCmd(j.acct))
	}
	return tea.Batch(cmds...)
}

// confirmExpungeAll asks again when the store can only expunge every
// \Deleted message of the folder, also ones other programs marked.
func (a *App) confirmExpungeAll(j purgeJob, n int, same bool, then func(a *App) tea.Cmd) tea.Cmd {
	note := fmt.Sprintf("The server can only remove ALL %s marked deleted in %q, also ones other programs marked.", count(n), j.folder)
	if same {
		note = fmt.Sprintf("The server can only remove all marked messages of %q at once. Only these %d are marked now.", j.folder, n)
		if n == 1 {
			note = fmt.Sprintf("The server can only remove all marked messages of %q at once. Only this one is marked now.", j.folder)
		}
	}
	j.all, j.flag, j.uids = true, false, nil
	a.confirmRemove(n, fmt.Sprintf("%q", j.folder), note, func(a *App) tea.Cmd {
		return a.purge(j, then)
	}, then)
	return nil
}

// --- marks made in this session ---

// markDeleted notes messages the user marked (on) or unmarked in this
// session. Quit removes only these (expunge_on_quit).
func (a *App) markDeleted(ac *Account, folder string, uids []mail.UID, on bool) {
	if a.sessionDeleted == nil {
		a.sessionDeleted = map[*Account]map[string]map[mail.UID]bool{}
	}
	if a.sessionDeleted[ac] == nil {
		a.sessionDeleted[ac] = map[string]map[mail.UID]bool{}
	}
	set := a.sessionDeleted[ac][folder]
	if set == nil {
		set = map[mail.UID]bool{}
		a.sessionDeleted[ac][folder] = set
	}
	for _, u := range uids {
		if on {
			set[u] = true
		} else {
			delete(set, u)
		}
	}
}

// forgetMarks drops marks of removed messages (all: of the whole folder).
func (a *App) forgetMarks(ac *Account, folder string, uids []mail.UID, all bool) {
	if a.sessionDeleted[ac] == nil {
		return
	}
	if all {
		delete(a.sessionDeleted[ac], folder)
		return
	}
	a.markDeleted(ac, folder, uids, false)
}

// sessionMarks lists, per folder, the messages marked deleted in this
// session that are still marked, without Trash folders.
func (a *App) sessionMarks() []purgeJob {
	var out []purgeJob
	for _, ac := range a.accounts {
		folders := a.sessionDeleted[ac]
		if len(folders) == 0 || ac.Store == nil || !ac.Connected || ac.Offline {
			continue
		}
		names := make([]string, 0, len(folders))
		for name := range folders {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			if ac.isTrash(name) {
				continue // quit never empties Trash: empty_trash_on_quit does
			}
			var uids []mail.UID
			for u := range folders[name] {
				if f := a.folder; f != nil && f.acct == ac && f.name == name && !f.Flags(u).Has(mail.FlagDeleted) {
					continue
				}
				uids = append(uids, u)
			}
			if len(uids) > 0 {
				slices.Sort(uids)
				out = append(out, purgeJob{acct: ac, folder: name, uids: uids, why: "expunge on quit", quit: true})
			}
		}
	}
	return out
}

// isTrash tells whether a folder is the account's Trash.
func (ac *Account) isTrash(name string) bool {
	if ac.TrashFolder() == name {
		return true
	}
	f, ok := ac.FolderInfo(name)
	return ok && f.Role == mail.RoleTrash
}

// isGmail: Gmail removes a message as soon as it is flagged \Deleted
// (its Auto-Expunge, on by default). In its Trash that is for good.
func (ac *Account) isGmail() bool {
	if ac.Cfg.Type == "gmail" {
		return true
	}
	host := strings.ToLower(ac.Cfg.IMAP)
	if i := strings.LastIndex(host, ":"); i >= 0 {
		host = host[:i]
	}
	return strings.HasSuffix(host, "gmail.com") || strings.HasSuffix(host, "googlemail.com")
}

// --- quitting ---

// quitSteps runs what quitting asks for, one step after the other, then
// quits: expunge_on_quit, then empty_trash_on_quit for each account.
func (a *App) quitSteps(doQuit func(a *App) tea.Cmd) tea.Cmd {
	a.quitQueue = nil
	if mode := a.cfg.General.ExpungeOnQuit; mode == "ask" || mode == "yes" {
		a.quitQueue = append(a.quitQueue, func(a *App) tea.Cmd { return a.quitExpunge(mode) })
	}
	for _, ac := range a.accounts {
		mode := a.cfg.EmptyTrashFor(ac.Cfg)
		if mode == "no" || ac.Store == nil || !ac.Connected || ac.Offline {
			continue
		}
		trash := ac.TrashFolder()
		if trash == "" || strings.HasPrefix(trash, config.LocalTrashPrefix) {
			continue // a local Trash is emptied by the local account
		}
		a.quitQueue = append(a.quitQueue, func(a *App) tea.Cmd { return a.quitEmptyTrash(ac, trash, mode) })
	}
	a.quitQueue = append(a.quitQueue, doQuit)
	return a.nextQuitStep(a)
}

func (a *App) nextQuitStep(*App) tea.Cmd {
	if len(a.quitQueue) == 0 {
		return nil
	}
	step := a.quitQueue[0]
	a.quitQueue = a.quitQueue[1:]
	return step(a)
}

// chain runs the jobs one after the other, then then.
func (a *App) chain(jobs []purgeJob, then func(a *App) tea.Cmd) tea.Cmd {
	if len(jobs) == 0 {
		return then(a)
	}
	return a.purge(jobs[0], func(a *App) tea.Cmd { return a.chain(jobs[1:], then) })
}

// quitExpunge removes what the user marked deleted in this session.
func (a *App) quitExpunge(mode string) tea.Cmd {
	jobs := a.sessionMarks()
	n := 0
	for _, j := range jobs {
		n += len(j.uids)
	}
	if n == 0 {
		return a.nextQuitStep(a)
	}
	run := func(a *App) tea.Cmd { return a.chain(jobs, a.nextQuitStep) }
	if mode == "yes" {
		return run(a)
	}
	where := fmt.Sprintf("%q", jobs[0].folder)
	if len(jobs) > 1 {
		where = fmt.Sprintf("%d folders", len(jobs))
	}
	a.confirmRemove(n, where, "Quitting: you marked mail deleted in this session.", run, a.nextQuitStep)
	return nil
}

type trashListedMsg struct {
	acct  *Account
	trash string
	mode  string
	uids  []mail.UID
	err   error
}

// quitEmptyTrash lists the Trash of an account, then removes it all.
func (a *App) quitEmptyTrash(ac *Account, trash, mode string) tea.Cmd {
	a.Status("Reading the Trash of %s...", ac.Name())
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		st, err := ac.Store.Open(ctx, trash)
		m := trashListedMsg{acct: ac, trash: trash, mode: mode, err: err}
		if st != nil {
			m.uids = st.UIDs
		}
		return m
	}
}

func (a *App) handleTrashListed(m trashListedMsg) tea.Cmd {
	if m.err != nil {
		a.closeErrs.Store(m.acct.Name()+" Trash", fmt.Errorf("not emptied: %w", m.err))
		return a.nextQuitStep(a)
	}
	if len(m.uids) == 0 {
		return a.nextQuitStep(a)
	}
	j := purgeJob{acct: m.acct, folder: m.trash, uids: m.uids, flag: true, whole: true, why: "empty Trash on quit", quit: true}
	run := func(a *App) tea.Cmd { return a.purge(j, a.nextQuitStep) }
	if m.mode == "yes" {
		return run(a)
	}
	a.confirmRemove(len(m.uids), fmt.Sprintf("the Trash of %s", m.acct.Name()), "Quitting: empty Trash?", run, a.nextQuitStep)
	return nil
}

// --- the local Trash of an IMAP account (trash_folder = "local:Trash") ---

// localAccount is the first account of type local.
func (a *App) localAccount() *Account {
	for _, ac := range a.accounts {
		if ac.Cfg.Type == "local" {
			return ac
		}
	}
	return nil
}

// moveToLocal moves messages to a folder of the local account: it copies
// each one, and removes them from the server only when all are copied.
func (a *App) moveToLocal(f *Folder, uids []mail.UID, dest string) tea.Cmd {
	la := a.localAccount()
	if la == nil || la.Store == nil {
		a.Error("trash_folder is %q, but there is no local account. Nothing deleted. Add one: S, A, A, then L", config.LocalTrashPrefix+dest)
		return nil
	}
	if la == f.acct {
		return a.moveMsgs(f, uids, dest, "Trash")
	}
	ac, src := f.acct, f.name
	f.Remove(uids)
	return func() tea.Msg {
		err := copyToLocal(ac, src, uids, la, dest)
		if err != nil {
			return opDoneMsg{err: fmt.Errorf("move to local %q failed, nothing deleted: %w", dest, err), reload: true}
		}
		ctx, cancel := ctxT()
		defer cancel()
		if err := ac.Store.SetFlags(ctx, src, uids, []mail.Flag{mail.FlagDeleted}, true); err != nil {
			return opDoneMsg{err: fmt.Errorf("copied to local %q, but not removed here: %w", dest, err), reload: true}
		}
		err = ac.Store.Expunge(ctx, src, uids)
		if errors.Is(err, mail.ErrExpungeAll) {
			return opDoneMsg{text: fmt.Sprintf("%s copied to local %q. The server cannot remove only them, so they stay marked deleted here", capital(count(len(uids))), dest), reload: true}
		}
		if err != nil {
			return opDoneMsg{err: fmt.Errorf("copied to local %q, but not removed here: %w", dest, err), reload: true}
		}
		return opDoneMsg{text: fmt.Sprintf("%s moved to local %q", capital(count(len(uids))), dest), reload: true}
	}
}

func copyToLocal(ac *Account, src string, uids []mail.UID, la *Account, dest string) error {
	ctx, cancel := ctxT()
	defer cancel()
	if err := la.Store.Connect(ctx); err != nil {
		return err
	}
	created := false
	for _, uid := range uids {
		m, err := ac.Store.Fetch(ctx, src, uid)
		if err != nil {
			return err
		}
		var fl []mail.Flag
		date := time.Now()
		if e := m.Envelope; e != nil {
			for f := range e.Flags {
				if f != mail.FlagDeleted {
					fl = append(fl, f)
				}
			}
			if !e.Date.IsZero() {
				date = e.Date
			}
		}
		err = la.Store.Append(ctx, dest, m.Raw, fl, date)
		if errors.Is(err, mail.ErrNoFolder) && !created {
			if err = la.Store.CreateFolder(ctx, dest); err == nil {
				created = true
				err = la.Store.Append(ctx, dest, m.Raw, fl, date)
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// --- delete folder ---

type folderListedMsg struct {
	acct   *Account
	folder string
	uids   []mail.UID
	err    error
}

// deleteFolder asks, then deletes a folder; its messages are removed for
// good the safe way (a copy first, the count typed when there are many).
func (a *App) deleteFolder(ac *Account, name string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		st, err := ac.Store.Open(ctx, name)
		m := folderListedMsg{acct: ac, folder: name, err: err}
		if st != nil {
			m.uids = st.UIDs
		}
		return m
	}
}

func (a *App) handleFolderListed(m folderListedMsg) tea.Cmd {
	if m.err != nil {
		a.Error("Folder %q not deleted: %v", m.folder, m.err)
		return nil
	}
	j := purgeJob{acct: m.acct, folder: m.folder, uids: m.uids, delete: true, why: "delete folder"}
	if len(m.uids) == 0 {
		a.Ask(fmt.Sprintf("DELETE the empty folder %q?", m.folder), "n", func(a *App) tea.Cmd { return a.purge(j, nil) })
		return nil
	}
	a.confirmRemove(len(m.uids), fmt.Sprintf("folder %q, and delete the folder", m.folder), "", func(a *App) tea.Cmd {
		return a.purge(j, nil)
	}, nil)
	return nil
}
