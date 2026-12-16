package backup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/backend/storefuzz"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// TestLiveBackup backs up a real IMAP server (make itest: the mailtest
// servers in Docker). It skips without NEOPINE_TEST_IMAP=host:port.
//
//	NEOPINE_TEST_IMAP      host:port
//	NEOPINE_TEST_IMAP_TLS  tls (default), starttls or none
//	NEOPINE_TEST_USER      login
//	NEOPINE_TEST_PASS      password
//
// The test makes two folders of its own (neopine-backup-test...), fills
// them, and removes them at the end. It reads the other folders of the
// account and changes nothing in them.
func TestLiveBackup(t *testing.T) {
	addr := os.Getenv("NEOPINE_TEST_IMAP")
	if addr == "" {
		t.Skip("NEOPINE_TEST_IMAP is not set (make itest)")
	}
	scratch(t)
	tlsMode := os.Getenv("NEOPINE_TEST_IMAP_TLS")
	if tlsMode == "" {
		tlsMode = "tls"
	}
	env := backend.Env{Credentials: testCreds{pw: os.Getenv("NEOPINE_TEST_PASS")}}
	acct := &config.Account{Name: "live", Type: "imap", IMAP: addr, IMAPTLS: tlsMode, Username: os.Getenv("NEOPINE_TEST_USER"), Insecure: true}
	st, err := backend.NewStore(acct, env)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	if err := st.Connect(ctx); err != nil {
		t.Fatal(err)
	}
	folders, err := st.Folders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	delim := "/"
	for _, f := range folders {
		if f.Delim != "" {
			delim = f.Delim
		}
	}
	// A server where a folder holds mail or folders, not both (UW): the
	// two test folders are side by side.
	top, sub := "neopine-backup-test", "neopine-backup-test"+delim+"sub"
	clean := func() {
		for _, f := range []string{sub, top, top + "-2"} {
			_ = st.DeleteFolder(ctx, f)
		}
	}
	clean()
	defer clean()
	if err := st.CreateFolder(ctx, top); err != nil {
		t.Fatalf("create %s: %v", top, err)
	}
	if err := st.CreateFolder(ctx, sub); err != nil {
		t.Logf("no folder inside a folder with mail on this server (%v): the second test folder is beside the first", err)
		sub = top + "-2"
		if err := st.CreateFolder(ctx, sub); err != nil {
			t.Fatalf("create %s: %v", sub, err)
		}
	}
	token := fmt.Sprintf("bk%d", time.Now().UnixNano())
	add := func(folder string, n int, flags ...mail.Flag) {
		t.Helper()
		raw := fmt.Sprintf("From: Backup Test <a@neopine.example>\r\nTo: you@neopine.example\r\nSubject: %s %d\r\nDate: Tue, 01 Dec 2026 10:00:%02d +0000\r\nMessage-ID: <%s.%d@neopine.example>\r\n\r\nLine one of %d.\r\nFrom the start of a line.\r\n>From a quoted one.\r\n.\r\nZa\xc5\xbc\xc3\xb3\xc5\x82\xc4\x87.\r\n%s\r\n",
			token, n, n%60, token, n, n, strings.Repeat("more text ", n%9))
		if err := st.Append(ctx, folder, []byte(raw), flags, time.Date(2026, 12, 1, 10, 0, n%60, 0, time.UTC)); err != nil {
			t.Fatalf("append to %s: %v", folder, err)
		}
	}
	for i := 1; i <= 10; i++ {
		var fl []mail.Flag
		if i%2 == 0 {
			fl = append(fl, mail.FlagSeen)
		}
		if i%5 == 0 {
			fl = append(fl, mail.FlagFlagged)
		}
		add(top, i, fl...)
	}
	for i := 11; i <= 14; i++ {
		add(sub, i)
	}
	// What the server gives back for the test folders (a server may
	// change a message: line ends, bytes that are no text).
	server := func() (map[string][]string, string) {
		t.Helper()
		out := map[string][]string{}
		var flags []string
		for _, f := range []string{top, sub} {
			fs, err := st.Open(ctx, f)
			if err != nil {
				t.Fatalf("open %s: %v", f, err)
			}
			out[f] = []string{}
			for _, uid := range fs.UIDs {
				m, err := st.Fetch(ctx, f, uid)
				if err != nil {
					t.Fatalf("fetch %s %d: %v", f, uid, err)
				}
				out[f] = append(out[f], exactID(m.Raw))
				var fl []string
				for _, x := range fs.Flags[uid].List() {
					if x != `\Recent` {
						fl = append(fl, string(x))
					}
				}
				sort.Strings(fl)
				flags = append(flags, fmt.Sprintf("%s %d %v", f, uid, fl))
			}
			sort.Strings(out[f])
		}
		sort.Strings(flags)
		return out, strings.Join(flags, "\n")
	}
	want, flagsBefore := server()

	dir := filepath.Join(t.TempDir(), "bk")
	all := Options{Dir: dir, Sources: Sources([]*config.Account{acct}, env)}
	mine := all
	mine.Folders = []string{top, sub}

	// 1. The whole account. The other folders are read too.
	res, err := Run(ctx, all)
	if err != nil || len(res.Problems) > 0 {
		t.Fatalf("first run: %v %s", err, resText(res))
	}
	if res.New < 14 || res.New != res.Messages {
		t.Fatalf("first run: %s", resText(res))
	}
	t.Logf("first run: %s", resText(res))
	holds := func(what string) {
		t.Helper()
		got := inBackup(t, dir)["live"]
		for f, ids := range want {
			if !contains(got[f], ids) {
				t.Fatalf("%s: folder %s: the backup lacks mail\n server %v\n backup %v", what, f, ids, got[f])
			}
		}
	}
	holds("first run")
	if got := inBackup(t, dir)["live"]; len(got[top]) != 10 || len(got[sub]) != 4 {
		t.Fatalf("copies: %d and %d", len(got[top]), len(got[sub]))
	}
	// The backup marked nothing as read and changed no flag.
	if _, flagsAfter := server(); flagsAfter != flagsBefore {
		t.Fatalf("the backup changed flags on the server:\n%s\n--\n%s", flagsBefore, flagsAfter)
	}
	if c := mustVerify(t, dir); !c.OK() {
		t.Fatalf("verify: %+v", c)
	}

	// 2. Nothing new.
	res, err = Run(ctx, mine)
	if err != nil || len(res.Problems) > 0 || res.New != 0 || res.Messages != 14 {
		t.Fatalf("second run: %v %s", err, resText(res))
	}

	// 3. New mail, and mail that goes away.
	add(top, 20)
	add(sub, 21)
	fs, err := st.Open(ctx, top)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetFlags(ctx, top, fs.UIDs[:1], []mail.Flag{mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	if err := st.Expunge(ctx, top, fs.UIDs[:1]); err != nil && !strings.Contains(err.Error(), "expunge all") {
		t.Logf("expunge: %v", err)
	}
	want, _ = server()
	res, err = Run(ctx, mine)
	if err != nil || len(res.Problems) > 0 || res.New != 2 {
		t.Fatalf("third run: %v %s", err, resText(res))
	}
	holds("third run")
	if got := inBackup(t, dir)["live"]; len(got[top]) != 11 || len(got[sub]) != 5 {
		t.Fatalf("copies after the third run: %d and %d (mail that went away must stay)", len(got[top]), len(got[sub]))
	}

	// 4. The connection breaks again and again; then a calm run.
	proxy, err := storefuzz.NewProxy(addr)
	if err != nil {
		t.Fatal(err)
	}
	defer proxy.Close()
	pacct := *acct
	pacct.IMAP = proxy.Addr()
	broken := filepath.Join(t.TempDir(), "broken")
	po := Options{Dir: broken, Folders: mine.Folders, Sources: Sources([]*config.Account{&pacct}, env), opTimeout: 20 * time.Second}
	po.Sources[0].Name = "live"
	for _, cut := range []int64{150, 400, 800, 1500, 3000, 600, 6000, 2000} {
		proxy.Arm(-1, cut)
		if _, err := Run(ctx, po); err != nil {
			t.Fatalf("broken connection: %v", err)
		}
	}
	proxy.Calm()
	res, err = Run(ctx, po)
	if err != nil || len(res.Problems) > 0 {
		t.Fatalf("calm run: %v %s", err, resText(res))
	}
	got := inBackup(t, broken)["live"]
	for f, ids := range want {
		if strings.Join(got[f], " ") != strings.Join(ids, " ") {
			t.Fatalf("after %d cuts: folder %s: backup and server differ\n server %v\n backup %v", proxy.Cuts(), f, ids, got[f])
		}
	}
	t.Logf("broken connection: %d cuts, the backup is whole", proxy.Cuts())

	// 5. A folder made again: new UIDVALIDITY, the same UIDs, other mail.
	old, err := st.Open(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteFolder(ctx, sub); err != nil {
		t.Fatalf("delete %s: %v", sub, err)
	}
	time.Sleep(1200 * time.Millisecond) // Cyrus: not twice in one second
	if err := st.CreateFolder(ctx, sub); err != nil {
		t.Fatalf("create %s again: %v", sub, err)
	}
	for i := 30; i <= 32; i++ {
		add(sub, i)
	}
	again, err := st.Open(ctx, sub)
	if err != nil {
		t.Fatal(err)
	}
	if again.UIDValidity == old.UIDValidity {
		// GreenMail: RFC 3501 wants a new UIDVALIDITY. Only a full run
		// can see that the mail is other mail.
		t.Logf("this server gave the folder made again its old UIDVALIDITY (%d): a full run", old.UIDValidity)
		mine.Full = true
	}
	want, _ = server()
	res, err = Run(ctx, mine)
	if err != nil || len(res.Problems) > 0 || res.New != 3 {
		t.Fatalf("run after the folder was made again: %v %s", err, resText(res))
	}
	holds("folder made again")
	if got := inBackup(t, dir)["live"]; len(got[sub]) != 8 {
		t.Fatalf("copies of %s: %d, want 8 (5 old, 3 new)", sub, len(got[sub]))
	}

	// 6. Another format, and a full run of the first backup.
	mbox := Options{Dir: filepath.Join(t.TempDir(), "mbox"), Format: "mbox", Folders: mine.Folders, Sources: all.Sources}
	now := len(want[top]) + len(want[sub])
	res, err = Run(ctx, mbox)
	if err != nil || len(res.Problems) > 0 || res.New != now {
		t.Fatalf("mbox: %v %s, the server has %d", err, resText(res), now)
	}
	if c := mustVerify(t, mbox.Dir); !c.OK() || c.Copies != now {
		t.Fatalf("mbox verify: %+v", c)
	}
	mine.Full = true
	res, err = Run(ctx, mine)
	if err != nil || len(res.Problems) > 0 || res.New != 0 {
		t.Fatalf("full run: %v %s", err, resText(res))
	}
	if c := mustVerify(t, dir); !c.OK() {
		t.Fatalf("last verify: %+v", c)
	}
}
