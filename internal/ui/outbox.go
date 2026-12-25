package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/plugin"
)

// Undo send. ^X, then y: the composer leaves the screen at once, and the
// message waits undo_send_seconds (default 10) before it goes to the
// server. While it waits, U takes it back: the composer opens again as it
// was. Quit sends the waiting messages at once. When NeoPine stops in
// another way (a signal, a lost terminal) main tries them once
// (FinishSends).
//
// The local copy of the message (interrupted/, autosave) stays until the
// server took the message. So after a kill, a crash or a failed send, C
// offers it again: no message is lost. A send that fails opens its
// composer again.

// outgoing is a message that waits to be sent, or is being sent.
type outgoing struct {
	s       *ComposeScreen
	d       *msg.Draft
	ac      *Account
	filter  string // send filter command, "" = none
	fcc     string // copy to this folder, "" = none
	raw     []byte // the message made already (signed or encrypted: pgpsend.go)
	at      time.Time
	due     time.Time
	running bool          // the send command was started
	done    chan struct{} // closed when the send command ends
	res     sentMsg       // its result, set before done closes
}

type sendTickMsg struct{ o *outgoing }

// sendClockMsg redraws the seconds of the waiting line.
type sendClockMsg struct{}

// sendWait is how long a sent message waits; 0 = undo send is off.
func (a *App) sendWait() time.Duration {
	return time.Duration(a.cfg.SendWait()) * time.Second
}

// queueSend sends a message the user confirmed: at once (no wait: the
// composer shows "Sending..." until the server answers) or after the
// wait (the composer leaves the screen now).
func (a *App) queueSend(o *outgoing) tea.Cmd {
	o.at = time.Now()
	o.done = make(chan struct{})
	a.outbox = append(a.outbox, o)
	wait := a.sendWait()
	if wait == 0 || o.ac.Offline {
		// Offline: a wait would only hide the error.
		o.s.sending = true
		a.Status("Sending mail...")
		return a.runSend(o)
	}
	o.due = o.at.Add(wait)
	o.s.autosave(a) // the copy is the message as it is sent
	a.removeScreen(o.s)
	a.status = "" // the waiting line shows (sendsHint)
	var cmds []tea.Cmd
	if !a.noTimers {
		cmds = append(cmds, tea.Tick(wait, func(time.Time) tea.Msg { return sendTickMsg{o} }))
		if !a.sendClock {
			a.sendClock = true
			cmds = append(cmds, sendClock())
		}
	}
	return tea.Batch(cmds...)
}

func sendClock() tea.Cmd {
	return tea.Tick(time.Second, func(time.Time) tea.Msg { return sendClockMsg{} })
}

// removeScreen takes a screen out of the stack, wherever it is.
func (a *App) removeScreen(s Screen) {
	for i, sc := range a.stack {
		if sc == s {
			a.stack = append(a.stack[:i], a.stack[i+1:]...)
			a.keyPage = 0
			return
		}
	}
}

// sendsWaiting returns the messages that wait for their time: U can take
// them back.
func (a *App) sendsWaiting() []*outgoing {
	var out []*outgoing
	for _, o := range a.outbox {
		if !o.running {
			out = append(out, o)
		}
	}
	return out
}

// sending tells whether a send command runs now.
func (a *App) sending() bool {
	return slices.ContainsFunc(a.outbox, func(o *outgoing) bool { return o.running })
}

// runSend starts the send command of a message.
func (a *App) runSend(o *outgoing) tea.Cmd {
	o.running = true
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		res := o.deliver(ctx)
		o.res = res
		close(o.done)
		return res
	}
}

// deliver runs the send filter, builds the message and sends it.
func (o *outgoing) deliver(ctx context.Context) sentMsg {
	d, ac := o.d, o.ac
	res := sentMsg{screen: o.s, acct: ac, out: o}
	if o.filter != "" && o.raw == nil {
		out, err := plugin.Run(o.filter, d.Body, map[string]string{"SUBJECT": d.Subject})
		if err != nil {
			res.err = fmt.Errorf("send filter: %w", err)
			return res
		}
		d.Body = out
		o.filter = "" // a second try must not filter twice
	}
	raw := o.raw
	if raw == nil {
		var err error
		if raw, err = d.Build(); err != nil {
			res.err = err
			return res
		}
	}
	sent, err := deliver(ctx, ac, d, raw, o.fcc)
	res.err = err
	if sent {
		res.n = len(d.Recipients())
		if err == nil {
			res.fcc = o.fcc
		}
	}
	return res
}

// handleSendTick: the wait of a message is over.
func (a *App) handleSendTick(m sendTickMsg) tea.Cmd {
	if !slices.Contains(a.outbox, m.o) || m.o.running {
		return nil // taken back, or sent already (quit)
	}
	return a.runSend(m.o)
}

func (a *App) handleSendClock() tea.Cmd {
	if len(a.sendsWaiting()) == 0 || a.noTimers {
		a.sendClock = false
		return nil
	}
	return sendClock()
}

// undoSend is U while a message waits to be sent and it is newer than
// every move that waits: the composer opens again.
func (a *App) undoSend() (tea.Cmd, bool) {
	w := a.sendsWaiting()
	if len(w) == 0 {
		return nil, false
	}
	o := w[len(w)-1]
	if m := a.waiting(); len(m) > 0 && m[len(m)-1].at.After(o.at) {
		return nil, false // U is for the move: it is newer
	}
	a.outbox = slices.DeleteFunc(a.outbox, func(x *outgoing) bool { return x == o })
	s := o.s
	s.sending = false
	a.Push(s)
	a.Status("Not sent: the message is open again. ^X sends it")
	return s.autosaveTick(a), true
}

// undoSendScreen tells whether U on the top screen can take a message
// back: the screens that do not take typed text.
func (a *App) undoSendScreen() bool {
	switch a.top().(type) {
	case *IndexScreen, *ViewerScreen, *MainMenu, *FolderList, *SearchScreen, *AddrBookScreen, *TextScreen, *AttachScreen:
		return true
	}
	return false
}

// sendsHint is the line shown while a message waits to be sent.
func (a *App) sendsHint() string {
	if !a.undoSendScreen() {
		return ""
	}
	w := a.sendsWaiting()
	if len(w) == 0 {
		return ""
	}
	o := w[len(w)-1]
	if m := a.waiting(); len(m) > 0 && m[len(m)-1].at.After(o.at) {
		return "" // the moves' line: U is for them
	}
	left := max(1, int(time.Until(o.due).Round(time.Second)/time.Second))
	text := fmt.Sprintf("Sending to %s in %d s. U takes it back", recipientsText(o.d), left)
	if n := len(w); n > 1 {
		text = fmt.Sprintf("%d messages wait to be sent. To %s in %d s: U takes it back", n, recipientsText(o.d), left)
	}
	return text
}

// recipientsText names the recipients of a message in a few words.
func recipientsText(d *msg.Draft) string {
	list := d.Recipients()
	if len(list) == 0 {
		return "nobody"
	}
	first := list[0]
	for _, ad := range append(append(append([]mail.Address{}, d.To...), d.Cc...), d.Bcc...) {
		if strings.EqualFold(ad.Email, first) {
			if ad.Name != "" {
				first = ad.Name
			}
			break
		}
	}
	if len(list) > 1 {
		return fmt.Sprintf("%s and %d more", first, len(list)-1)
	}
	return first
}

// handleSent: the server answered a send.
func (a *App) handleSent(m sentMsg) tea.Cmd {
	s := m.screen
	if o := m.out; o != nil {
		a.outbox = slices.DeleteFunc(a.outbox, func(x *outgoing) bool { return x == o })
	}
	s.sending = false
	idle := a.sendsIdle
	if m.err != nil && m.n == 0 {
		var cmds []tea.Cmd
		again := ""
		if s.dropped(a) {
			// The composer had left the screen: it comes back, so the
			// message is not lost.
			a.Push(s)
			cmds = append(cmds, s.autosaveTick(a))
			again = ". The message is open again"
		}
		if idle != nil {
			// Quitting stops: the user sees the message first.
			a.sendsIdle, a.quitQueue = nil, nil
			again += ". NeoPine did not quit"
		}
		a.syncOffline()
		a.Error("Send failed: %v%s", m.err, again)
		return tea.Batch(cmds...)
	}
	// Sent: the composer goes.
	s.dropSaved()
	a.removeScreen(s)
	var cmds []tea.Cmd
	if r := s.reply; r != nil && r.acct != nil && r.acct.Store != nil {
		flag := mail.FlagAnswered
		if r.forward {
			flag = mail.FlagForwarded
		}
		if f := a.folder; f != nil && f.acct == r.acct && f.name == r.folder {
			if e := f.envs[r.uid]; !r.resumed || (e != nil && sameMsgID(e.MessageID, r.msgID)) {
				f.SetFlag(r.uid, flag, true)
			}
		}
		cmds = append(cmds, a.op("", false, func(ctx context.Context) error {
			if r.resumed {
				envs, err := r.acct.Store.Envelopes(ctx, r.folder, []mail.UID{r.uid})
				if err != nil || len(envs) != 1 || !sameMsgID(envs[0].MessageID, r.msgID) {
					return nil // moved or gone: flag nothing
				}
			}
			return r.acct.Store.SetFlags(ctx, r.folder, []mail.UID{r.uid}, []mail.Flag{flag}, true)
		}))
	}
	switch {
	case m.err != nil:
		a.Error("%v", m.err)
	case m.fcc != "":
		a.Status("Message sent and copied to %q", m.fcc)
	default:
		a.Status("Message sent")
	}
	a.plugins.Fire(plugin.EventSent, map[string]string{"ACCOUNT": m.acct.Name()})
	if a.folder != nil && a.folder.acct == m.acct {
		cmds = append(cmds, a.openCmd(m.acct, a.folder.name, true, false))
	}
	if idle != nil && len(a.outbox) == 0 {
		a.sendsIdle = nil
		cmds = append(cmds, idle(a))
	}
	return tea.Batch(cmds...)
}

// quitSends is the first step of quitting: the waiting messages go now,
// and quitting goes on when the server took every one.
func (a *App) quitSends() tea.Cmd {
	return a.flushSends(a.nextQuitStep)
}

// flushSends starts every waiting message now and runs then when no
// message is being sent any more.
func (a *App) flushSends(then func(a *App) tea.Cmd) tea.Cmd {
	if len(a.outbox) == 0 {
		return then(a)
	}
	var cmds []tea.Cmd
	for _, o := range a.outbox {
		if !o.running {
			cmds = append(cmds, a.runSend(o))
		}
	}
	a.Status("Sending mail before quitting...")
	a.sendsIdle = then
	return tea.Batch(cmds...)
}

// sendsOf tells whether a message of the account waits or is being sent.
func (a *App) sendsOf(ac *Account) bool {
	return slices.ContainsFunc(a.outbox, func(o *outgoing) bool { return o.ac == ac })
}

// outboxCopy tells whether a local copy (interrupted/) belongs to a
// message that waits or is being sent: C must not offer it.
func (a *App) outboxCopy(path string) bool {
	return slices.ContainsFunc(a.outbox, func(o *outgoing) bool { return o.s.savePath() == path })
}

// FinishSends runs, after the program ended without a quit (a signal, a
// lost terminal), the messages that still wait, and waits for those being
// sent. It tries for at most d and returns what to tell the user. A
// message that did not go keeps its local copy: C offers it at the next
// start.
func (a *App) FinishSends(d time.Duration) []string {
	if len(a.outbox) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	var out []string
	for _, o := range a.outbox {
		who := recipientsText(o.d)
		var res sentMsg
		if !o.running {
			o.running = true
			res = o.deliver(ctx)
		} else {
			select {
			case <-o.done:
				res = o.res
			case <-ctx.Done():
				out = append(out, fmt.Sprintf("the message to %s was still being sent when NeoPine stopped; it may not have gone. Its copy stays: C offers it", who))
				continue
			}
		}
		switch {
		case res.n == 0:
			out = append(out, fmt.Sprintf("the message to %s was not sent: %v. Its copy stays: C offers it", who, res.err))
		case res.err != nil:
			o.s.dropSaved()
			out = append(out, fmt.Sprintf("the message to %s was sent: %v", who, res.err))
		default:
			o.s.dropSaved()
			out = append(out, fmt.Sprintf("the message to %s was sent", who))
		}
	}
	a.outbox = nil
	return out
}
