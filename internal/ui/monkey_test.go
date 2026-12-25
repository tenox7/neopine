package ui

import (
	"bytes"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/zalando/go-keyring"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/spell"
)

// TestMonkey presses random keys, pastes random text, clicks and resizes
// the real App on a demo account. Rules after each event: no panic, no
// hang, the screen fits the terminal, and no message is gone without a copy
// in DataDir()/removed.
//
//	NEOPINE_MONKEY_STEPS  events per seed (default 1500, short 300)
//	NEOPINE_MONKEY_SEEDS  seeds to run (default 4)
//	NEOPINE_MONKEY_SEED   run only this seed
func TestMonkey(t *testing.T) {
	steps, seeds := 1500, 4
	if testing.Short() {
		steps, seeds = 300, 2
	}
	if n, err := strconv.Atoi(os.Getenv("NEOPINE_MONKEY_STEPS")); err == nil {
		steps = n
	}
	if n, err := strconv.Atoi(os.Getenv("NEOPINE_MONKEY_SEEDS")); err == nil {
		seeds = n
	}
	list := make([]uint64, seeds)
	for i := range list {
		list[i] = rand.Uint64()
	}
	if n, err := strconv.ParseUint(os.Getenv("NEOPINE_MONKEY_SEED"), 10, 64); err == nil {
		list = []uint64{n}
	}
	for _, seed := range list {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) { monkey(t, seed, steps) })
	}
}

// sandbox keeps the App away from the user's files and programs: HOME,
// TMPDIR and the working folder are temporary, and PATH is empty, so no
// shell command, editor or viewer can start.
func sandbox(t *testing.T) {
	keyring.MockInit()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("PATH", t.TempDir())
	t.Setenv("EDITOR", "/nonexistent/editor")
	t.Setenv("VISUAL", "/nonexistent/editor")
	t.Chdir(t.TempDir())
}

type monkeyRun struct {
	t     *testing.T
	ta    *testApp
	rnd   *rand.Rand
	log   []string
	ids   map[string]bool // Message-IDs at the start
	acct  string          // the account name the ids belong to
	steps int
	undo  bool // undo_seconds is on: D and V wait, and the monkey ends the wait now and then
	// Counts for the log: events with a move that waits, undos, moves done.
	waited, undone, moved int
	filtered              int // events with a filter on the index
	threads               int // events with the index in threads
	folded                int // events with a collapsed thread
	dropped               int // events with a dropped file in the message that is written
	// Events with a message that waits to be sent, sends taken back, sends done.
	sendWaits, unsent, sent int
	// files: message files of the command line; a new App gets them too.
	files []string
	// drop: a file that exists; a paste of its path is a dropped file.
	drop string
	// noCopy: the monkey turned keep_removed off in Setup at some time.
	// A removal it then confirmed leaves no copy, by the user's choice.
	noCopy bool
}

func monkey(t *testing.T, seed uint64, steps int) {
	sandbox(t)
	m := &monkeyRun{t: t, rnd: rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))}
	// Half of the seeds run with moves that wait (undo_seconds).
	general := "undo_seconds = 0\n"
	if m.undo = seed%2 == 1; m.undo {
		// ^X waits too (undo_send_seconds), so U can take a message back.
		general = "undo_seconds = 60\nundo_send_seconds = 10\n"
	}
	// A third of the seeds run with the preview pane in the index.
	if seed%3 == 0 {
		general += "preview = true\n"
	}
	// Some with the folder pane, some with the preview at the right. The
	// monkey also presses the keys that change the panes (= \ ~).
	if seed%4 == 1 || seed%4 == 2 {
		general += "folder_pane = true\n"
	}
	if seed%4 >= 2 {
		general += "preview_side = \"right\"\n"
	}
	// Half of the seeds start in the thread sort; H collapses threads.
	if seed/7%2 == 0 {
		general += "sort = \"thread\"\n"
	}
	m.drop = filepath.Join(t.TempDir(), "dropped file.txt")
	if err := os.WriteFile(m.drop, []byte("a dropped file"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.start(general)
	m.ids, m.acct = m.storeIDs(), m.acctName()
	if len(m.ids) == 0 {
		t.Fatal("the demo store has no messages")
	}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("panic: %v\n%s\nlast events:\n  %s", r, debug.Stack(), strings.Join(m.log, "\n  "))
		}
	}()
	for i := 0; i < steps; i++ {
		m.steps = i
		m.event()
		m.checkView()
		m.checkHidden()
		if s := m.ta.a.composer(); s != nil && len(s.attach) > 0 {
			m.dropped++
		}
		if !config.Bool(m.ta.a.cfg.General.KeepRemoved, true) {
			m.noCopy = true
		}
		if m.ta.a.quitting {
			m.logf("(quit: start again)")
			m.checkMail()
			m.start("")
		}
		if i%25 == 24 {
			m.checkMail()
		}
	}
	m.checkMail()
	t.Logf("undo %v: %d events with a waiting move, %d with an undo, %d with a move done, %d with a filter, %d with threads, %d with a collapsed thread, %d with a dropped file attached, %d with a message that waits to be sent, %d sends taken back, %d sent", m.undo, m.waited, m.undone, m.moved, m.filtered, m.threads, m.folded, m.dropped, m.sendWaits, m.unsent, m.sent)
}

// start makes a new App on the same demo store (stores are kept by
// account name) and config folder.
func (m *monkeyRun) start(general string) {
	if m.ta == nil {
		m.ta = newTestAppWith(m.t, general+"\nexpunge_on_quit = \"ask\"\nempty_trash_on_quit = \"ask\"\n",
			"type = \"demo\"\nemail = \"you@neopine.example\"\n", 100*time.Millisecond)
		m.ta.a.noTimers = true
		m.ta.a.spellFind = monkeySpell
		return
	}
	cfg := m.ta.a.cfg
	old := m.ta
	// A backup of the App that quit ends before the next App starts, as
	// in main.
	old.a.StopBackup(20 * time.Second)
	m.t.Cleanup(func() { m.ta.a.StopBackup(20 * time.Second) })
	a := New(Options{Config: cfg, Caps: old.a.caps, Mode: "modern", Creds: old.a.creds, Plugins: old.a.plugins, Book: old.a.book, Files: m.files})
	a.purgeSync, a.noTimers = true, true
	a.webimg = nil // no test asks the web for pictures
	a.spellFind = monkeySpell
	m.ta = &testApp{t: m.t, a: a, wait: old.wait}
	a.open = m.ta.openOther  // no test starts a browser or a viewer
	if len(a.accounts) > 0 { // the setup screen can remove the account
		m.ta.ac = a.accounts[0]
	}
	m.ta.msg(tea.WindowSizeMsg{Width: 100, Height: 30})
	m.ta.run(a.Init())
}

func (m *monkeyRun) logf(format string, args ...any) {
	m.log = append(m.log, fmt.Sprintf("%d: ", m.steps)+fmt.Sprintf(format, args...))
	if len(m.log) > 60 {
		m.log = m.log[1:]
	}
}

func (m *monkeyRun) fail(format string, args ...any) {
	m.t.Helper()
	m.t.Fatalf(format+"\nscreen %T, prompt %v\nlast events:\n  %s", append(args, m.ta.a.top(), m.ta.a.prompt != nil, strings.Join(m.log, "\n  "))...)
}

var (
	monkeyCmds    = []rune("?<>.,-+=abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ;:|/\\!@#$%^&*()[]{}'\"`~0123456789 ")
	monkeyUnicode = []string{"é", "ß", "日", "本", "😀", "👩‍👩‍👧", "é", "ש", "م", "​", "‮", "ﷺ", "𝕏", " ", "Ω"}
	monkeySpecial = []rune{tea.KeyEnter, tea.KeyEscape, tea.KeyTab, tea.KeyBackspace, tea.KeyDelete, tea.KeyUp, tea.KeyDown,
		tea.KeyLeft, tea.KeyRight, tea.KeyPgUp, tea.KeyPgDown, tea.KeyHome, tea.KeyEnd, tea.KeySpace, tea.KeyInsert}
)

// monkeySpell is the spell checker of the monkey. It starts no program,
// and it does not know the words with an even count of characters.
func monkeySpell(string) (spellFunc, error) {
	return func(_ context.Context, text string) ([]string, error) {
		var bad []string
		for _, line := range strings.Split(text, "\n") {
			l := []rune(line)
			for _, sp := range spell.Words(l) {
				if (sp.End-sp.Start)%2 == 0 {
					bad = append(bad, string(l[sp.Start:sp.End]))
				}
			}
		}
		return bad, nil
	}, nil
}

// composer returns the composer when it is the top screen, or nil.
func (m *monkeyRun) composer() *ComposeScreen {
	s, _ := m.ta.a.top().(*ComposeScreen)
	return s
}

// preview returns the preview pane on the screen, or nil.
func (m *monkeyRun) preview() *ViewerScreen {
	if s, ok := m.ta.a.top().(*IndexScreen); ok {
		return s.pv
	}
	return nil
}

// event sends one random event.
func (m *monkeyRun) event() {
	r := m.rnd
	n := r.IntN(100)
	var msg tea.Msg
	switch {
	case m.undo && r.IntN(15) == 0:
		// The wait of the moves ends (the timer), or an old timer fires.
		msg = moveTickMsg{seq: m.ta.a.moveSeq - r.IntN(2)}
	case m.undo && len(m.ta.a.moves) > 0 && r.IntN(4) == 0:
		msg = tea.KeyPressMsg{Code: 'u', Text: "u"}
	case len(m.ta.a.sendsWaiting()) > 0 && r.IntN(5) == 0:
		// The wait of a message ends (its timer), or U takes it back.
		if w := m.ta.a.sendsWaiting(); r.IntN(2) == 0 {
			msg = sendTickMsg{w[r.IntN(len(w))]}
		} else {
			msg = tea.KeyPressMsg{Code: 'u', Text: "u"}
		}
	case m.composer() != nil && m.ta.a.prompt == nil && r.IntN(40) == 0:
		// Send what is written, to a recipient (random keys rarely
		// write an address).
		for _, f := range m.composer().fields {
			if f.name == "To" && strings.TrimSpace(f.edit.Value()) == "" {
				f.edit.Set("friend@neopine.example")
			}
		}
		msg = tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl}
	case m.ta.a.prompt != nil && strings.Contains(m.ta.a.prompt.Label, "Send message") && r.IntN(2) == 0:
		msg = tea.KeyPressMsg{Code: 'y', Text: "y"}
	case m.composer() != nil && r.IntN(8) == 0:
		// The text of the composer rested (the timer of the spell
		// check). Or an old timer fires.
		s := m.composer()
		msg = spellTickMsg{s, s.sp.seq - r.IntN(2)}
	case m.preview() != nil && r.IntN(10) == 0:
		// The message stayed in the preview pane (the timer of 2
		// seconds): it is marked as read and its pictures load. Or an
		// old timer fires.
		s := m.ta.a.top().(*IndexScreen)
		msg = previewTickMsg{seq: s.pvSeq - r.IntN(2), uid: m.preview().uid, read: true}
	case m.threadIndex() != nil && r.IntN(12) == 0:
		// H on a message of a thread with replies, so threads collapse
		// and expand often (a random key rarely lands on one).
		if f := m.threadIndex(); r.IntN(2) == 0 {
			var in []int
			for i, u := range f.order {
				if t := f.tree[f.rootOf(u)]; t != nil && t.size > 1 {
					in = append(in, i)
				}
			}
			if len(in) > 0 {
				f.cur = in[r.IntN(len(in))]
			}
		}
		msg = tea.KeyPressMsg{Code: 'h', Text: "h"}
	case n < 40:
		c := monkeyCmds[r.IntN(len(monkeyCmds))]
		msg = tea.KeyPressMsg{Code: c, Text: string(c)}
	case n < 55:
		switch r.IntN(4) {
		case 0:
			msg = tea.KeyPressMsg{Code: 'y', Text: "y"}
		case 1:
			msg = tea.KeyPressMsg{Code: 'n', Text: "n"}
		case 2:
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		default:
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		}
	case n < 70:
		msg = tea.KeyPressMsg{Code: monkeySpecial[r.IntN(len(monkeySpecial))]}
	case n < 78:
		msg = tea.KeyPressMsg{Code: rune('a' + r.IntN(26)), Mod: tea.ModCtrl}
	case n < 83:
		s := monkeyUnicode[r.IntN(len(monkeyUnicode))]
		msg = tea.KeyPressMsg{Code: []rune(s)[0], Text: s}
	case n < 86:
		if m.drop != "" && r.IntN(4) == 0 {
			msg = tea.PasteMsg{Content: m.drop} // a file dropped on the window
		} else {
			msg = tea.PasteMsg{Content: m.junk()}
		}
	case n < 90:
		w, h := 20+r.IntN(200), 6+r.IntN(80)
		if r.IntN(5) == 0 {
			w, h = 1+r.IntN(20), 1+r.IntN(6)
		}
		msg = tea.WindowSizeMsg{Width: w, Height: h}
	case n < 95:
		mo := tea.Mouse{X: r.IntN(max(1, m.ta.a.w+5)), Y: r.IntN(max(1, m.ta.a.h+5)), Button: tea.MouseLeft}
		if s, ok := m.ta.a.top().(*IndexScreen); ok && r.IntN(2) == 0 {
			// On a line between two panes: the mouse can move it.
			switch l := s.lay; r.IntN(4) {
			case 0:
				mo.X = l.fw
			case 1:
				mo.X = l.lx + l.lw
			case 2:
				// On the edge of the name column of the list.
				if f := m.ta.a.folder; f != nil {
					_, namex, namew, _ := indexCols(m.ta.a, f, l.lw)
					mo.X = l.lx + namex + namew + r.IntN(nameGrab)
				}
			default:
				mo.Y = l.lrows + 1 + r.IntN(2)
			}
		}
		switch r.IntN(6) {
		case 0, 1:
			msg = tea.MouseClickMsg(mo)
		case 2, 3:
			mo.X, mo.Y = r.IntN(max(1, m.ta.a.w+5)), r.IntN(max(1, m.ta.a.h+5))
			msg = tea.MouseMotionMsg(mo)
		case 4:
			msg = tea.MouseReleaseMsg(mo)
		default:
			mo.Button = tea.MouseWheelDown
			if r.IntN(2) == 0 {
				mo.Button = tea.MouseWheelUp
			}
			msg = tea.MouseWheelMsg(mo)
		}
	case n < 97:
		msg = tea.KeyPressMsg{Code: tea.KeyF1 + rune(r.IntN(12))}
	default:
		c := monkeyCmds[r.IntN(len(monkeyCmds))]
		msg = tea.KeyPressMsg{Code: c, Text: string(c), Mod: tea.ModAlt}
	}
	m.logf("%T %s", msg, short(fmt.Sprint(msg)))
	done := make(chan struct{})
	go func() {
		defer func() {
			if r := recover(); r != nil {
				m.t.Errorf("panic: %v\n%s", r, debug.Stack())
			}
			close(done)
		}()
		m.ta.msg(msg)
	}()
	select {
	case <-done:
	case <-time.After(60 * time.Second):
		m.fail("hang: the event did not finish in 60 s")
	}
	if m.t.Failed() {
		m.fail("failed")
	}
}

func short(s string) string {
	if len(s) > 60 {
		return fmt.Sprintf("%q... (%d bytes)", s[:60], len(s))
	}
	return fmt.Sprintf("%q", s)
}

// junk is pasted text: words, unicode, control characters, escape
// sequences, sometimes very long.
func (m *monkeyRun) junk() string {
	r := m.rnd
	n := r.IntN(80)
	if r.IntN(10) == 0 {
		n = 20000 + r.IntN(200000)
	}
	var b strings.Builder
	for b.Len() < n {
		switch r.IntN(8) {
		case 0:
			b.WriteString(monkeyUnicode[r.IntN(len(monkeyUnicode))])
		case 1:
			b.WriteByte(byte(r.IntN(32)))
		case 2:
			b.WriteString("\x1b[31m\x1b]0;title\a\x1b[2J")
		case 3:
			b.WriteString("\r\n")
		case 4:
			b.WriteString(`"quoted, name" <a@b.c>, `)
		default:
			b.WriteString("word ")
		}
	}
	return b.String()
}

// checkHidden: a message is out of the index only while its move waits.
// (The helper runs every command to its end, so no move runs now.)
func (m *monkeyRun) checkHidden() {
	a := m.ta.a
	f := a.folder
	if a.quitting || f == nil {
		return
	}
	if a.moving != 0 {
		m.fail("%d move commands still run after the event", a.moving)
	}
	if len(a.moves) > 0 {
		m.waited++
	}
	if a.sending() {
		m.fail("a send command still runs after the event")
	}
	if w := a.sendsWaiting(); len(w) > 0 {
		m.sendWaits++
		if !m.undo {
			m.fail("a message waits to be sent, but undo_send_seconds is 0")
		}
		for _, o := range w {
			if m.ta.onStack(o.s) {
				m.fail("the composer of a message that waits to be sent is on the screen")
			}
		}
	}
	if strings.HasPrefix(a.status, "Not sent:") {
		m.unsent++
	}
	if strings.HasPrefix(a.status, "Message sent") {
		m.sent++
	}
	if strings.HasPrefix(a.status, "Undone:") {
		m.undone++
	}
	if strings.Contains(a.status, " moved to ") {
		m.moved++
	}
	waits := map[mail.UID]bool{}
	for _, mv := range a.moves {
		if !m.undo && !mv.now {
			m.fail("a move waits, but undo_seconds is 0")
		}
		if mv.acct == f.acct && mv.folder == f.name {
			for _, u := range mv.uids {
				waits[u] = true
			}
		}
	}
	for u := range f.hidden {
		if !waits[u] {
			m.fail("message %d of %q is hidden, but no move waits for it", u, f.name)
		}
	}
	shown := map[mail.UID]bool{}
	for _, u := range f.order {
		if shown[u] {
			m.fail("message %d shows twice in the index", u)
		}
		shown[u] = true
		if f.hidden[u] {
			m.fail("message %d is hidden and shows in the index", u)
		}
	}
	if f.Count() > 0 && (f.cur < 0 || f.cur >= f.Count()) {
		m.fail("the cursor is at %d of %d messages", f.cur, f.Count())
	}
	// The filter (the / key): the index has every message that the
	// filter lets in and that no move hides, and no other. With no
	// filter that is every message of the folder.
	// A collapsed thread (H) hides its replies, and only them.
	for _, u := range f.state.UIDs {
		if want := !f.hidden[u] && f.passes(u) && !f.folds[u]; want != shown[u] {
			m.fail("message %d: in the index %v, want %v (filter %+v, folded %v)", u, shown[u], want, f.filter, f.folds[u])
		}
	}
	if f.filter != nil {
		m.filtered++
	} else if f.Count() != f.total()-len(f.folds) {
		m.fail("no filter, and the index shows %d of %d messages (%d folded)", f.Count(), f.total(), len(f.folds))
	}
	m.checkThreads(f)
}

// threadIndex is the open folder when the index is on top and shows
// threads.
func (m *monkeyRun) threadIndex() *Folder {
	s, ok := m.ta.a.top().(*IndexScreen)
	if f := m.ta.a.folder; ok && !s.inFolders && m.ta.a.prompt == nil && f != nil && f.threaded() {
		return f
	}
	return nil
}

// checkThreads: in the thread sort every reply is after its message and
// inside its thread, and a thread hides replies only while it is
// collapsed.
func (m *monkeyRun) checkThreads(f *Folder) {
	if f.sortBy == "thread" && f.haveAll() != f.threaded() {
		m.fail("thread sort: all headers %v, threads %v", f.haveAll(), f.threaded())
	}
	if !f.threaded() {
		if len(f.folds) > 0 {
			m.fail("%d messages folded with no threads", len(f.folds))
		}
		return
	}
	m.threads++
	if len(f.folds) > 0 {
		m.folded++
	}
	at := map[mail.UID]int{}
	for i, u := range f.order {
		at[u] = i
	}
	for i, u := range f.order {
		t := f.tree[u]
		if t == nil {
			m.fail("message %d shows with no place in a thread", u)
			continue
		}
		if t.parent == 0 {
			continue
		}
		p, ok := at[t.parent]
		if !ok || p >= i {
			m.fail("reply %d at %d, its message %d at %d (shown %v)", u, i, t.parent, p, ok)
		}
		if f.tree[t.parent] == nil || f.tree[t.parent].depth != t.depth-1 {
			m.fail("reply %d: depth %d under a message of another depth", u, t.depth)
		}
		// Between a message and its reply only the thread itself.
		for j := p + 1; j < i; j++ {
			if f.rootOf(f.order[j]) != f.rootOf(u) {
				m.fail("message %d of another thread between %d and its reply %d", f.order[j], t.parent, u)
			}
		}
	}
	for u := range f.folds {
		if !f.collapsed[f.rootOf(u)] {
			m.fail("message %d is folded, its thread is not collapsed", u)
		}
	}
}

// checkView: the screen fits the terminal.
func (m *monkeyRun) checkView() {
	a := m.ta.a
	if a.quitting {
		return
	}
	v := a.View()
	lines := strings.Split(v.Content, "\n")
	if len(lines) > a.h && a.h >= 5 {
		m.fail("the screen has %d lines, the terminal %d", len(lines), a.h)
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w > a.w && a.w >= 20 {
			m.fail("line %d is %d columns wide, the terminal %d: %q", i, w, a.w, ansi.Strip(l))
		}
	}
	if i, bad := badControl(v.Content); bad != "" {
		m.fail("the screen has a control sequence at byte %d: %q", i, bad)
	}
	if c := v.Cursor; c != nil && a.w >= 20 && a.h >= 5 {
		if c.X < 0 || c.X >= a.w || c.Y < 0 || c.Y >= a.h {
			m.fail("cursor at %d,%d is off the %dx%d screen", c.X, c.Y, a.w, a.h)
		}
	}
}

// badControl finds a control character or escape sequence other than SGR
// (colors) in the screen: text from mail or a paste must never reach the
// terminal as a command.
func badControl(s string) (int, string) {
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\n':
		case c == 0x1b:
			j := i + 1
			if strings.HasPrefix(s[j:], "]8;") {
				// An OSC 8 link (the viewer's links): its URL must hold no
				// control byte, and it ends with ST or BEL.
				k := j + 3
				for k < len(s) && s[k] >= 0x20 && s[k] != 0x7f {
					k++
				}
				switch {
				case strings.HasPrefix(s[k:], "\x1b\\"):
					i = k + 1
					continue
				case k < len(s) && s[k] == 0x07:
					i = k
					continue
				}
				return k, s[i:min(len(s), k+12)]
			}
			if j < len(s) && s[j] == '[' {
				j++
				for j < len(s) && (s[j] >= '0' && s[j] <= '9' || s[j] == ';' || s[j] == ':') {
					j++
				}
				if j < len(s) && s[j] == 'm' {
					i = j
					continue
				}
			}
			return i, s[i:min(len(s), i+12)]
		case c < 0x20 || c == 0x7f:
			return i, s[i:min(len(s), i+12)]
		case c == 0xc2 && i+1 < len(s) && s[i+1] >= 0x80 && s[i+1] < 0xa0: // C1 control in UTF-8
			return i, s[i:min(len(s), i+12)]
		}
	}
	return 0, ""
}

// storeIDs lists the Message-IDs in every folder of the store.
func (m *monkeyRun) storeIDs() map[string]bool {
	ctx := context.Background()
	out := map[string]bool{}
	if len(m.ta.a.accounts) == 0 || m.ta.a.accounts[0].Store == nil {
		return out
	}
	st := m.ta.a.accounts[0].Store
	folders, err := st.Folders(ctx)
	if err != nil {
		m.fail("folders: %v", err)
	}
	for _, f := range folders {
		fs, err := st.Open(ctx, f.Name)
		if err != nil {
			m.fail("open %q: %v", f.Name, err)
		}
		envs, err := st.Envelopes(ctx, f.Name, fs.UIDs)
		if err != nil {
			m.fail("envelopes %q: %v", f.Name, err)
		}
		for _, e := range envs {
			if e.MessageID != "" {
				out[e.MessageID] = true
			}
		}
	}
	return out
}

// removedIDs lists the Message-IDs of the copies in DataDir()/removed.
func removedIDs() map[string]bool { return removedIDsIn(config.DataDir(), map[string]bool{}) }

// removedIDsIn adds the Message-IDs of the copies under dir/removed to out.
func removedIDsIn(dir string, out map[string]bool) map[string]bool {
	filepath.WalkDir(filepath.Join(dir, "removed"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(p, ".eml") || strings.HasSuffix(p, ".mbox")) {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil
		}
		// .eml: one message; .mbox: many. A Message-ID line in a body
		// counts too: harmless for this check.
		for _, l := range bytes.Split(raw, []byte("\n")) {
			if k, v, ok := strings.Cut(string(l), ":"); ok && strings.EqualFold(k, "Message-ID") {
				id := strings.TrimSpace(v)
				out[id] = true
				out[strings.Trim(id, "<>")] = true
			}
		}
		return nil
	})
	return out
}

func (m *monkeyRun) acctName() string {
	if len(m.ta.a.accounts) == 0 {
		return ""
	}
	return m.ta.a.accounts[0].Name()
}

// isDemo: the first account is still a demo account. The setup screen can
// change its type; then there is no demo store to look at.
func (m *monkeyRun) isDemo() bool {
	return len(m.ta.a.accounts) > 0 && m.ta.a.accounts[0].Cfg.Type == "demo"
}

// checkMail: every message of the start is in a folder or has a copy.
func (m *monkeyRun) checkMail() {
	if !m.isDemo() {
		if m.acct != "" {
			m.logf("(account %q is not a demo account any more: no mail check)", m.acct)
		}
		m.acct, m.ids = "", nil
		return
	}
	if name := m.acctName(); name != m.acct {
		// The account was renamed or replaced in the setup screen: the
		// demo keeps a store for each name, so a new name has new mail.
		m.logf("(account %q is now %q: new demo store)", m.acct, name)
		m.acct, m.ids = name, m.storeIDs()
		return
	}
	now := m.storeIDs()
	saved := removedIDs()
	var chosen map[string]bool
	if m.noCopy {
		chosen = removedNoCopy()
	}
	for id := range m.ids {
		if !now[id] && !saved[id] {
			if chosen[id] {
				m.logf("(%s was removed with keep_removed off: no copy, as the option says)", id)
				delete(m.ids, id)
				continue
			}
			logb, _ := os.ReadFile(filepath.Join(config.DataDir(), "removed", "removed.log"))
			var files []string
			filepath.WalkDir(config.DataDir(), func(p string, d os.DirEntry, err error) error {
				if err == nil && !d.IsDir() {
					files = append(files, p)
				}
				return nil
			})
			cfgb, _ := os.ReadFile(filepath.Join(config.DataDir(), "config.toml"))
			m.fail("message %s is gone, and DataDir()/removed has no copy\nremoved.log:\n%s\nfiles: %q\nconfig:\n%s", id, logb, files, cfgb)
		}
	}
}

// removedNoCopy gives the Message-IDs that removed.log lists under a
// removal with no copy. Only keep_removed = false makes such a removal.
func removedNoCopy() map[string]bool {
	ids := map[string]bool{}
	logb, _ := os.ReadFile(filepath.Join(config.DataDir(), "removed", "removed.log"))
	none := false
	for _, l := range strings.Split(string(logb), "\n") {
		if !strings.HasPrefix(l, "  ") {
			none = strings.HasSuffix(l, ", copy: none")
			continue
		}
		if i := strings.LastIndex(l, " | "); none && i >= 0 {
			ids[l[i+3:]] = true
		}
	}
	return ids
}

var _ = mail.FlagSeen
