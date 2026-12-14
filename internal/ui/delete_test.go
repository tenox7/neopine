package ui

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/auth"
	_ "github.com/tenox7/neopine/internal/backend/demo"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/plugin"
	"github.com/tenox7/neopine/internal/term"
)

// testApp runs the real App on a demo account. It drives commands by
// hand: each one runs with a short timeout, so ticks are dropped.
type testApp struct {
	t  *testing.T
	a  *App
	ac *Account
}

func newTestApp(t *testing.T, extra string) *testApp {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("NEOPINE_CONFIG_DIR", dir)
	t.Setenv("NEOPINE_CACHE_DIR", filepath.Join(dir, "cache"))
	path := filepath.Join(dir, "config.toml")
	// Each test gets its own demo store: stores are kept by account name.
	toml := "[general]\nconfirm_quit = false\n" + extra + "\n[[account]]\nname = \"" + t.Name() + "\"\ntype = \"demo\"\nemail = \"you@neopine.example\"\n"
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
	a := New(Options{Config: cfg, Caps: term.Caps{}, Mode: "modern", Creds: auth.NewManager(dir), Plugins: pl})
	a.purgeSync = true // the test helper drops slow commands
	ta := &testApp{t: t, a: a, ac: a.accounts[0]}
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 30})
	ta.run(a.Init())
	if a.folder == nil || a.folder.name != "INBOX" {
		t.Fatal("INBOX did not open")
	}
	ta.key("i")
	if _, ok := a.top().(*IndexScreen); !ok {
		t.Fatalf("top screen is %T", a.top())
	}
	return ta
}

// run executes a command and every command that follows from it.
func (ta *testApp) run(cmd tea.Cmd) {
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0 && steps < 500; steps++ {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		ch := make(chan tea.Msg, 1)
		go func() { ch <- c() }()
		select {
		case m := <-ch:
			if b, ok := m.(tea.BatchMsg); ok {
				queue = append(queue, b...)
			} else if m != nil {
				_, next := ta.a.Update(m)
				queue = append(queue, next)
			}
		case <-time.After(150 * time.Millisecond): // a tick: drop it
		}
	}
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
	}
	km := tea.KeyPressMsg{Code: code}
	if len(k) == 1 {
		km.Text = k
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
	ta.key("s")
	for _, r := range "Archive" {
		ta.key(string(r))
	}
	ta.key("enter")
	if slices.Contains(ta.uids("INBOX"), uid) {
		t.Fatal("save left the message in INBOX")
	}
	if got := len(ta.uids("Archive")); got != archive+1 {
		t.Fatalf("Archive: %d, want %d", got, archive+1)
	}
}
