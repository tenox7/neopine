package ui

import (
	"context"
	"strings"
	"time"
	"unicode"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/spell"
)

// Spell check in the composer.
//
// The words of the text that the spell checker of the computer (aspell,
// or hunspell) does not know are marked while the user writes
// (Theme.Misspelled). No key starts it: a moment after the text rests,
// the lines with new words go to the checker, in the background.
//
// The composer keeps two lists of words for its message: the words the
// checker was asked about, and those of them it does not know. The
// editor marks a word by the list, not by a place in the text, so a
// mark is never at a wrong place after the text moved. A word is asked
// about once.
//
// Only the words of the user are checked: not quoted text, not the
// signature, not a forwarded message (spellSkip).
//
// ^T (the checker's own screen) is the way to correct words and to add
// one to the word list of the user. After it both lists are empty: the
// checker may know more words now.

const (
	// spellDelay is how long the text rests before new words are
	// checked. A word is not judged while its letters are typed.
	spellDelay   = 700 * time.Millisecond
	spellTimeout = 10 * time.Second
	// spellMax is the longest text, in characters, that is checked. The
	// words of a longer text are looked at for each key: too slow.
	spellMax = 256 << 10
)

// spellFunc gives the words of a text that the checker does not know.
type spellFunc func(ctx context.Context, text string) ([]string, error)

// findSpell is App.spellFind outside of tests: the program in PATH.
func findSpell(lang string) (spellFunc, error) {
	c, err := spell.Find(lang)
	if c == nil || err != nil {
		return nil, err
	}
	return c.Bad, nil
}

// speller gives the checker for the settings of now. nil: the option is
// off, the computer has no checker, or the checker failed.
func (a *App) speller() spellFunc {
	g := a.cfg.General
	if a.spellFind == nil || !config.Bool(g.SpellCheck, true) {
		return nil
	}
	a.spellLook()
	if a.spellOff {
		if !a.spellTold {
			a.spellTold = true
			a.Error("Spell check is off: %s (Setup, C: spell-lang, spell-check)", a.spellWhy)
		}
		return nil
	}
	return a.spellFn
}

// spellLook looks for the checker, once for each dictionary: at the
// first use, and again when spell_lang changes (a new try after a
// failure too). It tells the user nothing.
func (a *App) spellLook() {
	lang := strings.TrimSpace(a.cfg.General.SpellLang)
	if a.spellLooked && lang == a.spellLang {
		return
	}
	a.spellLooked, a.spellLang, a.spellOff, a.spellWhy, a.spellTold = true, lang, false, "", false
	fn, err := a.spellFind(lang)
	a.spellFn = fn
	if err != nil {
		a.spellOff, a.spellWhy = true, err.Error()
	}
}

// spellFailed: the checker gave an error. The user is told once, and
// nothing is checked until the dictionary changes or NeoPine starts
// again: an error for each word typed helps nobody.
func (a *App) spellFailed(err error) {
	a.spellOff, a.spellWhy, a.spellTold = true, err.Error(), true
	a.Error("Spell check is off: %s (Setup, C: spell-lang, spell-check)", a.spellWhy)
}

// spellNote is the line at the bottom of the main menu that says why
// the composer marks no misspelled words. "": it does, or the user
// turned the spell check off.
func (a *App) spellNote() string {
	if a.spellFind == nil || !config.Bool(a.cfg.General.SpellCheck, true) {
		return ""
	}
	a.spellLook()
	switch {
	case a.spellOff:
		return "Spell check is off: " + a.spellWhy
	case a.spellFn == nil:
		return "Spell check is off: aspell is not installed"
	}
	return ""
}

// spellState is the spell check of one message.
type spellState struct {
	known map[string]bool // words the checker was asked about
	want  string          // the new words the newest tick waits for
	seq   int             // the newest tick
	gen   int             // goes up when the lists are emptied
	busy  bool            // the checker runs
}

type spellTickMsg struct {
	s   *ComposeScreen
	seq int
}

type spellDoneMsg struct {
	s     *ComposeScreen
	gen   int
	asked []string // the new words of the lines that were sent
	bad   []string
	err   error
}

// spellSkip tells which lines are not the user's own words: quoted
// text, the line before it that names its writer ("On ... wrote:"), the
// signature, and all of a forwarded message.
func spellSkip(lines [][]rune) []bool {
	skip := make([]bool, len(lines))
	sig := false
	for i, l := range lines {
		s := string(l)
		t := strings.TrimSpace(s)
		switch {
		case strings.HasPrefix(t, "-----") && strings.HasSuffix(t, "-----") && strings.ContainsFunc(t, unicode.IsLetter):
			// "---------- Forwarded message ----------"
			for j := i; j < len(lines); j++ {
				skip[j] = true
			}
			return skip
		case msg.QuoteDepth(s) > 0:
			skip[i], sig = true, false
			for j := i - 1; j >= 0; j-- {
				p := strings.TrimSpace(string(lines[j]))
				if p == "" {
					continue
				}
				if strings.HasSuffix(p, ":") {
					skip[j] = true
				}
				break
			}
		case s == "-- " || s == "--":
			skip[i], sig = true, true
		case t == "":
			sig = false
		case sig:
			skip[i] = true
		}
	}
	return skip
}

// spellWork gives the lines that have words the checker was not asked
// about, and those words.
func (s *ComposeScreen) spellWork() (lines, words []string) {
	e := s.body
	n := 0
	for _, l := range e.lines {
		if n += len(l); n > spellMax {
			return nil, nil
		}
	}
	skip := spellSkip(e.lines)
	seen := map[string]bool{}
	for i, l := range e.lines {
		if skip[i] {
			continue
		}
		has := false
		for _, sp := range spell.Words(l) {
			w := string(l[sp.Start:sp.End])
			if s.sp.known[w] {
				continue
			}
			has = true
			if !seen[w] {
				seen[w] = true
				words = append(words, w)
			}
		}
		if has {
			lines = append(lines, string(l))
		}
	}
	return lines, words
}

// spellLater runs after every update of the composer. New words in the
// text start the wait again, so the check comes when the text rests.
func (s *ComposeScreen) spellLater(a *App) tea.Cmd {
	if a.speller() == nil {
		return nil
	}
	_, words := s.spellWork()
	want := strings.Join(words, "\n")
	if want == s.sp.want {
		return nil // no new words, or a tick waits for these already
	}
	s.sp.want = want
	s.sp.seq++
	if want == "" || a.noTimers {
		return nil
	}
	seq := s.sp.seq
	return tea.Tick(spellDelay, func(time.Time) tea.Msg { return spellTickMsg{s, seq} })
}

// spellCheck gives the lines with new words to the checker.
func (s *ComposeScreen) spellCheck(a *App) tea.Cmd {
	fn := a.speller()
	if fn == nil || s.sp.busy {
		return nil // a check that runs is followed by the next one (spellDone)
	}
	lines, words := s.spellWork()
	if len(lines) == 0 {
		return nil
	}
	s.sp.busy = true
	gen, text := s.sp.gen, strings.Join(lines, "\n")+"\n"
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), spellTimeout)
		defer cancel()
		bad, err := fn(ctx, text)
		return spellDoneMsg{s: s, gen: gen, asked: words, bad: bad, err: err}
	}
}

// spellDone: the checker answered.
func (s *ComposeScreen) spellDone(a *App, m spellDoneMsg) {
	s.sp.busy = false
	s.sp.want = "" // words typed in the meantime start a new wait
	if m.gen != s.sp.gen {
		return // the lists were emptied after the question
	}
	if m.err != nil {
		if a.speller() != nil { // told once, also with two composers
			a.spellFailed(m.err)
		}
		return
	}
	if s.sp.known == nil {
		s.sp.known = map[string]bool{}
	}
	if s.body.bad == nil {
		s.body.bad = map[string]bool{}
	}
	for _, w := range m.asked {
		s.sp.known[w] = true
	}
	for _, w := range m.bad {
		s.body.bad[w] = true
	}
}

// spellReset empties the lists: the text came back from another program
// (^T, the editor), and the checker may know other words now.
func (s *ComposeScreen) spellReset() {
	s.sp.known, s.body.bad, s.sp.want = nil, nil, ""
	s.sp.gen++
}

// misspelled gives the words of a line that the checker does not know.
// skip is spellSkip of all lines.
func (e *Editor) misspelled(row int, skip []bool) []spell.Span {
	if len(e.bad) == 0 || row >= len(skip) || skip[row] {
		return nil
	}
	line := e.lines[row]
	var out []spell.Span
	for _, sp := range spell.Words(line) {
		if e.bad[string(line[sp.Start:sp.End])] {
			out = append(out, sp)
		}
	}
	return out
}

// markSpans draws the characters start to end of a line, with the
// misspelled words in the style for them.
func markSpans(th *Theme, line []rune, start, end int, spans []spell.Span) string {
	var b strings.Builder
	at := start
	for _, sp := range spans {
		from, to := max(sp.Start, start), min(sp.End, end)
		if from >= to {
			continue
		}
		b.WriteString(th.T(string(line[at:from])))
		b.WriteString(th.Misspelled.Render(th.T(string(line[from:to]))))
		at = to
	}
	b.WriteString(th.T(string(line[at:end])))
	return b.String()
}
