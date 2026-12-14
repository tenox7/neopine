package cache

import (
	"context"
	"errors"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend/demo"
	"github.com/tenox7/neopine/internal/mail"
)

// flaky is the demo store with a switch that makes every call fail like
// an unreachable server, and counters for the calls the cache should save.
type flaky struct {
	*demo.Store
	down       atomic.Bool
	authFail   atomic.Bool
	uv         atomic.Uint32 // when set, replaces the demo's UIDVALIDITY
	envCalls   atomic.Int32
	fetchCalls atomic.Int32
}

func newFlaky() *flaky { return &flaky{Store: demo.New("you@neopine.example")} }

func netErr() error {
	return &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
}

var errAuth = errors.New("authentication failed")

func (f *flaky) err() error {
	if f.authFail.Load() {
		return errAuth
	}
	if f.down.Load() {
		return netErr()
	}
	return nil
}

func (f *flaky) Connect(ctx context.Context) error {
	if err := f.err(); err != nil {
		return err
	}
	return f.Store.Connect(ctx)
}
func (f *flaky) Folders(ctx context.Context) ([]mail.Folder, error) {
	if err := f.err(); err != nil {
		return nil, err
	}
	return f.Store.Folders(ctx)
}
func (f *flaky) Status(ctx context.Context, n string) (mail.Folder, error) {
	if err := f.err(); err != nil {
		return mail.Folder{}, err
	}
	return f.Store.Status(ctx, n)
}
func (f *flaky) Open(ctx context.Context, n string) (*mail.FolderState, error) {
	if err := f.err(); err != nil {
		return nil, err
	}
	st, err := f.Store.Open(ctx, n)
	if err == nil && f.uv.Load() != 0 {
		st.UIDValidity = f.uv.Load()
	}
	return st, err
}
func (f *flaky) Envelopes(ctx context.Context, n string, uids []mail.UID) ([]*mail.Envelope, error) {
	f.envCalls.Add(1)
	if err := f.err(); err != nil {
		return nil, err
	}
	return f.Store.Envelopes(ctx, n, uids)
}
func (f *flaky) Fetch(ctx context.Context, n string, uid mail.UID) (*mail.Message, error) {
	f.fetchCalls.Add(1)
	if err := f.err(); err != nil {
		return nil, err
	}
	return f.Store.Fetch(ctx, n, uid)
}
func (f *flaky) SetFlags(ctx context.Context, n string, uids []mail.UID, fl []mail.Flag, add bool) error {
	if err := f.err(); err != nil {
		return err
	}
	return f.Store.SetFlags(ctx, n, uids, fl, add)
}
func (f *flaky) Move(ctx context.Context, n string, uids []mail.UID, dest string) error {
	if err := f.err(); err != nil {
		return err
	}
	return f.Store.Move(ctx, n, uids, dest)
}
func (f *flaky) Expunge(ctx context.Context, n string, uids []mail.UID) error {
	if err := f.err(); err != nil {
		return err
	}
	return f.Store.Expunge(ctx, n, uids)
}

// noWatch hides the demo store's Watch.
type noWatch struct{ mail.Store }

func wrap(t *testing.T, inner mail.Store, dir string) *Store {
	t.Helper()
	st, err := Wrap(inner, Options{Dir: dir})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var s *Store
	switch v := st.(type) {
	case *Store:
		s = v
	case watchStore:
		s = v.Store
	}
	if s != nil {
		s.db.NoSync = true // tests do not need fsync
		return s
	}
	t.Fatalf("Wrap returned %T", st)
	return nil
}

// warm connects, lists folders and opens INBOX.
func warm(t *testing.T, s *Store) *mail.FolderState {
	t.Helper()
	ctx := context.Background()
	if err := s.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Folders(ctx); err != nil {
		t.Fatal(err)
	}
	st, err := s.Open(ctx, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	if st.Count() < 3 {
		t.Fatalf("INBOX has %d messages", st.Count())
	}
	return st
}

func TestWatcher(t *testing.T) {
	st, err := Wrap(newFlaky(), Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if _, ok := st.(mail.Watcher); !ok {
		t.Fatal("inner watches, cache does not")
	}
	st2, err := Wrap(noWatch{newFlaky()}, Options{Dir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	if _, ok := st2.(mail.Watcher); ok {
		t.Fatal("inner does not watch, cache does")
	}
	if _, ok := st2.(interface{ Offline() bool }); !ok {
		t.Fatal("no Offline method")
	}
	if u, ok := st2.(interface{ Unwrap() mail.Store }); !ok || u.Unwrap() == nil {
		t.Fatal("no Unwrap method")
	}
}

func TestHits(t *testing.T) {
	ctx := context.Background()
	f := newFlaky()
	s := wrap(t, f, t.TempDir())
	st := warm(t, s)

	envs, err := s.Envelopes(ctx, "INBOX", st.UIDs)
	if err != nil || len(envs) != st.Count() {
		t.Fatalf("envelopes: %d %v", len(envs), err)
	}
	if n := f.envCalls.Load(); n != 1 {
		t.Fatalf("inner envelopes calls: %d", n)
	}
	again, err := s.Envelopes(ctx, "INBOX", []mail.UID{st.UIDs[2], st.UIDs[0]})
	if err != nil || len(again) != 2 || again[0].UID != st.UIDs[2] || again[0].Subject != envs[2].Subject {
		t.Fatalf("cached envelopes: %+v %v", again, err)
	}
	if n := f.envCalls.Load(); n != 1 {
		t.Fatalf("cache miss: %d inner calls", n)
	}

	uid := st.UIDs[0]
	m1, err := s.Fetch(ctx, "INBOX", uid)
	if err != nil {
		t.Fatal(err)
	}
	m2, err := s.Fetch(ctx, "INBOX", uid)
	if err != nil || string(m2.Raw) != string(m1.Raw) || m2.Envelope.UID != uid {
		t.Fatalf("cached fetch: %v", err)
	}
	if n := f.fetchCalls.Load(); n != 1 {
		t.Fatalf("inner fetch calls: %d", n)
	}

	// Flags follow SetFlags.
	if err := s.SetFlags(ctx, "INBOX", []mail.UID{uid}, []mail.Flag{mail.FlagFlagged}, true); err != nil {
		t.Fatal(err)
	}
	e, _ := s.Envelopes(ctx, "INBOX", []mail.UID{uid})
	if len(e) != 1 || !e[0].Flags.Has(mail.FlagFlagged) {
		t.Fatalf("flag not in cache: %+v", e)
	}
	if m, _ := s.Fetch(ctx, "INBOX", uid); !m.Envelope.Flags.Has(mail.FlagFlagged) {
		t.Fatal("flag not on cached message")
	}
	if err := s.SetFlags(ctx, "INBOX", []mail.UID{uid}, []mail.Flag{mail.FlagFlagged}, false); err != nil {
		t.Fatal(err)
	}
	if e, _ := s.Envelopes(ctx, "INBOX", []mail.UID{uid}); e[0].Flags.Has(mail.FlagFlagged) {
		t.Fatal("flag still in cache")
	}
}

func TestPrune(t *testing.T) {
	ctx := context.Background()
	f := newFlaky()
	s := wrap(t, f, t.TempDir())
	st := warm(t, s)
	s.Envelopes(ctx, "INBOX", st.UIDs)
	moved, gone := st.UIDs[0], st.UIDs[1]
	s.Fetch(ctx, "INBOX", moved)
	body := s.bodyPath("INBOX", st.UIDValidity, moved)
	if _, err := os.Stat(body); err != nil {
		t.Fatalf("body not cached: %v", err)
	}

	if err := s.Move(ctx, "INBOX", []mail.UID{moved}, "Archive"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(body); !os.IsNotExist(err) {
		t.Fatal("moved message's body still cached")
	}
	if c := s.cachedEnvelopes("INBOX", []mail.UID{moved}); len(c) != 0 {
		t.Fatal("moved envelope still cached")
	}

	if err := s.SetFlags(ctx, "INBOX", []mail.UID{gone}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	keep := st.UIDs[2]
	if err := s.Expunge(ctx, "INBOX", []mail.UID{gone, keep}); err != nil {
		t.Fatal(err)
	}
	c := s.cachedEnvelopes("INBOX", []mail.UID{gone, keep})
	if c[gone] != nil || c[keep] == nil {
		t.Fatalf("expunge pruned wrong: gone %v keep %v", c[gone] != nil, c[keep] != nil)
	}
	cst, _ := s.cachedState("INBOX")
	for _, u := range cst.UIDs {
		if u == gone || u == moved {
			t.Fatalf("UID %d still in cached state", u)
		}
	}

	// A message removed by another program is pruned at the next Open.
	other := st.UIDs[3]
	s.Fetch(ctx, "INBOX", other)
	f.Store.SetFlags(ctx, "INBOX", []mail.UID{other}, []mail.Flag{mail.FlagDeleted}, true)
	f.Store.Expunge(ctx, "INBOX", nil)
	if _, err := s.Open(ctx, "INBOX"); err != nil {
		t.Fatal(err)
	}
	if c := s.cachedEnvelopes("INBOX", []mail.UID{other}); len(c) != 0 {
		t.Fatal("envelope of a message gone from the server is still cached")
	}
	if _, err := os.Stat(s.bodyPath("INBOX", st.UIDValidity, other)); !os.IsNotExist(err) {
		t.Fatal("body of a message gone from the server is still cached")
	}
}

func TestUIDValidity(t *testing.T) {
	ctx := context.Background()
	f := newFlaky()
	s := wrap(t, f, t.TempDir())
	st := warm(t, s)
	s.Envelopes(ctx, "INBOX", st.UIDs)
	s.Fetch(ctx, "INBOX", st.UIDs[0])
	old := s.bodyPath("INBOX", st.UIDValidity, st.UIDs[0])

	f.uv.Store(st.UIDValidity + 1)
	if _, err := s.Open(ctx, "INBOX"); err != nil {
		t.Fatal(err)
	}
	if c := s.cachedEnvelopes("INBOX", st.UIDs); len(c) != 0 {
		t.Fatalf("%d envelopes kept after a UIDVALIDITY change", len(c))
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("body kept after a UIDVALIDITY change")
	}
	calls := f.envCalls.Load()
	s.Envelopes(ctx, "INBOX", st.UIDs[:1])
	if f.envCalls.Load() != calls+1 {
		t.Fatal("envelopes not fetched again")
	}
}

func TestOffline(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	f := newFlaky()
	s := wrap(t, f, dir)
	st := warm(t, s)
	s.Envelopes(ctx, "INBOX", st.UIDs)
	s.Fetch(ctx, "INBOX", st.UIDs[0])

	f.down.Store(true)
	err := s.Connect(ctx)
	if !errors.Is(err, mail.ErrOffline) || !s.Offline() {
		t.Fatalf("connect: %v, offline %v", err, s.Offline())
	}
	var ne net.Error
	if !errors.As(err, &ne) {
		t.Fatal("offline error lost the network error")
	}
	checkOffline(t, s, st)
	if err := s.SetFlags(ctx, "INBOX", st.UIDs[:1], []mail.Flag{mail.FlagSeen}, true); !errors.Is(err, mail.ErrOffline) {
		t.Fatalf("set flags offline: %v", err)
	}
	if err := s.Move(ctx, "INBOX", st.UIDs[:1], "Trash"); !errors.Is(err, mail.ErrOffline) {
		t.Fatalf("move offline: %v", err)
	}
	if _, err := s.Fetch(ctx, "INBOX", st.UIDs[1]); !errors.Is(err, mail.ErrOffline) {
		t.Fatalf("fetch of an uncached message: %v", err)
	}
	if f.envCalls.Load() != 1 {
		t.Fatal("offline store asked the server")
	}

	f.down.Store(false)
	if err := s.Connect(ctx); err != nil || s.Offline() {
		t.Fatalf("back online: %v %v", err, s.Offline())
	}

	// A network error in another call also goes offline.
	f.down.Store(true)
	if _, err := s.Open(ctx, "INBOX"); err != nil || !s.Offline() {
		t.Fatalf("open with the server down: %v, offline %v", err, s.Offline())
	}
	f.down.Store(false)

	// Persistence: a new cache on the same directory has the mail.
	s.Close()
	f2 := newFlaky()
	f2.down.Store(true)
	s2 := wrap(t, f2, dir)
	if err := s2.Connect(ctx); !errors.Is(err, mail.ErrOffline) {
		t.Fatalf("reopened connect: %v", err)
	}
	checkOffline(t, s2, st)
}

func checkOffline(t *testing.T, s *Store, st *mail.FolderState) {
	t.Helper()
	ctx := context.Background()
	list, err := s.Folders(ctx)
	if err != nil || len(list) == 0 {
		t.Fatalf("offline folders: %d %v", len(list), err)
	}
	ost, err := s.Open(ctx, "INBOX")
	if err != nil || !ost.ReadOnly || ost.Count() != st.Count() || ost.UIDValidity != st.UIDValidity {
		t.Fatalf("offline open: %+v %v", ost, err)
	}
	if f, err := s.Status(ctx, "INBOX"); err != nil || f.Messages != st.Count() {
		t.Fatalf("offline status: %+v %v", f, err)
	}
	envs, err := s.Envelopes(ctx, "INBOX", st.UIDs)
	if err != nil || len(envs) != st.Count() {
		t.Fatalf("offline envelopes: %d %v", len(envs), err)
	}
	m, err := s.Fetch(ctx, "INBOX", st.UIDs[0])
	if err != nil || len(m.Raw) == 0 {
		t.Fatalf("offline fetch: %v", err)
	}
	if _, err := s.Open(ctx, "Junk"); !errors.Is(err, mail.ErrOffline) {
		t.Fatalf("offline open of an uncached folder: %v", err)
	}
}

func TestNoCacheYet(t *testing.T) {
	ctx := context.Background()
	f := newFlaky()
	s := wrap(t, f, t.TempDir())
	f.down.Store(true)
	if err := s.Connect(ctx); err == nil || errors.Is(err, mail.ErrOffline) || s.Offline() {
		t.Fatalf("connect with an empty cache: %v, offline %v", err, s.Offline())
	}
	f.down.Store(false)
	warm(t, s)

	// Login errors are not network errors.
	f.authFail.Store(true)
	if err := s.Connect(ctx); !errors.Is(err, errAuth) || errors.Is(err, mail.ErrOffline) || s.Offline() {
		t.Fatalf("auth error: %v, offline %v", err, s.Offline())
	}
}

func TestLock(t *testing.T) {
	old := lockTimeout
	lockTimeout = 100 * time.Millisecond
	defer func() { lockTimeout = old }()
	dir := t.TempDir()
	wrap(t, newFlaky(), dir)
	start := time.Now()
	if st, err := Wrap(newFlaky(), Options{Dir: dir}); err == nil {
		st.Close()
		t.Fatal("two caches on one directory")
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("lock wait %v", d)
	}
}

func TestConcurrent(t *testing.T) {
	ctx := context.Background()
	s := wrap(t, newFlaky(), t.TempDir())
	st := warm(t, s)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				uid := st.UIDs[(i+j)%len(st.UIDs)]
				s.Envelopes(ctx, "INBOX", st.UIDs)
				s.Fetch(ctx, "INBOX", uid)
				s.SetFlags(ctx, "INBOX", []mail.UID{uid}, []mail.Flag{mail.FlagSeen}, j%2 == 0)
				s.Status(ctx, "INBOX")
				if j%7 == 0 {
					s.Open(ctx, "INBOX")
				}
			}
		}(i)
	}
	wg.Wait()
}
