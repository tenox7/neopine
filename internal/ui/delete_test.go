package ui

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/addrbook"
	"github.com/tenox7/neopine/internal/auth"
	_ "github.com/tenox7/neopine/internal/backend/demo"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/plugin"
	"github.com/tenox7/neopine/internal/term"
)

// testApp runs the real App on a demo account (or a live IMAP account,
// live_delete_test.go). It drives commands by hand: each one runs with a
// timeout (wait), so ticks are dropped.
type testApp struct {
	t    *testing.T
	a    *App
	ac   *Account
	wait time.Duration
	raw  []string // escape codes the App wrote with tea.Raw

	openMu sync.Mutex
	opened []string // the links and files the App wanted to open in another program
}

// openOther stands in for osopen.Open: it starts nothing.
func (ta *testApp) openOther(target, _ string) error {
	ta.openMu.Lock()
	defer ta.openMu.Unlock()
	ta.opened = append(ta.opened, target)
	return nil
}

// opens gives what the App wanted to open, and forgets it.
func (ta *testApp) opens() []string {
	ta.openMu.Lock()
	defer ta.openMu.Unlock()
	out := ta.opened
	ta.opened = nil
	return out
}

func newTestApp(t *testing.T, extra string) *testApp {
	t.Helper()
	// Each test gets its own demo store: stores are kept by account name.
	return newTestAppWith(t, extra, "type = \"demo\"\nemail = \"you@neopine.example\"\n", 150*time.Millisecond)
}

// newTestAppWith starts the App with one account (its TOML lines, without
// the name) and opens its INBOX index. A wait over 1 s turns ticks off.
func newTestAppWith(t *testing.T, general, account string, wait time.Duration) *testApp {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("NEOPINE_CONFIG_DIR", dir)
	t.Setenv("NEOPINE_CACHE_DIR", filepath.Join(dir, "cache"))
	path := filepath.Join(dir, "config.toml")
	if !strings.Contains(general, "undo_seconds") {
		// D and V tell the server at once: most tests look at the server
		// right after the key. undo_test.go tests the wait.
		general = "undo_seconds = 0\n" + general
	}
	if !strings.Contains(general, "undo_send_seconds") {
		// ^X sends at once: outbox_test.go tests the wait.
		general = "undo_send_seconds = 0\n" + general
	}
	toml := "[general]\nconfirm_quit = false\nkeyring = false\n" + general + "\n[[account]]\nname = \"" + t.Name() + "\"\n" + account
	if err := os.WriteFile(path, []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := plugin.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	book, err := addrbook.Load(filepath.Join(dir, "addressbook"))
	if err != nil {
		t.Fatal(err)
	}
	var dbg *log.Logger
	if f := os.Getenv("NEOPINE_TEST_DEBUG"); f != "" { // protocol trace, appended
		w, err := os.OpenFile(f, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { w.Close() })
		dbg = log.New(w, "", log.Lmicroseconds)
	}
	a := New(Options{Config: cfg, Caps: term.Caps{}, Mode: "modern", Creds: auth.NewManager(dir), Plugins: pl, Book: book, Debug: dbg})
	a.purgeSync = true // the test helper drops slow commands
	a.webimg = nil     // no test asks the web for pictures (viewer_images_test.go gives a local server)
	a.spellFind = nil  // no test starts a spell checker (spell_test.go gives one that starts nothing)
	a.gpg = nil        // no test uses the user's keyring (findGPG is off in tests too)
	a.noTimers = wait > time.Second
	ta := &testApp{t: t, a: a, ac: a.accounts[0], wait: wait}
	a.open = ta.openOther // no test starts a browser or a viewer
	t.Cleanup(func() {
		// A backup that still runs writes into the test's folder.
		a.StopBackup(20 * time.Second)
		if ta.ac.Store != nil {
			ta.ac.Store.Close()
		}
	})
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 30})
	ta.run(a.Init())
	if a.folder == nil || a.folder.name != "INBOX" {
		t.Fatalf("INBOX did not open (status %q)", a.status)
	}
	ta.key("i")
	if _, ok := a.top().(*IndexScreen); !ok {
		t.Fatalf("top screen is %T", a.top())
	}
	return ta
}

// run executes a command and every command that follows from it.
//
// A command that does not answer in ta.wait is taken for a timer and
// left alone. A move command is never a timer: while the App says that
// one runs (App.moving), run waits for the answers of the commands it
// left. A send command is the same (App.sending). Else a move that is
// only slow (the race detector, a loaded computer) would go on behind
// the test, and the test would look at a folder in the middle of a move.
func (ta *testApp) run(cmd tea.Cmd) {
	queue := []tea.Cmd{cmd}
	var late []chan tea.Msg // the commands that did not answer in time
	handle := func(m tea.Msg) {
		if raw, ok := m.(tea.RawMsg); ok {
			ta.raw = append(ta.raw, fmt.Sprint(raw.Msg)) // what goes straight to the terminal
		}
		if b, ok := m.(tea.BatchMsg); ok {
			queue = append(queue, b...)
		} else if seq, ok := cmdList(m); ok {
			queue = append(queue, seq...) // tea.Sequence: one after the other
		} else if m != nil {
			_, next := ta.a.Update(m)
			queue = append(queue, next)
		}
	}
	// lateAnswer waits for one of the commands that were left, while a
	// move runs. It tells whether an answer came.
	lateAnswer := func() bool {
		for end := time.Now().Add(30 * time.Second); (ta.a.moving > 0 || ta.a.sending()) && len(late) > 0 && time.Now().Before(end); {
			for i, ch := range late {
				select {
				case m := <-ch:
					late = slices.Delete(late, i, i+1)
					handle(m)
					return true
				default:
				}
			}
			time.Sleep(2 * time.Millisecond)
		}
		return false
	}
	for steps := 0; steps < 500; steps++ {
		if len(queue) == 0 {
			if !lateAnswer() {
				return
			}
			continue
		}
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		ch := make(chan tea.Msg, 1)
		go func() { ch <- c() }()
		select {
		case m := <-ch:
			handle(m)
		case <-time.After(ta.wait): // a timer, or a command that is slow
			late = append(late, ch)
		}
	}
}

// cmdList reads the commands of a tea.Sequence message (its type is not
// exported).
func cmdList(m tea.Msg) ([]tea.Cmd, bool) {
	v := reflect.ValueOf(m)
	if !v.IsValid() || v.Kind() != reflect.Slice || v.Type().Elem() != reflect.TypeOf(tea.Cmd(nil)) {
		return nil, false
	}
	out := make([]tea.Cmd, v.Len())
	for i := range out {
		out[i], _ = v.Index(i).Interface().(tea.Cmd)
	}
	return out, true
}

func (ta *testApp) msg(m tea.Msg) {
	_, cmd := ta.a.Update(m)
	ta.run(cmd)
}

func (ta *testApp) key(k string) {
	code := []rune(k)[0]
	switch k {
	case "enter":
		code = tea.KeyEnter
	case "home":
		code = tea.KeyHome
	case "end":
		code = tea.KeyEnd
	case "tab":
		code = tea.KeyTab
	case "down":
		code = tea.KeyDown
	case "up":
		code = tea.KeyUp
	case "left":
		code = tea.KeyLeft
	case "right":
		code = tea.KeyRight
	case "space":
		code = tea.KeySpace
	case "pgup":
		code = tea.KeyPgUp
	case "pgdown":
		code = tea.KeyPgDown
	case "esc":
		code = tea.KeyEscape
	case "f2":
		code = tea.KeyF2
	}
	km := tea.KeyPressMsg{Code: code}
	if len(k) == 1 {
		km.Text = k
	}
	if rest, ok := strings.CutPrefix(k, "ctrl+"); ok && len(rest) == 1 {
		km = tea.KeyPressMsg{Code: rune(rest[0]), Mod: tea.ModCtrl}
	}
	ta.msg(km)
}

// uids returns the UIDs in a folder, straight from the store.
func (ta *testApp) uids(folder string) []mail.UID {
	st, err := ta.ac.Store.Open(context.Background(), folder)
	if err != nil {
		ta.t.Fatal(err)
	}
	return st.UIDs
}

func (ta *testApp) cur() mail.UID { return ta.a.folder.UIDAt(ta.a.folder.cur) }

func TestDeleteMovesToTrash(t *testing.T) {
	ta := newTestApp(t, "")
	inbox, trash := len(ta.uids("INBOX")), len(ta.uids("Trash"))
	uid := ta.cur()
	ta.key("d")
	if got := ta.uids("INBOX"); len(got) != inbox-1 || slices.Contains(got, uid) {
		t.Fatalf("INBOX after D: %d messages", len(got))
	}
	if got := len(ta.uids("Trash")); got != trash+1 {
		t.Fatalf("Trash after D: %d messages, want %d", got, trash+1)
	}
}

func TestDeleteInTrashOnlyMarks(t *testing.T) {
	ta := newTestApp(t, "")
	ta.key("d") // one message into Trash
	ta.run(ta.a.openCmd(ta.ac, "Trash", false, true))
	if ta.a.folder.name != "Trash" {
		t.Fatal("Trash did not open")
	}
	n := len(ta.uids("Trash"))
	ta.key("d")
	if got := len(ta.uids("Trash")); got != n {
		t.Fatalf("D in Trash removed mail: %d, want %d", got, n)
	}
	ta.key("x")
	ta.key("n")
	if got := len(ta.uids("Trash")); got != n {
		t.Fatal("X then N removed mail")
	}
	ta.key("x")
	ta.key("enter") // the default answer is No
	if got := len(ta.uids("Trash")); got != n {
		t.Fatal("X then Return removed mail")
	}
	ta.key("x")
	ta.key("y")
	if got := len(ta.uids("Trash")); got != n-1 {
		t.Fatalf("X then Y: %d messages, want %d", got, n-1)
	}
}

func TestMissingTrashDeletesNothing(t *testing.T) {
	ta := newTestApp(t, "")
	ta.ac.Cfg.Trash = "No Such Folder"
	n := len(ta.uids("INBOX"))
	ta.key("d")
	if got := len(ta.uids("INBOX")); got != n {
		t.Fatalf("D with a missing Trash folder: %d messages, want %d", got, n)
	}
}

func TestMarkModelAndExpungeOnlyShown(t *testing.T) {
	ta := newTestApp(t, `delete_model = "mark"`)
	ctx := context.Background()
	all := ta.uids("INBOX")
	uid := ta.cur()
	ta.key("d")
	if got := ta.uids("INBOX"); len(got) != len(all) {
		t.Fatal("D in mark mode removed mail")
	}
	// Another program flags a message NeoPine has not seen flagged.
	other := all[0]
	if other == uid {
		other = all[1]
	}
	if err := ta.ac.Store.SetFlags(ctx, "INBOX", []mail.UID{other}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
		t.Fatal(err)
	}
	ta.key("x")
	ta.key("y")
	got := ta.uids("INBOX")
	if slices.Contains(got, uid) {
		t.Fatal("X did not remove the marked message")
	}
	if !slices.Contains(got, other) {
		t.Fatal("X removed a message another program flagged")
	}
}

func TestRemoveModelAsks(t *testing.T) {
	ta := newTestApp(t, `delete_model = "remove"`)
	n := len(ta.uids("INBOX"))
	trash := len(ta.uids("Trash"))
	ta.key("d")
	ta.key("enter") // default No
	if got := len(ta.uids("INBOX")); got != n {
		t.Fatal("D then Return removed mail")
	}
	ta.key("d")
	ta.key("y")
	if got := len(ta.uids("INBOX")); got != n-1 {
		t.Fatalf("D then Y: %d messages, want %d", got, n-1)
	}
	if got := len(ta.uids("Trash")); got != trash {
		t.Fatal("remove mode put mail in Trash")
	}
}

func TestQuitDoesNotExpunge(t *testing.T) {
	ta := newTestApp(t, `delete_model = "mark"`)
	n := len(ta.uids("INBOX"))
	ta.key("d")
	ta.key("q")
	if got := len(ta.uids("INBOX")); got != n {
		t.Fatalf("quit expunged: %d messages, want %d", got, n)
	}
}

func TestSaveMoves(t *testing.T) {
	ta := newTestApp(t, "")
	uid := ta.cur()
	archive := len(ta.uids("Archive"))
	ta.key("v")
	for _, r := range "Archive" {
		ta.key(string(r))
	}
	ta.key("enter")
	if slices.Contains(ta.uids("INBOX"), uid) {
		t.Fatal("the move left the message in INBOX")
	}
	if got := len(ta.uids("Archive")); got != archive+1 {
		t.Fatalf("Archive: %d, want %d", got, archive+1)
	}
}

// V is Move in the index and in the viewer (Pine: S, Save). M is the main
// menu and S is Setup there, as on the other screens.
func TestMoveKeys(t *testing.T) {
	ta := newTestApp(t, "")
	a := ta.a
	check := func(where string) {
		t.Helper()
		top := a.top()
		var move, menu bool
		for _, k := range top.Keys(a) {
			move = move || (k.Label == "V" && k.Name == "Move")
			menu = menu || (k.Label == "M" && k.Name == "Main Menu")
			if k.Name == "Save" || k.Label == "F2" || (k.Label == "V") != (k.Name == "Move") || (k.Label == "M") != (k.Name == "Main Menu") {
				t.Errorf("%s: the key menu has %s %s", where, k.Label, k.Name)
			}
		}
		if !move || !menu {
			t.Errorf("%s: the key menu has V Move %v, M Main Menu %v", where, move, menu)
		}
		// S is a second key for Move here (Pine's key), not Setup.
		for _, k := range []string{"v", "s"} {
			ta.key(k)
			if a.prompt == nil || !strings.HasPrefix(a.prompt.Label, "MOVE to folder") || a.top() != top {
				t.Fatalf("%s: %s gave prompt %v, screen %T", where, k, a.prompt, a.top())
			}
			ta.key("esc")
			if a.prompt != nil {
				t.Fatalf("%s: Esc left the question", where)
			}
		}
	}
	inbox, archive := len(ta.uids("INBOX")), len(ta.uids("Archive"))
	check("index")
	ta.key("m")
	if _, ok := a.top().(*MainMenu); !ok || a.prompt != nil {
		t.Fatalf("M in the index gave %T, prompt %v", a.top(), a.prompt != nil)
	}
	ta.key("i")
	ta.key("enter")
	if _, ok := a.top().(*ViewerScreen); !ok {
		t.Fatalf("Return gave %T", a.top())
	}
	check("viewer")
	ta.key("m")
	if _, ok := a.top().(*MainMenu); !ok || a.prompt != nil {
		t.Fatalf("M in the viewer gave %T, prompt %v", a.top(), a.prompt != nil)
	}
	if got := len(ta.uids("INBOX")); got != inbox {
		t.Fatalf("INBOX has %d, want %d: a key moved mail", got, inbox)
	}
	// V in the viewer moves the message.
	ta.key("i")
	ta.key("enter")
	uid := a.top().(*ViewerScreen).uid
	ta.key("v")
	ta.typeText("Archive")
	if slices.Contains(ta.uids("INBOX"), uid) || len(ta.uids("Archive")) != archive+1 {
		t.Fatalf("V in the viewer: INBOX %d, Archive %d", len(ta.uids("INBOX")), len(ta.uids("Archive")))
	}
	// S moves a message too, in the index and in the viewer.
	ta.key("i")
	uid = ta.cur()
	ta.key("s")
	ta.typeText("Archive")
	if slices.Contains(ta.uids("INBOX"), uid) || len(ta.uids("Archive")) != archive+2 {
		t.Fatalf("S in the index: INBOX %d, Archive %d", len(ta.uids("INBOX")), len(ta.uids("Archive")))
	}
	ta.key("enter")
	uid = a.top().(*ViewerScreen).uid
	ta.key("s")
	ta.typeText("Archive")
	if slices.Contains(ta.uids("INBOX"), uid) || len(ta.uids("Archive")) != archive+3 {
		t.Fatalf("S in the viewer: INBOX %d, Archive %d", len(ta.uids("INBOX")), len(ta.uids("Archive")))
	}
	// On the other screens S is Setup, as before.
	ta.key("m")
	ta.key("s")
	if _, ok := a.top().(*SetupScreen); !ok {
		t.Fatalf("S in the main menu gave %T", a.top())
	}
	ta.key("<")
	ta.key("l")
	ta.key("s")
	if _, ok := a.top().(*SetupScreen); !ok {
		t.Fatalf("S in the folder list gave %T", a.top())
	}
	ta.key("<")
	// F2 is the main menu too, as on every screen.
	ta.key("i")
	ta.key("f2")
	if _, ok := a.top().(*MainMenu); !ok {
		t.Fatalf("F2 gave %T", a.top())
	}
}

// failFlags is a store whose flag changes fail (server error, offline).
type failFlags struct{ mail.Store }

func (failFlags) SetFlags(context.Context, string, []mail.UID, []mail.Flag, bool) error {
	return errors.New("connection lost")
}

// A D mark the server did not take must not stay on the screen.
func TestFailedMarkIsNotShown(t *testing.T) {
	ta := newTestApp(t, `delete_model = "mark"`)
	ta.ac.Store = failFlags{ta.ac.Store}
	uid := ta.cur()
	ta.key("d")
	if ta.a.folder.Flags(uid).Has(mail.FlagDeleted) {
		t.Fatal("the view shows a deleted mark the server does not have")
	}
	if !strings.Contains(ta.a.status, "connection lost") {
		t.Fatalf("status %q", ta.a.status)
	}
}

// An account's delete_model wins over the general one.
func TestDeleteModelPerAccount(t *testing.T) {
	demo := "type = \"demo\"\nemail = \"you@neopine.example\"\n"
	ta := newTestAppWith(t, `delete_model = "remove"`, demo+`delete_model = "mark"`+"\n", 150*time.Millisecond)
	n := len(ta.uids("INBOX"))
	uid := ta.cur()
	ta.key("d")
	if ta.a.prompt != nil || len(ta.uids("INBOX")) != n || !ta.a.folder.Flags(uid).Has(mail.FlagDeleted) {
		t.Fatal("account delete_model = mark: D must only mark")
	}
	ta = newTestAppWith(t, `delete_model = "mark"`, demo+`delete_model = "trash"`+"\n", 150*time.Millisecond)
	trash := len(ta.uids("Trash"))
	ta.key("d")
	if got := len(ta.uids("Trash")); got != trash+1 {
		t.Fatalf("account delete_model = trash: Trash has %d, want %d", got, trash+1)
	}
}

func TestSaveToNewFolderMoves(t *testing.T) {
	ta := newTestApp(t, "")
	n := len(ta.uids("INBOX"))
	ta.key("v")
	for _, r := range "Brand New" {
		ta.key(string(r))
	}
	ta.key("enter")
	if got := len(ta.uids("Brand New")); got != 1 {
		t.Fatalf("new folder: %d messages, want 1", got)
	}
	if got := len(ta.uids("INBOX")); got != n-1 {
		t.Fatalf("INBOX: %d messages, want %d (a move)", got, n-1)
	}
}

func TestSaveMarkModelQuitRemoves(t *testing.T) {
	ta := newTestApp(t, "delete_model = \"mark\"\nexpunge_on_quit = \"yes\"")
	n := len(ta.uids("INBOX"))
	uid := ta.cur()
	ta.key("v")
	for _, r := range "Archive" {
		ta.key(string(r))
	}
	ta.key("enter")
	if got := len(ta.uids("INBOX")); got != n {
		t.Fatal("V in the mark model removed the original")
	}
	ta.key("q")
	if slices.Contains(ta.uids("INBOX"), uid) {
		t.Fatal("quit with expunge_on_quit kept the saved message marked deleted")
	}
}
