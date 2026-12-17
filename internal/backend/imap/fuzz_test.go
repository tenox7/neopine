package imap

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/tenox7/neopine/third_party/go-imap"
	"github.com/tenox7/neopine/third_party/go-imap/imapserver"
	"github.com/tenox7/neopine/third_party/go-imap/imapserver/imapmemserver"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/backend/cache"
	"github.com/tenox7/neopine/internal/backend/storefuzz"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// fuzzEnv: NEOPINE_FUZZ_STEPS (default 150, short tests 40) and
// NEOPINE_FUZZ_SEED (default random; a failure prints its seed).
func fuzzSteps(t *testing.T, def int) int {
	if n, err := strconv.Atoi(os.Getenv("NEOPINE_FUZZ_STEPS")); err == nil && n > 0 {
		return n
	}
	if testing.Short() {
		return def / 4
	}
	return def
}

func fuzzSeed() uint64 {
	n, _ := strconv.ParseUint(os.Getenv("NEOPINE_FUZZ_SEED"), 10, 64)
	return n
}

func runFuzz(t *testing.T, s mail.Store, o storefuzz.Options) {
	t.Helper()
	o.Logf = func(f string, a ...any) {
		if os.Getenv("NEOPINE_FUZZ_VERBOSE") != "" {
			t.Logf(f, a...)
		}
	}
	if o.Seed == 0 {
		o.Seed = fuzzSeed()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	check := o.Check
	if check == nil {
		check = s
	}
	t.Cleanup(func() {
		cctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		// Close the others first: UW does not delete a folder another
		// session has open.
		if check != s {
			s.Close()
		}
		for _, o := range o.Others {
			o.Close()
		}
		_ = check.Connect(cctx)
		if err := storefuzz.Cleanup(cctx, check, o.Prefix); err != nil {
			t.Logf("cleanup: %v", err)
		}
		if err := storefuzz.CleanInbox(cctx, check); err != nil {
			t.Logf("cleanup INBOX: %v", err)
		}
	})
	res, err := storefuzz.Run(ctx, s, o)
	if res != nil {
		t.Logf("%s", res)
		for _, r := range res.Refused {
			t.Logf("refused: %s", r)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
}

// patient retries a store call while the server rate-limits it. It wraps
// the check connections, not the store under test.
type patient struct{ mail.Store }

func retry[T any](ctx context.Context, fn func(context.Context) (T, error)) (T, error) {
	for {
		v, err := fn(ctx)
		wait, ok := storefuzz.RateLimited(err)
		if !ok {
			return v, err
		}
		time.Sleep(wait)
		// The wait may pass the step's deadline: the retry gets its own.
		c, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		ctx = c
	}
}

func (p patient) Folders(ctx context.Context) ([]mail.Folder, error) {
	return retry(ctx, func(ctx context.Context) ([]mail.Folder, error) { return p.Store.Folders(ctx) })
}
func (p patient) Open(ctx context.Context, f string) (*mail.FolderState, error) {
	return retry(ctx, func(ctx context.Context) (*mail.FolderState, error) { return p.Store.Open(ctx, f) })
}
func (p patient) Envelopes(ctx context.Context, f string, u []mail.UID) ([]*mail.Envelope, error) {
	return retry(ctx, func(ctx context.Context) ([]*mail.Envelope, error) { return p.Store.Envelopes(ctx, f, u) })
}
func (p patient) Fetch(ctx context.Context, f string, u mail.UID) (*mail.Message, error) {
	return retry(ctx, func(ctx context.Context) (*mail.Message, error) { return p.Store.Fetch(ctx, f, u) })
}
func (p patient) ExpungeAllOnly(ctx context.Context) (bool, error) {
	return retry(ctx, func(ctx context.Context) (bool, error) { return p.Store.(mail.ExpungeChecker).ExpungeAllOnly(ctx) })
}

// limited retries every call of a store while the server rate-limits it
// (NEOPINE_FUZZ_RATE_LIMIT, Stalwart): a [LIMIT] reply means the server did
// nothing. The fuzz run makes far more commands a minute than a person.
type limited struct{ patient }

func retryErr(ctx context.Context, fn func(context.Context) error) error {
	_, err := retry(ctx, func(ctx context.Context) (struct{}, error) { return struct{}{}, fn(ctx) })
	return err
}

func (l limited) Status(ctx context.Context, f string) (mail.Folder, error) {
	return retry(ctx, func(ctx context.Context) (mail.Folder, error) { return l.Store.Status(ctx, f) })
}
func (l limited) SetFlags(ctx context.Context, f string, u []mail.UID, fl []mail.Flag, add bool) error {
	return retryErr(ctx, func(ctx context.Context) error { return l.Store.SetFlags(ctx, f, u, fl, add) })
}
func (l limited) Copy(ctx context.Context, f string, u []mail.UID, d string) error {
	return retryErr(ctx, func(ctx context.Context) error { return l.Store.Copy(ctx, f, u, d) })
}
func (l limited) Move(ctx context.Context, f string, u []mail.UID, d string) error {
	return retryErr(ctx, func(ctx context.Context) error { return l.Store.Move(ctx, f, u, d) })
}
func (l limited) Expunge(ctx context.Context, f string, u []mail.UID) error {
	return retryErr(ctx, func(ctx context.Context) error { return l.Store.Expunge(ctx, f, u) })
}
func (l limited) Append(ctx context.Context, f string, raw []byte, fl []mail.Flag, d time.Time) error {
	return retryErr(ctx, func(ctx context.Context) error { return l.Store.Append(ctx, f, raw, fl, d) })
}
func (l limited) Search(ctx context.Context, f string, q mail.Query) ([]mail.UID, error) {
	return retry(ctx, func(ctx context.Context) ([]mail.UID, error) { return l.Store.Search(ctx, f, q) })
}
func (l limited) CreateFolder(ctx context.Context, n string) error {
	return retryErr(ctx, func(ctx context.Context) error { return l.Store.CreateFolder(ctx, n) })
}
func (l limited) DeleteFolder(ctx context.Context, n string) error {
	return retryErr(ctx, func(ctx context.Context) error { return l.Store.DeleteFolder(ctx, n) })
}
func (l limited) RenameFolder(ctx context.Context, a, b string) error {
	return retryErr(ctx, func(ctx context.Context) error { return l.Store.RenameFolder(ctx, a, b) })
}
func (l limited) Connect(ctx context.Context) error {
	return retryErr(ctx, func(ctx context.Context) error { return l.Store.Connect(ctx) })
}
func (l limited) Offline() bool {
	o, ok := l.Store.(interface{ Offline() bool })
	return ok && o.Offline()
}

// wrap wraps st in limited when the server rate-limits.
func wrap(st mail.Store) mail.Store {
	if os.Getenv("NEOPINE_FUZZ_RATE_LIMIT") == "" {
		return st
	}
	return limited{patient{st}}
}

func prefix() string {
	b := make([]byte, 3)
	rand.Read(b)
	return "nf-" + hex.EncodeToString(b)
}

// memServer runs an in-memory IMAP server and returns its address.
func memServer(t *testing.T, caps imap.CapSet) string {
	t.Helper()
	mem := imapmemserver.New()
	user := imapmemserver.NewUser("bob", "secret")
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatal(err)
	}
	mem.AddUser(user)
	srv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         caps,
		InsecureAuth: true,
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

type fuzzServer struct {
	addr, tls, user, pass string
}

func (fs fuzzServer) store(t *testing.T, addr string) *Store {
	t.Helper()
	if addr == "" {
		addr = fs.addr
	}
	acct := &config.Account{Name: "fuzz", Type: "imap", IMAP: addr, IMAPTLS: fs.tls, Username: fs.user, Insecure: true}
	st, err := backend.NewStore(acct, backend.Env{Credentials: creds{pw: fs.pass}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st.(*Store)
}

// fuzzAll runs the store fuzz on one server: plain, with other connections
// at the same time, through a proxy that breaks the connections, and with
// the cache in front through that proxy.
func fuzzAll(t *testing.T, fs fuzzServer, steps int, o storefuzz.Options) {
	t.Run("plain", func(t *testing.T) {
		o := o
		o.Steps, o.Prefix = steps, prefix()
		runFuzz(t, wrap(fs.store(t, "")), o)
	})
	t.Run("others", func(t *testing.T) {
		o := o
		o.Steps, o.Prefix = steps, prefix()
		o.Check = patient{fs.store(t, "")}
		o.Others = []mail.Store{wrap(fs.store(t, "")), wrap(fs.store(t, ""))}
		runFuzz(t, wrap(fs.store(t, "")), o)
	})
	t.Run("chaos", func(t *testing.T) {
		p, err := storefuzz.NewProxy(fs.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		o := o
		o.Steps, o.Prefix, o.Proxy = steps, prefix(), p
		o.Check = patient{fs.store(t, "")}
		o.OpTimeout = 30 * time.Second
		runFuzz(t, wrap(fs.store(t, p.Addr())), o)
	})
	t.Run("cache chaos", func(t *testing.T) {
		p, err := storefuzz.NewProxy(fs.addr)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		cs, err := cache.Wrap(fs.store(t, p.Addr()), cache.Options{Dir: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		defer cs.Close()
		o := o
		o.Steps, o.Prefix, o.Proxy = steps, prefix(), p
		o.Check = patient{fs.store(t, "")}
		o.Others = []mail.Store{wrap(fs.store(t, ""))}
		o.OpTimeout = 30 * time.Second
		runFuzz(t, wrap(cs), o)
	})
}

// TestFuzzMem runs the store fuzz on go-imap's in-memory server, with and
// without MOVE and UIDPLUS.
func TestFuzzMem(t *testing.T) {
	for _, tc := range []struct {
		name string
		caps imap.CapSet
	}{
		{"imap4rev1", imap.CapSet{imap.CapIMAP4rev1: {}}},
		{"move uidplus", imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapMove: {}, imap.CapUIDPlus: {}}},
		{"imap4rev2", imap.CapSet{imap.CapIMAP4rev2: {}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			addr := memServer(t, tc.caps)
			fs := fuzzServer{addr: addr, tls: "none", user: "bob", pass: "secret"}
			fuzzAll(t, fs, fuzzSteps(t, 120), storefuzz.Options{Unicode: true, Inbox: true, TornAppend: true, KeepsDeleted: true})
		})
	}
}

// TestLiveFuzz runs the store fuzz on a real server (the variables of
// TestLive). It works in folders nf-* and deletes them; in INBOX it touches
// only its own messages.
func TestLiveFuzz(t *testing.T) {
	addr := os.Getenv("NEOPINE_TEST_IMAP")
	if addr == "" {
		t.Skip("NEOPINE_TEST_IMAP is not set (make itest)")
	}
	fs := fuzzServer{addr: addr, tls: os.Getenv("NEOPINE_TEST_IMAP_TLS"),
		user: os.Getenv("NEOPINE_TEST_USER"), pass: os.Getenv("NEOPINE_TEST_PASS")}
	if fs.tls == "" {
		fs.tls = "tls"
	}
	o := storefuzz.Options{Unicode: true, Inbox: true, Big: os.Getenv("NEOPINE_FUZZ_BIG") != "",
		SharedCopyFlags: os.Getenv("NEOPINE_FUZZ_SHARED_COPY_FLAGS") != "",
		FromQuote:       os.Getenv("NEOPINE_FUZZ_FROM_QUOTE") != "",
		SearchLag:       os.Getenv("NEOPINE_FUZZ_SEARCH_LAG") != ""}
	fuzzAll(t, fs, fuzzSteps(t, 150), o)
}
