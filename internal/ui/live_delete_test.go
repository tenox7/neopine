package ui

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/backend"
	_ "github.com/tenox7/neopine/internal/backend/imap"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// TestLiveDelete runs the delete, expunge and quit questions of the real
// App against a real IMAP server (make itest runs it on every mailtest
// server). It skips without NEOPINE_TEST_IMAP; the variables are the ones
// of TestLive (internal/backend/imap). It works only in folders it makes
// (nptest-*) and deletes them.
//
// A second connection ("other") plays another mail program: it fills the
// folders, flags and expunges behind NeoPine's back, and checks the server.
func TestLiveDelete(t *testing.T) {
	addr := os.Getenv("NEOPINE_TEST_IMAP")
	if addr == "" {
		t.Skip("NEOPINE_TEST_IMAP is not set (make itest)")
	}
	keyring.MockInit()
	lv := &live{t: t, addr: addr, tls: os.Getenv("NEOPINE_TEST_IMAP_TLS"),
		user: os.Getenv("NEOPINE_TEST_USER"), pass: os.Getenv("NEOPINE_TEST_PASS")}
	if lv.tls == "" {
		lv.tls = "tls"
	}
	lv.other = lv.store("other")

	t.Run("trash/D moves", func(t *testing.T) {
		f := lv.folders(t, 3, 0)
		ta := lv.app(t, "", f)
		uid := ta.cur()
		ta.key("d")
		lv.want(t, f.trash, 1, 0)
		if ta.leftDeleted() {
			lv.want(t, f.src, 3, 1)
			return
		}
		lv.want(t, f.src, 2, 0)
		if slices.Contains(lv.uids(f.src), uid) {
			t.Fatal("the message is still in the folder")
		}
		// Two tagged messages at once.
		ta.key("home")
		ta.key(":")
		ta.key(":")
		ta.key("d")
		lv.want(t, f.src, 0, 0)
		lv.want(t, f.trash, 3, 0)
	})

	t.Run("trash/D in Trash marks, X asks", func(t *testing.T) {
		f := lv.folders(t, 0, 2)
		ta := lv.app(t, "", f)
		ta.open(f.trash)
		uid := ta.cur()
		ta.key("d")
		lv.want(t, f.trash, 2, 1)
		ta.key("x")
		ta.key("n")
		lv.want(t, f.trash, 2, 1)
		ta.key("x")
		ta.key("enter") // the default is No
		lv.want(t, f.trash, 2, 1)
		ta.key("x")
		ta.key("y")
		if ta.expungeAllAsked() {
			ta.wantCopy(f.trash, 0) // no copy before the second question
			ta.key("y")
		}
		lv.want(t, f.trash, 1, 0)
		if slices.Contains(lv.uids(f.trash), uid) {
			t.Fatal("X removed the wrong message")
		}
		ta.wantCopy(f.trash, 1)
		ta.wantLog("expunge (X)")
	})

	t.Run("trash/missing folder deletes nothing", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		ta := lv.app(t, "", f)
		ta.ac.Cfg.Trash = f.src + "-nosuch" // at start NeoPine would ask (roles screen)
		ta.key("d")
		lv.want(t, f.src, 2, 0)
		ta.wantStatus("not on the server")
	})

	t.Run("trash/folder gone behind NeoPine", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		ta := lv.app(t, "", f)
		if err := lv.other.DeleteFolder(context.Background(), f.trash); err != nil {
			t.Fatal(err)
		}
		ta.key("d")
		lv.want(t, f.src, 2, 0)
		if n := ta.a.folder.Count(); n != 2 {
			t.Fatalf("the view shows %d messages, want 2", n)
		}
		ta.wantStatus("is not on the server")
	})

	t.Run("trash/local Trash", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		ta := lv.app(t, "", f)
		dir := t.TempDir()
		lc := &config.Account{Name: "Local", Type: "local", Path: filepath.Join(dir, "mail"), InboxPath: filepath.Join(dir, "spool")}
		lc.ApplyPreset()
		ta.a.accounts = append(ta.a.accounts, ta.a.newAccount(lc))
		ta.ac.Cfg.Trash = config.LocalTrashPrefix + "Trash"
		ta.key("d")
		if _, roles := ta.a.top().(*RolesScreen); roles {
			t.Fatalf("the roles screen opened: %s", ta.a.status)
		}
		data, err := os.ReadFile(filepath.Join(dir, "mail", "Trash"))
		if err != nil || strings.Count(string(data), "\nSubject: ") != 1 {
			t.Fatalf("local Trash: %v %q", err, data)
		}
		lv.want(t, f.trash, 0, 0)
		if ta.leftDeleted() {
			lv.want(t, f.src, 2, 1)
			return
		}
		lv.want(t, f.src, 1, 0)
	})

	t.Run("mark/D U X", func(t *testing.T) {
		f := lv.folders(t, 4, 0)
		ta := lv.app(t, `delete_model = "mark"`, f)
		ta.key("home")
		mine := ta.cur()
		ta.key("d")
		lv.want(t, f.src, 4, 1)
		ta.key("k") // back up: D moved down
		ta.key("u")
		lv.want(t, f.src, 4, 0)
		ta.key("k")
		ta.key("d")
		lv.want(t, f.src, 4, 1)
		other := lv.flagOther(t, f.src, mine)
		lv.want(t, f.src, 4, 2)
		ta.key("x")
		ta.key("y")
		if ta.expungeAllAsked() {
			// No UIDPLUS: X can only remove every flagged message.
			ta.key("n")
			lv.want(t, f.src, 4, 2)
			ta.wantCopy(f.src, 0)
			ta.key("x")
			ta.key("y")
			ta.key("y")
			lv.want(t, f.src, 2, 0)
			ta.wantCopy(f.src, 2)
			return
		}
		lv.want(t, f.src, 3, 1)
		got := lv.uids(f.src)
		if slices.Contains(got, mine) || !slices.Contains(got, other) {
			t.Fatal("X must remove only the message NeoPine marked")
		}
		ta.wantCopy(f.src, 1)
	})

	t.Run("remove/D asks", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		ta := lv.app(t, `delete_model = "remove"`, f)
		ta.key("d")
		ta.key("enter")
		lv.want(t, f.src, 2, 0)
		ta.key("d")
		ta.key("y")
		if ta.expungeAllAsked() {
			ta.key("y")
		}
		lv.want(t, f.src, 1, 0)
		lv.want(t, f.trash, 0, 0)
		ta.wantCopy(f.src, 1)
	})

	t.Run("quit/removes only session marks", func(t *testing.T) {
		f := lv.folders(t, 3, 0)
		ta := lv.app(t, "delete_model = \"mark\"\nexpunge_on_quit = \"yes\"", f)
		mine := ta.cur()
		other := lv.flagOther(t, f.src, mine)
		ta.key("d")
		ta.key("q")
		if !ta.a.quitting {
			t.Fatal("NeoPine did not quit")
		}
		got := lv.uids(f.src)
		if !slices.Contains(got, other) {
			t.Fatal("quit removed a message marked by another program")
		}
		if slices.Contains(got, mine) {
			// Allowed only where the server cannot remove one message.
			if _, ok := ta.a.closeErrs.Load(ta.ac.Name() + " " + f.src); !ok {
				t.Fatal("quit did not remove the message marked in this session, and said nothing")
			}
			lv.want(t, f.src, 3, 2)
			return
		}
		lv.want(t, f.src, 2, 1)
		ta.wantLog("expunge on quit")
	})

	t.Run("quit/ask then Return keeps", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		ta := lv.app(t, "delete_model = \"mark\"\nexpunge_on_quit = \"ask\"", f)
		ta.key("d")
		ta.key("q")
		ta.key("enter")
		lv.want(t, f.src, 2, 1)
		if !ta.a.quitting {
			t.Fatal("No should go on quitting")
		}
	})

	for i, setting := range []string{`expunge_on_quit = "yes"`, `expunge_on_quit = "ask"`, `empty_trash_on_quit = "ask"`} {
		t.Run(fmt.Sprintf("quit/never old marks in Trash %d", i), func(t *testing.T) {
			f := lv.folders(t, 0, 0)
			lv.fill(t, f.trash, 25, mail.FlagDeleted)
			ta := lv.app(t, setting, f)
			ta.open(f.trash)
			ta.key("q")
			ta.key("y")
			ta.key("y")
			ta.key("enter")
			lv.want(t, f.trash, 25, 25)
		})
	}

	t.Run("quit/empty Trash yes", func(t *testing.T) {
		f := lv.folders(t, 1, 2)
		lv.fill(t, f.trash, 1, mail.FlagDeleted)
		ta := lv.app(t, `empty_trash_on_quit = "yes"`, f)
		ta.key("q")
		lv.want(t, f.trash, 0, 0)
		lv.want(t, f.src, 1, 0)
		ta.wantCopy(f.trash, 3)
	})

	t.Run("quit/empty Trash ask, Return keeps", func(t *testing.T) {
		f := lv.folders(t, 0, 2)
		ta := lv.app(t, `empty_trash_on_quit = "ask"`, f)
		ta.key("q")
		ta.key("enter")
		lv.want(t, f.trash, 2, 0)
	})

	t.Run("mark/many need the count typed", func(t *testing.T) {
		f := lv.folders(t, 4, 0)
		ta := lv.app(t, "delete_model = \"mark\"\nconfirm_count = 2", f)
		ta.key("home") // first message: D moves down
		ta.key("d")
		ta.key("d")
		ta.key("d")
		lv.want(t, f.src, 4, 3)
		ta.key("x")
		ta.key("y")
		ta.key("y")
		ta.key("enter")
		lv.want(t, f.src, 4, 3)
		ta.key("x")
		ta.typeText("2")
		lv.want(t, f.src, 4, 3)
		ta.key("x")
		ta.typeText("3")
		if ta.expungeAllAsked() {
			ta.typeText("3")
		}
		lv.want(t, f.src, 1, 0)
	})

	t.Run("folder/delete with mail", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		ta := lv.app(t, "", f)
		ta.open("INBOX") // not the folder being deleted
		ta.run(ta.a.deleteFolder(ta.ac, f.src))
		ta.key("n")
		lv.want(t, f.src, 2, 0)
		ta.run(ta.a.deleteFolder(ta.ac, f.src))
		ta.key("y")
		if lv.exists(t, f.src) {
			t.Fatal("the folder is still there")
		}
		ta.wantCopy(f.src, 2)
		ta.wantLog("delete folder")
	})

	t.Run("folder/delete the open folder", func(t *testing.T) {
		f := lv.folders(t, 1, 0)
		ta := lv.app(t, "", f)
		ta.run(ta.a.deleteFolder(ta.ac, f.src))
		ta.key("y")
		if lv.exists(t, f.src) {
			t.Fatalf("the open folder is still there (status %q)", ta.a.status)
		}
		ta.wantCopy(f.src, 1)
	})

	t.Run("folder/delete empty asks", func(t *testing.T) {
		f := lv.folders(t, 0, 0)
		ta := lv.app(t, "", f)
		ta.open("INBOX")
		ta.run(ta.a.deleteFolder(ta.ac, f.trash))
		ta.key("enter")
		if !lv.exists(t, f.trash) {
			t.Fatal("Return deleted the folder")
		}
		ta.run(ta.a.deleteFolder(ta.ac, f.trash))
		ta.key("y")
		if lv.exists(t, f.trash) {
			t.Fatal("y did not delete the folder")
		}
	})

	t.Run("move/M moves", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		ta := lv.app(t, "", f)
		uid := ta.cur()
		ta.key("m")
		ta.typeText(f.trash)
		lv.want(t, f.trash, 1, 0)
		if ta.leftDeleted() {
			lv.want(t, f.src, 2, 1)
			return
		}
		lv.want(t, f.src, 1, 0)
		if slices.Contains(lv.uids(f.src), uid) {
			t.Fatal("the move left the message")
		}
	})

	t.Run("move/M to a new folder moves", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		dest := f.src + "-new"
		t.Cleanup(func() { lv.other.DeleteFolder(context.Background(), dest) })
		ta := lv.app(t, "", f)
		ta.key("m")
		ta.typeText(dest)
		lv.want(t, dest, 1, 0)
		if ta.leftDeleted() {
			lv.want(t, f.src, 2, 1)
			return
		}
		lv.want(t, f.src, 1, 0)
	})

	t.Run("move/M in mark model, quit removes", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		ta := lv.app(t, "delete_model = \"mark\"\nexpunge_on_quit = \"yes\"", f)
		ta.key("m")
		ta.typeText(f.trash)
		// Stalwart shows the original's \Deleted mark on the copy too, until
		// the original is expunged: count only.
		if n := len(lv.uids(f.trash)); n != 1 {
			t.Fatalf("%s: %d messages, want 1", f.trash, n)
		}
		lv.want(t, f.src, 2, 1)
		ta.key("q")
		if _, ok := ta.a.closeErrs.Load(ta.ac.Name() + " " + f.src); ok {
			lv.want(t, f.src, 2, 1) // no UIDPLUS: quit never widens a removal
			return
		}
		lv.want(t, f.src, 1, 0)
		lv.want(t, f.trash, 1, 0) // the copy keeps no mark
	})

	t.Run("mark/X after another program expunged it", func(t *testing.T) {
		f := lv.folders(t, 2, 0)
		ta := lv.app(t, `delete_model = "mark"`, f)
		mine := ta.cur()
		ta.key("d")
		lv.want(t, f.src, 2, 1)
		if err := lv.other.Expunge(context.Background(), f.src, []mail.UID{mine}); err != nil {
			if !errors.Is(err, mail.ErrExpungeAll) {
				t.Fatal(err)
			}
			if err := lv.other.Expunge(context.Background(), f.src, nil); err != nil {
				t.Fatal(err)
			}
		}
		lv.want(t, f.src, 1, 0)
		ta.key("x")
		ta.key("y")
		if ta.expungeAllAsked() {
			ta.key("y")
		}
		lv.want(t, f.src, 1, 0)
		t.Logf("status: %s", ta.a.status)
	})

	t.Run("keep_removed off", func(t *testing.T) {
		f := lv.folders(t, 0, 1)
		ta := lv.app(t, "keep_removed = false", f)
		ta.open(f.trash)
		ta.key("d")
		ta.key("x")
		if !strings.Contains(ta.a.prompt.Note, "cannot be undone") {
			t.Fatalf("question: %q", ta.a.prompt.Note)
		}
		ta.key("y")
		if ta.expungeAllAsked() {
			ta.key("y")
		}
		lv.want(t, f.trash, 0, 0)
		if ta.copyFile(f.trash) != "" {
			t.Fatal("a copy was made")
		}
		ta.wantLog("expunge (X)")
	})
}

// live holds the server and the "other program" connection.
type live struct {
	t                     *testing.T
	addr, tls, user, pass string
	other                 mail.Store
}

func (lv *live) store(name string) mail.Store {
	acct := &config.Account{Name: name, Type: "imap", IMAP: lv.addr, IMAPTLS: lv.tls,
		Username: lv.user, Password: lv.pass, Insecure: true}
	st, err := backend.NewStore(acct, backend.Env{Credentials: auth.NewManager(lv.t.TempDir())})
	if err != nil {
		lv.t.Fatal(err)
	}
	lv.t.Cleanup(func() { st.Close() })
	if err := st.Connect(context.Background()); err != nil {
		lv.t.Fatal(err)
	}
	return st
}

// liveFolders are the folders of one subtest: src is opened, trash is the
// account's Trash.
type liveFolders struct{ src, trash string }

// folders makes the folders of a subtest with n and nt messages, and
// deletes them after it.
func (lv *live) folders(t *testing.T, n, nt int) liveFolders {
	b := make([]byte, 3)
	rand.Read(b)
	id := "nptest-" + hex.EncodeToString(b)
	f := liveFolders{src: id, trash: id + "-trash"}
	ctx := context.Background()
	for _, name := range []string{f.src, f.trash} {
		if err := lv.other.CreateFolder(ctx, name); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { lv.other.DeleteFolder(context.Background(), name) })
	}
	lv.fill(t, f.src, n)
	lv.fill(t, f.trash, nt)
	return f
}

func (lv *live) fill(t *testing.T, folder string, n int, flags ...mail.Flag) {
	t.Helper()
	for i := range n {
		raw := fmt.Sprintf("From: x@neopine.example\r\nTo: friend@neopine.example\r\nSubject: %s %d\r\nMessage-ID: <%s.%d.%d@neopine.example>\r\nDate: %s\r\n\r\nbody %d\r\n",
			folder, i, folder, i, time.Now().UnixNano(), time.Now().Add(time.Duration(i)*time.Minute).Format(time.RFC1123Z), i)
		if err := lv.other.Append(context.Background(), folder, []byte(raw), flags, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
}

// app starts NeoPine on the account and opens the folder.
func (lv *live) app(t *testing.T, general string, f liveFolders) *testApp {
	acct := fmt.Sprintf("type = \"imap\"\nemail = \"friend@neopine.example\"\nimap = %q\nimap_tls = %q\nusername = %q\npassword = %q\ninsecure_skip_verify = true\nsent_folder = %q\ndrafts_folder = %q\ntrash_folder = %q\n",
		lv.addr, lv.tls, lv.user, lv.pass, f.src, f.src, f.trash)
	ta := newTestAppWith(t, general, acct, 30*time.Second)
	if _, roles := ta.a.top().(*RolesScreen); roles {
		t.Fatal("the roles screen opened")
	}
	ta.open(f.src)
	return ta
}

func (ta *testApp) open(name string) {
	ta.t.Helper()
	ta.run(ta.a.openCmd(ta.ac, name, false, true))
	if ta.a.folder == nil || ta.a.folder.name != name {
		ta.t.Fatalf("%q did not open (status %q)", name, ta.a.status)
	}
}

// uids lists a folder as the other program sees it.
func (lv *live) uids(folder string) []mail.UID {
	lv.t.Helper()
	st, err := lv.other.Open(context.Background(), folder)
	if err != nil {
		lv.t.Fatal(err)
	}
	return st.UIDs
}

// want checks the count of messages and of \Deleted ones on the server.
func (lv *live) want(t *testing.T, folder string, n, deleted int) {
	t.Helper()
	got := len(lv.uids(folder))
	del, err := lv.other.Search(context.Background(), folder, mail.Query{Deleted: true})
	if err != nil {
		t.Fatal(err)
	}
	if got != n || len(del) != deleted {
		t.Fatalf("%s: %d messages, %d deleted; want %d, %d", folder, got, len(del), n, deleted)
	}
}

func (lv *live) exists(t *testing.T, folder string) bool {
	fs, err := lv.other.Folders(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(fs, func(f mail.Folder) bool { return f.Name == folder })
}

// flagOther flags a message other than skip, as another program would.
func (lv *live) flagOther(t *testing.T, folder string, skip mail.UID) mail.UID {
	t.Helper()
	for _, u := range lv.uids(folder) {
		if u != skip {
			if err := lv.other.SetFlags(context.Background(), folder, []mail.UID{u}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
				t.Fatal(err)
			}
			return u
		}
	}
	t.Fatal("no other message")
	return 0
}

// expungeAllAsked: the server cannot remove single messages (no UIDPLUS),
// and NeoPine asks to remove every flagged message.
func (ta *testApp) expungeAllAsked() bool {
	return ta.a.prompt != nil && strings.Contains(ta.a.prompt.Note, "can only remove")
}

// leftDeleted: the server has neither MOVE nor UIDPLUS, so a move leaves
// the originals marked deleted (mail.ErrLeftDeleted), and NeoPine says so.
func (ta *testApp) leftDeleted() bool {
	return strings.Contains(ta.a.status, "stay marked deleted")
}

func (ta *testApp) wantStatus(s string) {
	ta.t.Helper()
	if !strings.Contains(ta.a.status, s) {
		ta.t.Fatalf("status %q, want %q", ta.a.status, s)
	}
}

func (ta *testApp) wantCopy(folder string, n int) {
	ta.t.Helper()
	if got := strings.Count(ta.copyFile(folder), "\nSubject: "); got != n {
		ta.t.Fatalf("copy of removed mail from %s has %d messages, want %d", folder, got, n)
	}
}

func (ta *testApp) wantLog(why string) {
	ta.t.Helper()
	log, _ := os.ReadFile(filepath.Join(removedDir(), "removed.log"))
	if !strings.Contains(string(log), why) {
		ta.t.Fatalf("removed.log has no %q: %q", why, log)
	}
}
