// Package backup copies the mail of accounts into files: one directory
// for each account, one mailbox for each folder.
//
// A backup only grows. Mail that goes away on the server (deleted, moved,
// a folder removed) stays in the backup. A run reads the mail it does not
// have yet (IMAP: by UID, while the folder keeps its UIDVALIDITY) and
// never writes a message twice: it knows the copies by their content.
//
// The backup reads mail and changes nothing on the server: the code here
// has only the reading half of a mail.Store.
//
// A run has two passes. The first counts: it lists every folder of every
// account, so the run knows how many messages it has to read (Total).
// The second reads them.
package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/tenox7/neopine/internal/mail"
)

// Source is one account to back up.
type Source struct {
	Name string
	// Open makes the account's store. Run connects it and closes it.
	Open func() (Reader, error)
	// NoUIDs: the UIDs of this store do not last from one run to the
	// next (local mailboxes number their mail again each time). Every
	// run then reads all mail of the account, and writes what is new.
	NoUIDs bool
}

// Reader is the reading half of a mail.Store: all the backup needs.
type Reader interface {
	Connect(ctx context.Context) error
	Close() error
	Folders(ctx context.Context) ([]mail.Folder, error)
	Open(ctx context.Context, folder string) (*mail.FolderState, error)
	Fetch(ctx context.Context, folder string, uid mail.UID) (*mail.Message, error)
}

// Options say what to back up and where.
type Options struct {
	// Dir is the backup folder. It is made when it does not exist.
	Dir string
	// Format of a new backup (see Formats); "" = eml. A backup keeps the
	// format it was made with.
	Format  string
	Sources []Source
	// Folders: only these folders. Exclude: not these.
	Folders []string
	Exclude []string
	// Full reads every message again and adds what the backup lacks. It
	// does not trust what the state says about the server's UIDs.
	Full bool
	// Progress is called for each step; it may be nil.
	Progress func(Event)

	// For tests.
	wrapFS    func(fsys) fsys
	wrapBox   func(box) box
	opTimeout time.Duration
	syncEvery int
	// keepLists: how long the list of a folder from the count pass is
	// good (0 = listFresh; under 0 = the folder is always listed again).
	// keepUIDs: the most UIDs the count pass keeps (0 = maxKept).
	keepLists time.Duration
	keepUIDs  int
}

// Stats count what a run did.
type Stats struct {
	Accounts int
	Folders  int
	Messages int   // messages in the folders that were read
	New      int   // copies written
	Bytes    int64 // their size
	Errors   int
}

// Event tells about one step of a run.
type Event struct {
	Account string
	Folder  string
	// Done of Todo messages of the folder are read.
	Done, Todo int
	// Text is a line for the log; "" when only the numbers changed.
	Text string
	// Err: Text is an error.
	Err   bool
	Stats Stats
	// Counting: the run still counts the mail (the first pass). Total
	// then grows, and has nothing read yet.
	Counting bool
	Total    Total
}

// Total is the work of a whole run, over all accounts and folders. The
// count pass finds it. The numbers are corrected while the run reads:
// when a folder is listed again, and when a part cannot be read.
type Total struct {
	Folders  int // folders counted
	Messages int // messages in them
	Todo     int // messages to read: the backup does not have them yet
	Done     int // of Todo: read
	// Elapsed is the time since the reading began.
	Elapsed time.Duration
}

// Result is what a run did.
type Result struct {
	Stats
	Dir    string
	Format string
	// Problems are the errors, one line each. A run with problems made a
	// backup that lacks something.
	Problems []string
}

// ErrFormat: the backup folder holds a backup in another format.
var ErrFormat = errors.New("the backup has another format")

const (
	// errorsInRow: after this many errors one after the other, the
	// account is given up (the server or the disk is gone).
	errorsInRow = 5
	// maxProblems is the most error lines a Result keeps.
	maxProblems = 1000
	// listFresh: the list of a folder from the count pass is used for
	// the reading when it is not older than this. Else the folder is
	// listed again: a long run does not read from an old list.
	listFresh = 5 * time.Minute
	// maxKept is the most UIDs the count pass keeps in memory for the
	// reading. Folders over it are listed again.
	maxKept = 1 << 20
)

var errGiveUp = errors.New("too many errors")

// noneID is the ID of a message with no bytes in the state: the backup
// knows it and keeps no copy of it. badID is the ID of a copy in the
// backup that cannot be read: it counts as a copy, of no message.
const (
	noneID = "00000000000000000000000000000000"
	badID  = "ffffffffffffffffffffffffffffffff"
)

// copyID is the ID of a copy as the mailbox gave it.
func copyID(raw []byte, err error) string {
	if err != nil {
		return badID
	}
	return exactID(raw)
}

type run struct {
	o      Options
	f      fsys
	root   *os.Root
	lock   *dirLock
	w      writer
	format string
	res    *Result
	acct   string
	folder string

	tot      Total
	started  time.Time // the reading began
	counting bool
	kept     int // UIDs in the lists the count pass keeps
	accts    []*counted
}

// counted is one account after the count pass.
type counted struct {
	st      Reader    // the connected store; nil when there is none
	err     error     // why the account cannot be read
	at      time.Time // when the count of the account ended
	folders []mail.Folder
	lists   map[string]*listed
	// left: messages to read in the folders the run did not reach yet,
	// as the count pass saw them.
	left int
}

// listed is one folder as the count pass saw it.
type listed struct {
	srv  *mail.FolderState
	err  error
	at   time.Time // zero: not kept
	todo int       // messages to read
}

// open opens the backup folder and locks it.
func open(o Options, create bool) (*run, error) {
	if o.Dir == "" {
		return nil, errors.New("no backup folder given")
	}
	dir, err := filepath.Abs(o.Dir)
	if err != nil {
		return nil, err
	}
	if create {
		if err := os.MkdirAll(dir, dirPerm); err != nil {
			return nil, err
		}
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	r := &run{o: o, root: root, f: rootFS{root}, res: &Result{Dir: dir}}
	if _, err := r.f.Lstat(stateDir); err != nil && !create {
		root.Close()
		return nil, fmt.Errorf("%s: no backup here", dir)
	}
	if err := r.f.MkdirAll(stateDir); err != nil {
		root.Close()
		return nil, err
	}
	if r.lock, err = lockDir(root, dir); err != nil {
		root.Close()
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	if o.wrapFS != nil {
		r.f = o.wrapFS(r.f)
		if create {
			if err := r.f.MkdirAll(stateDir); err != nil {
				r.close()
				return nil, err
			}
		}
	}
	if err := r.readMeta(create); err != nil {
		r.close()
		return nil, err
	}
	if r.w, err = newWriter(r.format, r.f, dir); err != nil {
		r.close()
		return nil, err
	}
	r.res.Format = r.format
	return r, nil
}

func (r *run) close() {
	r.lock.unlock()
	r.root.Close()
}

// readMeta finds the format of the backup, and writes it for a new one.
func (r *run) readMeta(create bool) error {
	want := strings.ToLower(strings.TrimSpace(r.o.Format))
	data, err := r.f.ReadFile(metaFile)
	switch {
	case err == nil:
		var m meta
		if !unsealJSON(data, &m) || !slices.Contains(Formats(), m.Format) {
			if want == "" {
				return fmt.Errorf("%s is damaged: give the format of this backup", metaFile)
			}
			break // written again below
		}
		if want != "" && want != m.Format {
			return fmt.Errorf("%w: %s. Use that format, or another folder", ErrFormat, m.Format)
		}
		r.format = m.Format
		return nil
	case !errors.Is(err, fs.ErrNotExist):
		return err
	case !create:
		return fmt.Errorf("%s: no backup here", r.res.Dir)
	}
	if want == "" {
		want = FormatEML
	}
	if _, err := newWriter(want, r.f, r.res.Dir); err != nil {
		return err
	}
	r.format = want
	if err := writeNew(r.f, metaFile, sealJSON(meta{V: stateVersion, Format: want}), zeroTime, true); err != nil {
		return err
	}
	return r.f.SyncDir(stateDir)
}

// Run makes or continues the backup. The error is for what stops the
// whole run: the folder cannot be used, another backup runs there, or ctx
// ended. What goes wrong with one account, folder or message is in
// Result.Problems, and the run goes on.
func Run(ctx context.Context, o Options) (*Result, error) {
	r, err := open(o, true)
	if err != nil {
		return nil, err
	}
	defer r.close()
	accts := make([]*counted, len(o.Sources))
	r.accts = accts
	r.counting = true
	for i, src := range o.Sources {
		if ctx.Err() != nil {
			break
		}
		accts[i] = r.count(ctx, src)
	}
	r.counting = false
	r.acct, r.folder = "", ""
	if ctx.Err() == nil && r.tot.Folders > 0 {
		r.note("%s", r.tot.Counted())
	}
	r.started = time.Now()
	for i, src := range o.Sources {
		if ctx.Err() != nil {
			break
		}
		r.account(ctx, src, accts[i])
	}
	for _, c := range accts {
		r.drop(c) // the accounts the run did not reach
	}
	// The last event: all that this run reads is read.
	r.acct, r.folder = "", ""
	r.event(Event{})
	r.logRun(ctx.Err())
	return r.res, ctx.Err()
}

func (r *run) timeout() time.Duration {
	if r.o.opTimeout > 0 {
		return r.o.opTimeout
	}
	return 10 * time.Minute
}

func (r *run) event(e Event) {
	if r.o.Progress == nil {
		return
	}
	e.Account, e.Folder, e.Stats = r.acct, r.folder, r.res.Stats
	e.Counting, e.Total = r.counting, r.tot
	if !r.started.IsZero() {
		e.Total.Elapsed = time.Since(r.started)
	}
	r.o.Progress(e)
}

func (r *run) note(format string, args ...any) {
	r.event(Event{Text: fmt.Sprintf(format, args...)})
}

// problem records an error and goes on.
func (r *run) problem(err error) {
	where := r.acct
	if r.folder != "" {
		where += ": " + r.folder
	}
	line := err.Error()
	if where != "" {
		line = where + ": " + line
	}
	r.res.Errors++
	if len(r.res.Problems) < maxProblems {
		r.res.Problems = append(r.res.Problems, line)
	}
	r.event(Event{Text: line, Err: true})
}

// acctRun is one account during a run.
type acctRun struct {
	dir    string            // its directory in the backup
	used   map[string]string // foldKey of a mailbox path -> the folder that has it
	noUIDs bool              // Source.NoUIDs
	// inRow counts the errors one after the other, over all folders: a
	// server that is gone fails in each of them.
	inRow int
	c     *counted
}

// findAcctDir finds the directory of an account. It makes nothing: the
// count pass only reads.
func (r *run) findAcctDir(name string) (string, bool) {
	base := encodeComponent(name)
	want := strings.ToValidUTF8(name, badRune)
	for n := 1; n <= 1000; n++ {
		d := base
		if n > 1 {
			d = fmt.Sprintf("%s~%d", base, n)
		}
		data, err := r.f.ReadFile(path.Join(stateDir, d, "account.json"))
		if err != nil {
			return "", false
		}
		var m acctMeta
		if ok := unsealJSON(data, &m); !ok {
			return "", false
		} else if m.Account == want {
			return d, true
		}
	}
	return "", false
}

// acctDir finds the directory of an account, or makes it. Two accounts
// whose names a file system takes as one get two directories.
func (r *run) acctDir(name string) (string, error) {
	base := encodeComponent(name)
	want := strings.ToValidUTF8(name, badRune)
	for n := 1; n <= 1000; n++ {
		d := base
		if n > 1 {
			d = fmt.Sprintf("%s~%d", base, n)
		}
		file := path.Join(stateDir, d, "account.json")
		data, err := r.f.ReadFile(file)
		if err == nil {
			var m acctMeta
			if ok := unsealJSON(data, &m); ok && m.Account == want {
				return d, nil
			} else if ok {
				continue // the directory of another account
			}
			// Damaged: take it, and write it again.
		} else if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		if err := r.f.MkdirAll(path.Join(stateDir, d)); err != nil {
			return "", err
		}
		if err := writeNew(r.f, file, sealJSON(acctMeta{V: stateVersion, Account: want}), zeroTime, true); err != nil {
			return "", err
		}
		return d, r.f.MkdirAll(d)
	}
	return "", fmt.Errorf("no free directory name for account %q", name)
}

// usedPaths reads which mailbox paths the folders of an account have.
func (r *run) usedPaths(dir string) map[string]string {
	used := map[string]string{}
	ents, err := r.f.ReadDir(path.Join(stateDir, dir))
	if err != nil {
		return used
	}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), stateSuffix) {
			continue
		}
		data, err := r.f.ReadHead(path.Join(stateDir, dir, e.Name()), 4*maxRelPath+1024)
		if err != nil {
			continue
		}
		if h, _, ok := readHeader(data); ok {
			used[foldKey(h.Path)] = h.Folder
		}
	}
	return used
}

// place gives a folder its mailbox path: the one its state names, else a
// new one that no other folder has.
func (a *acctRun) place(st *folderState, f mail.Folder, suffix string) {
	want := strings.ToValidUTF8(f.Name, badRune)
	if st.path != "" && validRel(st.path) && strings.HasSuffix(st.path, suffix) {
		if owner, taken := a.used[foldKey(st.path)]; !taken || owner == want {
			a.used[foldKey(st.path)] = want
			return
		}
	}
	for n := 1; ; n++ {
		p := folderPath(f.Name, f.Delim, suffix, n)
		if owner, taken := a.used[foldKey(p)]; taken && owner != want {
			continue
		}
		st.path, st.dirty = p, st.onDisk || st.dirty
		a.used[foldKey(p)] = want
		return
	}
}

func (r *run) wanted(name string) bool {
	match := func(list []string) bool {
		for _, n := range list {
			if n == name || strings.EqualFold(n, "INBOX") && strings.EqualFold(name, "INBOX") {
				return true
			}
		}
		return false
	}
	if len(r.o.Folders) > 0 && !match(r.o.Folders) {
		return false
	}
	return !match(r.o.Exclude)
}

// pick gives the folders of an account that the run backs up, in the
// order of the run.
func (r *run) pick(folders []mail.Folder) []mail.Folder {
	sort.SliceStable(folders, func(i, j int) bool { return folders[i].Name < folders[j].Name })
	done := map[string]bool{}
	var out []mail.Folder
	for _, f := range folders {
		if f.NoSelect || done[f.Name] || !r.wanted(f.Name) {
			continue
		}
		done[f.Name] = true
		out = append(out, f)
	}
	return out
}

// keepFor is how long a list of the count pass is good.
func (r *run) keepFor() time.Duration {
	if r.o.keepLists != 0 {
		return r.o.keepLists
	}
	return listFresh
}

// old tells whether something the count pass got at this time is too
// old to read from.
func (r *run) old(at time.Time) bool {
	return at.IsZero() || time.Since(at) >= r.keepFor()
}

// connect makes the store of an account, connects it and lists the
// folders. What goes wrong is in c.err.
func (r *run) connect(ctx context.Context, src Source, c *counted) {
	c.st, c.err, c.folders = nil, nil, nil
	if src.Open == nil {
		c.err = errors.New("no store")
		return
	}
	st, err := src.Open()
	if err != nil {
		c.err = err
		return
	}
	if st == nil {
		c.err = errors.New("no store")
		return
	}
	cctx, cancel := context.WithTimeout(ctx, r.timeout())
	err = st.Connect(cctx)
	cancel()
	if err != nil {
		st.Close()
		c.err = fmt.Errorf("cannot connect: %w", err)
		return
	}
	c.st = st
	cctx, cancel = context.WithTimeout(ctx, r.timeout())
	folders, err := st.Folders(cctx)
	cancel()
	if err != nil {
		c.err = fmt.Errorf("cannot list the folders: %w", err)
		return
	}
	c.folders = r.pick(folders)
}

// count is the first pass for one account: it connects, lists the
// folders and their messages, and counts the messages the backup does
// not have. It writes nothing and records no problem: account does, when
// the run reaches the account. The store stays connected for it.
func (r *run) count(ctx context.Context, src Source) *counted {
	c := &counted{lists: map[string]*listed{}}
	r.acct, r.folder = src.Name, ""
	r.event(Event{}) // the account is named before it connects
	defer func() { c.at = time.Now() }()
	r.connect(ctx, src, c)
	if c.err != nil {
		return c
	}
	dir, known := r.findAcctDir(src.Name)
	for _, f := range c.folders {
		if ctx.Err() != nil {
			return c
		}
		r.folder = f.Name
		l := &listed{}
		c.lists[f.Name] = l
		cctx, cancel := context.WithTimeout(ctx, r.timeout())
		l.srv, l.err = c.st.Open(cctx, f.Name)
		cancel()
		if ctx.Err() != nil {
			l.srv, l.err = nil, nil // stopped: not an answer of the server
			return c
		}
		l.at = time.Now()
		r.tot.Folders++
		if l.err == nil && l.srv != nil {
			uids := uniq(l.srv.UIDs)
			uv := l.srv.UIDValidity
			if src.NoUIDs {
				uv = 0
			}
			l.todo = len(uids)
			if known && !r.o.Full && uv != 0 {
				// As oneFolder does it: the UIDs of the state count
				// only while the folder has the same UIDVALIDITY.
				if old := loadFolderState(r.f, dir, f.Name, ""); old.uv == uv {
					todo, _ := plan(old, uids, true)
					l.todo = len(todo)
				}
			}
			r.tot.Messages += len(uids)
			r.tot.Todo += l.todo
			c.left += l.todo
			most := maxKept
			if r.o.keepUIDs > 0 {
				most = r.o.keepUIDs
			}
			if r.kept+len(l.srv.UIDs) > most {
				l.srv, l.at = nil, time.Time{} // not kept: listed again
			} else {
				r.kept += len(l.srv.UIDs)
			}
		}
		r.event(Event{})
	}
	r.folder = ""
	return c
}

// again connects an account a second time: the count pass was long ago
// (a long run, an account that waited for the ones before it). The run
// then reads as a run with no count pass does: a new connection, a new
// list of the folders, and each folder listed when its turn comes. Only
// the numbers of the count stay.
func (r *run) again(ctx context.Context, src Source, c *counted) {
	if c.st != nil {
		c.st.Close()
	}
	for _, l := range c.lists {
		l.srv, l.err, l.at = nil, nil, time.Time{}
	}
	r.connect(ctx, src, c)
}

// closeIdle closes the stores of the accounts that wait for their turn
// longer than a list is good. Their turn connects again (again): a
// connection that was idle for an hour is often dead when it is used.
func (r *run) closeIdle(cur *counted) {
	for _, c := range r.accts {
		if c != nil && c != cur && c.st != nil && r.old(c.at) {
			c.st.Close()
			c.st = nil
		}
	}
}

// drop ends an account: its store is closed, and the messages of the
// folders the run did not reach leave the total.
func (r *run) drop(c *counted) {
	if c == nil {
		return
	}
	r.tot.Todo -= c.left
	c.left = 0
	c.lists = nil
	if c.st != nil {
		c.st.Close()
		c.st = nil
	}
}

func (r *run) account(ctx context.Context, src Source, c *counted) {
	r.acct, r.folder = src.Name, ""
	r.res.Accounts++
	if c == nil {
		c = &counted{lists: map[string]*listed{}} // not counted: connects below
	}
	defer r.drop(c)
	dir, err := r.acctDir(src.Name)
	if err != nil {
		r.problem(err)
		return
	}
	if r.old(c.at) {
		r.again(ctx, src, c)
	}
	if c.err != nil {
		r.problem(c.err)
		return
	}
	a := &acctRun{dir: dir, used: r.usedPaths(dir), noUIDs: src.NoUIDs, c: c}
	for _, f := range c.folders {
		if ctx.Err() != nil {
			return
		}
		r.closeIdle(c)
		r.folder = f.Name
		l := c.lists[f.Name]
		delete(c.lists, f.Name)
		if err := r.oneFolder(ctx, c.st, a, f, l); errors.Is(err, errGiveUp) {
			r.folder = ""
			r.problem(fmt.Errorf("stopped after %d errors in a row", errorsInRow))
			return
		}
	}
	r.folder = ""
}

// list gives the messages of a folder: as the count pass saw them, when
// that was a moment ago; else the folder is listed again.
func (r *run) list(ctx context.Context, src Reader, name string, l *listed) (*mail.FolderState, error) {
	if l != nil && !r.old(l.at) {
		return l.srv, l.err
	}
	cctx, cancel := context.WithTimeout(ctx, r.timeout())
	defer cancel()
	return src.Open(cctx, name)
}

// mailboxError tells about a mailbox of the backup that cannot be used.
func mailboxError(mailbox string, err error) error {
	return fmt.Errorf("mailbox %s: %w (if it is damaged, move it out of the backup folder: the next backup then copies this folder again)", mailbox, err)
}

// failed counts a folder that could not be backed up at all. After some
// folders in a row the account is given up: the disk is full or gone.
func (a *acctRun) failed() error {
	a.inRow++
	if a.inRow >= errorsInRow {
		return errGiveUp
	}
	return nil
}

// uniq drops a UID that is in the list twice.
func uniq(uids []mail.UID) []mail.UID {
	seen := make(map[mail.UID]bool, len(uids))
	out := make([]mail.UID, 0, len(uids))
	for _, u := range uids {
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out
}

// reconcile makes the state say what the mailbox holds: copies that a
// run wrote before it was killed are counted, copies that went away are
// forgotten (so the mail is read again, when the server still has it).
// A full run reads every copy: it also finds a copy that changed. The
// state changes only when all of the mailbox could be read.
func (r *run) reconcile(st *folderState, bx box) error {
	names, named, err := bx.names()
	if err != nil {
		return err
	}
	if named && !r.o.Full && st.copies == len(st.files) {
		on := make(map[string]bool, len(names))
		for _, n := range names {
			on[n] = true
		}
		var gone []string
		for n := range st.files {
			if !on[n] {
				gone = append(gone, n)
			}
		}
		sort.Strings(gone)
		for _, n := range gone {
			st.add(record{K: "x", File: n})
			st.dirty = true
		}
		for _, n := range names {
			if _, ok := st.files[n]; ok {
				continue
			}
			raw, err := bx.read(n)
			if err != nil {
				return err
			}
			st.add(record{K: "o", ID: exactID(raw), File: n})
		}
		return nil
	}
	if !named && !r.o.Full {
		n, err := bx.count()
		if err != nil {
			return err
		}
		if n == st.copies {
			return nil
		}
	}
	// The state and the mailbox do not agree, or this is a full run:
	// read the mailbox. A copy that cannot be read stops the folder: to
	// take it for lost would write its message a second time, when the
	// fault goes away (a disk that fails now and then).
	var recs []record
	if named {
		for _, n := range names {
			raw, err := bx.read(n)
			if err != nil {
				return err
			}
			recs = append(recs, record{K: "o", ID: exactID(raw), File: n, Flags: st.flags[n]})
		}
	} else if err := bx.all(func(raw []byte, err error) error {
		if err != nil {
			return err
		}
		recs = append(recs, record{K: "o", ID: exactID(raw)})
		return nil
	}); err != nil {
		return err
	}
	st.add(record{K: "r"})
	st.dirty = true
	for _, rec := range recs {
		st.add(rec)
	}
	return nil
}

// plan sorts the folder's messages: the ones the backup has (by what the
// state says about their UIDs) and the ones to read.
func plan(st *folderState, uids []mail.UID, trust bool) (todo []mail.UID, seen map[string]int) {
	seen = map[string]int{}
	var fresh []mail.UID
	for _, uid := range uids {
		id, ok := st.uids[uid]
		switch {
		case !trust || !ok:
			fresh = append(fresh, uid)
		case id == noneID:
		case seen[id] < st.have[id]:
			seen[id]++
		default:
			todo = append(todo, uid) // its copy is not in the mailbox
		}
	}
	return append(todo, fresh...), seen
}

// oneFolder backs up one folder. l is the folder as the count pass saw
// it, or nil.
func (r *run) oneFolder(ctx context.Context, src Reader, a *acctRun, f mail.Folder, l *listed) error {
	r.res.Folders++
	// est, the count of the first pass, gives its place in the total to
	// the real count of this pass (planned), or leaves the total when
	// the folder cannot be read.
	est, planned := 0, false
	if l != nil {
		est = l.todo
		if a.c != nil {
			a.c.left -= est
		}
	}
	defer func() {
		if !planned {
			r.tot.Todo -= est
		}
	}()
	st := loadFolderState(r.f, a.dir, f.Name, "")
	a.place(st, f, r.w.suffix())
	mailbox := path.Join(a.dir, st.path)

	srv, err := r.list(ctx, src, f.Name, l)
	if err != nil {
		r.problem(fmt.Errorf("cannot open: %w", err))
		return nil
	}
	if srv == nil {
		r.problem(errors.New("cannot open: no folder state"))
		return nil
	}
	if a.noUIDs {
		srv.UIDValidity = 0
	}
	uids := uniq(srv.UIDs)
	r.res.Messages += len(uids)
	if st.uv != srv.UIDValidity {
		st.add(record{K: "v", UV: srv.UIDValidity})
		st.dirty = true
	}
	trust := !r.o.Full && srv.UIDValidity != 0
	todo, seen := plan(st, uids, trust)

	var bx box
	defer func() {
		if bx != nil {
			if err := bx.close(); err != nil {
				r.problem(fmt.Errorf("mailbox: %w", err))
			}
		}
	}()
	_, named := r.w.(*emlWriter)
	gone := false
	if st.copies > 0 && !named {
		_, err := r.f.Lstat(mailbox)
		gone = errors.Is(err, fs.ErrNotExist)
	}
	if len(todo) > 0 || r.o.Full || named || gone {
		// eml: the list of files is cheap, so a copy that went away is
		// found in every run. The other formats: a mailbox that is gone
		// is found in every run; one that lost a part, in a full run or
		// when there is new mail.
		if bx, err = r.w.open(mailbox, true); err != nil {
			bx = nil
			r.problem(mailboxError(mailbox, err))
			return a.failed()
		}
		if r.o.wrapBox != nil {
			bx = r.o.wrapBox(bx)
		}
		if err := r.reconcile(st, bx); err != nil {
			r.problem(mailboxError(mailbox, err))
			return a.failed()
		}
		todo, seen = plan(st, uids, trust)
	}
	read := 0
	r.tot.Todo += len(todo) - est
	planned = true
	defer func() { r.tot.Todo -= len(todo) - read }() // what this run did not read
	if len(todo) > 0 {
		r.note("%s: reading %d of %d", f.Name, len(todo), len(uids))
	}

	every := r.o.syncEvery
	if every <= 0 {
		every = 100
	}
	save := func() {
		if bx != nil {
			if err := bx.sync(); err != nil {
				r.problem(fmt.Errorf("mailbox: %w", err))
			}
		}
		if err := st.flush(r.f); err != nil {
			r.problem(fmt.Errorf("state: %w", err))
		}
	}
	var result error
	stop := false
	sinceSave, lastSave := 0, time.Now()
	for i, uid := range todo {
		if ctx.Err() != nil {
			break
		}
		cctx, cancel := context.WithTimeout(ctx, r.timeout())
		m, err := src.Fetch(cctx, f.Name, uid)
		cancel()
		read++
		r.tot.Done++
		switch {
		case errors.Is(err, mail.ErrNotFound):
			continue // removed since the folder was opened
		case err != nil && ctx.Err() != nil:
		case err != nil:
			r.problem(fmt.Errorf("message %d: %w", uid, err))
			a.inRow++
		case m == nil || len(m.Raw) == 0:
			if srv.UIDValidity != 0 {
				st.add(record{K: "s", UV: srv.UIDValidity, UID: uint32(uid), ID: noneID})
			}
		default:
			if m.Envelope == nil {
				m.Envelope = &mail.Envelope{UID: uid, Flags: srv.Flags[uid]}
			}
			id := r.w.id(m.Raw)
			if seen[id] < st.have[id] {
				// The backup has this message: the folder got new
				// UIDs, or the state was lost.
				seen[id]++
				if srv.UIDValidity != 0 {
					st.add(record{K: "s", UV: srv.UIDValidity, UID: uint32(uid), ID: id})
				}
				a.inRow = 0
				break
			}
			name, err := bx.add(m, id)
			if err != nil {
				// The mailbox takes no mail (damaged, or the disk is
				// full): the other messages of the folder would fail
				// the same way.
				r.problem(mailboxError(mailbox, fmt.Errorf("message %d: cannot write: %w", uid, err)))
				a.inRow++
				stop = true
				break
			}
			a.inRow = 0
			seen[id]++
			rec := record{K: "o", ID: id, File: name, Flags: flagLetters(m.Envelope.Flags)}
			if srv.UIDValidity != 0 {
				rec.K, rec.UV, rec.UID = "m", srv.UIDValidity, uint32(uid)
			}
			st.add(rec)
			r.res.New++
			r.res.Bytes += int64(len(m.Raw))
			sinceSave++
		}
		if a.inRow >= errorsInRow {
			result = errGiveUp
			break
		}
		if stop {
			break
		}
		if sinceSave >= every || time.Since(lastSave) > 10*time.Second {
			save()
			sinceSave, lastSave = 0, time.Now()
			r.closeIdle(a.c)
		}
		r.event(Event{Done: i + 1, Todo: len(todo)})
	}
	if bx != nil {
		if err := bx.sync(); err != nil {
			r.problem(fmt.Errorf("mailbox: %w", err))
		}
	}
	if err := st.finish(r.f); err != nil {
		r.problem(fmt.Errorf("state: %w", err))
	}
	return result
}
