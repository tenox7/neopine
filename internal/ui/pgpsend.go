package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/pgp"
	"github.com/tenox7/neopine/internal/plugin"
)

// Signed and encrypted mail (PGP/MIME, RFC 3156). In the send question
// G turns signing on and off, E encryption. The message is made when the
// user says yes, before the undo-send wait: gpg signs with the key of the
// From address and encrypts to every recipient and to the sender (so the
// copy in Sent can be read). Bcc recipients are hidden in the encrypted
// message. NeoPine first asks gpg in the background; when the key needs
// its passphrase it lends the terminal to gpg, as for decryption. The
// subject is not encrypted, and a postponed message is kept as written.

// onOff names a key of the send question with its state.
func onOff(name string, on bool) string {
	if on {
		return name + " (on)"
	}
	return name
}

// pgpWords says what PGP does to the message: "signed", "encrypted".
func (s *ComposeScreen) pgpWords() string {
	switch {
	case s.sign && s.encrypt:
		return "signed and encrypted"
	case s.sign:
		return "signed"
	case s.encrypt:
		return "encrypted"
	}
	return ""
}

type cryptoDoneMsg struct {
	o           *outgoing
	sign, enc   bool
	trust, ask  bool
	raw         []byte
	missing     []string // recipients with no key
	uncertified []string // recipients whose key the user has not certified
	err         error
}

// cryptoSend makes the signed or encrypted message, then queues it.
// trust: the user said yes to keys they have not certified.
func (a *App) cryptoSend(o *outgoing, sign, enc, trust bool) tea.Cmd {
	o.s.sending = true
	a.Status("PGP: making the message...")
	g := a.gpg
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), pgpTimeout)
		defer cancel()
		m := cryptoMsg(ctx, g, o, sign, enc, trust, false)
		return m
	}
}

// cryptoMsg runs the send filter, checks the keys and makes the message.
func cryptoMsg(ctx context.Context, g *pgp.GPG, o *outgoing, sign, enc, trust, ask bool) cryptoDoneMsg {
	m := cryptoDoneMsg{o: o, sign: sign, enc: enc, trust: trust, ask: ask}
	d := o.d
	from := d.From.Email
	if o.filter != "" {
		out, err := plugin.Run(o.filter, d.Body, map[string]string{"SUBJECT": d.Subject})
		if err != nil {
			m.err = fmt.Errorf("send filter: %w", err)
			return m
		}
		d.Body = out
		o.filter = ""
	}
	if sign && !g.SecretKey(ctx, from) {
		m.err = fmt.Errorf("your keyring has no secret key for %s: it cannot sign. G turns signing off", from)
		return m
	}
	var to, hidden []string
	if enc {
		seen := map[string]bool{}
		check := func(list []mail.Address, into *[]string) {
			for _, ad := range list {
				e := strings.ToLower(ad.Email)
				if e == "" || seen[e] {
					continue
				}
				seen[e] = true
				switch st, _ := g.PublicKey(ctx, ad.Email); st {
				case pgp.KeyNone:
					m.missing = append(m.missing, ad.Email)
				case pgp.KeyUncertified:
					m.uncertified = append(m.uncertified, ad.Email)
				}
				*into = append(*into, ad.Email)
			}
		}
		check(d.To, &to)
		check(d.Cc, &to)
		check(d.Bcc, &hidden)
		if len(m.missing) > 0 || len(m.uncertified) > 0 && !trust {
			return m
		}
		// To the sender too, so the copy in Sent can be read.
		if st, _ := g.PublicKey(ctx, from); st != pgp.KeyNone && !seen[strings.ToLower(from)] {
			to = append(to, from)
		}
	}
	d.QP = true // no line may change on the way: trailing spaces are encoded
	plain, err := d.Build()
	if err != nil {
		m.err = err
		return m
	}
	head, part := pgp.SplitMessage(plain)
	part = pgp.Canonical(part)
	var ct string
	var body []byte
	if enc {
		data, err := g.Encrypt(ctx, part, to, hidden, sign, from, trust, ask)
		if err != nil {
			m.err = err
			return m
		}
		ct, body = pgp.EncryptedBody(data)
	} else {
		sig, micalg, err := g.Sign(ctx, part, from, ask)
		if err != nil {
			m.err = err
			return m
		}
		ct, body = pgp.SignedBody(part, sig, micalg)
	}
	m.raw = pgp.JoinMessage(head, ct, body)
	return m
}

// cryptoDone: the message is made, or what is missing is told.
func (a *App) cryptoDone(m cryptoDoneMsg) tea.Cmd {
	s := m.o.s
	s.sending = false
	switch {
	case errors.Is(m.err, pgp.ErrPassphrase) && !m.ask:
		// The key needs its passphrase: gpg gets the terminal.
		s.sending = true
		g := *a.gpg
		var out cryptoDoneMsg
		return a.runTerm(func(w io.Writer) error {
			if g.TTY == "" {
				g.TTY = ttyName()
			}
			fmt.Fprintln(w, "\r\nNeoPine: gpg signs the message. It may ask for the passphrase of your key.")
			ctx, cancel := context.WithTimeout(context.Background(), pgpTimeout)
			defer cancel()
			out = cryptoMsg(ctx, &g, m.o, m.sign, m.enc, m.trust, true)
			return nil
		}, func(err error) tea.Msg {
			if out.o == nil {
				return cryptoDoneMsg{o: m.o, ask: true, err: err}
			}
			return out
		})
	case errors.Is(m.err, pgp.ErrCancelled):
		a.Status("Not sent: the passphrase was cancelled")
		return nil
	case m.err != nil:
		a.Error("Not sent: %v", m.err)
		return nil
	case len(m.missing) > 0:
		a.Error("Not sent: no key for %s. Import the key into gpg, or press E to send without encryption", strings.Join(m.missing, ", "))
		return nil
	case len(m.uncertified) > 0 && !m.trust:
		o := m.o
		a.Ask(fmt.Sprintf("You have not certified the key of %s. Encrypt to it anyway?", strings.Join(m.uncertified, ", ")), "n", func(a *App) tea.Cmd {
			return a.cryptoSend(o, m.sign, m.enc, true)
		})
		a.prompt.Note = "A key you have not certified (gpg --sign-key) may not be the person's own key."
		return nil
	}
	m.o.raw = m.raw
	return a.queueSend(m.o)
}

// isPGPMail tells whether a built message is signed or encrypted (for
// tests and the debug log).
func isPGPMail(raw []byte) bool {
	return bytes.Contains(raw, []byte("multipart/signed")) || bytes.Contains(raw, []byte("multipart/encrypted"))
}
