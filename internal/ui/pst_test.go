package ui

import (
	"context"
	"crypto/sha256"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	_ "github.com/tenox7/neopine/internal/backend/pst"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/pst/psttest"
)

// pstApp starts the App on an Outlook data file (psttest.Sample) as the
// first account. other adds the demo account as the second.
func pstApp(t *testing.T, other bool) (ta *testApp, path string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "old mail.pst")
	if err := os.WriteFile(path, psttest.Build(psttest.Sample(), psttest.Options{Crypt: 1}), 0o644); err != nil {
		t.Fatal(err)
	}
	acct := "type = \"pst\"\npath = " + `"` + path + `"` + "\n"
	if other {
		acct += "\n[[account]]\nname = \"Demo\"\ntype = \"demo\"\nemail = \"you@neopine.example\"\n"
	}
	return newTestAppWith(t, "", acct, 2*time.Second), path
}

func fileSum(t *testing.T, path string) [32]byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(b)
}

func (ta *testApp) account(name string) *Account {
	for _, ac := range ta.a.accounts {
		if ac.Name() == name {
			return ac
		}
	}
	ta.t.Fatalf("no account %q", name)
	return nil
}

func mailCount(t *testing.T, ac *Account, folder string) int {
	t.Helper()
	st, err := ac.Store.Open(context.Background(), folder)
	if err != nil {
		t.Fatal(err)
	}
	return len(st.UIDs)
}

// The index and the message text of an Outlook data file.
func TestPSTRead(t *testing.T) {
	ta, path := pstApp(t, false)
	before := fileSum(t, path)
	if !ta.ac.readOnly() || ta.a.folder.Count() != 5 {
		t.Fatalf("read only %v, %d messages", ta.ac.readOnly(), ta.a.folder.Count())
	}
	lines := strings.Join(ta.screen(), "\n")
	for _, want := range []string{"Welcome", "Report", "Ann Example", "Builder, Bob", "Rich text only"} {
		if !strings.Contains(lines, want) {
			t.Errorf("index has no %q:\n%s", want, lines)
		}
	}
	ta.subjectAt("Report")
	if ta.a.folder.Flags(ta.cur()).Has(mail.FlagSeen) {
		t.Fatal("the unread message shows as read")
	}
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok || v.c == nil {
		t.Fatalf("top screen is %T", ta.a.top())
	}
	text := strings.Join(ta.screen(), "\n")
	for _, want := range []string{"Builder, Bob", "report.pdf", "The report is attached."} {
		if !strings.Contains(text, want) {
			t.Errorf("message has no %q:\n%s", want, text)
		}
	}
	// The message shows as read now, for this session: the file keeps its mark.
	if !ta.a.folder.Flags(ta.cur()).Has(mail.FlagSeen) {
		t.Error("the message that was opened shows as unread")
	}
	if fileSum(t, path) != before {
		t.Fatal("the file changed")
	}
}

// Nothing changes an Outlook data file: D, X and the folder commands say
// so and do nothing.
func TestPSTReadOnly(t *testing.T) {
	ta, path := pstApp(t, false)
	before := fileSum(t, path)
	refused := func(what string) {
		t.Helper()
		if !strings.Contains(ta.a.status, "Outlook data file") {
			t.Errorf("%s: status %q", what, ta.a.status)
		}
		ta.a.status = ""
		if ta.a.prompt != nil {
			t.Errorf("%s: a question %q", what, ta.a.prompt.Label)
			ta.key("ctrl+c")
		}
	}
	ta.key("d")
	refused("D in the index")
	ta.key("x")
	refused("X")
	ta.key("v")
	refused("V with no other account")
	ta.key("enter")
	ta.key("d")
	refused("D in the message")
	ta.key("<")
	if n := ta.a.folder.Count(); n != 5 || len(ta.a.folder.Deleted()) != 0 || len(ta.a.moves) != 0 {
		t.Fatalf("%d messages, %d marked deleted, %d moves", n, len(ta.a.folder.Deleted()), len(ta.a.moves))
	}
	// The folder list.
	ta.key("<")
	if _, ok := ta.a.top().(*FolderList); !ok {
		t.Fatalf("top screen is %T", ta.a.top())
	}
	for _, k := range []string{"a", "d", "r"} {
		ta.key("down")
		ta.key(k)
		refused(k + " in the folder list")
	}
	if got := len(ta.ac.Folders); got != 5 {
		t.Errorf("%d folders", got)
	}
	// C: the account sends no mail, and there is no other.
	ta.key("c")
	if _, ok := ta.a.top().(*ComposeScreen); ok || !strings.Contains(ta.a.status, "sends no mail") {
		t.Errorf("C: top screen %T, status %q", ta.a.top(), ta.a.status)
	}
	if fileSum(t, path) != before {
		t.Fatal("the file changed")
	}
}

// V copies messages to a folder of the first account that takes mail.
func TestPSTCopy(t *testing.T) {
	ta, path := pstApp(t, true)
	before := fileSum(t, path)
	demo := ta.account("Demo")
	had := mailCount(t, demo, "INBOX")
	ta.subjectAt("Report")
	ta.key("v")
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Label, "COPY to folder in <Demo>") {
		t.Fatalf("V: prompt %+v, status %q", ta.a.prompt, ta.a.status)
	}
	ta.typeText("INBOX")
	ta.wantStatus(`1 message copied to "INBOX" in <Demo>`)
	if n := mailCount(t, demo, "INBOX"); n != had+1 {
		t.Fatalf("Demo INBOX has %d messages, want %d", n, had+1)
	}
	// The copy is the message, with its file.
	st, _ := demo.Store.Open(context.Background(), "INBOX")
	found := false
	for _, uid := range st.UIDs {
		m, err := demo.Store.Fetch(context.Background(), "INBOX", uid)
		if err != nil {
			t.Fatal(err)
		}
		if m.Envelope.Subject == "Report" {
			found = strings.Contains(string(m.Raw), "report.pdf") && !m.Envelope.Flags.Has(mail.FlagSeen)
		}
	}
	if !found {
		t.Error("the copy is not the message with its file, unread as it was")
	}
	// The file has it still.
	if ta.a.folder.Count() != 5 || fileSum(t, path) != before {
		t.Fatalf("%d messages in the file's folder; file changed: %v", ta.a.folder.Count(), fileSum(t, path) != before)
	}
	// A new folder is made in the other account.
	ta.key("v")
	ta.typeText("From Outlook")
	ta.wantStatus(`copied to "From Outlook" in <Demo>`)
	if n := mailCount(t, demo, "From Outlook"); n != 1 {
		t.Fatalf("the new folder has %d messages", n)
	}
	if f, ok := demo.FolderInfo("From Outlook"); !ok || f.Messages != 1 {
		t.Errorf("the folder list of the other account has no new folder: %+v", f)
	}
	// C and R write with the account that sends mail.
	ta.key("c")
	c, ok := ta.a.top().(*ComposeScreen)
	if !ok || c.acct != demo || c.draft.From.Email != "you@neopine.example" {
		t.Fatalf("C: top screen %T", ta.a.top())
	}
}

// Options.Files: an Outlook data file from the command line is the first
// account of the run, and the config does not get it.
func TestPSTFromCommandLine(t *testing.T) {
	ta, path := pstApp(t, false)
	cfg := ta.a.cfg
	cfg.Accounts = []*config.Account{{Name: "Demo", Type: "demo", Email: "you@neopine.example"}}
	cfg.Accounts[0].ApplyPreset()
	a := New(Options{Config: cfg, Caps: ta.a.caps, Mode: "modern", Creds: ta.a.creds, Plugins: ta.a.plugins, Book: ta.a.book, Files: []string{path}})
	a.webimg, a.noTimers, a.spellFind = nil, true, nil
	if len(a.accounts) != 2 || a.accounts[0].Cfg.Type != "pst" || a.accounts[0].Name() != "old mail" || len(cfg.Accounts) != 1 {
		t.Fatalf("accounts %d, first %+v; config has %d", len(a.accounts), a.accounts[0].Cfg, len(cfg.Accounts))
	}
	nt := &testApp{t: t, a: a, ac: a.accounts[0], wait: 2 * time.Second}
	t.Cleanup(func() { a.accounts[0].Store.Close() })
	nt.msg(tea.WindowSizeMsg{Width: 100, Height: 30})
	nt.run(a.Init())
	if a.folder == nil || a.folder.acct != a.accounts[0] || a.folder.Count() != 5 {
		t.Fatalf("the file's INBOX did not open (status %q)", a.status)
	}
}

// Random keys on an Outlook data file, with the demo account beside it:
// no panic, the screen fits, and the file never changes.
func TestPSTMonkey(t *testing.T) {
	sandbox(t)
	steps := 600
	if testing.Short() {
		steps = 150
	}
	for seed := uint64(1); seed <= 3; seed++ {
		ta, path := pstApp(t, true)
		before := fileSum(t, path)
		m := &monkeyRun{t: t, ta: ta, rnd: rand.New(rand.NewPCG(seed, 99))}
		ta.wait = 100 * time.Millisecond
		ta.a.noTimers = true
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("panic: %v\n%s\nlast events:\n  %s", r, debug.Stack(), strings.Join(m.log, "\n  "))
				}
			}()
			for i := 0; i < steps; i++ {
				m.steps = i
				m.event()
				m.checkView()
				if m.ta.a.quitting {
					m.logf("(quit: start again)")
					m.start("")
				}
			}
		}()
		if fileSum(t, path) != before {
			t.Fatalf("seed %d: the file changed\nlast events:\n  %s", seed, strings.Join(m.log, "\n  "))
		}
	}
}

// The account form for an Outlook data file: a path and a name, no
// address, no servers.
func TestPSTAccountForm(t *testing.T) {
	ta := newTestApp(t, "")
	c := config.Account{Type: "pst"}
	f := newAccountForm(&c, nil)
	if err := f.check(ta.a); err == nil || !strings.Contains(err.Error(), "path") {
		t.Errorf("no path: %v", err)
	}
	c.Path = "/tmp/Old Mail.pst"
	if err := f.check(ta.a); err != nil {
		t.Errorf("a path and no address: %v", err)
	}
	var keys []string
	for _, fld := range f.visible() {
		keys = append(keys, fld.key)
	}
	if got := strings.Join(keys, " "); got != "type name path" {
		t.Errorf("fields: %s", got)
	}
	// The name of the file is the name of the account; it must be free.
	ta.a.cfg.Accounts = append(ta.a.cfg.Accounts, &config.Account{Name: "Old Mail", Type: "demo"})
	if err := f.check(ta.a); err == nil || !strings.Contains(err.Error(), "exists") {
		t.Errorf("a name that is taken: %v", err)
	}
	c.ApplyPreset()
	if c.Name != "Old Mail" {
		t.Errorf("name %q", c.Name)
	}
}
