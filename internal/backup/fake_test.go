package backup

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/mail"

	_ "github.com/tenox7/neopine/internal/backend/local/maildirfolder"
	_ "github.com/tenox7/neopine/internal/backend/local/mbox"
	_ "github.com/tenox7/neopine/internal/backend/local/mbx"
	_ "github.com/tenox7/neopine/internal/backend/local/mh"
	_ "github.com/tenox7/neopine/internal/backend/local/mix"
	_ "github.com/tenox7/neopine/internal/backend/local/mx"
	_ "github.com/tenox7/neopine/internal/backend/local/tenex"
)

// TestMain: the tests do not wait for the disk (see syncFiles), but when
// NEOPINE_TEST_FSYNC is set.
func TestMain(m *testing.M) {
	syncFiles = os.Getenv("NEOPINE_TEST_FSYNC") != ""
	os.Exit(m.Run())
}

// long tells whether the tests run in full: every format with every
// other, more rounds, larger mail (NEOPINE_BACKUP_LONG=1). The plain run
// (make check) tests each thing once.
func long() bool { return os.Getenv("NEOPINE_BACKUP_LONG") != "" }

// fakeStore is a mail server in memory: the source of the backup tests.
// It has only the reading half of a store, as the backup wants it, and
// counts the calls.
type fakeStore struct {
	mu      sync.Mutex
	name    string
	folders map[string]*fakeFolder

	connects, opens, fetches, closes int
	fetches0                         int    // fetches when a test set its fault
	lastUV                           uint32 // each new folder gets a new UIDVALIDITY, as RFC 3501 wants
	errConnect, errFolders           error
	// onFetch runs before each Fetch (n counts from 1); an error it
	// returns is the error of the Fetch.
	onFetch func(n int, folder string, uid mail.UID) error
	onOpen  func(folder string) error
}

type fakeFolder struct {
	name, delim string
	noSelect    bool
	uv          uint32
	next        mail.UID
	msgs        []*fakeMsg
}

type fakeMsg struct {
	uid   mail.UID
	raw   []byte
	flags mail.Flags
	date  time.Time
}

func newFake(name string) *fakeStore {
	return &fakeStore{name: name, folders: map[string]*fakeFolder{}}
}

func (s *fakeStore) source() Source {
	return Source{Name: s.name, Open: func() (Reader, error) { return s, nil }}
}

// folder returns the folder, and makes it when it is not there.
func (s *fakeStore) folder(name string) *fakeFolder {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.folders[name]
	if f == nil {
		s.lastUV++
		f = &fakeFolder{name: name, delim: "/", uv: s.lastUV, next: 1}
		s.folders[name] = f
	}
	return f
}

func (s *fakeStore) add(folder string, raw string, flags ...mail.Flag) mail.UID {
	f := s.folder(folder)
	s.mu.Lock()
	defer s.mu.Unlock()
	uid := f.next
	f.next++
	f.msgs = append(f.msgs, &fakeMsg{uid: uid, raw: []byte(raw), flags: mail.NewFlags(flags...),
		date: time.Date(2026, 12, 1, 10, 0, int(uid)%60, 0, time.UTC)})
	return uid
}

func (s *fakeStore) remove(folder string, uid mail.UID) {
	f := s.folder(folder)
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, m := range f.msgs {
		if m.uid == uid {
			f.msgs = append(f.msgs[:i:i], f.msgs[i+1:]...)
			return
		}
	}
}

// renumber gives the folder a new UIDVALIDITY and new UIDs, as a server
// does that made the folder again.
func (s *fakeStore) renumber(folder string) {
	f := s.folder(folder)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastUV++
	f.uv = s.lastUV
	f.next = 1
	for _, m := range f.msgs {
		m.uid = f.next
		f.next++
	}
}

func (s *fakeStore) deleteFolder(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.folders, name)
}

func (s *fakeStore) Connect(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.connects++
	return s.errConnect
}

func (s *fakeStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closes++
	return nil
}

func (s *fakeStore) Folders(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.errFolders != nil {
		return nil, s.errFolders
	}
	var out []mail.Folder
	for _, f := range s.folders {
		out = append(out, mail.Folder{Name: f.name, Delim: f.delim, NoSelect: f.noSelect})
	}
	return out, nil
}

func (s *fakeStore) Open(ctx context.Context, name string) (*mail.FolderState, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	hook := s.onOpen
	s.opens++
	s.mu.Unlock()
	if hook != nil {
		if err := hook(name); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.folders[name]
	if f == nil {
		return nil, mail.ErrNoFolder
	}
	st := &mail.FolderState{Name: name, UIDValidity: f.uv, Flags: map[mail.UID]mail.Flags{}}
	for _, m := range f.msgs {
		st.UIDs = append(st.UIDs, m.uid)
		st.Flags[m.uid] = m.flags.Clone()
	}
	return st, nil
}

func (s *fakeStore) Fetch(ctx context.Context, name string, uid mail.UID) (*mail.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.fetches++
	n, hook := s.fetches, s.onFetch
	s.mu.Unlock()
	if hook != nil {
		if err := hook(n, name, uid); err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.folders[name]
	if f == nil {
		return nil, mail.ErrNoFolder
	}
	for _, m := range f.msgs {
		if m.uid == uid {
			raw := append([]byte(nil), m.raw...)
			return &mail.Message{Raw: raw, Envelope: &mail.Envelope{UID: uid, Flags: m.flags.Clone(), Date: m.date, Size: int64(len(raw))}}, nil
		}
	}
	return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
}

// ids returns the IDs of the messages of every folder, as format takes
// them: folder -> sorted IDs.
func (s *fakeStore) ids(format string) map[string][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := idFunc(format)
	out := map[string][]string{}
	for name, f := range s.folders {
		if f.noSelect {
			continue
		}
		l := []string{}
		for _, m := range f.msgs {
			if len(m.raw) > 0 {
				l = append(l, id(m.raw))
			}
		}
		sort.Strings(l)
		out[name] = l
	}
	return out
}

// idFunc gives the ID a message from the server has in a format.
func idFunc(format string) func([]byte) string {
	lf := local.Lookup(format)
	if lf == nil {
		return exactID
	}
	return func(raw []byte) string { return exactID(local.Normalize(lf, raw)) }
}

func mustRun(t testing.TB, o Options) *Result {
	t.Helper()
	res, err := Run(context.Background(), o)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Problems) > 0 {
		t.Fatalf("Run: problems:\n  %s", strings.Join(res.Problems, "\n  "))
	}
	return res
}

// inBackup reads the mail that is in the backup, without the state's
// word for it: account directory -> folder -> sorted IDs. The folders are
// the ones the state files name.
func inBackup(t testing.TB, dir string) map[string]map[string][]string {
	t.Helper()
	out, err := readBackup(Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// readBackup is inBackup for any options (a backup in memory). A folder
// whose state file or mailbox cannot be read is left out.
func readBackup(o Options) (map[string]map[string][]string, error) {
	o.Format, o.Sources = "", nil
	r, err := open(o, false)
	if err != nil {
		return nil, fmt.Errorf("open backup: %w", err)
	}
	defer r.close()
	out := map[string]map[string][]string{}
	accts, err := r.f.ReadDir(stateDir)
	if err != nil {
		return nil, err
	}
	for _, a := range accts {
		if !a.IsDir() {
			continue
		}
		if _, err := r.f.ReadFile(path.Join(stateDir, a.Name(), "account.json")); err != nil {
			continue
		}
		out[a.Name()] = map[string][]string{}
		files, _ := r.f.ReadDir(path.Join(stateDir, a.Name()))
		for _, f := range files {
			if !strings.HasSuffix(f.Name(), stateSuffix) {
				continue
			}
			data, err := r.f.ReadFile(path.Join(stateDir, a.Name(), f.Name()))
			if err != nil {
				continue
			}
			h, _, ok := readHeader(data)
			if !ok {
				continue
			}
			ids := []string{}
			bx, err := r.w.open(path.Join(a.Name(), h.Path), false)
			if errors.Is(err, fs.ErrNotExist) {
				out[a.Name()][h.Folder] = ids
				continue
			}
			if err != nil {
				continue
			}
			err = bx.all(func(raw []byte, err error) error {
				ids = append(ids, copyID(raw, err))
				return nil
			})
			bx.close()
			if err != nil {
				continue
			}
			sort.Strings(ids)
			out[a.Name()][h.Folder] = ids
		}
	}
	return out, nil
}

// contains tells whether the sorted list big holds every entry of the
// sorted list small, as often as small has it.
func contains(big, small []string) bool {
	i := 0
	for _, s := range small {
		for i < len(big) && big[i] < s {
			i++
		}
		if i >= len(big) || big[i] != s {
			return false
		}
		i++
	}
	return true
}

// checkHolds fails when the backup lacks a message the store has.
func checkHolds(t testing.TB, dir, format string, stores ...*fakeStore) {
	t.Helper()
	got := inBackup(t, dir)
	for _, s := range stores {
		acct := got[encodeComponent(s.name)]
		for folder, ids := range s.ids(format) {
			if !contains(acct[strings.ToValidUTF8(folder, badRune)], ids) {
				t.Fatalf("%s: folder %q: the backup lacks mail.\n server: %v\n backup: %v", s.name, folder, ids, acct[folder])
			}
		}
	}
}

// tree lists every file under dir, with its size: to see that nothing
// changed. The lock and the log of the runs are left out.
func tree(t testing.TB, dir string) map[string]int64 {
	t.Helper()
	out := map[string]int64{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if d.IsDir() || rel == filepath.Join(stateDir, "lock") || rel == filepath.FromSlash(runLog) {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = fi.Size()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// mailFiles lists the files of the backup that are not state.
func mailFiles(t testing.TB, dir string) []string {
	var out []string
	for name := range tree(t, dir) {
		if !strings.HasPrefix(name, stateDir+"/") {
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

func msgText(n int, body string) string {
	return fmt.Sprintf("From: a%d@example.com\r\nSubject: test %d\r\nDate: Tue, 01 Dec 2026 10:00:%02d +0000\r\nMessage-ID: <%d@backup.test>\r\n\r\n%s\r\n", n, n, n%60, n, body)
}

func readAll(t testing.TB, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
