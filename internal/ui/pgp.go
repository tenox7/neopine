package ui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/pgp"
)

// PGP with the gpg program (internal/pgp). Reading: a signed message
// (PGP/MIME or inline) is checked when it is fetched, and an encrypted
// one decrypted, in the background with no passphrase question. When the
// key needs its passphrase, the message view lends the terminal to gpg
// (pinentry asks), as an editor gets it. A line under the header tells
// the result. Nothing decrypted is written to disk: only the message
// cache in memory has it.

const pgpTimeout = 60 * time.Second

// pgpState is what PGP found in a message.
type pgpState struct {
	kind      pgp.Kind
	sig       pgp.Signature // the signature, also one inside the encryption
	encrypted bool
	decrypted bool  // the parsed message is the decrypted one
	err       error // decryption failed; pgp.ErrPassphrase: it needs the terminal
	noGPG     bool  // gpg is not installed: not checked
	tried     bool  // the terminal was lent once for this message
}

type pgpDoneMsg struct {
	key    msgKey
	parsed *msg.Parsed // the decrypted message, or nil
	st     *pgpState
}

// checkPGP checks or decrypts a fetched message, in the background (ask
// false) or with the terminal (ask true). It returns the message to show
// (the decrypted one, or p) and the state; nil when it is not PGP.
func checkPGP(ctx context.Context, g *pgp.GPG, raw []byte, p *msg.Parsed, opts msg.Options, ask bool) (*msg.Parsed, *pgpState) {
	f := pgp.Find(raw)
	kind, data := f.Kind, f.Data
	if kind == pgp.None && p.Body != nil && p.Body.IsText() {
		if kind = pgp.InlineKind(p.Body.Body); kind != pgp.None {
			data = p.Body.Body
		}
	}
	if kind == pgp.None {
		return p, nil
	}
	st := &pgpState{kind: kind, encrypted: kind == pgp.Encrypted || kind == pgp.InlineEncrypted}
	if g == nil {
		st.noGPG = true
		return p, st
	}
	switch kind {
	case pgp.Signed:
		st.sig = g.Verify(ctx, f.Signed, f.Sig)
		return p, st
	case pgp.InlineSigned:
		text, sig := g.Clear(ctx, data)
		st.sig = sig
		if sig.Status == pgp.SigNone || len(text) == 0 {
			return p, st
		}
		return reparse(raw, text, opts), st
	}
	plain, sig, err := g.Decrypt(ctx, data, ask)
	if err != nil {
		st.err = err
		return p, st
	}
	st.decrypted, st.sig = true, sig
	whole := pgp.Decrypted(raw, plain)
	if sig.Status == pgp.SigNone {
		// Signed first, then encrypted: a multipart/signed inside.
		if in := pgp.Find(whole); in.Kind == pgp.Signed {
			st.sig = g.Verify(ctx, in.Signed, in.Sig)
		}
	}
	return reparse(raw, plain, opts), st
}

// reparse makes the message of the header of raw and the decrypted (or
// checked) text. Its pictures on the web are not loaded: a load would
// tell the sender, or anyone on the way, that the message was read.
func reparse(raw, plain []byte, opts msg.Options) *msg.Parsed {
	p, _ := msg.Parse(pgp.Decrypted(raw, plain), opts)
	keep := p.Images[:0]
	for _, im := range p.Images {
		if s := strings.ToLower(im.Src); !strings.HasPrefix(s, "http:") && !strings.HasPrefix(s, "https:") {
			keep = append(keep, im)
		}
	}
	p.Images = keep
	return p
}

// pgpLine is the line under the header; err tells it is a warning.
func (st *pgpState) line(preview bool) (text string, warn bool) {
	sig := st.sig.Text()
	switch {
	case st.noGPG:
		what := "signed"
		if st.encrypted {
			what = "encrypted"
		}
		return "PGP: " + what + ". gpg is not installed: not checked", false
	case !st.encrypted:
		return "PGP: " + sig, st.sig.Status == pgp.SigBad || st.sig.Status == pgp.SigError
	case st.decrypted && sig != "":
		return "PGP: encrypted, " + sig, st.sig.Status == pgp.SigBad
	case st.decrypted:
		return "PGP: encrypted (not signed)", false
	case errors.Is(st.err, pgp.ErrPassphrase) && preview:
		return "PGP: encrypted. Return opens it (gpg asks for your passphrase)", false
	case errors.Is(st.err, pgp.ErrPassphrase):
		return "PGP: encrypted. A click here gives gpg the terminal for your passphrase", false
	case errors.Is(st.err, pgp.ErrCancelled):
		return "PGP: encrypted, not decrypted: cancelled. A click here tries again", true
	case errors.Is(st.err, pgp.ErrNoSecretKey):
		return "PGP: encrypted for a key that is not in your keyring", true
	}
	return "PGP: encrypted, not decrypted: " + firstLine(fmt.Sprint(st.err)), true
}

// pgpHead adds the PGP line under the header.
func (s *ViewerScreen) pgpHead(a *App, w int) {
	st := s.c.pgp
	if st == nil {
		return
	}
	text, warn := st.line(s.preview)
	kind := lkPGP
	if warn {
		kind = lkPGPWarn
	}
	s.lines = append(s.lines, vline{kind: kind, text: "  " + msg.Truncate("[ "+msg.CleanLine(text)+" ]", max(10, w-3), "...")}, vline{kind: lkBody})
}

// needsTerm tells whether the message waits for gpg with the terminal.
func (st *pgpState) needsTerm() bool {
	return st != nil && st.encrypted && !st.decrypted && errors.Is(st.err, pgp.ErrPassphrase)
}

// decryptTerm lends the terminal to gpg to decrypt the message of the
// viewer: pinentry asks for the passphrase.
func (a *App) decryptTerm(s *ViewerScreen) tea.Cmd {
	if s.c == nil || s.c.pgp == nil || a.gpg == nil || s.preview {
		return nil
	}
	st := s.c.pgp
	st.tried = true
	k := msgKey{s.f.acct, s.f.name, s.uid}
	raw, parsed := s.c.raw.Raw, s.c.parsed
	opts := msg.Options{PreferHTML: a.cfg.General.ShowHTML == "prefer-html"}
	g := *a.gpg
	var out *pgpDoneMsg
	return a.runTerm(func(w io.Writer) error {
		if g.TTY == "" {
			g.TTY = ttyName()
		}
		fmt.Fprintln(w, "\r\nNeoPine: gpg decrypts the message. It may ask for the passphrase of your key.")
		ctx, cancel := context.WithTimeout(context.Background(), pgpTimeout)
		defer cancel()
		p, nst := checkPGP(ctx, &g, raw, parsed, opts, true)
		nst.tried = true
		out = &pgpDoneMsg{key: k, parsed: p, st: nst}
		return nil
	}, func(err error) tea.Msg {
		if out == nil {
			return pgpDoneMsg{key: k, st: &pgpState{kind: st.kind, encrypted: true, err: err, tried: true}}
		}
		return *out
	})
}

// ttyName names the terminal, for pinentry (GPG_TTY).
func ttyName() string {
	if t := os.Getenv("GPG_TTY"); t != "" || runtime.GOOS == "windows" {
		return t
	}
	cmd := exec.Command("tty")
	cmd.Stdin = os.Stdin
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// pgpDone: the terminal gave gpg its passphrase, or not.
func (a *App) pgpDone(m pgpDoneMsg) tea.Cmd {
	c, ok := msgCache[m.key]
	if !ok {
		return nil
	}
	if m.parsed != nil && m.st.decrypted {
		c.parsed = m.parsed
		c.imgs = newImageSet(m.parsed)
	}
	c.pgp = m.st
	cachePut(m.key, c)
	for _, sc := range a.stack {
		if v, ok := sc.(*ViewerScreen); ok && v.f.acct == m.key.acct && v.f.name == m.key.folder && v.uid == m.key.uid && v.c != nil {
			cc := c
			v.c = &cc
			v.rebuild()
		}
	}
	switch {
	case m.st.decrypted:
		a.Status("Decrypted")
	case m.st.err != nil:
		a.Error("Not decrypted: %v", m.st.err)
	}
	return nil
}

// funcExec runs a function as tea.Exec runs a program: the terminal is
// free while it runs.
type funcExec struct {
	run    func(w io.Writer) error
	stdout io.Writer
}

func (f *funcExec) Run() error {
	w := f.stdout
	if w == nil {
		w = io.Discard
	}
	return f.run(w)
}
func (f *funcExec) SetStdin(io.Reader)    {}
func (f *funcExec) SetStdout(w io.Writer) { f.stdout = w }
func (f *funcExec) SetStderr(io.Writer)   {}

// execFunc lends the terminal to a function (gpg and its pinentry).
func (a *App) execFunc(run func(w io.Writer) error, done func(error) tea.Msg) tea.Cmd {
	after := a.afterExec
	return tea.Exec(&funcExec{run: run}, func(err error) tea.Msg {
		if after != nil {
			after()
		}
		a.execs.Add(1)
		return done(err)
	})
}

// notDecrypted refuses to answer a message that is not decrypted yet:
// the answer would have none of its text.
func (a *App) notDecrypted(c cachedMsg) bool {
	if c.pgp.needsTerm() {
		a.Error("The message is encrypted and not decrypted yet: open it first (gpg asks for your passphrase)")
		return true
	}
	return false
}

// encryptAnswer: the answer to an encrypted message is encrypted too (E
// in the send question turns it off).
func (a *App) encryptAnswer(c cachedMsg) {
	if c.pgp == nil || !c.pgp.encrypted || a.gpg == nil {
		return
	}
	if s, ok := a.top().(*ComposeScreen); ok {
		s.encrypt = true
	}
}
