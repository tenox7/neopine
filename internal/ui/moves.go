package ui

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
)

// Moves that wait. D (to Trash) and V (to a folder) take the messages out
// of the view at once, but the server is told later: undo_seconds after
// the last D, V or U. Until then U brings the last ones back, and nothing
// has happened to the mail. undo_seconds = 0: the server is told at once.
//
// The moves of one wait go to the server together, one command for each
// folder pair. They go at once when the user leaves the folder, presses
// X, or quits. If NeoPine stops in another way (kill, power, a lost
// terminal), the moves that still wait are tried once (FinishMoves); what
// is not moved stays where it was. No mail is lost in any of these cases.
//
// A move is never a removal for good: that is purge.go, and it never waits.

// move is one D or V: messages of one folder that go to another one.
type move struct {
	acct   *Account
	folder string
	uv     uint32 // UIDVALIDITY of folder when the user chose the messages
	uids   []mail.UID
	dest   string
	local  *Account // dest is a folder of this local account (trash_folder = "local:NAME")
	create bool     // make dest first (V to a new folder)
	label  string   // dest in messages: Trash, or the name in quotes
	key    string   // the key that made it: D, V or !
	now    bool     // it does not wait
	at     time.Time
	// spam: the move is a spam report (spamJunk) or takes one back
	// (spamNotJunk): the messages get the keyword first (spam.go).
	spam spamKind

	// What run did.
	err  error
	left bool // copied, but the originals stay marked deleted (mail.ErrLeftDeleted)
	// markErr: the server did not take the keyword. The mail moved.
	markErr error
}

// undoCap: a move waits at most this many times undo_seconds, also when
// the user never stops.
const undoCap = 5

type movesDoneMsg struct {
	jobs []*move
	quit bool // part of quitting: errors also go to stderr after exit
}

type moveTickMsg struct{ seq int }

// msgsMsg is several results of one command, handled in order.
type msgsMsg []tea.Msg

// undoWait is how long a move waits; 0 = undo is off.
func (a *App) undoWait() time.Duration {
	return time.Duration(a.cfg.UndoWait()) * time.Second
}

// queueMove hides the messages and puts their move in the queue.
func (a *App) queueMove(f *Folder, m *move) tea.Cmd {
	if f == nil || len(m.uids) == 0 {
		return nil
	}
	m.acct, m.folder, m.uv, m.at = f.acct, f.name, f.state.UIDValidity, time.Now()
	wait := a.undoWait()
	// No wait when it would only hide an error (offline), or when the
	// server cannot finish a move (the mail comes back marked deleted).
	m.now = wait == 0 || m.acct.Offline || m.acct.leavesDeleted
	f.Hide(m.uids)
	a.moves = append(a.moves, m)
	if m.now {
		return a.startMoves(false)
	}
	a.moveSeq++
	a.status = "" // the waiting line shows (movesHint)
	return a.moveTimer()
}

// waiting returns the moves that wait for the timer: U can take them back.
func (a *App) waiting() []*move {
	var out []*move
	for _, m := range a.moves {
		if !m.now {
			out = append(out, m)
		}
	}
	return out
}

// moveTimer starts the wait again: undo_seconds from now, but no move
// waits longer than undoCap times that.
func (a *App) moveTimer() tea.Cmd {
	w := a.waiting()
	if a.noTimers || len(w) == 0 {
		return nil
	}
	wait := a.undoWait()
	due := time.Now().Add(wait)
	if limit := w[0].at.Add(undoCap * wait); limit.Before(due) {
		due = limit
	}
	seq := a.moveSeq
	return tea.Tick(max(0, time.Until(due)), func(time.Time) tea.Msg { return moveTickMsg{seq: seq} })
}

// startMoves sends moves to the server: all of them, or only those that
// do not wait. It returns nil when there is nothing to send.
func (a *App) startMoves(all bool) tea.Cmd {
	return a.movesCmd(all, false)
}

func (a *App) movesCmd(all, quit bool) tea.Cmd {
	var run, keep []*move
	for _, m := range a.moves {
		if all || m.now {
			run = append(run, m)
		} else {
			keep = append(keep, m)
		}
	}
	if len(run) == 0 {
		return nil
	}
	if !all && a.moving > 0 {
		return nil // they go together when the running ones are done
	}
	a.moves = keep
	if all {
		a.moveSeq++ // no timer is needed any more
	}
	a.moving++
	jobs := joinMoves(run)
	return func() tea.Msg {
		for _, j := range jobs {
			ctx, cancel := ctxT()
			j.run(ctx)
			cancel()
		}
		return movesDoneMsg{jobs: jobs, quit: quit}
	}
}

// joinMoves makes one move of the moves between the same two folders.
func joinMoves(list []*move) []*move {
	var out []*move
	for _, m := range list {
		i := slices.IndexFunc(out, func(o *move) bool {
			return o.acct == m.acct && o.folder == m.folder && o.uv == m.uv && o.dest == m.dest && o.local == m.local && o.spam == m.spam
		})
		if i < 0 {
			c := *m
			c.uids = slices.Clone(m.uids)
			out = append(out, &c)
			continue
		}
		for _, u := range m.uids {
			if !slices.Contains(out[i].uids, u) {
				out[i].uids = append(out[i].uids, u)
			}
		}
		out[i].create = out[i].create || m.create
	}
	return out
}

// run does the move on the server. It sets err or left.
func (m *move) run(ctx context.Context) {
	ctx = mail.WithUIDValidity(ctx, m.uv)
	st := m.acct.Store
	if m.local != nil {
		m.runLocal(ctx)
		return
	}
	if m.create {
		if err := st.CreateFolder(ctx, m.dest); err != nil {
			m.err = fmt.Errorf("cannot create %s, nothing saved: %w", m.label, err)
			return
		}
	}
	// A spam report: the keyword first, so the message has it when it
	// comes to the Junk folder (a server learns from one or the other).
	// A server that takes no keyword still gets the move.
	m.markErr = markSpam(ctx, st, m.folder, m.uids, m.spam)
	err := st.Move(ctx, m.folder, m.uids, m.dest)
	switch {
	case errors.Is(err, mail.ErrLeftDeleted):
		m.left = true
	case err != nil:
		m.err = fmt.Errorf("move to %s failed, nothing deleted: %w", m.label, err)
	}
}

// runLocal moves to a folder of the local account: a copy there first,
// then the originals are removed here.
func (m *move) runLocal(ctx context.Context) {
	st := m.acct.Store
	if err := copyToLocal(ctx, m.acct, m.folder, m.uids, m.local, m.dest); err != nil {
		m.err = fmt.Errorf("move to %s failed, nothing deleted: %w", m.label, err)
		return
	}
	if err := st.SetFlags(ctx, m.folder, m.uids, []mail.Flag{mail.FlagDeleted}, true); err != nil {
		m.err = fmt.Errorf("copied to %s, but not removed here: %w", m.label, err)
		return
	}
	err := st.Expunge(ctx, m.folder, m.uids)
	switch {
	case errors.Is(err, mail.ErrExpungeAll):
		m.left = true
	case err != nil:
		m.err = fmt.Errorf("copied to %s, but not removed here: %w", m.label, err)
	}
}

// handleMoveTick: the wait is over.
func (a *App) handleMoveTick(m moveTickMsg) tea.Cmd {
	if m.seq != a.moveSeq {
		return nil // a later D, V or U started the wait again
	}
	return a.startMoves(true)
}

// handleMovesDone shows what the server did and reloads the folder once
// no move runs any more.
func (a *App) handleMovesDone(m movesDoneMsg) tea.Cmd {
	a.moving = max(0, a.moving-1)
	quit := m.quit || a.movesIdle != nil // quitting waits for these
	f := a.folder
	var okN int
	var okLabel, left string
	var fail, noMark error
	for _, j := range m.jobs {
		here := f != nil && f.acct == j.acct && f.name == j.folder
		switch {
		case j.err != nil:
			// Nothing moved: the messages show again.
			if here {
				f.Unhide(j.uids, false)
			}
			if fail == nil {
				fail = j.err
			}
			a.debugf("move %s/%s: %v", j.acct.Name(), j.folder, j.err)
			if quit {
				a.closeErrs.Store(j.acct.Name()+" "+j.folder, j.err)
			}
		case j.left:
			// They come back marked deleted. Later moves of this account
			// do not wait: the wait would only delay this.
			j.acct.leavesDeleted = true
			if here {
				f.Unhide(j.uids, false)
			}
			left = fmt.Sprintf("%s copied to %s. The server cannot remove only them, so they stay marked deleted here", capital(count(len(j.uids))), j.label)
		default:
			j.at = time.Now()
			a.lastMove = j
			if here {
				f.Gone(j.uids)
			}
			if okLabel != "" && okLabel != j.label {
				okLabel = "other folders"
			} else {
				okLabel = j.label
			}
			okN += len(j.uids)
			if j.markErr != nil && noMark == nil {
				noMark = j.markErr
				a.debugf("spam mark %s/%s: %v", j.acct.Name(), j.folder, j.markErr)
			}
		}
	}
	switch {
	case fail != nil:
		a.syncOffline()
		a.Error("%v", fail)
	case left != "":
		a.Status("%s", left)
	case okN > 0 && noMark != nil:
		a.Status("%s moved to %s. The server did not take the mark (%s)", capital(count(okN)), okLabel, firstLine(noMark.Error()))
	case okN > 0:
		a.Status("%s moved to %s", capital(count(okN)), okLabel)
	}
	var cmds []tea.Cmd
	cmds = append(cmds, a.startMoves(false)) // those that came meanwhile
	if a.moving > 0 {
		return tea.Batch(cmds...)
	}
	// A reload that started before now may not know the moves: drop it.
	a.reloadMin = a.reloadSeq + 1
	if f != nil {
		cmds = append(cmds, a.openCmd(f.acct, f.name, true, false))
	}
	if a.cur != nil && a.cur.Store != nil {
		cmds = append(cmds, a.foldersCmd(a.cur))
	}
	if idle := a.movesIdle; idle != nil {
		a.movesIdle = nil
		cmds = append(cmds, idle(a))
	}
	return tea.Batch(cmds...)
}

// undoKey is U. A message marked deleted is unmarked, as in Pine (handled
// is false: the caller does it). Else the last waiting D or V of the folder
// is taken back: its messages show again and the cursor goes to them.
func (a *App) undoKey(f *Folder, targets []mail.UID) (cmd tea.Cmd, undone, handled bool) {
	if f == nil {
		return nil, false, false
	}
	for _, u := range targets {
		if f.Flags(u).Has(mail.FlagDeleted) {
			return nil, false, false
		}
	}
	for i := len(a.moves) - 1; i >= 0; i-- {
		m := a.moves[i]
		if m.now || m.acct != f.acct || m.folder != f.name {
			continue
		}
		a.moves = slices.Delete(a.moves, i, i+1)
		a.moveSeq++
		n := f.Unhide(m.uids, true)
		text := fmt.Sprintf("Undone: %s back in %q", plural2(n, "1 message is", "%d messages are"), f.name)
		if rest := countMoves(a.waiting()); rest > 0 {
			text += fmt.Sprintf(". %s", plural2(rest, "1 more waits", "%d more wait"))
		}
		a.Status("%s", text)
		return a.moveTimer(), true, true
	}
	if l := a.lastMove; l != nil && l.acct == f.acct && l.folder == f.name && time.Since(l.at) < 10*time.Minute {
		a.lastMove = nil
		a.Status("Nothing to undo: the mail is in %s already. Open that folder and press V to move it back", l.label)
		return nil, false, true
	}
	return nil, false, false
}

// nameUndo names the U key "Undo" while moves or a sent message wait.
func nameUndo(a *App, keys []Key) {
	if len(a.waiting()) == 0 && len(a.sendsWaiting()) == 0 {
		return
	}
	for i := range keys {
		if keys[i].Label == "U" {
			keys[i].Name = "Undo"
		}
	}
}

func countMoves(list []*move) int {
	n := 0
	for _, m := range list {
		n += len(m.uids)
	}
	return n
}

// movesHint is the line shown while moves wait and nothing else is on the
// status line.
func (a *App) movesHint() string {
	switch a.top().(type) {
	case *IndexScreen, *ViewerScreen: // where U works
	default:
		return ""
	}
	w := a.waiting()
	n := countMoves(w)
	if n == 0 {
		return ""
	}
	last := w[len(w)-1]
	where, same := last.label, true
	for _, m := range w {
		same = same && m.label == last.label
	}
	if !same {
		return fmt.Sprintf("%s to move. U undoes the last %s", plural2(n, "1 message waits", "%d messages wait"), last.key)
	}
	return fmt.Sprintf("%s for %s. U undoes the last %s", plural2(n, "1 message waits", "%d messages wait"), where, last.key)
}

// quitMoves is the first step of quitting: the waiting moves go to the
// server, and quitting goes on when no move runs any more.
func (a *App) quitMoves() tea.Cmd {
	cmd := a.movesCmd(true, true)
	if a.moving == 0 {
		return a.nextQuitStep(a)
	}
	a.Status("Moving mail before quitting...")
	a.movesIdle = a.nextQuitStep
	return cmd
}

// dropMoves forgets the waiting moves of a folder whose UIDs name other
// messages now (a new UIDVALIDITY). Nothing was moved.
func (a *App) dropMoves(ac *Account, folder string) {
	n := 0
	a.moves = slices.DeleteFunc(a.moves, func(m *move) bool {
		if m.acct != ac || m.folder != folder {
			return false
		}
		n += len(m.uids)
		return true
	})
	if n > 0 {
		a.Error("%q was made again on the server. %s not moved", folder, plural2(n, "1 message was", "%d messages were"))
	}
}

// movesOf takes the waiting moves that need an account out of the queue
// and returns a function that does them. The account closes (removed or
// changed in Setup): as at quit, its moves go first. Call the function
// off the event loop, before the store closes.
func (a *App) movesOf(ac *Account) func() {
	var run []*move
	a.moves = slices.DeleteFunc(a.moves, func(m *move) bool {
		if m.acct != ac && m.local != ac {
			return false
		}
		run = append(run, m)
		return true
	})
	jobs := joinMoves(run)
	return func() {
		for _, j := range jobs {
			ctx, cancel := ctxT()
			j.run(ctx)
			cancel()
			if j.err != nil {
				a.debugf("move %s/%s before the account closed: %v", j.acct.Name(), j.folder, j.err)
			}
		}
	}
}

// FinishMoves runs, after the program ended without a quit (a signal, a
// lost terminal), the moves that still wait. It tries for at most d and
// returns what to tell the user. What is not moved stays where it was.
func (a *App) FinishMoves(d time.Duration) []string {
	if len(a.moves) == 0 {
		return nil
	}
	jobs := joinMoves(a.moves)
	a.moves = nil
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	var out []string
	// Local mailboxes write a removal when they close.
	stores := map[mail.Store]bool{}
	defer func() {
		for st := range stores {
			st.Close()
		}
	}()
	for _, j := range jobs {
		j.run(ctx)
		stores[j.acct.Store] = true
		if j.local != nil {
			stores[j.local.Store] = true
		}
		who := fmt.Sprintf("%s %q", j.acct.Name(), j.folder)
		switch {
		case j.err != nil:
			out = append(out, fmt.Sprintf("%s: %s not moved to %s, still in the folder: %v", who, count(len(j.uids)), j.label, j.err))
		case j.left:
			out = append(out, fmt.Sprintf("%s: %s copied to %s; the originals stay marked deleted", who, count(len(j.uids)), j.label))
		default:
			out = append(out, fmt.Sprintf("%s: %s moved to %s", who, count(len(j.uids)), j.label))
		}
	}
	return out
}
