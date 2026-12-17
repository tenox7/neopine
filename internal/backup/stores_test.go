package backup

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/third_party/go-imap"
	"github.com/tenox7/neopine/third_party/go-imap/imapserver"
	"github.com/tenox7/neopine/third_party/go-imap/imapserver/imapmemserver"

	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/backend"
	_ "github.com/tenox7/neopine/internal/backend/demo"
	_ "github.com/tenox7/neopine/internal/backend/imap"
	"github.com/tenox7/neopine/internal/backend/local"
	_ "github.com/tenox7/neopine/internal/backend/maildir"
	"github.com/tenox7/neopine/internal/backend/storefuzz"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// These tests back up NeoPine's real stores: the demo account, local
// mailboxes in every format, a maildir, and an IMAP server in memory.

type testCreds struct{ pw string }

func (c testCreds) Password(*config.Account) (string, error) { return c.pw, nil }
func (testCreds) Token(*config.Account) (string, error)      { return "", auth.ErrNeedLogin }

// scratch keeps NeoPine's own directories of a test away from the user's.
func scratch(t testing.TB) {
	t.Helper()
	d := t.TempDir()
	t.Setenv("NEOPINE_CONFIG_DIR", filepath.Join(d, "config"))
	t.Setenv("NEOPINE_CACHE_DIR", filepath.Join(d, "cache"))
	t.Setenv("NEOPINE_DATA_DIR", filepath.Join(d, "data"))
}

// allMail reads every message of a store: folder -> the raw messages,
// sorted, and the flags of all of them as one text.
func allMail(t testing.TB, st mail.Store) (map[string][]string, string) {
	t.Helper()
	ctx := context.Background()
	folders, err := st.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	var flags []string
	for _, f := range folders {
		if f.NoSelect {
			continue
		}
		fs, err := st.Open(ctx, f.Name)
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		out[f.Name] = []string{}
		for _, uid := range fs.UIDs {
			m, err := st.Fetch(ctx, f.Name, uid)
			if err != nil {
				t.Fatalf("fetch %s %d: %v", f.Name, uid, err)
			}
			out[f.Name] = append(out[f.Name], string(m.Raw))
			var fl []string
			for _, x := range fs.Flags[uid].List() {
				fl = append(fl, string(x))
			}
			sort.Strings(fl)
			flags = append(flags, fmt.Sprintf("%s %d %v", f.Name, uid, fl))
		}
		sort.Strings(out[f.Name])
	}
	sort.Strings(flags)
	return out, strings.Join(flags, "\n")
}

// checkStore backs a real store up in a format, and compares the backup
// with the mail read from the store itself. It tells how many messages
// the store has.
func checkStore(t *testing.T, acct *config.Account, format string) int {
	t.Helper()
	env := backend.Env{Credentials: testCreds{pw: "secret"}}
	st, err := backend.NewStore(acct, env)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if err := st.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	want, flagsBefore := allMail(t, st)
	total := 0
	for _, msgs := range want {
		total += len(msgs)
	}
	dir := filepath.Join(t.TempDir(), "bk")
	o := Options{Dir: dir, Format: format, Sources: Sources([]*config.Account{acct}, env)}
	res := mustRun(t, o)
	if res.New != total || res.Messages != total {
		t.Fatalf("%s to %s: %d new, the store has %d: %s", acct.Type, format, res.New, total, resText(res))
	}
	id := idFunc(format)
	got := inBackup(t, dir)[encodeComponent(acct.Name)]
	for folder, msgs := range want {
		var ids []string
		for _, raw := range msgs {
			ids = append(ids, id([]byte(raw)))
		}
		sort.Strings(ids)
		if strings.Join(got[folder], " ") != strings.Join(ids, " ") {
			t.Fatalf("%s to %s: folder %q:\n backup %v\n store  %v", acct.Type, format, folder, got[folder], ids)
		}
	}
	if c := mustVerify(t, dir); !c.OK() || c.Copies != total {
		t.Fatalf("verify: %+v", c)
	}
	if res := mustRun(t, o); res.New != 0 {
		t.Fatalf("second run: %s", resText(res))
	}
	// The backup changed nothing in the store: not the mail, not a flag.
	after, flagsAfter := allMail(t, st)
	if fmt.Sprint(after) != fmt.Sprint(want) || flagsAfter != flagsBefore {
		t.Fatalf("%s: the backup changed the store:\n%s\n--\n%s", acct.Type, flagsBefore, flagsAfter)
	}
	return total
}

func TestDemoStore(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		scratch(t)
		acct := &config.Account{Name: "Demo " + format, Type: "demo", Email: "you@neopine.example"}
		acct.ApplyPreset()
		if n := checkStore(t, acct, format); n < 40 {
			t.Fatalf("the demo account has %d messages", n)
		}
	})
}

// TestDemoEML: the eml files of the demo account are the demo messages,
// byte for byte.
func TestDemoEML(t *testing.T) {
	scratch(t)
	acct := &config.Account{Name: "Demo", Type: "demo", Email: "you@neopine.example"}
	env := backend.Env{}
	dir := t.TempDir()
	mustRun(t, Options{Dir: dir, Sources: Sources([]*config.Account{acct}, env)})
	st, _ := backend.NewStore(acct, env)
	want, _ := allMail(t, st)
	for folder, msgs := range want {
		var got []string
		ents, _ := os.ReadDir(filepath.Join(dir, "Demo", filepath.FromSlash(folder)))
		for _, e := range ents {
			if strings.HasSuffix(e.Name(), ".eml") {
				got = append(got, readAll(t, filepath.Join(dir, "Demo", filepath.FromSlash(folder), e.Name())))
			}
		}
		sort.Strings(got)
		if strings.Join(got, "\x00") != strings.Join(msgs, "\x00") {
			t.Fatalf("folder %s: %d files, %d messages, or other bytes", folder, len(got), len(msgs))
		}
	}
}

// localAccount makes a local account (as Pine: an inbox file and a folder
// collection) in a format, with mail in it.
func localAccount(t *testing.T, format string) *config.Account {
	t.Helper()
	root := t.TempDir()
	acct := &config.Account{Name: "local", Type: "local", Path: filepath.Join(root, "mail"),
		InboxPath: filepath.Join(root, "spool"), FolderFormat: format}
	if err := os.MkdirAll(acct.Path, 0o700); err != nil {
		t.Fatal(err)
	}
	st, err := backend.NewStore(acct, backend.Env{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	for _, folder := range []string{"sent-mail", "saved-messages", "lists/go", "lists/alpine"} {
		if err := st.CreateFolder(ctx, folder); err != nil {
			t.Fatalf("create %s: %v", folder, err)
		}
	}
	n := 0
	for i, raw := range hostileMessages {
		if raw == "" {
			continue
		}
		folder := []string{"INBOX", "sent-mail", "saved-messages", "lists/go"}[i%4]
		var fl []mail.Flag
		if i%3 == 0 {
			fl = append(fl, mail.FlagSeen)
		}
		if i%5 == 0 {
			fl = append(fl, mail.FlagFlagged, mail.FlagDeleted)
		}
		if err := st.Append(ctx, folder, []byte(raw), fl, time.Date(2026, 12, 1, 10, 0, n, 0, time.UTC)); err != nil {
			t.Fatalf("append to %s: %v", folder, err)
		}
		n++
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	return acct
}

// TestLocalStore: local mailboxes in every format as the source, into a
// few formats.
func TestLocalStore(t *testing.T) {
	for _, src := range local.Formats() {
		for _, format := range []string{"eml", "mbox", "maildir", "mix"} {
			if !long() && format != "eml" && src != "mbox" {
				continue // each format as the source once, and mbox into each
			}
			t.Run(src+" to "+format, func(t *testing.T) {
				scratch(t)
				acct := localAccount(t, src)
				if n := checkStore(t, acct, format); n < 30 {
					t.Fatalf("%d messages", n)
				}
			})
		}
	}
}

// TestLocalStoreChanges: a local mailbox numbers its mail again when it
// is opened. A backup must not take the numbers of the last run for the
// same messages.
func TestLocalStoreChanges(t *testing.T) {
	for _, src := range []string{"mbox", "mbx", "maildir", "mh", "mix"} {
		t.Run(src, func(t *testing.T) {
			scratch(t)
			acct := localAccount(t, src)
			env := backend.Env{}
			dir := filepath.Join(t.TempDir(), "bk")
			o := Options{Dir: dir, Sources: Sources([]*config.Account{acct}, env)}
			first := mustRun(t, o)

			// The first message of a folder goes, and a new one comes: in
			// a format that counts, the new one may get a number that
			// another message had. (Not the inbox: that file is mbox in
			// every account.)
			st, _ := backend.NewStore(acct, env)
			ctx := context.Background()
			st.Connect(ctx)
			const folder = "saved-messages"
			fs, err := st.Open(ctx, folder)
			if err != nil || len(fs.UIDs) < 3 {
				t.Fatalf("open: %v", err)
			}
			if err := st.SetFlags(ctx, folder, fs.UIDs[:1], []mail.Flag{mail.FlagDeleted}, true); err != nil {
				t.Fatal(err)
			}
			if err := st.Expunge(ctx, folder, fs.UIDs[:1]); err != nil {
				t.Fatal(err)
			}
			fresh := "Subject: fresh\n\nnew mail after the first backup\n"
			if err := st.Append(ctx, folder, []byte(fresh), nil, time.Now()); err != nil {
				t.Fatal(err)
			}
			if err := st.Close(); err != nil {
				t.Fatal(err)
			}

			res := mustRun(t, o)
			if res.New != 1 {
				t.Fatalf("second run: %s", resText(res))
			}
			found := false
			for _, name := range mailFiles(t, dir) {
				if strings.HasPrefix(name, "local/"+folder+"/") && readAll(t, filepath.Join(dir, filepath.FromSlash(name))) == string(local.Normalize(local.Lookup(src), []byte(fresh))) {
					found = true
				}
			}
			if !found {
				t.Fatal("the new message is not in the backup")
			}
			// The message that went away is still in the backup.
			if got := len(mailFiles(t, dir)); got != first.New+1 {
				t.Fatalf("%d files, want %d", got, first.New+1)
			}
		})
	}
}

func TestMaildirStore(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		scratch(t)
		root := filepath.Join(t.TempDir(), "Maildir")
		acct := &config.Account{Name: "md", Type: "maildir", Path: root}
		st, err := backend.NewStore(acct, backend.Env{})
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.Background()
		if err := st.Connect(ctx); err != nil {
			t.Fatal(err)
		}
		for _, f := range []string{"Sent", "Lists", "Lists.go"} {
			if err := st.CreateFolder(ctx, f); err != nil {
				t.Fatal(err)
			}
		}
		for i := 1; i <= 12; i++ {
			folder := []string{"INBOX", "Sent", "Lists.go"}[i%3]
			if err := st.Append(ctx, folder, []byte(msgText(i, "maildir")), []mail.Flag{mail.FlagSeen}, time.Now()); err != nil {
				t.Fatal(err)
			}
		}
		st.Close()
		if n := checkStore(t, acct, format); n != 12 {
			t.Fatalf("%d messages", n)
		}
	})
}

// imapServer runs an IMAP server in memory and returns its address.
func imapServer(t testing.TB) string {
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
		Caps:         imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}, imap.CapMove: {}},
		InsecureAuth: true,
		Logger:       log.New(io.Discard, "", 0), // the broken connections of the tests
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return ln.Addr().String()
}

func imapAccount(addr string) *config.Account {
	return &config.Account{Name: "imap", Type: "imap", IMAP: addr, IMAPTLS: "none", Username: "bob", Insecure: true}
}

// imapFill puts mail on the server.
func imapFill(t testing.TB, acct *config.Account, n int) mail.Store {
	t.Helper()
	st, err := backend.NewStore(acct, backend.Env{Credentials: testCreds{pw: "secret"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	ctx := context.Background()
	if err := st.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"Sent", "Lists/go", "Zażółć", "Empty"} {
		if err := st.CreateFolder(ctx, f); err != nil {
			t.Fatalf("create %s: %v", f, err)
		}
	}
	for i := 1; i <= n; i++ {
		folder := []string{"INBOX", "Sent", "Lists/go", "Zażółć"}[i%4]
		raw := msgText(i, strings.Repeat("imap body line\r\nFrom the server\r\n", i%7+1))
		var fl []mail.Flag
		if i%2 == 0 {
			fl = append(fl, mail.FlagSeen)
		}
		if i%5 == 0 {
			fl = append(fl, mail.FlagFlagged)
		}
		if err := st.Append(ctx, folder, []byte(raw), fl, time.Date(2026, 12, 1, 10, 0, i%60, 0, time.UTC)); err != nil {
			t.Fatalf("append: %v", err)
		}
	}
	return st
}

// TestIMAPStore: a real IMAP session. The backup does not mark mail as
// read (BODY.PEEK), and gets only new mail the next time.
func TestIMAPStore(t *testing.T) {
	allFormats(t, func(t *testing.T, format string) {
		scratch(t)
		acct := imapAccount(imapServer(t))
		imapFill(t, acct, 30)
		if n := checkStore(t, acct, format); n != 30 {
			t.Fatalf("%d messages", n)
		}
	})
}

// TestIMAPIncremental: new mail, removed mail, a folder that is made
// again, over a real IMAP session.
func TestIMAPIncremental(t *testing.T) {
	scratch(t)
	acct := imapAccount(imapServer(t))
	st := imapFill(t, acct, 20)
	env := backend.Env{Credentials: testCreds{pw: "secret"}}
	dir := filepath.Join(t.TempDir(), "bk")
	o := Options{Dir: dir, Sources: Sources([]*config.Account{acct}, env)}
	if res := mustRun(t, o); res.New != 20 {
		t.Fatalf("first: %s", resText(res))
	}
	ctx := context.Background()
	// New mail.
	if err := st.Append(ctx, "INBOX", []byte(msgText(100, "new")), nil, time.Now()); err != nil {
		t.Fatal(err)
	}
	// A message is removed for good on the server.
	fs, err := st.Open(ctx, "Sent")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetFlags(ctx, "Sent", fs.UIDs[:2], []mail.Flag{mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	if err := st.Expunge(ctx, "Sent", fs.UIDs[:2]); err != nil {
		t.Fatal(err)
	}
	// A folder is removed and made again with other mail: the same
	// UIDs, a new UIDVALIDITY.
	if err := st.DeleteFolder(ctx, "Lists/go"); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateFolder(ctx, "Lists/go"); err != nil {
		t.Fatal(err)
	}
	for i := 200; i < 203; i++ {
		if err := st.Append(ctx, "Lists/go", []byte(msgText(i, "in the folder made again")), nil, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	// A message moves from INBOX to Sent.
	fs, _ = st.Open(ctx, "INBOX")
	if err := st.Move(ctx, "INBOX", fs.UIDs[:1], "Sent"); err != nil {
		t.Fatal(err)
	}
	res := mustRun(t, o)
	// 1 new + 3 in the folder made again + 1 moved (a new message for Sent).
	if res.New != 5 {
		t.Fatalf("second: %s", resText(res))
	}
	got := inBackup(t, dir)["imap"]
	// Nothing went away in the backup: INBOX 5+1, Sent 5+1, Lists/go 5+3.
	if len(got["INBOX"]) != 6 || len(got["Sent"]) != 6 || len(got["Lists/go"]) != 8 || len(got["Zażółć"]) != 5 || len(got["Empty"]) != 0 {
		t.Fatalf("backup: INBOX %d, Sent %d, Lists/go %d, Zażółć %d", len(got["INBOX"]), len(got["Sent"]), len(got["Lists/go"]), len(got["Zażółć"]))
	}
	want, _ := allMail(t, st)
	for folder, msgs := range want {
		var ids []string
		for _, raw := range msgs {
			ids = append(ids, exactID([]byte(raw)))
		}
		sort.Strings(ids)
		if !contains(got[folder], ids) {
			t.Fatalf("folder %s lacks mail", folder)
		}
	}
	if res := mustRun(t, o); res.New != 0 {
		t.Fatalf("third: %s", resText(res))
	}
	if c := mustVerify(t, dir); !c.OK() {
		t.Fatalf("verify: %+v", c)
	}
}

// TestIMAPBrokenConnection: the connection to the server breaks again and
// again. Each run tells what it could not get, and the runs together make
// the backup whole, with no message twice.
func TestIMAPBrokenConnection(t *testing.T) {
	scratch(t)
	addr := imapServer(t)
	st := imapFill(t, imapAccount(addr), 40)
	proxy, err := storefuzz.NewProxy(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	acct := imapAccount(proxy.Addr())
	env := backend.Env{Credentials: testCreds{pw: "secret"}}
	dir := filepath.Join(t.TempDir(), "bk")
	o := Options{Dir: dir, Sources: Sources([]*config.Account{acct}, env), opTimeout: 5 * time.Second}
	bad := 0
	for round, cut := range []int64{20, 60, 150, 300, 900, 2500, 200, 6000, 1500, 12000, 4000, 20000} {
		proxy.Arm(-1, cut)
		res, err := Run(context.Background(), o)
		if err != nil {
			t.Fatalf("round %d: %v", round, err)
		}
		if len(res.Problems) > 0 {
			bad++
		}
		if got := len(mailFiles(t, dir)); got > 40 {
			t.Fatalf("round %d: %d files for 40 messages", round, got)
		}
	}
	if bad == 0 || proxy.Cuts() == 0 {
		t.Fatalf("the connection never broke (%d cuts): the test tests nothing", proxy.Cuts())
	}
	proxy.Calm()
	res := mustRun(t, o)
	if got := len(mailFiles(t, dir)); got != 40 {
		t.Fatalf("after the calm run: %d files, %s", got, resText(res))
	}
	want, _ := allMail(t, st)
	got := inBackup(t, dir)["imap"]
	for folder, msgs := range want {
		var ids []string
		for _, raw := range msgs {
			ids = append(ids, exactID([]byte(raw)))
		}
		sort.Strings(ids)
		if strings.Join(got[folder], " ") != strings.Join(ids, " ") {
			t.Fatalf("folder %s: backup and server differ", folder)
		}
	}
	if c := mustVerify(t, dir); !c.OK() || c.Copies != 40 {
		t.Fatalf("verify: %+v", c)
	}
}

// TestIMAPStalled: a server that stops in the middle. The run ends at the
// time limit and says so.
func TestIMAPStalled(t *testing.T) {
	scratch(t)
	addr := imapServer(t)
	imapFill(t, imapAccount(addr), 8)
	proxy, err := storefuzz.NewProxy(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	acct := imapAccount(proxy.Addr())
	env := backend.Env{Credentials: testCreds{pw: "secret"}}
	dir := filepath.Join(t.TempDir(), "bk")
	o := Options{Dir: dir, Sources: Sources([]*config.Account{acct}, env), opTimeout: 400 * time.Millisecond}
	proxy.Stall(true)
	start := time.Now()
	res, err := Run(context.Background(), o)
	if err != nil || len(res.Problems) == 0 {
		t.Fatalf("stalled: %v %s", err, resText(res))
	}
	if d := time.Since(start); d > 20*time.Second {
		t.Fatalf("the run took %v", d)
	}
	proxy.Calm()
	if res := mustRun(t, o); res.New != 8 {
		t.Fatalf("after the stall: %s", resText(res))
	}
}

// TestBigMessages: messages of some megabytes, and many small ones.
func TestBigMessages(t *testing.T) {
	if testing.Short() {
		t.Skip("short")
	}
	mb, formats := 3, []string{"eml", "mbox"}
	if long() {
		mb, formats = 12, []string{"eml", "mbox", "maildir", "mbx", "mix"}
	}
	big := []byte("Subject: big\r\n\r\n")
	line := bytes.Repeat([]byte("0123456789abcdef"), 4)
	for len(big) < mb<<20 {
		big = append(big, line...)
		big = append(big, "\r\n"...)
	}
	for _, format := range formats {
		t.Run(format, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "bk")
			s := newFake("a")
			s.add("INBOX", string(big))
			s.add("INBOX", string(big[:len(big)/2]))
			for i := 0; i < 300; i++ {
				s.add("Many", msgText(i, "small"))
			}
			o := Options{Dir: dir, Format: format, Sources: []Source{s.source()}}
			res := mustRun(t, o)
			if res.New != 302 || res.Bytes < int64(mb<<20) {
				t.Fatalf("%s", resText(res))
			}
			checkHolds(t, dir, format, s)
			if c := mustVerify(t, dir); !c.OK() || c.Copies != 302 {
				t.Fatalf("verify: %+v", c)
			}
			if res := mustRun(t, o); res.New != 0 {
				t.Fatalf("second: %s", resText(res))
			}
		})
	}
}

// TestSources: the sources made from the config.
func TestSources(t *testing.T) {
	scratch(t)
	accts := []*config.Account{
		{Name: "i", Type: "imap"}, {Name: "g", Type: "gmail"}, {Name: "l", Type: "local"}, {Name: "m", Type: "maildir", Path: "/nonexistent"}, {Name: "d", Type: "demo"}, {Name: "x", Type: "nosuch"},
	}
	srcs := Sources(accts, backend.Env{})
	want := map[string]bool{"i": false, "g": false, "l": true, "m": true, "d": false, "x": false}
	for _, s := range srcs {
		if s.NoUIDs != want[s.Name] {
			t.Errorf("%s: NoUIDs = %v", s.Name, s.NoUIDs)
		}
	}
	if _, err := srcs[5].Open(); err == nil {
		t.Error("an unknown account type: no error")
	}
	cfg := &config.Config{}
	if got := Dir(cfg); got != DefaultDir() || !strings.HasPrefix(got, os.Getenv("NEOPINE_DATA_DIR")) {
		t.Errorf("default folder: %q", got)
	}
	cfg.General.BackupDir = "~/mail-backup"
	if home, _ := os.UserHomeDir(); Dir(cfg) != filepath.Join(home, "mail-backup") {
		t.Errorf("folder from the config: %q", Dir(cfg))
	}
}
