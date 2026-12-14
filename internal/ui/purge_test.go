package ui

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// fill appends n messages to a folder, flagged as given.
func (ta *testApp) fill(folder string, n int, flags ...mail.Flag) {
	ta.t.Helper()
	ctx := context.Background()
	for i := range n {
		raw := fmt.Sprintf("From: x@example.com\r\nSubject: filler %d\r\nMessage-ID: <f%d@example.com>\r\n\r\nbody %d\r\n", i, i, i)
		if err := ta.ac.Store.Append(ctx, folder, []byte(raw), flags, time.Now()); err != nil {
			ta.t.Fatal(err)
		}
	}
}

func (ta *testApp) typeText(s string) {
	for _, r := range s {
		ta.key(string(r))
	}
	ta.key("enter")
}

// copyFile reads the copy of removed mail made today for a folder.
func (ta *testApp) copyFile(folder string) string {
	path := filepath.Join(removedDir(), fileSafe(ta.ac.Name()), fileSafe(folder)+"-"+time.Now().Format("2006-01-02")+".mbox")
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// The user's case: 10000 messages in Trash, marked deleted by another
// program or an earlier session. Quit with every setting that removes
// mail, and press y at every question: nothing goes.
func TestQuitNeverTakesOldMarksInTrash(t *testing.T) {
	for i, setting := range []string{`expunge_on_quit = "yes"`, `expunge_on_quit = "ask"`, `empty_trash_on_quit = "ask"`} {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			ta := newTestApp(t, setting)
			ta.fill("Trash", 10000, mail.FlagDeleted)
			n := len(ta.uids("Trash"))
			ta.run(ta.a.openCmd(ta.ac, "Trash", false, true))
			ta.key("q")
			ta.key("y")
			ta.key("y")
			ta.key("enter")
			if got := len(ta.uids("Trash")); got != n {
				t.Fatalf("quit removed mail from Trash: %d left of %d", got, n)
			}
		})
	}
}

func TestQuitRemovesOnlySessionMarks(t *testing.T) {
	ta := newTestApp(t, "delete_model = \"mark\"\nexpunge_on_quit = \"yes\"")
	all := ta.uids("INBOX")
	mine := ta.cur()
	other := all[0]
	if other == mine {
		other = all[1]
	}
	// Marked by another program (or an earlier session).
	if err := ta.ac.Store.SetFlags(context.Background(), "INBOX", []mail.UID{other}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	ta.key("d")
	ta.key("q")
	got := ta.uids("INBOX")
	if slices.Contains(got, mine) {
		t.Fatal("quit did not remove the message marked in this session")
	}
	if !slices.Contains(got, other) {
		t.Fatal("quit removed a message marked before this session")
	}
	if !ta.a.quitting {
		t.Fatal("NeoPine did not quit")
	}
	if !strings.Contains(ta.copyFile("INBOX"), "Subject:") {
		t.Fatal("no copy of the removed message")
	}
	log, _ := os.ReadFile(filepath.Join(removedDir(), "removed.log"))
	if !strings.Contains(string(log), "removed 1 (expunge on quit)") {
		t.Fatalf("removed.log: %q", log)
	}
}

func TestQuitAskNoKeepsMail(t *testing.T) {
	ta := newTestApp(t, "delete_model = \"mark\"\nexpunge_on_quit = \"ask\"")
	n := len(ta.uids("INBOX"))
	ta.key("d")
	ta.key("q")
	ta.key("enter") // default No
	if got := len(ta.uids("INBOX")); got != n {
		t.Fatal("quit with ask, then Return, removed mail")
	}
	if !ta.a.quitting {
		t.Fatal("No should go on quitting")
	}
}

func TestManyNeedTypedCount(t *testing.T) {
	ta := newTestApp(t, "delete_model = \"mark\"\nconfirm_count = 2")
	n := len(ta.uids("INBOX"))
	ta.key("d")
	ta.key("d")
	ta.key("d")
	ta.key("x")
	ta.key("y")
	ta.key("y")
	ta.key("enter")
	if got := len(ta.uids("INBOX")); got != n {
		t.Fatal("y y removed 3 messages above confirm_count")
	}
	ta.key("x")
	ta.typeText("2")
	if got := len(ta.uids("INBOX")); got != n {
		t.Fatal("a wrong count removed mail")
	}
	ta.key("x")
	ta.typeText("3")
	if got := len(ta.uids("INBOX")); got != n-3 {
		t.Fatalf("typed 3: %d messages, want %d", got, n-3)
	}
}

func TestNoCopyNothingRemoved(t *testing.T) {
	ta := newTestApp(t, `delete_model = "mark"`)
	// removed/ cannot be made: a file is in the way.
	if err := os.WriteFile(removedDir(), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	n := len(ta.uids("INBOX"))
	ta.key("d")
	ta.key("x")
	ta.key("y")
	if got := len(ta.uids("INBOX")); got != n {
		t.Fatal("removed mail without a copy")
	}
	if !strings.Contains(ta.a.status, "cannot save a copy") {
		t.Fatalf("status %q", ta.a.status)
	}
}

func TestKeepRemovedOff(t *testing.T) {
	ta := newTestApp(t, "delete_model = \"mark\"\nkeep_removed = false")
	n := len(ta.uids("INBOX"))
	ta.key("d")
	ta.key("x")
	ta.key("y")
	if got := len(ta.uids("INBOX")); got != n-1 {
		t.Fatal("X then Y did not remove")
	}
	if ta.copyFile("INBOX") != "" {
		t.Fatal("keep_removed = false made a copy")
	}
}

func TestGmailAsksInTrash(t *testing.T) {
	ta := newTestApp(t, "")
	ta.ac.Cfg.IMAP = "imap.gmail.com:993"
	ta.key("d") // to Trash
	ta.run(ta.a.openCmd(ta.ac, "Trash", false, true))
	n := len(ta.uids("Trash"))
	uid := ta.cur()
	ta.key("d")
	ta.key("n")
	if ta.a.folder.Flags(uid).Has(mail.FlagDeleted) {
		t.Fatal("Gmail: D in Trash marked without a question")
	}
	ta.key("d")
	ta.key("y")
	if got := len(ta.uids("Trash")); got != n-1 {
		t.Fatalf("Gmail: D then Y: %d, want %d", got, n-1)
	}
	if ta.copyFile("Trash") == "" {
		t.Fatal("Gmail: no copy")
	}
}

func TestEmptyTrashOnQuit(t *testing.T) {
	ta := newTestApp(t, `empty_trash_on_quit = "yes"`)
	ta.fill("Trash", 3)
	ta.key("q")
	if got := len(ta.uids("Trash")); got != 0 {
		t.Fatalf("Trash after quit: %d messages", got)
	}
	if got := strings.Count(ta.copyFile("Trash"), "\nSubject: filler"); got != 3 {
		t.Fatalf("copy has %d messages, want 3", got)
	}
}

func TestDeleteFolderSafe(t *testing.T) {
	ta := newTestApp(t, "")
	ctx := context.Background()
	if err := ta.ac.Store.CreateFolder(ctx, "Big"); err != nil {
		t.Fatal(err)
	}
	ta.fill("Big", 25)
	ta.run(ta.a.deleteFolder(ta.ac, "Big"))
	ta.key("y")
	ta.key("enter")
	if _, err := ta.ac.Store.Open(ctx, "Big"); err != nil {
		t.Fatal("y deleted a folder of 25 messages")
	}
	ta.run(ta.a.deleteFolder(ta.ac, "Big"))
	ta.typeText("25")
	if _, err := ta.ac.Store.Open(ctx, "Big"); err == nil {
		t.Fatal("typed 25: folder still there")
	}
	if got := strings.Count(ta.copyFile("Big"), "\nSubject: filler"); got != 25 {
		t.Fatalf("copy has %d messages, want 25", got)
	}
}

func TestLocalTrash(t *testing.T) {
	ta := newTestApp(t, "")
	dir := t.TempDir()
	lc := &config.Account{Name: "Local", Type: "local", Path: filepath.Join(dir, "mail"), InboxPath: filepath.Join(dir, "spool")}
	lc.ApplyPreset()
	ta.a.accounts = append(ta.a.accounts, ta.a.newAccount(lc))
	ta.ac.Cfg.Trash = "local:Trash"
	uid := ta.cur()
	trash := len(ta.uids("Trash"))
	ta.key("d")
	for i := 0; i < 200 && slices.Contains(ta.uids("INBOX"), uid); i++ {
		time.Sleep(25 * time.Millisecond) // the move runs in the background
	}
	if slices.Contains(ta.uids("INBOX"), uid) {
		t.Fatal("D left the message on the server")
	}
	if got := len(ta.uids("Trash")); got != trash {
		t.Fatal("D put the message in the server Trash")
	}
	data, err := os.ReadFile(filepath.Join(dir, "mail", "Trash"))
	if err != nil || !strings.Contains(string(data), "Subject:") {
		t.Fatalf("local Trash: %v %q", err, data)
	}
}

func TestLocalTrashNeedsLocalAccount(t *testing.T) {
	ta := newTestApp(t, "")
	ta.ac.Cfg.Trash = "local:Trash"
	n := len(ta.uids("INBOX"))
	ta.key("d")
	if got := len(ta.uids("INBOX")); got != n {
		t.Fatal("D without a local account removed mail")
	}
}

// allOnly is a store that can only expunge every \Deleted message (IMAP
// without UIDPLUS).
type allOnly struct{ mail.Store }

func (allOnly) ExpungeAllOnly(context.Context) (bool, error) { return true, nil }

func (s allOnly) Expunge(ctx context.Context, folder string, uids []mail.UID) error {
	if uids != nil {
		return mail.ErrExpungeAll
	}
	return s.Store.Expunge(ctx, folder, nil)
}

// Without UIDPLUS, X asks again before any copy is made, and the copy
// holds each message once.
func TestExpungeAllAsksBeforeCopy(t *testing.T) {
	ta := newTestApp(t, `delete_model = "mark"`)
	ta.ac.Store = allOnly{ta.ac.Store}
	all := ta.uids("INBOX")
	mine := ta.cur()
	other := all[0]
	if other == mine {
		other = all[1]
	}
	if err := ta.ac.Store.SetFlags(context.Background(), "INBOX", []mail.UID{other}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	ta.key("d")
	ta.key("x")
	ta.key("y")
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Note, "ALL 2 messages") {
		t.Fatal("no second question about all marked messages")
	}
	if ta.copyFile("INBOX") != "" {
		t.Fatal("a copy was made before the second question")
	}
	ta.key("n")
	if got := len(ta.uids("INBOX")); got != len(all) {
		t.Fatalf("No removed mail: %d of %d left", got, len(all))
	}
	ta.key("x")
	ta.key("y")
	ta.key("y")
	if got := len(ta.uids("INBOX")); got != len(all)-2 {
		t.Fatalf("%d messages left, want %d", got, len(all)-2)
	}
	if n := strings.Count(ta.copyFile("INBOX"), "\nSubject: "); n != 2 {
		t.Fatalf("the copy has %d messages, want 2", n)
	}
}

// Without UIDPLUS, when nothing is marked deleted any more, X says so.
func TestExpungeAllNothingMarked(t *testing.T) {
	ta := newTestApp(t, `delete_model = "mark"`)
	ta.ac.Store = allOnly{ta.ac.Store}
	n := len(ta.uids("INBOX"))
	uid := ta.cur()
	ta.key("d")
	// Another program removes the mark.
	if err := ta.ac.Store.SetFlags(context.Background(), "INBOX", []mail.UID{uid}, []mail.Flag{mail.FlagDeleted}, false); err != nil {
		t.Fatal(err)
	}
	ta.key("x")
	ta.key("y")
	if ta.a.prompt != nil {
		t.Fatalf("a second question: %q", ta.a.prompt.Note)
	}
	if !strings.Contains(ta.a.status, "no message") {
		t.Fatalf("status %q", ta.a.status)
	}
	if got := len(ta.uids("INBOX")); got != n {
		t.Fatalf("%d messages, want %d", got, n)
	}
}

// Without UIDPLUS, when only the user's marks are there, the second
// question says so.
func TestExpungeAllOnlyMine(t *testing.T) {
	ta := newTestApp(t, `delete_model = "mark"`)
	ta.ac.Store = allOnly{ta.ac.Store}
	n := len(ta.uids("INBOX"))
	ta.key("d")
	ta.key("x")
	ta.key("y")
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Note, "Only this one is marked now") {
		t.Fatal("no second question for this message")
	}
	ta.key("y")
	if got := len(ta.uids("INBOX")); got != n-1 {
		t.Fatalf("%d messages, want %d", got, n-1)
	}
}
