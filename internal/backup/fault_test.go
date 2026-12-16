package backup

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// The fault tests break a backup at every place where it can break: each
// file operation fails once (disk full, I/O error), the program is
// killed at each file operation, each fetch fails, the user stops at each
// fetch. Then a plain run must make the backup whole: every message once,
// nothing written twice, the check good.

// faultWorld is a server with mail and a backup of it in memory.
type faultWorld struct {
	t      testing.TB
	dir    string
	mem    *memFS
	stores []*fakeStore
	want   int // messages with bytes on the servers
}

func newFaultWorld(t testing.TB) *faultWorld {
	w := &faultWorld{t: t, dir: filepath.Join(t.TempDir(), "bk"), mem: newMemFS()}
	a, b := newFake("Work"), newFake("home")
	for i := 1; i <= 4; i++ {
		a.add("INBOX", msgText(i, "inbox"))
	}
	a.add("INBOX", msgText(1, "inbox")) // the same message twice
	a.add("Lists/go", msgText(10, "list"))
	a.add("Lists", msgText(11, "parent"))
	a.add("inbox", msgText(12, "a name that is INBOX on some disks"))
	a.add("Sent", "")
	a.folder("Empty")
	b.add("INBOX", msgText(20, "home"))
	b.add("../x", msgText(21, "hostile name"))
	w.stores = []*fakeStore{a, b}
	w.want = 10
	return w
}

func (w *faultWorld) opts() Options {
	o := Options{Dir: w.dir, syncEvery: 2, wrapFS: func(fsys) fsys { return w.mem }}
	for _, s := range w.stores {
		o.Sources = append(o.Sources, s.source())
	}
	return o
}

// more adds mail for a second backup: new mail, new UIDs, a removal.
func (w *faultWorld) more() {
	a := w.stores[0]
	a.add("INBOX", msgText(30, "new"))
	a.add("New", msgText(31, "new folder"))
	a.remove("INBOX", 2)
	a.renumber("Lists")
	w.stores[1].add("INBOX", msgText(32, "new"))
	w.want += 3 - 1
}

// copies counts the copies in the backup.
func (w *faultWorld) copies() int {
	got, err := readBackup(w.opts())
	if err != nil {
		w.t.Fatal(err)
	}
	n := 0
	for _, folders := range got {
		for _, ids := range folders {
			n += len(ids)
		}
	}
	return n
}

// whole runs a plain backup and checks that the backup is whole: all
// mail, nothing twice (most = the copies it may hold at most).
func (w *faultWorld) whole(what string, most int) {
	w.t.Helper()
	w.mem.revive()
	for _, s := range w.stores {
		s.onFetch, s.onOpen = nil, nil
	}
	res, err := Run(context.Background(), w.opts())
	if err != nil || len(res.Problems) > 0 {
		w.t.Fatalf("%s: the run after: %v %s", what, err, resText(res))
	}
	if len(w.mem.faults) > 0 {
		w.t.Fatalf("%s: %s", what, strings.Join(w.mem.faults, "; "))
	}
	got, err := readBackup(w.opts())
	if err != nil {
		w.t.Fatalf("%s: %v", what, err)
	}
	for _, s := range w.stores {
		for d, folders := range got {
			if d != encodeComponent(s.name) {
				continue
			}
			for folder, ids := range s.ids(FormatEML) {
				if !contains(folders[folder], ids) {
					w.t.Fatalf("%s: %s/%q lacks mail: %v, want %v", what, s.name, folder, folders[folder], ids)
				}
			}
		}
	}
	if n := w.copies(); n > most {
		w.t.Fatalf("%s: %d copies in the backup, %d at most: mail was written twice", what, n, most)
	}
	c, err := Verify(context.Background(), w.opts())
	if err != nil || !c.OK() || c.Extra != 0 {
		w.t.Fatalf("%s: verify: %+v %v", what, c, err)
	}
	res, err = Run(context.Background(), w.opts())
	if err != nil || res.New != 0 || len(res.Problems) > 0 {
		w.t.Fatalf("%s: one more run: %v %s", what, err, resText(res))
	}
}

// ops counts the file operations of a run.
func (w *faultWorld) ops(run func()) int {
	w.mem.mu.Lock()
	w.mem.ops = 0
	w.mem.mu.Unlock()
	run()
	w.mem.mu.Lock()
	defer w.mem.mu.Unlock()
	return w.mem.ops
}

func sweep(t *testing.T, kill, second, noLinks bool) {
	// How many file operations does the run have?
	base := newFaultWorld(t)
	base.mem.noLinks = noLinks
	if second {
		base.whole("first backup", base.want)
		base.more()
	}
	n := base.ops(func() {
		if res, err := Run(context.Background(), base.opts()); err != nil || len(res.Problems) > 0 {
			t.Fatalf("the run to count: %v %s", err, resText(res))
		}
	})
	if n < 50 {
		t.Fatalf("only %d file operations", n)
	}
	step := 1
	if testing.Short() {
		step = 7
	}
	for k := 1; k <= n+2; k += step {
		w := newFaultWorld(t)
		w.mem.noLinks = noLinks
		most := w.want
		if second {
			w.whole("first backup", w.want)
			w.more()
			most = w.want + 1 // the message that was removed stays in the backup
		}
		w.mem.mu.Lock()
		w.mem.ops = 0
		if kill {
			w.mem.dieAt = k
		} else {
			w.mem.failAt = k
		}
		w.mem.mu.Unlock()
		res, err := Run(context.Background(), w.opts())
		what := fmt.Sprintf("file operation %d of %d (kill=%v, second=%v, links=%v)", k, n, kill, second, !noLinks)
		if len(w.mem.faults) > 0 {
			t.Fatalf("%s: %s", what, strings.Join(w.mem.faults, "; "))
		}
		// A run with a fault must say so, when the fault did harm: a run
		// that says "all good" must have made the backup whole.
		if !kill && err == nil && res != nil && len(res.Problems) == 0 {
			w.mem.revive()
			if got := w.copies(); got < most-1 {
				t.Fatalf("%s: the run told no problem, and the backup has %d copies of %d", what, got, most)
			}
		}
		w.whole(what, most)
	}
}

func TestEveryFileOperationFails(t *testing.T) {
	t.Run("first", func(t *testing.T) { sweep(t, false, false, false) })
	t.Run("second", func(t *testing.T) { sweep(t, false, true, false) })
	t.Run("no links", func(t *testing.T) { sweep(t, false, false, true) })
}

func TestKilledAtEveryFileOperation(t *testing.T) {
	t.Run("first", func(t *testing.T) { sweep(t, true, false, false) })
	t.Run("second", func(t *testing.T) { sweep(t, true, true, false) })
	t.Run("no links", func(t *testing.T) { sweep(t, true, true, true) })
}

// TestOtherDiskErrors: the kinds of error a disk gives.
func TestOtherDiskErrors(t *testing.T) {
	for _, e := range []error{syscall.ENOSPC, syscall.EIO, syscall.EACCES, syscall.EROFS, syscall.EDQUOT, syscall.ENAMETOOLONG, syscall.EMFILE} {
		for _, k := range []int{3, 9, 17, 30, 44, 61, 80} {
			w := newFaultWorld(t)
			w.mem.failErr = e
			w.mem.failAt = k
			Run(context.Background(), w.opts())
			w.whole(fmt.Sprintf("%v at file operation %d", e, k), w.want)
		}
	}
}

// TestDiskFullForGood: a disk that takes no more writes. The run tells
// it and ends; with room again, the next run makes the backup whole.
func TestDiskFullForGood(t *testing.T) {
	w := newFaultWorld(t)
	full := &failAfter{fsys: w.mem, left: 25}
	o := w.opts()
	o.wrapFS = func(fsys) fsys { return full }
	res, err := Run(context.Background(), o)
	if err == nil && (res == nil || len(res.Problems) == 0) {
		t.Fatalf("a full disk, and no problem told: %s", resText(res))
	}
	if res != nil && res.Errors > 3*errorsInRow {
		t.Errorf("%d errors: the run did not give up", res.Errors)
	}
	w.whole("after a full disk", w.want)
}

// failAfter is a disk that is full after some writes.
type failAfter struct {
	fsys
	left int
}

func (f *failAfter) full() bool {
	f.left--
	return f.left < 0
}

func (f *failAfter) Create(name string) (wfile, error) {
	if f.full() {
		return nil, syscall.ENOSPC
	}
	return f.fsys.Create(name)
}

func (f *failAfter) Append(name string) (wfile, error) {
	if f.full() {
		return nil, syscall.ENOSPC
	}
	return f.fsys.Append(name)
}

func (f *failAfter) MkdirAll(name string) error {
	if f.full() {
		return syscall.ENOSPC
	}
	return f.fsys.MkdirAll(name)
}

// TestEveryFetchFails: one fetch fails; the run tells it and goes on with
// the other messages; the next run gets the one that failed.
func TestEveryFetchFails(t *testing.T) {
	base := newFaultWorld(t)
	base.whole("count", base.want)
	fetches := base.stores[0].fetches + base.stores[1].fetches
	for k := 1; k <= fetches; k++ {
		w := newFaultWorld(t)
		total := 0
		for _, s := range w.stores {
			s.onFetch = func(int, string, mail.UID) error {
				if total++; total == k {
					return errors.New("server error")
				}
				return nil
			}
		}
		res, err := Run(context.Background(), w.opts())
		if err != nil || res.Errors != 1 || len(res.Problems) != 1 || !strings.Contains(res.Problems[0], "server error") {
			t.Fatalf("fetch %d fails: %v %s", k, err, resText(res))
		}
		// Only the message that failed is missing (an empty one has no
		// copy anyway).
		if got := w.copies(); got < w.want-1 {
			t.Fatalf("fetch %d fails: %d copies, want %d or one less", k, got, w.want)
		}
		w.whole(fmt.Sprintf("fetch %d fails", k), w.want)
	}
}

// TestStoppedAtEveryFetch: the user stops the backup (^C).
func TestStoppedAtEveryFetch(t *testing.T) {
	base := newFaultWorld(t)
	base.whole("count", base.want)
	fetches := base.stores[0].fetches + base.stores[1].fetches
	for k := 1; k <= fetches; k++ {
		w := newFaultWorld(t)
		ctx, cancel := context.WithCancel(context.Background())
		total := 0
		for _, s := range w.stores {
			s.onFetch = func(int, string, mail.UID) error {
				if total++; total == k {
					cancel()
				}
				return nil
			}
		}
		res, err := Run(ctx, w.opts())
		cancel()
		if !errors.Is(err, context.Canceled) || res == nil || len(res.Problems) != 0 {
			t.Fatalf("stopped at fetch %d: %v %s", k, err, resText(res))
		}
		if total > k+1 {
			t.Fatalf("stopped at fetch %d: %d fetches were made", k, total)
		}
		if !strings.Contains(res.Line(err), "Backup stopped") {
			t.Errorf("result line: %s", res.Line(err))
		}
		w.whole(fmt.Sprintf("stopped at fetch %d", k), w.want)
	}
	// Stopped before the start.
	w := newFaultWorld(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := Run(ctx, w.opts())
	if !errors.Is(err, context.Canceled) || res.New != 0 || w.stores[0].connects != 0 {
		t.Fatalf("stopped before the start: %v %s", err, resText(res))
	}
	w.whole("stopped before the start", w.want)
}

// TestServerGone: after some errors one after the other the account is
// given up, and the next account is still done.
func TestServerGone(t *testing.T) {
	w := newFaultWorld(t)
	a := w.stores[0]
	a.onFetch = func(n int, _ string, _ mail.UID) error {
		if n >= 2 {
			return errors.New("connection lost")
		}
		return nil
	}
	res, err := Run(context.Background(), w.opts())
	if err != nil || res.Errors != errorsInRow+1 {
		t.Fatalf("server gone: %v %s", err, resText(res))
	}
	if last := res.Problems[len(res.Problems)-1]; !strings.Contains(last, "stopped after 5 errors in a row") || !strings.HasPrefix(last, "Work: ") {
		t.Errorf("last problem: %q", last)
	}
	if a.fetches != 1+errorsInRow {
		t.Errorf("%d fetches after the server went away", a.fetches)
	}
	if w.stores[1].fetches != 2 {
		t.Errorf("the second account: %d fetches", w.stores[1].fetches)
	}
	w.whole("server gone", w.want)
}

// TestErrorsNotInRow: errors with good fetches between them do not stop
// the account.
func TestErrorsNotInRow(t *testing.T) {
	dir := t.TempDir()
	s := newFake("a")
	for i := 1; i <= 40; i++ {
		s.add("INBOX", msgText(i, "x"))
	}
	s.onFetch = func(n int, _ string, _ mail.UID) error {
		if n%2 == 0 {
			return errors.New("odd server")
		}
		return nil
	}
	res, err := Run(context.Background(), Options{Dir: dir, Sources: []Source{s.source()}})
	if err != nil || res.Errors != 20 || res.New != 20 {
		t.Fatalf("%v %s", err, resText(res))
	}
	s.onFetch = nil
	if res := mustRun(t, Options{Dir: dir, Sources: []Source{s.source()}}); res.New != 20 {
		t.Fatalf("next run: %s", resText(res))
	}
}

// TestAccountErrors: an account that cannot connect or list its folders
// is told, and the other accounts are backed up.
func TestAccountErrors(t *testing.T) {
	w := newFaultWorld(t)
	w.stores[0].errConnect = errors.New("no route to host")
	res, err := Run(context.Background(), w.opts())
	if err != nil || res.Errors != 1 || res.Problems[0] != "Work: cannot connect: no route to host" || res.New != 2 {
		t.Fatalf("connect: %v %s", err, resText(res))
	}
	if w.stores[0].closes != 1 {
		t.Errorf("the store that did not connect was not closed")
	}
	w.stores[0].errConnect = nil
	w.stores[0].errFolders = errors.New("LIST failed")
	res, err = Run(context.Background(), w.opts())
	if err != nil || res.Errors != 1 || res.Problems[0] != "Work: cannot list the folders: LIST failed" {
		t.Fatalf("list: %v %s", err, resText(res))
	}
	w.stores[0].errFolders = nil
	w.stores[0].onOpen = func(name string) error {
		if name == "INBOX" {
			return errors.New("SELECT failed")
		}
		return nil
	}
	res, err = Run(context.Background(), w.opts())
	if err != nil || res.Errors != 1 || res.Problems[0] != "Work: INBOX: cannot open: SELECT failed" || res.New != 3 {
		t.Fatalf("open: %v %s", err, resText(res))
	}
	// A source with no store, and one whose store cannot be made.
	o := w.opts()
	o.Sources = append(o.Sources, Source{Name: "none"}, Source{Name: "broken", Open: func() (Reader, error) { return nil, errors.New("unknown type") }})
	w.stores[0].onOpen = nil
	res, err = Run(context.Background(), o)
	if err != nil || res.Errors != 2 || res.Problems[0] != "none: no store" || res.Problems[1] != "broken: unknown type" {
		t.Fatalf("no store: %v %s", err, resText(res))
	}
	w.whole("account errors", w.want)
}
