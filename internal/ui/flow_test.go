package ui

import (
	"fmt"
	"math/rand/v2"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/msg"
)

// flowEditor gives an editor with auto justify and a short line.
func flowEditor(text string, fill int) *Editor {
	e := NewEditor(text, fill)
	e.flow = true
	e.width, e.height = 200, 50
	return e
}

func (e *Editor) press(keys ...string) {
	for _, k := range keys {
		var m tea.KeyPressMsg
		switch k {
		case "enter":
			m = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "backspace":
			m = tea.KeyPressMsg{Code: tea.KeyBackspace}
		case "delete":
			m = tea.KeyPressMsg{Code: tea.KeyDelete}
		case "left":
			m = tea.KeyPressMsg{Code: tea.KeyLeft}
		case "right":
			m = tea.KeyPressMsg{Code: tea.KeyRight}
		case "up":
			m = tea.KeyPressMsg{Code: tea.KeyUp}
		case "down":
			m = tea.KeyPressMsg{Code: tea.KeyDown}
		case "home":
			m = tea.KeyPressMsg{Code: tea.KeyHome}
		case "end":
			m = tea.KeyPressMsg{Code: tea.KeyEnd}
		case "ctrl+home":
			m = tea.KeyPressMsg{Code: tea.KeyHome, Mod: tea.ModCtrl}
		case "ctrl+end":
			m = tea.KeyPressMsg{Code: tea.KeyEnd, Mod: tea.ModCtrl}
		case "space":
			m = tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
		default:
			if rest, ok := strings.CutPrefix(k, "ctrl+"); ok {
				m = tea.KeyPressMsg{Code: rune(rest[0]), Mod: tea.ModCtrl}
			} else {
				m = tea.KeyPressMsg{Code: []rune(k)[0], Text: k}
			}
		}
		e.HandleKey(m)
	}
}

// typeText presses the keys of a text; "\n" is Return.
func (e *Editor) typeText(text string) {
	for _, r := range text {
		switch r {
		case '\n':
			e.press("enter")
		case ' ':
			e.press("space")
		default:
			e.press(string(r))
		}
	}
}

// show gives the text with the line ends the editor made as "~" and the
// cursor as "|".
func (e *Editor) show() string {
	e.fixSoft()
	var b strings.Builder
	for i, l := range e.lines {
		s := string(l)
		if i == e.row {
			s = string(l[:e.col]) + "|" + string(l[e.col:])
		}
		b.WriteString(s)
		if e.soft[i] {
			b.WriteString("~")
		}
		if i < len(e.lines)-1 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

func wantShow(t *testing.T, what string, e *Editor, want string) {
	t.Helper()
	if got := e.show(); got != want {
		t.Fatalf("%s:\n%s\nwant:\n%s", what, got, want)
	}
}

func TestFlowLines(t *testing.T) {
	for _, c := range []struct {
		text string
		fill int
		want []string
	}{
		{"", 10, []string{""}},
		{"   ", 10, []string{"   "}},
		{"one two three", 20, []string{"one two three"}},
		{"one two three", 7, []string{"one two", "three"}},
		{"one two three", 8, []string{"one two", "three"}},
		{"one two three", 6, []string{"one", "two", "three"}},
		// A word longer than the line stands alone.
		{"a https://example.org/a/long/address b", 10, []string{"a", "https://example.org/a/long/address", "b"}},
		{"https://example.org/a/long/address", 10, []string{"https://example.org/a/long/address"}},
		// The last space is the line end; more spaces stay above.
		{"one two.  Three four", 9, []string{"one two. ", "Three", "four"}},
		// Spaces at the end do not make a line: the next word is not
		// there yet.
		{"one two ", 7, []string{"one two "}},
		{"one two   ", 7, []string{"one two   "}},
		{"one two x", 7, []string{"one two", "x"}},
		// Spaces at the start stay with the first word.
		{"  one two", 5, []string{"  one", "two"}},
		{"      one two", 5, []string{"      one", "two"}},
		// No line starts with ">" when another cut is there.
		{"if aaa > bbb then", 7, []string{"if", "aaa >", "bbb", "then"}},
		{"aa bb > cc", 6, []string{"aa", "bb >", "cc"}},
		{"aaaa >bbb", 6, []string{"aaaa", ">bbb"}},
		// Wide characters count two cells.
		{"日本語 日本語 日本", 13, []string{"日本語 日本語", "日本"}},
		{"日本語 日本語 日本", 12, []string{"日本語", "日本語 日本"}},
	} {
		t.Run(fmt.Sprintf("%q/%d", c.text, c.fill), func(t *testing.T) {
			r := []rune(c.text)
			var got []string
			for _, cut := range flowLines(r, c.fill) {
				got = append(got, string(r[cut[0]:cut[1]]))
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

// TestFlowTyping: the paragraph the user writes in is laid out again at
// each change, and the cursor stays at its place in the text.
func TestFlowTyping(t *testing.T) {
	e := flowEditor("", 20)
	e.typeText("The quick brown fox jumps over the lazy dog")
	wantShow(t, "typed", e, "The quick brown fox~\njumps over the lazy~\ndog|")

	// Text added at the start moves the words down, through all lines.
	e.press("ctrl+home")
	e.typeText("Today ")
	wantShow(t, "added at the start", e, "Today |The quick~\nbrown fox jumps over~\nthe lazy dog")

	// Text added in a line: the word that does not fit goes down, and
	// the cursor goes with the word it is in.
	e.press("end")
	e.typeText("estly")
	wantShow(t, "a word grows and still fits", e, "Today The quickestly|~\nbrown fox jumps over~\nthe lazy dog")
	e.typeText("x")
	wantShow(t, "a word grows at the end of a line", e, "Today The~\nquickestlyx| brown~\nfox jumps over the~\nlazy dog")

	// Text removed pulls the words back up.
	e.press("backspace", "backspace", "backspace", "backspace", "backspace", "backspace")
	wantShow(t, "the word is short again", e, "Today The quick|~\nbrown fox jumps over~\nthe lazy dog")
	e.press("ctrl+home")
	for range "Today " {
		e.press("delete")
	}
	wantShow(t, "removed at the start", e, "|The quick brown fox~\njumps over the lazy~\ndog")
}

// TestFlowSpaces: a space at the end of a full line makes no new line,
// and spaces are never lost.
func TestFlowSpaces(t *testing.T) {
	e := flowEditor("", 20)
	e.typeText("The quick brown foxes")
	wantShow(t, "full", e, "The quick brown~\nfoxes|")
	e = flowEditor("", 20)
	e.typeText("The quick brown fox ")
	wantShow(t, "a space after the last word that fits", e, "The quick brown fox |")
	e.typeText("j")
	wantShow(t, "the next word", e, "The quick brown fox~\nj|")
	e.press("backspace")
	wantShow(t, "the word is gone: back on the line above", e, "The quick brown fox |")

	e = flowEditor("", 20)
	e.typeText("The quick brown.  Fox jumps")
	wantShow(t, "two spaces after a full stop", e, "The quick brown. ~\nFox jumps|")
	e.press("up", "end")
	wantShow(t, "the end of the line above", e, "The quick brown. |~\nFox jumps")
	// The line end stands for a space: Delete at the end of the line
	// takes that space away, as in a word processor.
	e.press("delete")
	wantShow(t, "Delete at a soft line end", e, "The quick brown. |Fox~\njumps")
}

// TestFlowParagraphs: only the paragraph of the cursor changes. A line
// end the user made is never taken away.
func TestFlowParagraphs(t *testing.T) {
	e := flowEditor("", 20)
	e.typeText("Hi Bob,\nthe quick brown fox jumps over.\nThanks,\nAnn\n\nNext paragraph is here too.")
	wantShow(t, "typed", e, "Hi Bob,\nthe quick brown fox~\njumps over.\nThanks,\nAnn\n\nNext paragraph is~\nhere too.|")

	// Write in the second line: its paragraph is two lines. The
	// greeting above, "Thanks," below and the next paragraph stay.
	e.row, e.col = 1, 0
	e.typeText("Yesterday ")
	wantShow(t, "added", e, "Hi Bob,\nYesterday |the quick~\nbrown fox jumps~\nover.\nThanks,\nAnn\n\nNext paragraph is~\nhere too.")

	// Much text into the last line of a paragraph: the new lines come
	// before the next line of the user, which does not move up.
	e.row, e.col = 3, len(e.lines[3])
	e.typeText(" It ran far away from here.")
	wantShow(t, "added at the end of the paragraph", e, "Hi Bob,\nYesterday the quick~\nbrown fox jumps~\nover. It ran far~\naway from here.|\nThanks,\nAnn\n\nNext paragraph is~\nhere too.")

	// Remove text: nothing comes up from "Thanks,".
	for range " away from here." {
		e.press("backspace")
	}
	wantShow(t, "removed", e, "Hi Bob,\nYesterday the quick~\nbrown fox jumps~\nover. It ran far|\nThanks,\nAnn\n\nNext paragraph is~\nhere too.")
}

// TestFlowLoadedText: text that was not typed here (a quoted message, a
// signature, a paste) has only line ends of the user: a change in one
// line does not join it to the next.
func TestFlowLoadedText(t *testing.T) {
	e := flowEditor("A first line of the text\nand its second line\n\n-- \nAnn Example\nExample Corp", 30)
	e.press("end")
	e.typeText(" grows longer")
	wantShow(t, "a line of loaded text", e, "A first line of the text grows~\nlonger|\nand its second line\n\n-- \nAnn Example\nExample Corp")
	e.row, e.col = 5, len(e.lines[5])
	e.typeText(", a place of work with a long name")
	wantShow(t, "a line of the signature", e, "A first line of the text grows~\nlonger\nand its second line\n\n-- \nAnn Example, a place of work~\nwith a long name|\nExample Corp")

	// A paste: its lines stay as they are, also a long one.
	e = flowEditor("", 20)
	long := "a line that is much longer than twenty cells"
	e.Insert("first\n" + long + "\nlast")
	wantShow(t, "pasted", e, "first\n"+long+"\nlast|")
	// Removing text from a line that stands alone does not wrap it.
	e.row, e.col = 1, 6
	e.press("backspace")
	if len(e.lines) != 3 {
		t.Fatalf("Backspace wrapped a pasted line:\n%s", e.show())
	}
	// Writing in it does.
	e.typeText("x")
	wantShow(t, "typed in the pasted line", e, "first\na linx| that is much~\nlonger than twenty~\ncells\nlast")
}

// TestFlowQuoted: quoted text is never laid out again.
func TestFlowQuoted(t *testing.T) {
	e := flowEditor("> a quoted line of text\n> and one more", 20)
	e.press("end")
	e.typeText("!")
	if !strings.HasPrefix(e.show(), "> a quoted line of") || len(e.lines) != 3 || string(e.lines[2]) != "> and one more" {
		t.Fatalf("typed in a quoted line:\n%s", e.show())
	}
	for i, soft := range e.soft {
		if soft {
			t.Fatalf("line %d of quoted text has a soft line end", i)
		}
	}
}

// TestFlowReturn: Return makes a line end of the user.
func TestFlowReturn(t *testing.T) {
	text := "The quick brown fox jumps over the lazy dog"
	e := flowEditor("", 20)
	e.typeText(text)
	// In a line: two paragraphs; the second one closes up.
	e.row, e.col = 1, 6
	e.press("enter")
	wantShow(t, "Return in a line", e, "The quick brown fox~\njumps \n|over the lazy dog")

	// At the start of a line the editor made: an empty line comes
	// above, as in pico, and it parts the paragraph.
	e = flowEditor("", 20)
	e.typeText(text)
	e.row, e.col = 1, 0
	e.press("enter")
	wantShow(t, "Return at the start of a line", e, "The quick brown fox\n\n|jumps over the lazy~\ndog")
	// Backspace twice joins them again: once for the empty line, once
	// for the line end.
	e.press("backspace")
	wantShow(t, "the empty line is gone", e, "The quick brown fox\n|jumps over the lazy~\ndog")
	e.press("backspace")
	wantShow(t, "joined", e, "The quick brown~\nfox|jumps over the~\nlazy dog")

	// At the end of a line the editor made: an empty line below.
	e = flowEditor("", 20)
	e.typeText(text)
	e.row, e.col = 0, len(e.lines[0])
	e.press("enter")
	wantShow(t, "Return at the end of a line", e, "The quick brown fox\n|\njumps over the lazy~\ndog")
}

// TestFlowCut: ^K takes a line out and the paragraph closes; ^U at the
// same place puts it back as it was.
func TestFlowCut(t *testing.T) {
	e := flowEditor("", 20)
	e.typeText("The quick brown fox jumps over the lazy dog and more")
	before := "The quick brown fox~\njumps over the lazy~\ndog and more"
	e.row, e.col = 1, 3
	wantShow(t, "typed", e, strings.Replace(before, "jum", "jum|", 1))
	e.press("ctrl+k")
	wantShow(t, "^K", e, "The quick brown fox~\n|dog and more")
	e.press("ctrl+u")
	wantShow(t, "^U", e, "The quick brown fox~\njumps over the lazy~\n|dog and more")
	// At another place the lines are lines of their own.
	e.press("ctrl+home", "ctrl+k", "ctrl+k")
	wantShow(t, "two lines cut", e, "|dog and more")
	e.press("ctrl+end", "enter", "ctrl+u")
	wantShow(t, "put at the end", e, "dog and more\nThe quick brown fox~\njumps over the lazy\n|")
}

// TestFlowJustify: ^J joins the lines of a paragraph the user made, and
// the paragraph flows from then on.
func TestFlowJustify(t *testing.T) {
	e := flowEditor("The quick\nbrown fox jumps\nover the\nlazy dog\n\nnext", 20)
	e.press("ctrl+j")
	wantShow(t, "^J", e, "The quick brown fox~\njumps over the lazy~\ndog|\n\nnext")
	e.press("ctrl+home")
	e.typeText("So ")
	wantShow(t, "typed after ^J", e, "So |The quick brown~\nfox jumps over the~\nlazy dog\n\nnext")
}

// TestFlowOff: with auto justify off the editor is as before: a word
// that does not fit starts a new line, and nothing else moves.
func TestFlowOff(t *testing.T) {
	e := NewEditor("", 20)
	e.width, e.height = 200, 50
	e.typeText("The quick brown fox jumps over the lazy dog")
	wantShow(t, "typed", e, "The quick brown fox\njumps over the lazy\ndog|")
	e.press("ctrl+home")
	e.typeText("Today ")
	wantShow(t, "added at the start", e, "Today |The quick\nbrown\nfox\njumps over the lazy\ndog")
	if e.FlowMark() != "" {
		t.Fatal("a mark with auto justify off")
	}
}

// TestFlowMark: the line ends the editor made go into a draft and come
// back, only for the same text.
func TestFlowMark(t *testing.T) {
	e := flowEditor("", 20)
	e.typeText("The quick brown fox jumps over the lazy dog\n\nAnd a second paragraph of text.")
	mark := e.FlowMark()
	if mark == "" {
		t.Fatal("no mark")
	}
	want := e.show()
	again := flowEditor(e.Value()+"\n\n", 20) // a saved message can end with more empty lines
	again.row, again.col = e.row, e.col
	again.SetFlowMark(mark)
	wantShow(t, "the same text", again, want+"\n\n")

	for name, text := range map[string]string{
		"a changed word": strings.Replace(e.Value(), "quick", "quack", 1),
		"one line more":  "x\n" + e.Value(),
	} {
		other := flowEditor(text, 20)
		other.SetFlowMark(mark)
		for i, soft := range other.soft {
			if soft {
				t.Fatalf("%s: line %d has a soft line end", name, i)
			}
		}
	}
	for _, bad := range []string{"", "1", "2 6 00000000 AA", "1 x y z", "1 6 zzzzzzzz !!!!", mark + " more", strings.Repeat("A", 5000)} {
		other := flowEditor(e.Value(), 20)
		other.SetFlowMark(bad)
		for i, soft := range other.soft {
			if soft {
				t.Fatalf("the mark %q gave line %d a soft line end", bad, i)
			}
		}
	}
	// No mark for a text with no line end of the editor, or a long one.
	if m := flowEditor("one\ntwo", 20).FlowMark(); m != "" {
		t.Fatalf("a mark for loaded text: %q", m)
	}
	long := flowEditor(strings.Repeat("x\n", flowMarkLines+1), 20)
	long.soft[0] = true
	if m := long.FlowMark(); m != "" {
		t.Fatalf("a mark for %d lines", flowMarkLines+1)
	}
}

// TestFlowEdited: text that comes back from the spell checker has the
// same lines, so the paragraphs flow as before.
func TestFlowEdited(t *testing.T) {
	e := flowEditor("", 20)
	e.typeText("The quikc brown fox jumps over the lazy dog\n\nnext")
	e.SetEdited(strings.Replace(e.Value(), "quikc", "quick", 1))
	wantShow(t, "a word corrected", e, "|The quick brown fox~\njumps over the lazy~\ndog\n\nnext")
	e.SetEdited("all\nnew\ntext")
	wantShow(t, "another text", e, "|all\nnew\ntext")
}

// flat gives the text without spaces and line ends, and the place of
// the cursor in it: what no layout may change.
func (e *Editor) flat() ([]rune, int) {
	var b []rune
	at := 0
	for i, l := range e.lines {
		for j, r := range l {
			if i == e.row && j == e.col {
				at = len(b)
			}
			if r != ' ' {
				b = append(b, r)
			}
		}
		if i == e.row && e.col >= len(l) {
			at = len(b)
		}
	}
	return b, at
}

func noSpace(s string) []rune {
	return []rune(strings.NewReplacer(" ", "", "\n", "").Replace(s))
}

// put gives the characters with more of them at a place.
func put(text []rune, at int, more []rune) []rune {
	return append(append(append([]rune{}, text[:at]...), more...), text[at:]...)
}

// take gives the characters without n of them at a place.
func take(text []rune, at, n int) []rune {
	return append(append([]rune{}, text[:at]...), text[at+n:]...)
}

// checkEditor: the things that are true after every key.
func checkEditor(t *testing.T, e *Editor, what string) {
	t.Helper()
	if len(e.lines) == 0 || len(e.soft) != len(e.lines) || e.soft[len(e.soft)-1] {
		t.Fatalf("%s: %d lines, %d line ends, the last one soft: %v", what, len(e.lines), len(e.soft), len(e.soft) > 0 && e.soft[len(e.soft)-1])
	}
	if e.row < 0 || e.row >= len(e.lines) || e.col < 0 || e.col > len(e.lines[e.row]) {
		t.Fatalf("%s: the cursor is at %d,%d:\n%s", what, e.row, e.col, e.Value())
	}
	if !e.flow {
		for i, soft := range e.soft {
			if soft {
				t.Fatalf("%s: auto justify is off, and line %d has a soft line end", what, i)
			}
		}
	}
}

// checkRun: the paragraph of the cursor is laid out: each line fits, or
// is one word.
func checkRun(t *testing.T, e *Editor, what string) {
	t.Helper()
	first, last := e.run(e.row)
	if msg.QuoteDepth(string(e.lines[first])) > 0 {
		return
	}
	for i := first; i <= last; i++ {
		l := trimSpaces(e.lines[i])
		if runesWidth(l) > e.fill && strings.Contains(strings.TrimLeft(string(l), " "), " ") {
			t.Fatalf("%s: line %d is %d cells wide (fill column %d):\n%s", what, i, runesWidth(l), e.fill, e.show())
		}
		if i > first && len(e.lines[i]) == 0 {
			t.Fatalf("%s: line %d of a paragraph is empty:\n%s", what, i, e.show())
		}
	}
}

// editorStep does one random thing to the editor and checks that the
// letters of the text, and the letter at the cursor, are what that
// thing must give.
func editorStep(t *testing.T, e *Editor, r *rand.Rand, log *[]string) {
	t.Helper()
	text, at := e.flat()
	wantText, wantAt, moved := text, at, false
	// In quoted text a key wraps the line as pico does, and no more.
	first, _ := e.run(e.row)
	quoted := msg.QuoteDepth(string(e.lines[first])) > 0
	words := []string{"a", "to", "the", "word", "quick", "paragraph", "https://example.org/a/long/address", "日本語", "é", "x>y", ">"}
	var what string
	switch n := r.IntN(100); {
	case n < 38:
		w := words[r.IntN(len(words))]
		c := []rune(w)[r.IntN(len([]rune(w)))]
		what = "type " + string(c)
		e.press(string(c))
		wantText, wantAt = put(text, at, []rune{c}), at+1
	case n < 52:
		what = "space"
		e.press("space")
	case n < 58:
		what = "enter"
		e.press("enter")
	case n < 72:
		what = "backspace"
		if e.col > 0 && e.lines[e.row][e.col-1] != ' ' {
			wantText, wantAt = take(text, at-1, 1), at-1
		}
		e.press("backspace")
	case n < 80:
		what = "delete"
		if e.col < len(e.lines[e.row]) && e.lines[e.row][e.col] != ' ' {
			wantText = take(text, at, 1)
		}
		e.press("delete")
	case n < 90:
		k := []string{"left", "right", "up", "down", "home", "end", "ctrl+home", "ctrl+end"}[r.IntN(8)]
		what = k
		e.press(k)
		moved = true
	case n < 93:
		what = "^K"
		start := 0
		for _, l := range e.lines[:e.row] {
			start += len(noSpace(string(l)))
		}
		wantText = take(text, start, len(noSpace(string(e.lines[e.row]))))
		e.press("ctrl+k")
		moved = true
	case n < 95:
		what = "^U"
		start := 0
		for _, l := range e.lines[:e.row] {
			start += len(noSpace(string(l)))
		}
		wantText = put(text, start, noSpace(strings.Join(e.cut, "")))
		e.press("ctrl+u")
		moved = true
	case n < 97:
		what = "^J"
		if strings.Contains(e.Value(), ">") {
			return // ^J changes the marks of quoted text
		}
		e.press("ctrl+j")
		moved = true
	default:
		paste := []string{"pasted words here", "two\nlines", "a long line that is pasted and has more cells than the fill column", "\n"}[r.IntN(4)]
		what = fmt.Sprintf("paste %q", paste)
		e.Insert(paste)
		wantText, wantAt = put(text, at, noSpace(paste)), at+len(noSpace(paste))
	}
	*log = append(*log, what)
	if len(*log) > 12 {
		*log = (*log)[1:]
	}
	checkEditor(t, e, what)
	got, gotAt := e.flat()
	if string(got) != string(wantText) {
		t.Fatalf("after %q the letters are\n%q\nwant\n%q\nlast keys: %q\n%s", what, string(got), string(wantText), *log, e.show())
	}
	if !moved && gotAt != wantAt {
		t.Fatalf("after %q the cursor is at letter %d, want %d\nlast keys: %q\n%s", what, gotAt, wantAt, *log, e.show())
	}
	if e.flow && !quoted && strings.HasPrefix(what, "type") {
		checkRun(t, e, what)
	}
}

// TestFlowRandomKeys: random keys in an editor with and without auto
// justify. No letter is lost, none is added, their order stays, and the
// cursor stays at its letter.
func TestFlowRandomKeys(t *testing.T) {
	seeds := uint64(60)
	if n, err := strconv.ParseUint(os.Getenv("NEOPINE_FLOW_SEEDS"), 10, 32); err == nil && n > 0 {
		seeds = n // a long run
	}
	for seed := uint64(1); seed <= seeds; seed++ {
		r := rand.New(rand.NewPCG(seed, 7))
		e := NewEditor("", 12+r.IntN(30))
		e.flow = seed%4 != 0
		e.width, e.height = 20+r.IntN(80), 5+r.IntN(20)
		if seed%3 == 0 {
			e.SetValue("Hi Bob,\nsome text that was here before, in one long line of the user\n> quoted text\n> more of it\n\n-- \nAnn")
		}
		var log []string
		for i := 0; i < 1500; i++ {
			editorStep(t, e, r, &log)
			if t.Failed() {
				return
			}
		}
		// The screen can draw it, and the mark of a draft gives the
		// same line ends back.
		e.Render(NewTheme("modern", config.General{}, nil), e.width, e.height)
		if mark := e.FlowMark(); mark != "" {
			again := flowEditor(e.Value(), e.fill)
			again.SetFlowMark(mark)
			again.checkSoft()
			e.checkSoft()
			if !reflect.DeepEqual(again.soft, e.soft) {
				t.Fatalf("seed %d: the mark gave other line ends", seed)
			}
		}
	}
}

// FuzzReflow: a new layout of any paragraph keeps every character, the
// place of the cursor, and the lines of the user.
func FuzzReflow(f *testing.F) {
	f.Add("The quick brown fox jumps over the lazy dog", uint8(20), uint16(7), uint64(0b101))
	f.Add("a  b   c\n\n> q\n日本語 日本語 x\n  lead", uint8(12), uint16(3), uint64(0xffff))
	f.Add(" \n \n>\n", uint8(11), uint16(0), uint64(3))
	f.Fuzz(func(t *testing.T, text string, fill uint8, cur uint16, softBits uint64) {
		if len(text) > 4000 {
			return
		}
		e := flowEditor(text, int(fill))
		for i := range e.soft {
			e.soft[i] = softBits&(1<<(i%64)) != 0
		}
		e.fixSoft()
		e.row = int(cur) % len(e.lines)
		e.col = int(cur/7) % (len(e.lines[e.row]) + 1)
		first, last := e.run(e.row)
		// The paragraph as one line, and the lines around it.
		join := func(first, last int) (string, int) {
			var b []rune
			at := 0
			for i := first; i <= last; i++ {
				if i > first {
					b = append(b, ' ')
				}
				if i == e.row {
					at = len(b) + e.col
				}
				b = append(b, e.lines[i]...)
			}
			return string(b), at
		}
		before, at := join(first, last)
		var above, below []string
		for _, l := range e.lines[:first] {
			above = append(above, string(l))
		}
		for _, l := range e.lines[last+1:] {
			below = append(below, string(l))
		}
		tail := e.soft[last]
		did := e.reflow()
		checkEditor(t, e, "reflow")
		nfirst, nlast := e.run(e.row)
		if nfirst != first {
			t.Fatalf("the paragraph starts at line %d, was %d", nfirst, first)
		}
		after, nat := join(nfirst, nlast)
		if after != before || nat != at {
			t.Fatalf("the paragraph is %q with the cursor at %d, was %q at %d", after, nat, before, at)
		}
		if e.soft[nlast] != tail && nlast < len(e.lines)-1 {
			t.Fatalf("the line end after the paragraph changed")
		}
		var nabove, nbelow []string
		for _, l := range e.lines[:nfirst] {
			nabove = append(nabove, string(l))
		}
		for _, l := range e.lines[nlast+1:] {
			nbelow = append(nbelow, string(l))
		}
		if !reflect.DeepEqual(above, nabove) || !reflect.DeepEqual(below, nbelow) {
			t.Fatalf("lines outside of the paragraph changed")
		}
		if did && e.fill > 10 {
			checkRun(t, e, "reflow")
		}
	})
}

// TestFlowDraft: a postponed message that is opened again flows as
// before, and the header that says how is never sent.
func TestFlowDraft(t *testing.T) {
	ta := newTestAppWith(t, "fill_column = 30\n", demoAccount, 5*time.Second)
	a := ta.a
	s := ta.compose()
	if !s.body.flow {
		t.Fatal("auto justify is not on in the composer")
	}
	s.fields[1].edit.Set("friend@neopine.example")
	for _, f := range s.fields {
		if f.name == "Subject" {
			f.edit.Set("A draft that flows")
		}
	}
	s.body.SetValue("")
	s.body.typeText("The quick brown fox jumps over the lazy dog and runs away.\nA line of its own.")
	want := s.body.show()
	if !strings.Contains(want, "~") {
		t.Fatalf("the text has no line end of the editor:\n%s", want)
	}
	ta.key("ctrl+o")
	if _, ok := a.top().(*ComposeScreen); ok {
		t.Fatalf("still in the composer: %q", a.status)
	}
	ta.open("Drafts")
	uid := ta.subjectAt("A draft that flows")
	m, err := ta.ac.Store.Fetch(t.Context(), "Drafts", uid)
	if err != nil || !strings.Contains(string(m.Raw), flowHeader+": 1 ") {
		t.Fatalf("the draft has no %s line: %v", flowHeader, err)
	}
	ta.key("enter")
	s, ok := a.top().(*ComposeScreen)
	if !ok {
		t.Fatalf("Return on the draft: %T, %q", a.top(), a.status)
	}
	s.body.row, s.body.col = 2, len(s.body.lines[2])
	lines := strings.Split(want, "\n")
	if got := strings.Split(s.body.show(), "\n"); !reflect.DeepEqual(got[:2], lines[:2]) {
		t.Fatalf("the draft opened as\n%s\nwant\n%s", s.body.show(), want)
	}
	// It flows: text at the start moves the words of the paragraph, and
	// the line of its own stays.
	s.body.row, s.body.col = 0, 0
	s.body.typeText("Today ")
	if got := s.body.show(); !strings.HasPrefix(got, "Today |The quick brown fox~\njumps over the lazy dog and~\nruns away.\nA line of its own.") {
		t.Fatalf("typed in the draft:\n%s", got)
	}
	// What is sent has no line of NeoPine's own.
	d, err := s.build(a)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := d.Build()
	if err != nil || strings.Contains(string(raw), "X-Neopine") {
		t.Fatalf("the message to send has a line of NeoPine's own: %v", err)
	}
}

// TestFlowOption: auto_justify = false gives the composer of before.
func TestFlowOption(t *testing.T) {
	ta := newTestAppWith(t, "auto_justify = false\n", demoAccount, 5*time.Second)
	if s := ta.compose(); s.body.flow {
		t.Fatal("auto_justify = false: the composer flows")
	}
	found := false
	for _, o := range options {
		found = found || o.name == "auto-justify"
	}
	if !found || !strings.Contains(helpCompose, "Auto justify") {
		t.Fatal("Setup or the help does not have auto justify")
	}
}
