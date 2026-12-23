package ui

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/spell"
)

// fakeSpell stands in for the spell checker program: it starts nothing,
// does not know the words of bad, and records what it was asked.
type fakeSpell struct {
	mu    sync.Mutex
	bad   map[string]bool
	texts []string      // one for each question
	langs []string      // one for each time NeoPine looked for a checker
	err   error         // the checker fails
	none  bool          // the computer has no checker
	gate  chan struct{} // not nil: a question waits for it
}

func (f *fakeSpell) find(lang string) (spellFunc, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.langs = append(f.langs, lang)
	if f.none {
		return nil, nil
	}
	if lang == "no such" {
		return nil, errors.New(`"no such" is not the name of a dictionary`)
	}
	return f.ask, nil
}

func (f *fakeSpell) ask(_ context.Context, text string) ([]string, error) {
	f.mu.Lock()
	gate := f.gate
	f.texts = append(f.texts, text)
	err := f.err
	f.mu.Unlock()
	if gate != nil {
		<-gate
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range strings.Split(text, "\n") {
		l := []rune(line)
		for _, sp := range spell.Words(l) {
			if w := string(l[sp.Start:sp.End]); f.bad[w] {
				out = append(out, w)
			}
		}
	}
	return out, nil
}

func (f *fakeSpell) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.texts...)
}

// spellApp gives the composer of a test App with the fake checker, the
// cursor in the text. The test gives the ticks itself (no timers).
func spellApp(t *testing.T, general string, bad ...string) (*testApp, *ComposeScreen, *fakeSpell) {
	t.Helper()
	ta := newTestAppWith(t, general, demoAccount, 5*time.Second)
	f := &fakeSpell{bad: map[string]bool{}}
	for _, w := range bad {
		f.bad[w] = true
	}
	ta.a.spellFind = f.find
	return ta, ta.compose(), f
}

// write puts text into the message, as a paste does.
func (ta *testApp) write(text string) { ta.msg(tea.PasteMsg{Content: text}) }

// spellTick is the timer of the spell check: the text rested.
func (ta *testApp) spellTick(s *ComposeScreen) { ta.msg(spellTickMsg{s, s.sp.seq}) }

// marked gives the words the composer shows as misspelled, line by line.
func marked(s *ComposeScreen) []string {
	var out []string
	skip := spellSkip(s.body.lines)
	for i, l := range s.body.lines {
		for _, sp := range s.body.misspelled(i, skip) {
			out = append(out, string(l[sp.Start:sp.End]))
		}
	}
	return out
}

func wantWords(t *testing.T, what string, got []string, want ...string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s: %q, want %q", what, got, want)
	}
}

// TestSpellMarks: the words the checker does not know are marked after
// the text rested, with no key. A word is asked about once.
func TestSpellMarks(t *testing.T) {
	ta, s, f := spellApp(t, "", "recieve", "teh", "wrod")
	a := ta.a
	if s.sp.seq != 0 || len(f.asked()) != 0 {
		t.Fatalf("an empty message: tick %d, %d questions", s.sp.seq, len(f.asked()))
	}
	ta.write("I recieve teh mail.")
	if s.sp.seq == 0 || s.sp.want == "" {
		t.Fatal("new words started no wait")
	}
	if len(f.asked()) != 0 || len(marked(s)) != 0 {
		t.Fatalf("before the text rested: %q asked, %q marked", f.asked(), marked(s))
	}
	// A timer of an older text does nothing.
	ta.msg(spellTickMsg{s, s.sp.seq - 1})
	if len(f.asked()) != 0 {
		t.Fatal("an old timer asked the checker")
	}
	ta.spellTick(s)
	wantWords(t, "asked", f.asked(), "I recieve teh mail.\n")
	wantWords(t, "marked", marked(s), "recieve", "teh")
	if a.statusErr {
		t.Fatalf("status %q", a.status)
	}

	// The screen shows them in the style of misspelled words.
	bad := a.th.Misspelled.Render("recieve")
	if bad == "recieve" {
		t.Fatal("the style of misspelled words changes nothing")
	}
	view := strings.Join(s.View(a, 100, 20), "\n")
	if !strings.Contains(view, "I "+bad+" "+a.th.Misspelled.Render("teh")+" mail.") {
		t.Fatalf("the screen:\n%q", view)
	}

	// No new word: no question. The same wrong word again is marked at
	// once, also in a new place.
	seq := s.sp.seq
	ta.key("enter")
	ta.write("teh mail I recieve")
	if s.sp.seq != seq || s.sp.want != "" {
		t.Fatal("known words started a wait")
	}
	wantWords(t, "marked", marked(s), "recieve", "teh", "teh", "recieve")
	// A new word: only its line goes to the checker.
	ta.key("enter")
	ta.write("a wrod")
	ta.spellTick(s)
	wantWords(t, "asked", f.asked(), "I recieve teh mail.\n", "a wrod\n")
	wantWords(t, "marked", marked(s), "recieve", "teh", "teh", "recieve", "wrod")

	// The user corrects a word: its mark goes with it, at once.
	s.body.SetValue("I receive teh mail.")
	ta.msg(nil)
	wantWords(t, "marked", marked(s), "teh")
}

// TestSpellTyping: each key starts the wait again, so a word is not
// judged while its letters come.
func TestSpellTyping(t *testing.T) {
	ta, s, f := spellApp(t, "", "wro", "wrod")
	last := 0
	for _, k := range []string{"w", "r", "o", "d"} {
		ta.key(k)
		if s.sp.seq <= last {
			t.Fatalf("the key %q started no new wait", k)
		}
		ta.msg(spellTickMsg{s, last}) // the timer of the key before
		last = s.sp.seq
	}
	if len(f.asked()) != 0 {
		t.Fatalf("asked while the user typed: %q", f.asked())
	}
	ta.spellTick(s)
	wantWords(t, "asked", f.asked(), "wrod\n")
	wantWords(t, "marked", marked(s), "wrod")
}

// TestSpellTimer: with timers, new words give a timer that comes back
// with the tick of the text.
func TestSpellTimer(t *testing.T) {
	ta, s, _ := spellApp(t, "", "wrod")
	ta.a.noTimers = false
	s.body.Insert("a wrod")
	cmd := s.spellLater(ta.a)
	if cmd == nil {
		t.Fatal("no timer")
	}
	start := time.Now()
	m, ok := cmd().(spellTickMsg)
	if !ok || m.s != s || m.seq != s.sp.seq {
		t.Fatalf("the timer gave %+v", m)
	}
	if d := time.Since(start); d < spellDelay/2 {
		t.Fatalf("the timer took %v", d)
	}
	if s.spellLater(ta.a) != nil {
		t.Fatal("a second timer for the same words")
	}
}

// TestSpellSkip: only the words of the user are checked.
func TestSpellSkip(t *testing.T) {
	text := []string{
		"my wrod",               // 0 checked
		"",                      // 1
		"-- ",                   // 2 signature
		"Ann Exmaple",           // 3
		"Exmaple Corp",          // 4
		"",                      // 5
		"after teh signature",   // 6 checked
		"On Monday, Bob wroet:", // 7 names the writer
		"",                      // 8
		"> quoted wrod",         // 9
		">> deeper wrod",        // 10
		"between teh quotes",    // 11 checked
		"  > quoted wrod",       // 12
		"a line with a colon:",  // 13 checked: no quote follows
		"text",                  // 14 checked
		"---------- Forwarded message ----------", // 15
		"From: Carl Exmaple",                      // 16
		"",                                        // 17
		"forwarded wrod",                          // 18
		"-- ",                                     // 19
		"Ann",                                     // 20
	}
	var lines [][]rune
	for _, l := range text {
		lines = append(lines, []rune(l))
	}
	var checked []int
	for i, skip := range spellSkip(lines) {
		if !skip && strings.TrimSpace(text[i]) != "" {
			checked = append(checked, i)
		}
	}
	if want := []int{0, 6, 11, 13, 14}; !reflect.DeepEqual(checked, want) {
		t.Fatalf("checked lines %v, want %v", checked, want)
	}
	if got := spellSkip(nil); len(got) != 0 {
		t.Fatalf("no lines: %v", got)
	}

	// In the composer: the other lines do not go to the checker, and a
	// word that is wrong in the user's text has no mark in them.
	ta, s, f := spellApp(t, "", "wrod", "teh", "wroet", "Exmaple")
	s.body.SetValue(strings.Join(text, "\n"))
	ta.msg(nil)
	ta.spellTick(s)
	wantWords(t, "asked", f.asked(), "my wrod\nafter teh signature\nbetween teh quotes\na line with a colon:\ntext\n")
	wantWords(t, "marked", marked(s), "wrod", "teh", "teh")
	view := strings.Join(s.View(ta.a, 100, 40), "\n")
	if n := strings.Count(view, ta.a.th.Misspelled.Render("wrod")); n != 1 {
		t.Fatalf("the screen marks wrod %d times", n)
	}
}

// TestSpellBusy: one question at a time. Words typed while the checker
// runs are asked about after its answer.
func TestSpellBusy(t *testing.T) {
	ta, s, f := spellApp(t, "", "frist", "secnod")
	f.gate = make(chan struct{})
	ta.write("frist")
	done := make(chan tea.Msg, 1)
	cmd := s.spellCheck(ta.a)
	if cmd == nil || !s.sp.busy {
		t.Fatal("no question")
	}
	go func() { done <- cmd() }()
	ta.key("enter")
	ta.write("secnod")
	if s.spellCheck(ta.a) != nil {
		t.Fatal("a second question while the first runs")
	}
	ta.spellTick(s) // the timer comes while the checker runs
	close(f.gate)
	ta.msg(<-done)
	if s.sp.busy {
		t.Fatal("still busy after the answer")
	}
	wantWords(t, "asked", f.asked(), "frist\n")
	wantWords(t, "marked", marked(s), "frist")
	if s.sp.want == "" {
		t.Fatal("the words typed in the meantime started no wait")
	}
	ta.spellTick(s)
	wantWords(t, "asked", f.asked(), "frist\n", "secnod\n")
	wantWords(t, "marked", marked(s), "frist", "secnod")
}

// TestSpellReset: text that comes back from another program (^T, the
// editor) is checked again from the start, and an answer about the old
// text is dropped.
func TestSpellReset(t *testing.T) {
	ta, s, f := spellApp(t, "", "teh", "wrod")
	ta.write("teh wrod")
	old := s.spellCheck(ta.a)
	if old == nil {
		t.Fatal("no question")
	}
	answer := old()
	// ^T: the user added "wrod" to the word list and left "teh".
	delete(f.bad, "wrod")
	ta.msg(editDoneMsg{screen: s, path: "", text: "teh wrod\n"})
	if len(s.sp.known) != 0 || len(s.body.bad) != 0 {
		t.Fatalf("after the editor: %d known, %d wrong", len(s.sp.known), len(s.body.bad))
	}
	ta.msg(answer) // the answer of before
	wantWords(t, "marked after the old answer", marked(s))
	ta.msg(nil)
	ta.spellTick(s)
	wantWords(t, "marked", marked(s), "teh")
	wantWords(t, "asked", f.asked(), "teh wrod\n", "teh wrod\n")
}

// TestSpellOff: the option, a computer with no checker, and a text that
// is too long.
func TestSpellOff(t *testing.T) {
	t.Run("option", func(t *testing.T) {
		ta, s, f := spellApp(t, "spell_check = false\n", "teh")
		ta.write("teh mail")
		ta.spellTick(s)
		if len(f.langs) != 0 || len(f.asked()) != 0 || len(marked(s)) != 0 || s.sp.seq != 0 {
			t.Fatalf("spell_check = false: looked %d times, asked %q", len(f.langs), f.asked())
		}
	})
	t.Run("no checker", func(t *testing.T) {
		ta := newTestAppWith(t, "", demoAccount, 5*time.Second)
		f := &fakeSpell{bad: map[string]bool{"teh": true}, none: true}
		ta.a.spellFind = f.find
		s := ta.compose()
		ta.write("teh mail")
		ta.key("enter")
		ta.write("teh mail")
		ta.spellTick(s)
		if len(f.langs) != 1 || len(f.asked()) != 0 || len(marked(s)) != 0 || ta.a.statusErr {
			t.Fatalf("no checker: looked %d times, asked %q, status %q", len(f.langs), f.asked(), ta.a.status)
		}
	})
	t.Run("long text", func(t *testing.T) {
		ta, s, f := spellApp(t, "", "teh")
		s.body.SetValue(strings.Repeat("teh mail is long\n", spellMax/16+10))
		ta.msg(nil)
		ta.spellTick(s)
		if len(f.asked()) != 0 || s.sp.want != "" {
			t.Fatalf("a text of over %d characters was asked about", spellMax)
		}
	})
	t.Run("no test starts a program", func(t *testing.T) {
		ta := newTestApp(t, "")
		if ta.a.spellFind != nil || ta.a.speller() != nil {
			t.Fatal("the test App has a spell checker")
		}
	})
}

// TestSpellFails: a checker that fails is told once and not asked
// again, until the dictionary changes.
func TestSpellFails(t *testing.T) {
	ta, s, f := spellApp(t, "", "teh")
	a := ta.a
	f.err = errors.New(`No word lists can be found for the language "xx".`)
	ta.write("teh mail")
	ta.spellTick(s)
	if !a.statusErr || !strings.Contains(a.status, "Spell check is off: No word lists") {
		t.Fatalf("status %q", a.status)
	}
	a.status, a.statusErr = "", false
	ta.key("enter")
	ta.write("more wrods")
	ta.spellTick(s)
	if len(f.asked()) != 1 || a.status != "" || len(marked(s)) != 0 {
		t.Fatalf("after the failure: %d questions, status %q", len(f.asked()), a.status)
	}
	// Another dictionary: a new try.
	f.err = nil
	a.cfg.General.SpellLang = "en_GB"
	ta.msg(nil)
	ta.spellTick(s)
	if got := f.langs; !reflect.DeepEqual(got, []string{"", "en_GB"}) {
		t.Fatalf("looked for the dictionaries %q", got)
	}
	wantWords(t, "marked", marked(s), "teh")
	// A name that is no dictionary: told, and off.
	a.cfg.General.SpellLang = "no such"
	ta.key("enter")
	ta.write("teh agian")
	if !a.statusErr || !strings.Contains(a.status, "is not the name of a dictionary") || a.speller() != nil {
		t.Fatalf("status %q", a.status)
	}
}

// TestSpellWrap: a marked word that the screen cuts in two has its mark
// on both rows, and marks do not change what the lines show.
func TestSpellWrap(t *testing.T) {
	th := newTestApp(t, "").a.th
	e := NewEditor("ab wrongword cd wrongword", 0)
	plain, _, _ := e.Render(th, 8, 10)
	e.bad = map[string]bool{"wrongword": true}
	got, _, _ := e.Render(th, 8, 10)
	m := func(s string) string { return th.Misspelled.Render(s) }
	want := []string{"ab " + m("wrong"), m("word") + " cd ", m("wrongwor"), m("d")}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
	if len(plain) != len(got) {
		t.Fatalf("the marks changed the rows: %d and %d", len(plain), len(got))
	}
	for i := range got {
		if ansi.Strip(got[i]) != plain[i] {
			t.Errorf("row %d: %q and %q", i, ansi.Strip(got[i]), plain[i])
		}
	}
	// A quoted line keeps its own style.
	e = NewEditor("> wrongword", 0)
	e.bad = map[string]bool{"wrongword": true}
	if rows, _, _ := e.Render(th, 40, 3); strings.Contains(rows[0], m("wrongword")) {
		t.Fatalf("a quoted line has a mark: %q", rows[0])
	}
}

// TestSpellSetup: Setup has the two options, and the Kolor screen the
// style.
func TestSpellSetup(t *testing.T) {
	names := map[string]bool{}
	for _, o := range options {
		names[o.name] = true
	}
	if !names["spell-check"] || !names["spell-lang"] {
		t.Fatal("Setup has no spell-check or spell-lang")
	}
	found := false
	for _, it := range ColorItems {
		found = found || it.Key == "misspelled"
	}
	if !found {
		t.Fatal("Kolor has no item for misspelled words")
	}
	if !strings.Contains(helpCompose, "Spelling:") {
		t.Fatal("the help of the composer does not name the spell check")
	}
}

// TestSpellNote: the main menu says at its bottom when the composer
// cannot check spelling, and why. No line when it can, or when the user
// turned the spell check off.
func TestSpellNote(t *testing.T) {
	menu := func(ta *testApp) string {
		ta.t.Helper()
		ta.key("m")
		if _, ok := ta.a.top().(*MainMenu); !ok {
			ta.t.Fatalf("M gave %T", ta.a.top())
		}
		lines := ta.a.top().View(ta.a, 80, 20)
		if len(lines) > 20 {
			ta.t.Fatalf("the main menu has %d lines on a screen of 20", len(lines))
		}
		return ansi.Strip(strings.Join(lines, "\n"))
	}
	const none = "Spell check is off: aspell is not installed"

	ta := newTestAppWith(t, "", demoAccount, 5*time.Second)
	if got := menu(ta); strings.Contains(got, "Spell check") {
		t.Fatalf("a test App (it looks for no checker) has the line:\n%s", got)
	}
	f := &fakeSpell{none: true}
	ta.a.spellFind = f.find
	got := menu(ta)
	if !strings.Contains(got, none) || !strings.Contains(got, "a tribute to Pine") {
		t.Fatalf("no checker on the computer:\n%s", got)
	}
	// The line is the last but one, and the status line stays empty.
	lines := strings.Split(got, "\n")
	if n := len(lines); !strings.Contains(lines[n-2], none) || ta.a.statusErr {
		t.Fatalf("the place of the line, or the status %q:\n%s", ta.a.status, got)
	}
	menu(ta)
	if len(f.langs) != 1 {
		t.Fatalf("NeoPine looked for the checker %d times", len(f.langs))
	}
	// The user turned the spell check off: no line.
	off := false
	ta.a.cfg.General.SpellCheck = &off
	if got := menu(ta); strings.Contains(got, "Spell check") {
		t.Fatalf("spell_check = false:\n%s", got)
	}
	ta.a.cfg.General.SpellCheck = nil

	// A checker is there: no line.
	ta = newTestAppWith(t, "", demoAccount, 5*time.Second)
	f = &fakeSpell{bad: map[string]bool{"teh": true}}
	ta.a.spellFind = f.find
	if got := menu(ta); strings.Contains(got, "Spell check") {
		t.Fatalf("with a checker:\n%s", got)
	}
	// It fails in the composer: the main menu says why from then on.
	f.err = errors.New(`No word lists can be found for the language "xx".`)
	s := ta.compose()
	ta.write("teh mail")
	ta.spellTick(s)
	ta.a.Pop()
	if got := menu(ta); !strings.Contains(got, `Spell check is off: No word lists can be found for the language "xx".`) {
		t.Fatalf("after a failure:\n%s", got)
	}
	// A dictionary name that is none: the line says so.
	ta.a.cfg.General.SpellLang = "no such"
	if got := menu(ta); !strings.Contains(got, "is not the name of a dictionary") {
		t.Fatalf("a bad name of a dictionary:\n%s", got)
	}

	// Many accounts do not push the line off the screen.
	ta = newTestAppWith(t, "", demoAccount+strings.Repeat("\n[[account]]\ntype = \"demo\"\nemail = \"you@neopine.example\"\n", 12), 5*time.Second)
	ta.a.spellFind = (&fakeSpell{none: true}).find
	if got := menu(ta); !strings.Contains(got, none) {
		t.Fatalf("with 13 accounts:\n%s", got)
	}
}
