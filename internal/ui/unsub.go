package ui

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// Unsubscribe from a mailing list (the Z key in the message text).
//
// A sender of bulk mail writes in the header how to leave the list
// (List-Unsubscribe, msg.Unsubscribe). The message text then has the
// line "[ Mailing list: Z unsubscribes ]". Z asks first, and tells what
// goes where. There are three ways, in this order:
//
//	one-click  a web request to the sender (RFC 8058), when the mail
//	           offers it;
//	mail       a mail from the user to the address of the list;
//	browser    the page of the list in the browser.
//
// A way that failed is not tried again for that message: the next Z
// takes the next way (RFC 2369).
//
// Every way tells the sender that the address of the user works. That
// is good for a newsletter and bad for spam, so nothing goes out before
// the user says yes, and the question in a Junk folder says so.

type unsubWay int

const (
	unsubNone     unsubWay = iota
	unsubOneClick          // a web request
	unsubMail              // a mail to the list
	unsubBrowser           // a page in the browser
)

// unsubState is what NeoPine did about the list of one message in this
// session.
type unsubState struct {
	info   *msg.Unsubscribe
	acct   *Account
	done   unsubWay          // the way that worked; unsubNone = none yet
	busy   bool              // a request is on its way
	failed map[unsubWay]bool // the next Z takes another way
}

// unsubTimeout is how long a web request to a list can take.
const unsubTimeout = 30 * time.Second

type unsubDoneMsg struct {
	key  msgKey
	way  unsubWay
	to   string // the host or the address the request went to
	sent bool   // the request went out; an error then is about the copy in Sent
	err  error
}

// ways gives the ways NeoPine has for the list, the best first.
func (st *unsubState) ways(a *App) []unsubWay {
	u := st.info
	var out []unsubWay
	// No DKIM result is asked for. RFC 8058 tells the sender to sign such
	// a mail, but many mail servers do not write their result where a
	// mail program can trust it, and the way that is left then is worse:
	// the address answers a POST only (a browser gets an error or a file),
	// and the browser sends the cookies of the user. This request has no
	// cookie and follows no redirect, and the user saw the host and said
	// yes. A signature would not say more about the host: any sender can
	// sign its own mail.
	if u.OneClick && a.webimg != nil {
		out = append(out, unsubOneClick)
	}
	if ac := st.acct; u.Mail != nil && ac != nil && ac.Sender != nil && ac.Cfg.Email != "" {
		out = append(out, unsubMail)
	}
	if u.Web != "" {
		out = append(out, unsubBrowser)
	}
	return out
}

// way gives the way the next Z takes: the first that did not fail. When
// all failed, it starts with the first again (the network may be back).
// unsubNone = NeoPine has no way for this list.
func (st *unsubState) way(a *App) unsubWay {
	ways := st.ways(a)
	for _, w := range ways {
		if !st.failed[w] {
			return w
		}
	}
	if len(ways) == 0 {
		return unsubNone
	}
	clear(st.failed)
	return ways[0]
}

// unsubOf gives the state of the list of the message on the screen, and
// its key. nil: the message names no way to unsubscribe.
func (s *ViewerScreen) unsubOf(a *App) (*unsubState, msgKey) {
	k := msgKey{s.f.acct, s.f.name, s.uid}
	if s.c == nil || s.attached {
		// An attached message was sent to another person, or long ago:
		// its list is not one to leave from here.
		return nil, k
	}
	if st := a.unsubs[k]; st != nil {
		return st, k
	}
	u := s.c.parsed.Unsubscribe()
	if u == nil {
		return nil, k
	}
	return &unsubState{info: u, acct: s.f.acct, failed: map[unsubWay]bool{}}, k
}

// unsubNote is the line of the message text that says the message is
// from a mailing list. "": it is not, or it names no way to leave.
func (s *ViewerScreen) unsubNote(a *App) string {
	st, _ := s.unsubOf(a)
	switch {
	case st == nil:
		return ""
	case st.busy:
		return "[ Mailing list: the unsubscribe request is on its way ]"
	case st.done != unsubNone:
		return "[ Mailing list: unsubscribe request sent ]"
	case len(st.ways(a)) == 0:
		return "" // a mail address only, and this account cannot send
	}
	return "[ Mailing list: Z unsubscribes ]"
}

// webHost is the host of a web address of a mail, for a question.
func webHost(address string) string {
	u, err := url.Parse(address)
	if err != nil {
		return ""
	}
	return u.Host
}

// unsubscribe asks, and then asks the list to take the user off (Z).
func (s *ViewerScreen) unsubscribe(a *App) tea.Cmd {
	if s.c == nil {
		return nil
	}
	st, k := s.unsubOf(a)
	if st == nil {
		a.Status("This message names no way to unsubscribe (no List-Unsubscribe header)")
		return nil
	}
	switch {
	case st.busy:
		a.Status("The unsubscribe request is on its way")
		return nil
	case st.done != unsubNone:
		a.Status("The unsubscribe request for this message was sent already")
		return nil
	}
	u, way := st.info, st.way(a)
	var (
		ask string
		run func(a *App) tea.Cmd
	)
	switch way {
	case unsubOneClick:
		host := webHost(u.Web)
		ask = fmt.Sprintf("Unsubscribe from this list? A web request goes to %s", host)
		run = func(a *App) tea.Cmd { return a.unsubWeb(k, host, u.Web) }
	case unsubMail:
		from, to := st.acct.Cfg.Email, strings.Join(u.Mail.To, ", ")
		ask = fmt.Sprintf("Unsubscribe from this list? A mail goes from %s to %s", from, to)
		run = func(a *App) tea.Cmd { return a.unsubMail(k, st.acct, u.Mail) }
	case unsubBrowser:
		ask = fmt.Sprintf("Unsubscribe from this list? The browser opens a page of %s", webHost(u.Web))
		run = func(a *App) tea.Cmd { return a.openURL(u.Web) }
	default:
		a.Error("This list takes an unsubscribe mail only, and %s cannot send mail", st.acct.Name())
		return nil
	}
	a.Ask(ask, "n", func(a *App) tea.Cmd {
		if way == unsubBrowser {
			return run(a) // NeoPine cannot know what the user does on the page
		}
		if a.unsubs == nil {
			a.unsubs = map[msgKey]*unsubState{}
		}
		a.unsubs[k] = st
		st.busy = true
		a.rebuildUnsub(k)
		a.Status("Unsubscribing...")
		return run(a)
	})
	if s.f.role == mail.RoleJunk {
		a.prompt.Note = "This message is in the Junk folder. An unsubscribe tells the sender that your address works: do not answer spam."
	}
	return nil
}

// unsubWeb sends the one-click request.
func (a *App) unsubWeb(k msgKey, host, address string) tea.Cmd {
	client := a.webimg
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), unsubTimeout)
		defer cancel()
		err := client.OneClick(ctx, address)
		return unsubDoneMsg{key: k, way: unsubOneClick, to: host, sent: err == nil, err: err}
	}
}

// unsubMail sends the mail a list asks for, and keeps a copy in Sent as
// for any mail the user sends. The From line has the address alone: the
// list needs no name.
func (a *App) unsubMail(k msgKey, ac *Account, m *msg.UnsubMail) tea.Cmd {
	d := &msg.Draft{
		From:    mail.Address{Email: ac.Cfg.Email},
		Subject: m.Subject,
		Body:    m.Body,
		Headers: map[string]string{"User-Agent": "NeoPine/" + Version},
	}
	for _, ad := range m.To {
		d.To = append(d.To, mail.Address{Email: ad})
	}
	if d.Subject == "" {
		d.Subject = "unsubscribe"
	}
	if d.Body == "" {
		d.Body = "unsubscribe\n"
	}
	fcc := ""
	if !ac.SavesSent() {
		fcc = ac.FolderFor(mail.RoleSent)
	}
	to := strings.Join(m.To, ", ")
	return func() tea.Msg {
		raw, err := d.Build()
		if err != nil {
			return unsubDoneMsg{key: k, way: unsubMail, to: to, err: err}
		}
		ctx, cancel := ctxT()
		defer cancel()
		sent, err := deliver(ctx, ac, d, raw, fcc)
		return unsubDoneMsg{key: k, way: unsubMail, to: to, sent: sent, err: err}
	}
}

// unsubDone: a request came back.
func (a *App) unsubDone(m unsubDoneMsg) {
	st := a.unsubs[m.key]
	if st == nil {
		return
	}
	st.busy = false
	defer a.rebuildUnsub(m.key)
	if !m.sent {
		st.failed[m.way] = true
		next := ""
		switch st.way(a) {
		case m.way:
			next = " Z tries again"
		case unsubOneClick:
			next = " Z again: a web request to the sender"
		case unsubMail:
			next = " Z again: a mail to the list"
		case unsubBrowser:
			next = " Z again: the page of the list in the browser"
		}
		a.Error("Unsubscribe failed: %v.%s", m.err, next)
		return
	}
	st.done = m.way
	switch {
	case m.err != nil:
		a.Error("Unsubscribe mail to %s: %v", m.to, m.err)
	case m.way == unsubOneClick:
		a.Status("Unsubscribe request sent: %s said OK", m.to)
	default:
		a.Status("Unsubscribe mail sent to %s", m.to)
	}
}

// rebuildUnsub lays out again the screens that show the message: its
// mailing list line changed.
func (a *App) rebuildUnsub(k msgKey) {
	for _, sc := range a.stack {
		if v, ok := sc.(*ViewerScreen); ok && v.f.acct == k.acct && v.f.name == k.folder && v.uid == k.uid {
			v.rebuild()
		}
	}
}
