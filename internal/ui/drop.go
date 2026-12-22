package ui

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/msg"
)

// A file dropped on the terminal window.
//
// The terminal gives a drop to the program as a paste of the path of the
// file. Each terminal writes the path in its own way:
//
//	/Users/me/My\ File.pdf          Terminal, iTerm2, Ghostty, WezTerm
//	'/home/me/My File.pdf'          GNOME Terminal (VTE), Konsole, foot
//	/home/me/My File.pdf            Alacritty; kitty (one path on a line)
//	"C:\Users\me\My File.pdf"       Windows Terminal
//	file:///home/me/My%20File.pdf   some others
//
// A paste does not say where it came from. So the text decides: it is a
// drop only when it is nothing but absolute paths of files that exist.
// And NeoPine asks before it attaches: text from the clipboard can be a
// path too, and a file the user did not mean must not go into a mail.

const (
	maxDropText  = 32 << 10 // a longer paste is text
	maxDropFiles = 100
)

// dropFile is one file of a drop.
type dropFile struct {
	path string
	size int64
}

// dropPaths gives the files that a pasted text names, or nil when the
// text is not a drop. win: the paths are Windows paths. stat says whether
// a path is a file, and its size.
func dropPaths(text string, win bool, stat func(string) (int64, bool)) []dropFile {
	if len(text) > maxDropText || !utf8.ValidString(text) {
		return nil
	}
	text = strings.Trim(text, " \t\r\n")
	if text == "" {
		return nil
	}
	for _, r := range text {
		if (r < ' ' && r != '\t' && r != '\r' && r != '\n') || r == 0x7f {
			return nil
		}
	}
	all := func(items []string) []dropFile {
		if len(items) == 0 || len(items) > maxDropFiles {
			return nil
		}
		out := make([]dropFile, 0, len(items))
		for _, it := range items {
			p := dropPath(it, win)
			if p == "" {
				return nil
			}
			size, ok := stat(p)
			if !ok {
				return nil
			}
			out = append(out, dropFile{path: p, size: size})
		}
		return out
	}
	// The text as it is: one path, spaces and all.
	if !strings.ContainsAny(text, "\r\n") {
		if fs := all([]string{text}); fs != nil {
			return fs
		}
	}
	// One path on each line.
	var lines []string
	for _, l := range strings.FieldsFunc(text, func(r rune) bool { return r == '\r' || r == '\n' }) {
		if l = strings.Trim(l, " \t"); l != "" {
			lines = append(lines, l)
		}
	}
	if len(lines) > 1 {
		if fs := all(lines); fs != nil {
			return fs
		}
	}
	// Words as a shell reads them: quotes and backslashes.
	if words, ok := shellWords(text, win); ok {
		return all(words)
	}
	return nil
}

// dropPath is the absolute path that one item of a drop names, or "".
func dropPath(s string, win bool) string {
	if len(s) > 7 && strings.EqualFold(s[:7], "file://") {
		u, err := url.Parse(s)
		if err != nil || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
			return ""
		}
		if u.Host != "" && !strings.EqualFold(u.Host, "localhost") {
			return "" // a file of another computer
		}
		s = u.Path
		if win {
			s = strings.ReplaceAll(strings.TrimPrefix(s, "/"), "/", `\`)
		}
	}
	if !absDropPath(s, win) {
		return ""
	}
	return s
}

// absDropPath says that s is an absolute path of this computer. A drop
// always gives one; a path that is not absolute is text.
//
// No Windows network path (\\server\share): to look at one makes Windows
// log in to that server, and pasted text can name any server.
func absDropPath(s string, win bool) bool {
	if !win {
		return len(s) > 1 && s[0] == '/'
	}
	if len(s) < 4 || s[1] != ':' || (s[2] != '\\' && s[2] != '/') {
		return false
	}
	c := s[0] | 0x20
	return c >= 'a' && c <= 'z'
}

// shellWords splits s as a shell does: white space divides, quotes keep
// together, and (not on Windows, where it divides paths) a backslash
// takes the next character as it is. ok is false for a quote that does
// not end.
func shellWords(s string, win bool) (words []string, ok bool) {
	var b strings.Builder
	in := false // a word has begun
	var quote rune
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case quote == '\'':
			if r == '\'' {
				quote = 0
			} else {
				b.WriteRune(r)
			}
		case quote == '"':
			switch {
			case r == '"':
				quote = 0
			case r == '\\' && !win && i+1 < len(rs) && strings.ContainsRune("\"\\$`", rs[i+1]):
				i++
				b.WriteRune(rs[i])
			default:
				b.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == '\\' && !win:
			if i+1 >= len(rs) {
				return nil, false
			}
			i++
			b.WriteRune(rs[i])
			in = true
		case r == ' ' || r == '\t' || r == '\r' || r == '\n':
			if in {
				words = append(words, b.String())
				b.Reset()
				in = false
			}
		default:
			b.WriteRune(r)
			in = true
		}
	}
	if quote != 0 {
		return nil, false
	}
	if in {
		words = append(words, b.String())
	}
	return words, true
}

// statFile says that path is a file that can be attached (not a folder, a
// pipe or a device), and gives its size.
func statFile(path string) (int64, bool) {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() {
		return 0, false
	}
	return fi.Size(), true
}

// droppedFiles gives the files of a paste that is a drop, else nil.
func droppedFiles(text string) []dropFile {
	return dropPaths(text, runtime.GOOS == "windows", statFile)
}

// composer is the message the user writes: the composer nearest to the
// top of the stack (the address book or the help can be above it).
func (a *App) composer() *ComposeScreen {
	for i := len(a.stack) - 1; i >= 0; i-- {
		if s, ok := a.stack[i].(*ComposeScreen); ok {
			return s
		}
	}
	return nil
}

// pasted handles a paste that no question took. A drop of files goes to
// the message the user writes, or starts a message; other text goes to
// the screen.
func (a *App) pasted(m tea.PasteMsg) tea.Cmd {
	files := droppedFiles(m.Content)
	if len(files) == 0 {
		return a.top().Update(a, m)
	}
	s := a.composer()
	if s != nil && s == a.top() {
		if f := s.cur(); f != nil && f.kind == hdrAttach {
			// On the attachment line the user says what the drop is for.
			s.attachFiles(a, files)
			return nil
		}
	}
	a.askDrop(s, files, m.Content)
	return nil
}

// askDrop asks before the files of a drop are attached to s, or (s is
// nil) before a new message starts with them. More drops while the
// question is up join it: some terminals paste each file alone.
func (a *App) askDrop(s *ComposeScreen, files []dropFile, text string) {
	texts := []string{text}
	asText := s != nil && s == a.top() // N can put the path into the message
	p := &Prompt{Default: "y"}
	p.Label = dropQuestion(s == nil, files)
	p.Choices = []Key{K("Y", "Attach"), K("N", "No")}
	if asText {
		p.Choices[1] = K("N", "Paste path")
	}
	if s == nil {
		p.Choices[0] = K("Y", "Yes")
	}
	p.OnPaste = func(a *App, more string) (tea.Cmd, bool) {
		fs := droppedFiles(more)
		if len(fs) == 0 || len(files)+len(fs) > maxDropFiles {
			return nil, true // not a file: a question takes no text
		}
		files = append(files, fs...)
		texts = append(texts, more)
		p.Label = dropQuestion(s == nil, files)
		return nil, true
	}
	p.Done = func(a *App, v string, ok bool) tea.Cmd {
		switch {
		case !ok:
			a.Status("Cancelled")
		case v == "y" && s == nil:
			return a.composeWith(files)
		case v == "y":
			if !a.inStack(s) {
				a.Error("The message is not open any more: nothing attached")
				return nil
			}
			s.attachFiles(a, files)
		case asText && a.top() == s:
			for _, t := range texts {
				s.pasteText(t)
			}
		default:
			a.Status("Cancelled")
		}
		return nil
	}
	a.prompt = p
}

// dropQuestion is the text of the question for these files.
func dropQuestion(newMessage bool, files []dropFile) string {
	var total int64
	for _, f := range files {
		total += f.size
	}
	what := fmt.Sprintf("%q (%s)", filepath.Base(files[0].path), fileSize(total))
	if len(files) > 1 {
		what = fmt.Sprintf("%d files (%s)", len(files), fileSize(total))
	}
	if newMessage {
		return "New message with " + what + " attached?"
	}
	return "Attach " + what + "?"
}

// fileSize is a size for a sentence: humanSize gives a bare number for a
// small file.
func fileSize(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d bytes", n)
	}
	return humanSize(n)
}

func (a *App) inStack(s Screen) bool {
	for _, sc := range a.stack {
		if sc == s {
			return true
		}
	}
	return false
}

// loadFiles reads the files. Those that cannot be read are told in bad.
func loadFiles(files []dropFile) (ats []msg.Attachment, bad []string) {
	for _, f := range files {
		at, err := msg.LoadAttachment(f.path)
		if err != nil {
			bad = append(bad, err.Error())
			continue
		}
		ats = append(ats, at)
	}
	return ats, bad
}

// attachedStatus tells what was attached and what was not.
func (a *App) attachedStatus(ats []msg.Attachment, bad []string) {
	var total int64
	for _, at := range ats {
		total += int64(len(at.Data))
	}
	done := ""
	switch len(ats) {
	case 0:
	case 1:
		done = fmt.Sprintf("Attached %s (%s)", ats[0].Name, fileSize(total))
	default:
		done = fmt.Sprintf("Attached %d files (%s)", len(ats), fileSize(total))
	}
	if len(bad) == 0 {
		a.Status("%s", done)
		return
	}
	if done != "" {
		done = ". " + done
	}
	a.Error("Not attached: %s%s", strings.Join(bad, "; "), done)
}

// attachFiles adds the files to the message.
func (s *ComposeScreen) attachFiles(a *App, files []dropFile) {
	if s.sending {
		a.Error("The message is on its way: nothing attached")
		return
	}
	ats, bad := loadFiles(files)
	s.attach = append(s.attach, ats...)
	a.attachedStatus(ats, bad)
}

// composeWith starts a new message with the files attached.
func (a *App) composeWith(files []dropFile) tea.Cmd {
	ats, bad := loadFiles(files)
	a.attachedStatus(ats, bad)
	if len(ats) == 0 {
		return nil
	}
	return a.composeNew(&msg.Draft{Attachments: ats})
}

// dropInPrompt is for the "File to attach" question: a file dropped
// there is attached at once, and the question ends.
func (s *ComposeScreen) dropInPrompt(a *App, text string) (tea.Cmd, bool) {
	files := droppedFiles(text)
	if len(files) == 0 {
		return nil, false
	}
	a.prompt = nil
	s.attachFiles(a, files)
	return nil, true
}

// typedDrop reads the text of the "File to attach" question as a drop: a
// terminal with no paste mode types the path of a dropped file, in its
// own quoting, after the text that was there (initial).
func typedDrop(v, initial string) []dropFile {
	if fs := droppedFiles(v); len(fs) > 0 {
		return fs
	}
	if rest, ok := strings.CutPrefix(v, initial); ok && initial != "" {
		return droppedFiles(rest)
	}
	return nil
}
