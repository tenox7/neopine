package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/addrbook"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// Bugs TestMonkey found, kept as plain tests.

// A big paste into a prompt hung NeoPine (Render was quadratic), and its
// control bytes reached the screen.
func TestLineEditPaste(t *testing.T) {
	e := NewLineEdit("")
	junk := strings.Repeat("word \x1b[2J\x07\x9b\r\n\tß😀 ", 20000) // about 400 KB
	start := time.Now()
	e.Insert(junk)
	th := NewTheme("modern", config.General{}, config.ThemeOverride{})
	out, cur := e.Render(th, 80)
	if d := time.Since(start); d > 2*time.Second {
		t.Errorf("insert and render took %v", d)
	}
	if w := ansi.StringWidth(out); w > 80 {
		t.Errorf("render is %d columns wide, want at most 80", w)
	}
	if cur < 0 || cur > 80 {
		t.Errorf("cursor at %d", cur)
	}
	for _, r := range e.Value() {
		if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 {
			t.Fatalf("control character %U kept", r)
		}
	}
}

// The key menu was wider than a narrow terminal.
func TestKeyMenuNarrow(t *testing.T) {
	ta := newTestApp(t, "")
	for w := 20; w <= 40; w++ {
		ta.msg(tea.WindowSizeMsg{Width: w, Height: 10})
		for _, row := range ta.a.renderKeyMenu() {
			if got := ansi.StringWidth(row); got != w {
				t.Errorf("width %d: key menu row is %d wide: %q", w, got, ansi.Strip(row))
			}
		}
	}
}

// Down in an empty address book set the selection to -1; the next entry
// then crashed the screen.
func TestAddrBookEmptyThenAdd(t *testing.T) {
	ta := newTestApp(t, "")
	book, err := addrbook.Load(t.TempDir() + "/book")
	if err != nil {
		t.Fatal(err)
	}
	ta.a.book = book
	s := newAddrBook(nil)
	ta.a.Push(s)
	ta.msg(tea.KeyPressMsg{Code: tea.KeyDown})
	ta.msg(tea.KeyPressMsg{Code: tea.KeyPgDown})
	book.Add(&addrbook.Entry{Nick: "a", Addrs: []string{"a@x"}})
	ta.a.View()
	if s.sel != 0 {
		t.Errorf("selection %d, want 0", s.sel)
	}
}

// T with no address book crashed.
func TestTakeAddrNoBook(t *testing.T) {
	ta := newTestApp(t, "")
	ta.a.book = nil
	ta.a.takeAddr(&mail.Envelope{From: []mail.Address{{Name: "A", Email: "a@x"}}})
	if ta.a.prompt != nil {
		t.Error("a prompt opened without an address book")
	}
}

// A cursor below the screen (a tiny terminal) must stay hidden.
func TestCursorTinyTerminal(t *testing.T) {
	ta := newTestApp(t, "")
	ta.key("c")
	if _, ok := ta.a.top().(*ComposeScreen); !ok {
		t.Skipf("C opened %T", ta.a.top())
	}
	ta.msg(tea.WindowSizeMsg{Width: 16, Height: 3})
	if c := ta.a.View().Cursor; c != nil && (c.Y >= ta.a.h || c.X >= ta.a.w) {
		t.Errorf("cursor at %d,%d on a %dx%d screen", c.X, c.Y, ta.a.w, ta.a.h)
	}
}

// Bugs the parser fuzzing showed in the UI.

// A default path made from mail is not expanded: "$HOME" or "${HOME}" in
// a subject or attachment name must not pick another folder.
func TestExpandPathFromMail(t *testing.T) {
	t.Setenv("HOME", "/home/x")
	def := "/save/..${HOME}.txt"
	if got := expandPath(def, def); got != def {
		t.Errorf("unchanged default became %q", got)
	}
	if got := expandPath("~/a.txt", def); got != "/home/x/a.txt" {
		t.Errorf("typed path: %q", got)
	}
	for _, s := range []string{"$HOME", "${HOME}/x", "..", "~root", strings.Repeat("ż", 70)} {
		n := safeFileName(s)
		if strings.ContainsAny(n, "$~/") || strings.HasPrefix(n, ".") || !utf8.ValidString(n) {
			t.Errorf("safeFileName(%q) = %q", s, n)
		}
	}
}

// A newline in a server's Subject made a fake line in removed.log.
func TestLogLineOneLine(t *testing.T) {
	e := &mail.Envelope{Subject: "a\r\n  2026-01-01 | fake | line", MessageID: "x\ny"}
	if l := logLine(e); strings.ContainsAny(l, "\r\n") {
		t.Errorf("log line has a line break: %q", l)
	}
}

// A postponed draft whose text looks like HTML came back rendered.
func TestDraftKeepsHTMLText(t *testing.T) {
	body := "<html><body><b>keep</b> this</body></html>"
	raw := "From: a@x\r\nTo: b@x\r\nSubject: d\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n" + body + "\r\n"
	p, _ := msg.Parse([]byte(raw), msg.Options{})
	if d := draftFrom(p); !strings.Contains(d.Body, "<b>keep</b>") {
		t.Errorf("draft body %q, want the markup kept", d.Body)
	}
}

// TestRoleHowShowsMark: the roles screen names the server's SPECIAL-USE mark.
func TestRoleHowShowsMark(t *testing.T) {
	folders := []mail.Folder{
		{Name: "Spam", Role: mail.RoleJunk, RoleSure: true},
		{Name: "Sent Items", Role: mail.RoleSent},
	}
	for _, c := range []struct {
		role      mail.Role
		name, how string
	}{
		{mail.RoleJunk, "Spam", `the server marks it \Junk`},
		{mail.RoleSent, "Sent Items", "guessed from the name: check it"},
		{mail.RoleTrash, "", "not found"},
	} {
		name, how := detectRole(folders, c.role)
		if name != c.name || how != c.how {
			t.Errorf("%s: got %q, %q; want %q, %q", c.role, name, how, c.name, c.how)
		}
	}
}

// TestSortSaved: $ R (reverse) and $ D are kept in config.toml, so the
// order is the same after a restart and in the next folder.
func TestSortSaved(t *testing.T) {
	ta := newTestApp(t, "")
	path := filepath.Join(os.Getenv("NEOPINE_CONFIG_DIR"), "config.toml")
	load := func() string {
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		return cfg.General.SortOrder
	}
	ta.key("$")
	ta.key("r")
	if got := load(); got != "reverse-arrival" {
		t.Fatalf("after $ R: sort in config = %q, want reverse-arrival", got)
	}
	if !ta.a.folder.reverse {
		t.Fatal("the folder is not reversed")
	}
	ta.key("$")
	ta.key("d")
	if got := load(); got != "date" {
		t.Fatalf("after $ D: sort in config = %q, want date", got)
	}
	ta.key("$")
	ta.key("r")
	if got := load(); got != "reverse-date" {
		t.Fatalf("after $ R: sort in config = %q, want reverse-date", got)
	}
}
