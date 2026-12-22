package ui

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/msg"
)

// fakeStat knows these files. asked gets every path it was asked for.
func fakeStat(asked *[]string, files ...string) func(string) (int64, bool) {
	return func(p string) (int64, bool) {
		if asked != nil {
			*asked = append(*asked, p)
		}
		return int64(len(p)), slices.Contains(files, p)
	}
}

func TestDropPaths(t *testing.T) {
	const (
		a     = "/Users/me/a.pdf"
		sp    = "/Users/me/My File (1).pdf"
		quote = "/Users/me/it's.txt"
		uni   = "/home/me/ü ñ.png"
		back  = `/Users/me/back\slash`
		wa    = `C:\Users\me\a.pdf`
		wsp   = `C:\Users\me\My File.pdf`
		unc   = `\\server\share\a.pdf`
	)
	unix := []string{a, sp, quote, uni, back, "/"}
	win := []string{wa, wsp, unc, `\Users\me\a.pdf`}
	cases := []struct {
		name, text string
		win        bool
		want       []string
	}{
		{"plain", a, false, []string{a}},
		{"line end", a + "\n", false, []string{a}},
		{"spaces as they are (Alacritty)", sp + " ", false, []string{sp}},
		{"backslashes (Terminal, iTerm2)", `/Users/me/My\ File\ \(1\).pdf `, false, []string{sp}},
		{"backslash before spaces only (WezTerm)", `/Users/me/My\ File\ (1).pdf`, false, []string{sp}},
		{"single quotes (VTE)", `'/Users/me/My File (1).pdf' `, false, []string{sp}},
		{"a quote in the name (VTE)", `'/Users/me/it'\''s.txt'`, false, []string{quote}},
		{"a quote with a backslash", `/Users/me/it\'s.txt`, false, []string{quote}},
		{"double quotes", `"/Users/me/My File (1).pdf"`, false, []string{sp}},
		{"two with backslashes", `/Users/me/a.pdf /Users/me/My\ File\ \(1\).pdf `, false, []string{a, sp}},
		{"two in quotes", `'/Users/me/a.pdf' '/Users/me/My File (1).pdf'`, false, []string{a, sp}},
		{"a line each (kitty)", a + "\n" + sp, false, []string{a, sp}},
		{"a line each, CRLF", a + "\r\n" + sp + "\r\n", false, []string{a, sp}},
		{"a quoted line each", "'" + a + "'\n'" + sp + "'\n", false, []string{a, sp}},
		{"file URL", "file:///Users/me/My%20File%20(1).pdf", false, []string{sp}},
		{"file URL, localhost", "file://localhost/Users/me/a.pdf", false, []string{a}},
		{"file URLs", "file:///Users/me/a.pdf\r\nFILE:///home/me/%C3%BC%20%C3%B1.png\r\n", false, []string{a, uni}},
		{"a backslash in the name", back, false, []string{back}},
		{"the same file twice", a + " " + a, false, []string{a, a}},

		{"text", "hello world", false, nil},
		{"nothing", " \r\n\t", false, nil},
		{"no such file", "/Users/me/none.pdf", false, nil},
		{"not absolute", "a.pdf", false, nil},
		{"home", "~/a.pdf", false, nil},
		{"a path in a sentence", "see " + a, false, nil},
		{"a path, then words", a + " is the file", false, nil},
		{"one of two is missing", a + " /Users/me/none", false, nil},
		{"one of two lines is text", a + "\nhello", false, nil},
		{"file URL of another computer", "file://server/Users/me/a.pdf", false, nil},
		{"file URL with a query", "file:///Users/me/a.pdf?x=1", false, nil},
		{"web address", "https://example.com/Users/me/a.pdf", false, nil},
		{"escape sequence", a + "\x1b[31m", false, nil},
		{"NUL", a + "\x00", false, nil},
		{"a quote that does not end", "'" + a, false, nil},
		{"a backslash at the end", "/Users/me/none\\", false, nil},
		{"the root", "/", false, nil},
		{"not UTF-8", a + "\xff", false, nil},
		{"a Windows path on Unix", wa, false, nil},

		{"Windows", wa, true, []string{wa}},
		{"Windows, quotes", `"C:\Users\me\My File.pdf"`, true, []string{wsp}},
		{"Windows, as it is", wsp, true, []string{wsp}},
		{"Windows, two", wa + ` "` + wsp + `"`, true, []string{wa, wsp}},
		{"Windows, file URL", "file:///C:/Users/me/My%20File.pdf", true, []string{wsp}},
		{"Windows, network path", unc, true, nil},
		{"Windows, network path in quotes", `"` + unc + `"`, true, nil},
		{"Windows, network file URL", "file://server/share/a.pdf", true, nil},
		{"Windows, no drive", `\Users\me\a.pdf`, true, nil},
		{"Windows, drive only", `C:a.pdf`, true, nil},
		{"Windows, a Unix path", a, true, nil},
	}
	for _, c := range cases {
		var asked []string
		files := unix
		if c.win {
			files = win
		}
		var got []string
		for _, f := range dropPaths(c.text, c.win, fakeStat(&asked, files...)) {
			got = append(got, f.path)
			if f.size != int64(len(f.path)) {
				t.Errorf("%s: size %d of %q", c.name, f.size, f.path)
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q gives %q, want %q", c.name, c.text, got, c.want)
		}
		for _, p := range asked {
			if !absDropPath(p, c.win) {
				t.Errorf("%s: looked at %q, which is not an absolute local path", c.name, p)
			}
		}
	}
}

func TestDropPathsLimits(t *testing.T) {
	const a = "/a"
	st := fakeStat(nil, a)
	if n := len(dropPaths(strings.Repeat(a+" ", maxDropFiles), false, st)); n != maxDropFiles {
		t.Fatalf("%d files, want %d", n, maxDropFiles)
	}
	if got := dropPaths(strings.Repeat(a+" ", maxDropFiles+1), false, st); got != nil {
		t.Fatalf("%d files: more than the limit", len(got))
	}
	// A long paste is text, and no file is looked at.
	var asked []string
	long := "/" + strings.Repeat("x", maxDropText)
	if got := dropPaths(long, false, fakeStat(&asked, long)); got != nil || len(asked) != 0 {
		t.Fatalf("a paste of %d bytes: %d files, %d files looked at", len(long), len(got), len(asked))
	}
	// Text that names no absolute path makes no file system call.
	asked = nil
	dropPaths(strings.Repeat("word and 'more' words\n", 500), false, fakeStat(&asked))
	if len(asked) != 0 {
		t.Fatalf("plain text: looked at %q", asked)
	}
}

func FuzzDropPaths(f *testing.F) {
	for _, s := range []string{
		"/a", `/a\ b '/c d' "/e"`, "file:///a%20b\r\nfile:///c", `"C:\a b" C:\c`, `\\server\share\x`,
		"'", `\`, "a\x00b", "/a\n/b\n", "file://host/a", "file://%zz", "",
	} {
		f.Add(s, false)
		f.Add(s, true)
	}
	f.Fuzz(func(t *testing.T, text string, win bool) {
		stat := func(p string) (int64, bool) {
			if !absDropPath(p, win) {
				t.Fatalf("looked at %q: not an absolute local path", p)
			}
			return 1, len(p)%3 != 0
		}
		got := dropPaths(text, win, stat)
		if len(got) > maxDropFiles {
			t.Fatalf("%d files", len(got))
		}
		for _, g := range got {
			if !absDropPath(g.path, win) || len(g.path)%3 == 0 {
				t.Fatalf("%q is no file of the test", g.path)
			}
		}
	})
}

// writeDrop writes a file for a drop and gives its path.
func writeDrop(t *testing.T, name string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte("data of "+name), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// asDropped writes a path as a terminal pastes a dropped file.
func asDropped(path string) string {
	if runtime.GOOS == "windows" {
		return `"` + path + `" `
	}
	return strings.NewReplacer(" ", `\ `, "(", `\(`, ")", `\)`).Replace(path) + " "
}

func (ta *testApp) paste(s string) { ta.msg(tea.PasteMsg{Content: s}) }

// compose opens the composer with the cursor in the text.
func (ta *testApp) compose() *ComposeScreen {
	ta.t.Helper()
	ta.key("c")
	s, ok := ta.a.top().(*ComposeScreen)
	if !ok {
		ta.t.Fatalf("no composer: %T, status %q", ta.a.top(), ta.a.status)
	}
	s.focus = len(s.visible())
	return s
}

func (ta *testApp) wantAttached(s *ComposeScreen, names ...string) {
	ta.t.Helper()
	var got []string
	for _, at := range s.attach {
		got = append(got, at.Name)
		if string(at.Data) != "data of "+at.Name {
			ta.t.Fatalf("attachment %q holds %q", at.Name, at.Data)
		}
	}
	if !slices.Equal(got, names) {
		ta.t.Fatalf("attached %q, want %q (status %q)", got, names, ta.a.status)
	}
}

// A file dropped on the composer: a question, then it is an attachment
// of the message that is sent.
func TestDropAttach(t *testing.T) {
	ta := newTestApp(t, "")
	s := ta.compose()
	text := s.body.Value()
	p := writeDrop(t, "My Report (1).pdf")

	ta.paste(asDropped(p))
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Label, `Attach "My Report (1).pdf"`) {
		t.Fatalf("no question for the drop: %+v, status %q", ta.a.prompt, ta.a.status)
	}
	ta.wantAttached(s)
	if s.body.Value() != text {
		t.Fatalf("the path went into the text: %q", s.body.Value())
	}
	ta.key("enter")
	if ta.a.prompt != nil {
		t.Fatalf("the question stays: %q", ta.a.prompt.Label)
	}
	ta.wantAttached(s, "My Report (1).pdf")
	ta.wantStatus("Attached My Report (1).pdf")
	if s.body.Value() != text {
		t.Fatalf("the text changed: %q", s.body.Value())
	}

	// The message that would go out has the file.
	d, err := s.build(ta.a)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := d.Build()
	if err != nil {
		t.Fatal(err)
	}
	got, err := msg.Parse(raw, msg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, part := range got.Attachments {
		if part.Filename == "My Report (1).pdf" && string(part.Body) == "data of My Report (1).pdf" {
			found = true
		}
	}
	if !found {
		t.Fatalf("the built message has no such attachment:\n%s", raw)
	}
}

// N puts the path into the text, as a paste did before; ^C does nothing.
func TestDropNoAndCancel(t *testing.T) {
	ta := newTestApp(t, "")
	s := ta.compose()
	text := s.body.Value()
	p := writeDrop(t, "a.txt")

	ta.paste(p)
	ta.key("esc")
	ta.wantAttached(s)
	if ta.a.prompt != nil || s.body.Value() != text {
		t.Fatalf("after cancel: prompt %v, text %q", ta.a.prompt, s.body.Value())
	}

	ta.paste(p)
	ta.key("n")
	ta.wantAttached(s)
	if ta.a.prompt != nil || !strings.Contains(s.body.Value(), p) {
		t.Fatalf("after n the text has no path: %q", s.body.Value())
	}
}

// Text that is not a file is text, as before: in the message text and in
// a header field.
func TestDropNotAFile(t *testing.T) {
	ta := newTestApp(t, "")
	s := ta.compose()
	dir := t.TempDir()
	for _, text := range []string{"hello there", filepath.Join(dir, "none.txt"), dir, "see " + writeDrop(t, "a.txt")} {
		ta.paste(text)
		if ta.a.prompt != nil {
			t.Fatalf("%q: a question %q", text, ta.a.prompt.Label)
		}
		if !strings.Contains(s.body.Value(), text) {
			t.Fatalf("%q is not in the text: %q", text, s.body.Value())
		}
	}
	ta.wantAttached(s)

	s.focus = 1 // To
	ta.paste("friend@neopine.example")
	if got := s.cur().edit.Value(); got != "friend@neopine.example" {
		t.Fatalf("To holds %q", got)
	}
	// A drop there asks too, and leaves the field alone.
	ta.paste(writeDrop(t, "b.txt"))
	ta.key("y")
	ta.wantAttached(s, "b.txt")
	if got := s.cur().edit.Value(); got != "friend@neopine.example" {
		t.Fatalf("To holds %q after the drop", got)
	}
}

// On the attachment line a drop needs no question.
func TestDropOnAttachLine(t *testing.T) {
	ta := newTestApp(t, "")
	s := ta.compose()
	for i, f := range s.visible() {
		if f.kind == hdrAttach {
			s.focus = i
		}
	}
	ta.paste(asDropped(writeDrop(t, "one.txt")) + asDropped(writeDrop(t, "two two.txt")))
	if ta.a.prompt != nil {
		t.Fatalf("a question on the attachment line: %q", ta.a.prompt.Label)
	}
	ta.wantAttached(s, "one.txt", "two two.txt")
	ta.wantStatus("Attached 2 files")
	// Other text does nothing there, as before.
	ta.paste("hello")
	ta.wantAttached(s, "one.txt", "two two.txt")
}

// ^J asks for a file: a drop there is the answer.
func TestDropInAttachPrompt(t *testing.T) {
	ta := newTestApp(t, "")
	s := ta.compose()
	s.focus = 1 // To: in the text ^J is Justify
	ta.key("ctrl+j")
	if ta.a.prompt == nil || ta.a.prompt.Input == nil {
		t.Fatal("^J did not ask")
	}
	ta.paste(asDropped(writeDrop(t, "in prompt.txt")))
	if ta.a.prompt != nil {
		t.Fatalf("the question stays: %q", ta.a.prompt.Input.Value())
	}
	ta.wantAttached(s, "in prompt.txt")

	// Text that is no file goes into the line.
	ta.key("ctrl+j")
	before := ta.a.prompt.Input.Value()
	ta.paste("notes.txt")
	if got := ta.a.prompt.Input.Value(); got != before+"notes.txt" {
		t.Fatalf("the line holds %q", got)
	}
	ta.key("esc")

	// A terminal with no paste mode types the path, quoted, after the
	// text that is there.
	if runtime.GOOS != "windows" {
		ta.key("ctrl+j")
		ta.typeText(asDropped(writeDrop(t, "typed file.txt")))
		ta.wantAttached(s, "in prompt.txt", "typed file.txt")
	}
}

// Some terminals paste each file of a drop alone: one question for all.
func TestDropMoreFiles(t *testing.T) {
	ta := newTestApp(t, "")
	s := ta.compose()
	ta.paste(asDropped(writeDrop(t, "1.txt")))
	ta.paste(asDropped(writeDrop(t, "2.txt")))
	ta.paste("some text") // not for a question
	ta.paste(writeDrop(t, "3.txt") + "\n" + writeDrop(t, "4.txt") + "\n")
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Label, "Attach 4 files") {
		t.Fatalf("question: %+v", ta.a.prompt)
	}
	ta.key("y")
	ta.wantAttached(s, "1.txt", "2.txt", "3.txt", "4.txt")
	ta.wantStatus("Attached 4 files")
}

// A paste while another question is up changes nothing.
func TestDropUnderQuestion(t *testing.T) {
	ta := newTestApp(t, "")
	s := ta.compose()
	s.focus = 1
	ta.paste("friend@neopine.example")
	s.focus = len(s.visible())
	text := s.body.Value()
	ta.key("ctrl+x")
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Label, "Send") {
		t.Fatalf("no send question: %+v, status %q", ta.a.prompt, ta.a.status)
	}
	q := ta.a.prompt
	ta.paste("more words")
	ta.paste(writeDrop(t, "late.txt"))
	if ta.a.prompt != q || s.body.Value() != text {
		t.Fatalf("the paste went through the question: text %q", s.body.Value())
	}
	ta.wantAttached(s)
	ta.key("n")
}

// A file that goes away before the answer: told, nothing attached.
func TestDropFileGone(t *testing.T) {
	ta := newTestApp(t, "")
	s := ta.compose()
	p, keep := writeDrop(t, "gone.txt"), writeDrop(t, "stays.txt")
	ta.paste(p + "\n" + keep)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	ta.key("y")
	ta.wantAttached(s, "stays.txt")
	if !ta.a.statusErr || !strings.Contains(ta.a.status, "Not attached") || !strings.Contains(ta.a.status, "Attached stays.txt") {
		t.Fatalf("status %q", ta.a.status)
	}
}

// A drop on another screen starts a message with the file.
func TestDropNewMessage(t *testing.T) {
	ta := newTestApp(t, "")
	p := writeDrop(t, "new.txt")

	ta.paste("only text") // nothing
	if ta.a.prompt != nil {
		t.Fatalf("text in the index asks %q", ta.a.prompt.Label)
	}
	ta.paste(p)
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Label, `New message with "new.txt"`) {
		t.Fatalf("question: %+v", ta.a.prompt)
	}
	ta.key("n")
	if _, ok := ta.a.top().(*ComposeScreen); ok || ta.a.prompt != nil {
		t.Fatal("n started a message")
	}
	ta.paste(p)
	ta.key("y")
	s, ok := ta.a.top().(*ComposeScreen)
	if !ok {
		t.Fatalf("no composer: %T, status %q", ta.a.top(), ta.a.status)
	}
	ta.wantAttached(s, "new.txt")
}

// The help is above the composer: the drop is for the message under it.
func TestDropWithScreenAbove(t *testing.T) {
	ta := newTestApp(t, "")
	s := ta.compose()
	ta.key("ctrl+g")
	if ta.a.top() == Screen(s) {
		t.Fatal("no help screen")
	}
	ta.paste(writeDrop(t, "under.txt"))
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Label, "Attach") {
		t.Fatalf("question: %+v", ta.a.prompt)
	}
	// N has no text field to paste into here.
	ta.key("n")
	ta.wantAttached(s)
	ta.paste(writeDrop(t, "under.txt"))
	ta.key("y")
	ta.wantAttached(s, "under.txt")
	if n := len(ta.a.stack); n < 2 || ta.a.stack[n-2] != Screen(s) {
		t.Fatal("a second composer")
	}
}

// A drop starts a message, and an interrupted one is continued: the
// files go with it.
func TestDropContinuesInterrupted(t *testing.T) {
	ta := newTestApp(t, "")
	if err := os.MkdirAll(interruptedDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	old := "From: you@neopine.example\r\nTo: friend@neopine.example\r\nSubject: old one\r\n\r\ntext\r\n"
	if err := os.WriteFile(filepath.Join(interruptedDir(), "20261221-000000-aaaaaaaa.eml"), []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	ta.paste(writeDrop(t, "with.txt"))
	ta.key("y")
	if ta.a.prompt == nil || !strings.Contains(ta.a.prompt.Label, "interrupted") {
		t.Fatalf("question: %+v", ta.a.prompt)
	}
	ta.key("y")
	s, ok := ta.a.top().(*ComposeScreen)
	if !ok {
		t.Fatalf("no composer: %T", ta.a.top())
	}
	if d, _ := s.build(ta.a); d == nil || d.Subject != "old one" {
		t.Fatalf("not the interrupted message: %+v", d)
	}
	ta.wantAttached(s, "with.txt")
}
