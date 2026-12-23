package ui

import (
	"context"
	"encoding/base64"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// Tests of message files and attached messages (eml.go).

// innerMsg is a message with an HTML text and a file of its own.
const innerMsg = "From: Ann Example <ann@example.org>\r\nTo: Bob Example <bob@example.net>\r\nSubject: Re: Printer manual\r\n" +
	"Date: Sun, 15 Nov 2026 10:11:12 -0800\r\nMessage-ID: <inner1@example.org>\r\nMIME-Version: 1.0\r\n" +
	"List-Unsubscribe: <mailto:leave@example.org>\r\n" +
	"Content-Type: multipart/mixed; boundary=\"in\"\r\n\r\n" +
	"--in\r\nContent-Type: text/html; charset=utf-8\r\n\r\n<p>The <b>disk image</b> boots now. See <a href=\"https://example.org/notes\">the notes</a>.</p>\r\n" +
	"--in\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=\"boot.log\"\r\n\r\nboot log line 1\r\n--in--\r\n"

// holder makes a message that has other messages as attachments. With
// generic the attachment has a general type and a name that ends in .eml.
func holder(subject string, generic bool, inner ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "From: Carl Example <carl@example.org>\r\nTo: you@neopine.example\r\nSubject: %s\r\n", subject)
	fmt.Fprintf(&b, "Date: Mon, 16 Nov 2026 20:59:20 -0800\r\nMessage-ID: <%s@example.org>\r\nMIME-Version: 1.0\r\n", strings.ReplaceAll(subject, " ", "."))
	b.WriteString("Content-Type: multipart/mixed; boundary=\"out" + fmt.Sprint(len(subject)) + "\"\r\n\r\n")
	sep := "--out" + fmt.Sprint(len(subject))
	b.WriteString(sep + "\r\nContent-Type: text/plain\r\n\r\nFYI, see the attached message.\r\n")
	for i, in := range inner {
		if generic {
			fmt.Fprintf(&b, "%s\r\nContent-Type: application/octet-stream; name=\"saved %d.EML\"\r\nContent-Transfer-Encoding: base64\r\nContent-Disposition: attachment; filename=\"saved %d.EML\"\r\n\r\n%s\r\n",
				sep, i, i, base64.StdEncoding.EncodeToString([]byte(in)))
			continue
		}
		fmt.Fprintf(&b, "%s\r\nContent-Type: message/rfc822\r\nContent-Disposition: attachment; filename=\"Re: Printer manual.eml\"\r\n\r\n%s\r\n", sep, in)
	}
	b.WriteString(sep + "--\r\n")
	return b.String()
}

// deliver puts messages into INBOX of the test account and shows them.
func (ta *testApp) deliver(raw ...string) {
	ta.t.Helper()
	for _, r := range raw {
		if err := ta.ac.Store.Append(context.Background(), "INBOX", []byte(r), nil, time.Now()); err != nil {
			ta.t.Fatal(err)
		}
	}
	ta.key("ctrl+r")
	ta.msg(nil)
}

// openAttached opens the message with the subject and then its attached
// message, with > and Return.
func (ta *testApp) openAttached(subject string) *ViewerScreen {
	ta.t.Helper()
	ta.subjectAt(subject)
	ta.key("enter")
	ta.key(">")
	if _, ok := ta.a.top().(*AttachScreen); !ok {
		ta.t.Fatalf("> gave %T", ta.a.top())
	}
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok || !v.attached || v.c == nil {
		ta.t.Fatalf("Return on the attached message gave %T %+v (status %q)", ta.a.top(), v, ta.a.status)
	}
	return v
}

// stateOf is the UIDs and flags of a folder on the store, as a text.
func (ta *testApp) stateOf(folder string) string {
	ta.t.Helper()
	st, err := ta.ac.Store.Open(context.Background(), folder)
	if err != nil {
		ta.t.Fatal(err)
	}
	var b strings.Builder
	for _, u := range st.UIDs {
		var fl []string
		for f, on := range st.Flags[u] {
			if on {
				fl = append(fl, string(f))
			}
		}
		slices.Sort(fl)
		fmt.Fprintf(&b, "%d%v ", u, fl)
	}
	return b.String()
}

// An attached message opens in the message view: header, the text of its
// HTML, its own attachments. The commands for a message of a folder do
// nothing, and do not reach the folder behind it.
func TestAttachedMessage(t *testing.T) {
	ta := newTestApp(t, "")
	ta.deliver(holder("Fwd: Printer manual", false, innerMsg))
	outer := ta.subjectAt("Fwd: Printer")
	ta.key("enter")
	// The message view says that there is an attached message.
	if body := ta.body(); !strings.Contains(body, "[ Attached message: > and Return open it ]") || !strings.Contains(body, `Message/RFC822, "Re: Printer manual.eml"`) {
		t.Fatalf("the message that holds it:\n%s", body)
	}
	ta.key("<")
	v := ta.openAttached("Fwd: Printer")
	if v.Title() != "ATTACHED MESSAGE" || v.Info(ta.a) != "Re: Printer manual.eml" || v.c.parsed.Subject != "Re: Printer manual" {
		t.Fatalf("title %q, info %q, subject %q", v.Title(), v.Info(ta.a), v.c.parsed.Subject)
	}
	body := ta.body()
	for _, want := range []string{"From: Ann Example <ann@example.org>", "To: Bob Example <bob@example.net>", "Subject: Re: Printer manual",
		"disk image boots now", "the notes", `Text/PLAIN, "boot.log"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the attached message lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "<p>") || strings.Contains(body, "Mailing list") {
		t.Errorf("raw HTML, or an unsubscribe line, in an attached message:\n%s", body)
	}
	keys := v.Keys(ta.a)
	if !hasKey(keys, "<", "Back") || !hasKey(keys, "V", "CopyTo") || !hasKey(keys, "R", "Reply") || hasKey(keys, "D", "Delete") || hasKey(keys, "!", "Spam") {
		t.Errorf("keys: %+v", keys)
	}
	// It is in no folder: the open folder is as it was.
	if ta.a.folder.name != "INBOX" || ta.a.folder.acct != ta.ac || v.f == ta.a.folder || v.f.acct.parent != ta.ac {
		t.Fatalf("folder %q, parent %v", ta.a.folder.name, v.f.acct.parent)
	}
	before := ta.stateOf("INBOX")
	for _, k := range []string{"d", "*", "!", "u", "x", "z", "n", "p"} {
		ta.key(k)
		if ta.a.top() != Screen(v) || ta.a.prompt != nil {
			t.Fatalf("%s: top %T, prompt %v", k, ta.a.top(), ta.a.prompt != nil)
		}
		if now := ta.stateOf("INBOX"); now != before {
			t.Fatalf("%s changed the folder behind the attached message:\n%s\n%s", k, before, now)
		}
	}
	if ta.a.folder.Flags(outer).Has(mail.FlagFlagged) || ta.a.folder.Flags(outer).Has(mail.FlagDeleted) {
		t.Fatal("the message that holds it got a flag")
	}
	// Its own attachments, and back, step by step.
	ta.key(">")
	as, ok := ta.a.top().(*AttachScreen)
	if !ok || len(as.parts) != 2 || as.parts[1].Name() != "boot.log" {
		t.Fatalf("> in the attached message: %T %+v", ta.a.top(), as)
	}
	ta.key("<")
	if ta.a.top() != Screen(v) {
		t.Fatalf("< from its attachments: %T", ta.a.top())
	}
	ta.key("<")
	if _, ok := ta.a.top().(*AttachScreen); !ok {
		t.Fatalf("< from the attached message: %T", ta.a.top())
	}
	ta.key("<")
	if ov, ok := ta.a.top().(*ViewerScreen); !ok || ov.attached || ov.uid != outer {
		t.Fatalf("< from the list: %T", ta.a.top())
	}
	// A click on the line under the box opens it at once.
	ov := ta.a.top().(*ViewerScreen)
	ta.a.View() // the layout
	row := -1
	for i, l := range ov.lines {
		if l.kind == lkPart {
			row = i
		}
	}
	if row < 0 {
		t.Fatal("no line for the attached message")
	}
	ta.run(ov.Mouse(ta.a, MouseEvent{Kind: MouseClick, X: 5, Y: row - ov.top}))
	if cv, ok := ta.a.top().(*ViewerScreen); !ok || !cv.attached || cv.c == nil || cv.c.parsed.Subject != "Re: Printer manual" {
		t.Fatalf("a click on the line: %T", ta.a.top())
	}
	// I goes to the index from anywhere.
	ta.key("i")
	if _, ok := ta.a.top().(*IndexScreen); !ok {
		t.Fatalf("I: %T", ta.a.top())
	}
}

// V copies the attached message to a folder of the account; R and F
// write with the account; E saves it as a file.
func TestAttachedCommands(t *testing.T) {
	ta := newTestApp(t, "")
	ta.deliver(holder("Fwd: Printer manual", false, innerMsg))
	inbox := len(ta.uids("INBOX"))
	ta.openAttached("Fwd: Printer")
	ta.key("v")
	if ta.a.prompt == nil || !strings.HasPrefix(ta.a.prompt.Label, "COPY to folder in <"+ta.ac.Name()+">") {
		t.Fatalf("V: %+v (status %q)", ta.a.prompt, ta.a.status)
	}
	ta.typeText("Kept")
	ta.want("Kept", 1)
	ta.want("INBOX", inbox)
	e := ta.envIn("Kept", "Re: Printer manual")
	if e == nil || e.From[0].Email != "ann@example.org" {
		t.Fatalf("the copy: %+v", e)
	}
	m, err := ta.ac.Store.Fetch(context.Background(), "Kept", e.UID)
	if err != nil || string(m.Raw) != innerMsg {
		t.Fatalf("the copy has other bytes: %v", err)
	}
	// Reply: to the sender of the attached message, from the account.
	ta.key("r")
	ta.key("y")
	cs, ok := ta.a.top().(*ComposeScreen)
	if !ok || cs.acct != ta.ac {
		t.Fatalf("R: %T (status %q)", ta.a.top(), ta.a.status)
	}
	if to := cs.fields[1].edit.Value(); !strings.Contains(to, "ann@example.org") {
		t.Errorf("To: %q", to)
	}
	if from := cs.fields[0].edit.Value(); !strings.Contains(from, "you@neopine.example") {
		t.Errorf("From: %q", from)
	}
	if text := strings.Join(ta.a.top().View(ta.a, 100, 26), "\n"); !strings.Contains(text, "disk image") {
		t.Errorf("the reply does not quote the attached message:\n%s", text)
	}
}

// A file with a general type and a name that ends in .eml is a message
// too. A message in an attached message opens the same way, and its
// copies go to the account of the first message.
func TestAttachedByNameAndNested(t *testing.T) {
	ta := newTestApp(t, "")
	ta.deliver(holder("Saved mail", true, innerMsg), holder("Outside", false, holder("Middle", false, innerMsg)))
	v := ta.openAttached("Saved mail")
	if v.c.parsed.Subject != "Re: Printer manual" || v.Info(ta.a) != "saved 0.EML" {
		t.Fatalf("by name: %q %q", v.c.parsed.Subject, v.Info(ta.a))
	}
	ta.key("i")
	mid := ta.openAttached("Outside")
	if mid.c.parsed.Subject != "Middle" {
		t.Fatalf("the middle message: %q", mid.c.parsed.Subject)
	}
	ta.key(">")
	ta.key("enter")
	in, ok := ta.a.top().(*ViewerScreen)
	if !ok || !in.attached || in.c == nil || in.c.parsed.Subject != "Re: Printer manual" || in.f.acct.parent != ta.ac {
		t.Fatalf("the message in the attached message: %T %+v", ta.a.top(), in)
	}
	ta.key("<")
	ta.key("<")
	if ta.a.top() != Screen(mid) {
		t.Fatalf("back: %T", ta.a.top())
	}
}

// No key in an attached message changes the folder behind it: the
// message view has commands for the message of a folder, and that is
// another message here.
func TestAttachedKeysLeaveFolder(t *testing.T) {
	for _, general := range []string{"", undoOn, "delete_model = \"mark\"\n"} {
		ta := newTestApp(t, general)
		ta.deliver(holder("Fwd: Printer manual", false, innerMsg))
		ta.subjectAt("Fwd: Printer")
		ta.key("enter") // read: the one change the test makes
		ta.key("<")
		before, files := ta.stateOf("INBOX"), ta.stateOf("Trash")+ta.stateOf("Junk")
		for _, r := range monkeyCmds {
			k := string(r)
			if r == ' ' {
				k = "space"
			}
			switch strings.ToLower(k) {
			case "q", "c", "r", "f", "v", "e", "|", "s", "a", "b", "t", "@":
				continue // they ask, write a new message, or open Setup or the backup
			}
			ta.a.showIndex()
			ta.a.prompt = nil
			ta.openAttached("Fwd: Printer")
			ta.key(k)
			for i := 0; i < 3 && ta.a.prompt != nil; i++ {
				ta.key("ctrl+c")
			}
			ta.tick() // a move that waited goes now
			if now := ta.stateOf("INBOX"); now != before {
				t.Fatalf("%q, key %q: the folder changed\n%s\n%s", general, k, before, now)
			}
			if now := ta.stateOf("Trash") + ta.stateOf("Junk"); now != files {
				t.Fatalf("%q, key %q: mail went to Trash or Junk", general, k)
			}
			if ta.a.quitting {
				t.Fatalf("key %q quit", k)
			}
		}
	}
}

// nameColon: the names of the test files have a colon, as "Re: x.eml"
// has, where a file name can have one.
var nameColon = func() string {
	if runtime.GOOS == "windows" {
		return ""
	}
	return ":"
}()

// emlApp writes message files and starts the App with them, as
// "neopine FILE.eml" does, and with the demo account.
func emlApp(t *testing.T, texts ...string) (*testApp, []string) {
	t.Helper()
	ta := newTestApp(t, "")
	dir := t.TempDir()
	var files []string
	for i, text := range texts {
		p := filepath.Join(dir, fmt.Sprintf("Mail %d%s saved.eml", i+1, nameColon))
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, p)
	}
	old := ta.a
	a := New(Options{Config: old.cfg, Caps: old.caps, Mode: "modern", Creds: old.creds, Plugins: old.plugins, Book: old.book, Files: files})
	a.purgeSync, a.noTimers, a.webimg = true, true, nil
	nt := &testApp{t: t, a: a, ac: a.accounts[0], wait: 2 * time.Second}
	a.open = nt.openOther
	t.Cleanup(func() { a.StopBackup(20 * time.Second) })
	nt.msg(tea.WindowSizeMsg{Width: 100, Height: 30})
	nt.run(a.Init())
	return nt, files
}

func sumsOf(t *testing.T, files []string) string {
	t.Helper()
	var b strings.Builder
	for _, f := range files {
		s := fileSum(t, f)
		fmt.Fprintf(&b, "%x ", s[:8])
	}
	return b.String()
}

// "neopine FILE.eml" shows the message. NeoPine only reads the file.
func TestMessageFile(t *testing.T) {
	ta, files := emlApp(t, holder("Fwd: Printer manual", false, innerMsg))
	before := sumsOf(t, files)
	a := ta.a
	if len(a.accounts) != 2 || a.accounts[0].Cfg.Type != emlType || a.accounts[0].Name() != "Mail 1"+nameColon+" saved" || len(a.cfg.Accounts) != 1 {
		t.Fatalf("accounts: %d, first %+v; the config has %d", len(a.accounts), a.accounts[0].Cfg, len(a.cfg.Accounts))
	}
	v, ok := a.top().(*ViewerScreen)
	if !ok || v.attached || v.c == nil || v.c.parsed.Subject != "Fwd: Printer manual" {
		t.Fatalf("the start: %T (status %q)", a.top(), a.status)
	}
	if a.folder == nil || a.folder.acct != a.accounts[0] || a.folder.Count() != 1 || !a.accounts[0].readOnly() {
		t.Fatalf("the folder of the file: %+v", a.folder)
	}
	// Its attached message opens as in any account.
	ta.key(">")
	ta.key("enter")
	if av, ok := a.top().(*ViewerScreen); !ok || !av.attached || av.c.parsed.Subject != "Re: Printer manual" {
		t.Fatalf("the attached message of a file: %T", a.top())
	}
	// A copy goes to the first account that takes mail: the file takes none.
	ta.key("v")
	if a.prompt == nil || !strings.HasPrefix(a.prompt.Label, "COPY to folder in <"+a.accounts[1].Name()+">") {
		t.Fatalf("V: %+v (status %q)", a.prompt, a.status)
	}
	ta.key("ctrl+c")
	ta.key("i")
	// The file cannot be changed.
	for _, k := range []string{"d", "!", "x"} {
		ta.key(k)
		if !a.statusErr || !strings.Contains(a.status, "is a message file: NeoPine only reads it") || a.prompt != nil {
			t.Fatalf("%s: status %q", k, a.status)
		}
	}
	if a.folder.Count() != 1 || sumsOf(t, files) != before {
		t.Fatal("the file or the index changed")
	}
	// It is not an account of Setup, and not mail for the backup.
	ta.key("m") // S in the index is Move
	ta.key("s")
	ta.key("a")
	if _, ok := a.top().(*AccountsScreen); !ok {
		t.Fatalf("M S A: %T", a.top())
	}
	for _, k := range []string{"d", "enter", "f"} {
		ta.key(k)
		if _, ok := a.top().(*AccountsScreen); !ok || a.prompt != nil || !strings.Contains(a.status, "of the command line") {
			t.Fatalf("%s on the file account: %T, status %q", k, a.top(), a.status)
		}
	}
	ta.key("f2")
	ta.key("b")
	if body := ta.body(); !strings.Contains(body, "Accounts : 1 (") || strings.Contains(body, "Mail 1") {
		t.Errorf("the backup screen:\n%s", body)
	}
	if len(a.cfg.Accounts) != 1 || sumsOf(t, files) != before {
		t.Fatal("the config or the file changed")
	}
}

// More files: the index lists them, in the order of the command line.
func TestMessageFiles(t *testing.T) {
	ta, files := emlApp(t, innerMsg, holder("Second file", false, innerMsg), "this is not a mail message\n")
	a := ta.a
	if _, ok := a.top().(*IndexScreen); !ok || a.folder.Count() != 3 || a.accounts[0].Name() != "Message files" {
		t.Fatalf("the start: %T, %d messages, account %q", a.top(), a.folder.Count(), a.accounts[0].Name())
	}
	ta.msg(nil)
	a.View()
	if got := ta.subjects(); !slices.Equal(got, []string{"Re: Printer manual", "Second file", "(Mail 3" + nameColon + " saved.eml)"}) {
		t.Fatalf("the index: %q", got)
	}
	// The filter works on files too.
	ta.key("/")
	ta.typeKeys("second")
	ta.key("enter")
	ta.wantShown(1)
	ta.key("esc")
	// A file that is no message shows as text, and nothing fails.
	ta.key("end")
	ta.key("enter")
	if v, ok := a.top().(*ViewerScreen); !ok || v.c == nil || v.err != nil || !strings.Contains(ta.body(), "this is not a mail message") {
		t.Fatalf("not a message: %T\n%s", a.top(), ta.body())
	}
	_ = files
}

// Random keys on message files: the files never change.
func TestMessageFilesMonkey(t *testing.T) {
	sandbox(t)
	steps := 600
	if testing.Short() {
		steps = 150
	}
	for seed := uint64(1); seed <= 3; seed++ {
		ta, files := emlApp(t, holder("Fwd: Printer manual", false, innerMsg), innerMsg)
		before := sumsOf(t, files)
		m := &monkeyRun{t: t, ta: ta, rnd: rand.New(rand.NewPCG(seed, 77)), files: files}
		ta.wait = 100 * time.Millisecond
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
		if sumsOf(t, files) != before {
			t.Fatalf("seed %d: a file changed\nlast events:\n  %s", seed, strings.Join(m.log, "\n  "))
		}
		ents, err := os.ReadDir(filepath.Dir(files[0]))
		if err != nil || len(ents) != len(files) {
			t.Fatalf("seed %d: the folder of the files has %d files (%v)", seed, len(ents), err)
		}
	}
}

// The parts that are messages.
func TestIsMessagePart(t *testing.T) {
	ta := newTestApp(t, "")
	ta.deliver(holder("Both kinds", false, innerMsg), holder("By name", true, innerMsg))
	for subject, want := range map[string]int{"Both kinds": 1, "By name": 1, "lunch?": 0} {
		ta.subjectAt(subject)
		ta.key("enter")
		v := ta.a.top().(*ViewerScreen)
		if got := len(attachedMessages(v.c.parsed)); got != want {
			t.Errorf("%s: %d attached messages, want %d", subject, got, want)
		}
		ta.key("<")
	}
	if isMessagePart(nil) || !isMessageFile("a.EML") || isMessageFile("a.eml.txt") || isMessageFile("eml") {
		t.Error("names")
	}
	_ = config.DeleteMark
}
