package ui

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/pgp"
)

// Tests of PGP in the App. Each test has a keyring of its own in a
// temporary folder: never the user's. Keys: you@ and friend@ (no
// passphrase), pass@ (passphrase "pw"), and dave@ (only the public key,
// not certified).

type testKeys struct {
	g    *pgp.GPG
	home string
}

func pgpKeys(t *testing.T) *testKeys {
	t.Helper()
	path, err := exec.LookPath("gpg")
	if err != nil {
		t.Skip("gpg is not installed")
	}
	mk := func() string {
		h, err := os.MkdirTemp("", "npg") // short: the agent's socket path has a limit
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			exec.Command("gpgconf", "--homedir", h, "--kill", "gpg-agent").Run()
			os.RemoveAll(h)
		})
		if err := os.WriteFile(filepath.Join(h, "gpg-agent.conf"), []byte("pinentry-program /usr/bin/false\nallow-loopback-pinentry\ndefault-cache-ttl 0\nmax-cache-ttl 0\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return h
	}
	home, other := mk(), mk()
	run := func(h string, stdin []byte, args ...string) []byte {
		t.Helper()
		cmd := exec.Command(path, append([]string{"--batch", "--homedir", h}, args...)...)
		cmd.Stdin = bytes.NewReader(stdin)
		var e bytes.Buffer
		cmd.Stderr = &e
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("gpg %v: %v: %s", args, err, e.String())
		}
		return out
	}
	key := func(h, uid, pass string) {
		run(h, nil, "--pinentry-mode", "loopback", "--passphrase", pass, "--quick-gen-key", uid, "ed25519", "sign", "never")
		fpr := ""
		for _, l := range strings.Split(string(run(h, nil, "--with-colons", "--list-keys", uid)), "\n") {
			if f := strings.Split(l, ":"); f[0] == "fpr" && fpr == "" {
				fpr = f[9]
			}
		}
		run(h, nil, "--pinentry-mode", "loopback", "--passphrase", pass, "--quick-add-key", fpr, "cv25519", "encr", "never")
	}
	key(home, "You <you@neopine.example>", "")
	key(home, "Friend <friend@neopine.example>", "")
	key(home, "Pass <pass@neopine.example>", "pw")
	key(other, "Dave <dave@example.org>", "")
	run(home, run(other, nil, "--armor", "--export", "dave@example.org"), "--import")
	return &testKeys{g: &pgp.GPG{Path: path, Home: home}, home: home}
}

// pgpApp is a test App with the test keyring. The terminal is never
// lent: runTerm runs at once, and gives the passphrase of pass@ so (no
// pinentry starts).
func pgpApp(t *testing.T) (*testApp, *recSender, *testKeys) {
	t.Helper()
	k := pgpKeys(t)
	// gpg takes longer than the usual wait for a command: a slow command
	// must not be taken for a timer.
	ta := newTestAppWith(t, "", "type = \"demo\"\nemail = \"you@neopine.example\"\n", 10*time.Second)
	rec := &recSender{}
	ta.ac.Sender = rec
	ta.a.gpg = k.g
	// A call that may ask gets the passphrase of pass@ from the test.
	k.g.Extra = []string{"--pinentry-mode", "loopback", "--passphrase", "pw"}
	ta.a.runTerm = func(run func(w io.Writer) error, done func(error) tea.Msg) tea.Cmd {
		return func() tea.Msg { return done(run(io.Discard)) }
	}
	return ta, rec, k
}

func (k *testKeys) ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return c
}

// G signs: the message is multipart/signed, and its signature is good.
func TestPGPSign(t *testing.T) {
	ta, rec, k := pgpApp(t)
	s := ta.writeMail("friend@neopine.example", "Signed", "Signed text.\n-- \nYou")
	ta.key("ctrl+x")
	p := ta.a.prompt
	if p == nil || !strings.Contains(fmt.Sprint(p.Choices), "Sign") || !strings.Contains(fmt.Sprint(p.Choices), "Encrypt") {
		t.Fatalf("question %+v", p)
	}
	ta.key("g")
	if p := ta.a.prompt; p == nil || p.Label != "Send message, signed?" {
		t.Fatalf("question %+v", p)
	}
	ta.key("y")
	if rec.count() != 1 || !isPGPMail(rec.raw) || ta.onStack(s) {
		t.Fatalf("sent %d (status %q): %.300s", rec.count(), ta.a.status, rec.raw)
	}
	f := pgp.Find(rec.raw)
	if f.Kind != pgp.Signed {
		t.Fatalf("not signed:\n%s", rec.raw)
	}
	if sig := k.g.Verify(k.ctx(t), f.Signed, f.Sig); sig.Status != pgp.SigGood || sig.Signer != "You <you@neopine.example>" {
		t.Fatalf("%+v", sig)
	}
	got, _ := msg.Parse(rec.raw, msg.Options{})
	if got.Subject != "Signed" || !strings.Contains(got.Text, "Signed text.") {
		t.Fatalf("subject %q, text %q", got.Subject, got.Text)
	}
}

// E encrypts to the recipients and the sender; Bcc is hidden.
func TestPGPEncrypt(t *testing.T) {
	ta, rec, k := pgpApp(t)
	s := ta.writeMail("friend@neopine.example", "Secret", "The plan is secret.")
	for _, f := range s.fields {
		if f.name == "Bcc" {
			f.edit.Set("pass@neopine.example")
		}
	}
	ta.key("ctrl+x")
	ta.key("e")
	ta.key("g")
	if p := ta.a.prompt; p == nil || p.Label != "Send message, signed and encrypted?" {
		t.Fatalf("question %+v", p)
	}
	ta.key("y")
	if rec.count() != 1 || bytes.Contains(rec.raw, []byte("secret.")) {
		t.Fatalf("sent %d (status %q): %.300s", rec.count(), ta.a.status, rec.raw)
	}
	f := pgp.Find(rec.raw)
	if f.Kind != pgp.Encrypted {
		t.Fatalf("not encrypted:\n%s", rec.raw)
	}
	plain, sig, err := k.g.Decrypt(k.ctx(t), f.Data, false)
	if err != nil || !bytes.Contains(plain, []byte("The plan is secret.")) || sig.Status != pgp.SigGood {
		t.Fatalf("%v %+v: %q", err, sig, plain)
	}
	if bytes.Contains(rec.raw, []byte("Bcc")) || !strings.Contains(strings.Join(rec.rcpts, " "), "pass@neopine.example") {
		t.Fatalf("bcc: %q", rec.rcpts)
	}
}

// No key: not sent, and told who has none. A key the user has not
// certified: asked first.
func TestPGPKeys(t *testing.T) {
	ta, rec, _ := pgpApp(t)
	s := ta.writeMail("friend@neopine.example, nobody@example.org", "Keys", "Text.")
	ta.key("ctrl+x")
	ta.key("e")
	ta.key("y")
	if rec.count() != 0 || !ta.a.statusErr || !strings.Contains(ta.a.status, "no key for nobody@example.org") || ta.a.top() != s || s.sending {
		t.Fatalf("sent %d, status %q, top %T", rec.count(), ta.a.status, ta.a.top())
	}
	s.fields[1].edit.Set("dave@example.org")
	ta.key("ctrl+x")
	ta.key("y") // E is still on
	if p := ta.a.prompt; p == nil || !strings.Contains(p.Label, "not certified the key of dave@example.org") || p.Default != "n" {
		t.Fatalf("question %+v (status %q)", p, ta.a.status)
	}
	ta.key("y")
	if rec.count() != 1 || pgp.Find(rec.raw).Kind != pgp.Encrypted {
		t.Fatalf("sent %d (status %q)", rec.count(), ta.a.status)
	}
}

// A key with a passphrase: gpg gets the terminal (here: the test gives
// the passphrase), and the message goes.
func TestPGPSignPassphrase(t *testing.T) {
	ta, rec, _ := pgpApp(t)
	s := ta.writeMail("friend@neopine.example", "Pass", "Text.")
	s.fields[0].edit.Set("Pass <pass@neopine.example>")
	ta.key("ctrl+x")
	ta.key("g")
	ta.key("y")
	if rec.count() != 1 || pgp.Find(rec.raw).Kind != pgp.Signed {
		t.Fatalf("sent %d (status %q)", rec.count(), ta.a.status)
	}
}

// readMail delivers a message and opens it.
func (ta *testApp) readMail(subject, raw string) *ViewerScreen {
	ta.t.Helper()
	ta.deliver(raw)
	ta.subjectAt(subject)
	ta.key("enter")
	v, ok := ta.a.top().(*ViewerScreen)
	if !ok || v.c == nil {
		ta.t.Fatalf("the viewer did not open: %T (status %q)", ta.a.top(), ta.a.status)
	}
	ta.a.View()
	return v
}

func pgpLine(v *ViewerScreen) (string, int) {
	for _, l := range v.lines {
		if l.kind == lkPGP || l.kind == lkPGPWarn {
			return strings.TrimSpace(l.text), l.kind
		}
	}
	return "", -1
}

// mailFrom makes a signed or encrypted message as another program would.
func (k *testKeys) mailFrom(t *testing.T, subject, text string, sign, enc bool, to string) string {
	t.Helper()
	part := pgp.Canonical([]byte("Content-Type: text/plain; charset=utf-8\nContent-Transfer-Encoding: quoted-printable\n\n" + text + "\n"))
	head := "From: Friend <friend@neopine.example>\r\nTo: you@neopine.example\r\nSubject: " + subject + "\r\nDate: Mon, 21 Dec 2026 10:00:00 +0000\r\nMessage-ID: <" + strings.ReplaceAll(subject, " ", "") + "@neopine.example>\r\n"
	var ct string
	var body []byte
	if enc {
		data, err := k.g.Encrypt(k.ctx(t), part, []string{to}, nil, sign, "friend@neopine.example", false, false)
		if err != nil {
			t.Fatal(err)
		}
		ct, body = pgp.EncryptedBody(data)
	} else {
		sig, micalg, err := k.g.Sign(k.ctx(t), part, "friend@neopine.example", false)
		if err != nil {
			t.Fatal(err)
		}
		ct, body = pgp.SignedBody(part, sig, micalg)
	}
	return string(pgp.JoinMessage([]byte(head), ct, body))
}

func TestPGPReadSigned(t *testing.T) {
	ta, _, k := pgpApp(t)
	v := ta.readMail("Signed news", k.mailFrom(t, "Signed news", "All is well.", true, false, ""))
	if line, kind := pgpLine(v); line != "[ PGP: good signature: Friend <friend@neopine.example> ]" || kind != lkPGP {
		t.Fatalf("line %q kind %d", line, kind)
	}
	// Changed on the way: BAD.
	raw := strings.Replace(k.mailFrom(t, "Changed news", "All is well.", true, false, ""), "All is well.", "All is lost.", 1)
	ta.key("<")
	v = ta.readMail("Changed news", raw)
	if line, kind := pgpLine(v); !strings.Contains(line, "BAD signature") || kind != lkPGPWarn {
		t.Fatalf("line %q kind %d", line, kind)
	}
	// Without gpg: told, not checked.
	ta.key("<")
	ta.a.gpg = nil
	v = ta.readMail("Unchecked news", k.mailFrom(t, "Unchecked news", "Hm.", true, false, ""))
	if line, _ := pgpLine(v); !strings.Contains(line, "gpg is not installed") {
		t.Fatalf("line %q", line)
	}
}

// An encrypted message is decrypted; the answer is encrypted too.
func TestPGPReadEncrypted(t *testing.T) {
	ta, _, k := pgpApp(t)
	v := ta.readMail("Secret news", k.mailFrom(t, "Secret news", "The vault code is 1234.", true, true, "you@neopine.example"))
	if line, _ := pgpLine(v); line != "[ PGP: encrypted, good signature: Friend <friend@neopine.example> ]" {
		t.Fatalf("line %q", line)
	}
	if !strings.Contains(v.c.parsed.Text, "The vault code is 1234.") || v.c.parsed.Subject != "Secret news" {
		t.Fatalf("text %q, subject %q", v.c.parsed.Text, v.c.parsed.Subject)
	}
	ta.key("r")
	ta.key("y") // include the original
	s, ok := ta.a.top().(*ComposeScreen)
	if !ok || !s.encrypt || !strings.Contains(s.body.Value(), "> The vault code is 1234.") {
		t.Fatalf("composer %T, encrypt %v", ta.a.top(), ok && s.encrypt)
	}
}

// A key with a passphrase: the viewer lends the terminal to gpg. A bad
// passphrase says so; a click tries again.
func TestPGPReadPassphrase(t *testing.T) {
	ta, _, k := pgpApp(t)
	raw := k.mailFrom(t, "Locked news", "Behind a passphrase.", false, true, "pass@neopine.example")
	v := ta.readMail("Locked news", raw)
	if line, _ := pgpLine(v); line != "[ PGP: encrypted (not signed) ]" || !strings.Contains(v.c.parsed.Text, "Behind a passphrase.") {
		t.Fatalf("line %q, text %q (status %q)", line, v.c.parsed.Text, ta.a.status)
	}
	// The reply of the index before the message was opened: refused.
	ta.key("<")
	ta.deliver(strings.Replace(raw, "Locked news", "Locked again", -1))
	ta.subjectAt("Locked again")
	delete(msgCache, msgKey{ta.ac, "INBOX", ta.cur()})
	ta.key("r")
	if !ta.a.statusErr || !strings.Contains(ta.a.status, "not decrypted yet") {
		t.Fatalf("status %q", ta.a.status)
	}
	// A wrong passphrase.
	k.g.Extra = []string{"--pinentry-mode", "loopback", "--passphrase", "wrong"}
	ta.key("enter")
	v = ta.a.top().(*ViewerScreen)
	ta.a.View()
	if line, kind := pgpLine(v); kind != lkPGPWarn || !strings.Contains(line, "not decrypted") {
		t.Fatalf("line %q kind %d (status %q)", line, kind, ta.a.status)
	}
}

// A decrypted message loads no pictures from the web.
func TestPGPNoWebPictures(t *testing.T) {
	plain := []byte("Content-Type: text/html; charset=utf-8\r\n\r\n<p>Hi</p><img src=\"https://tracker.example.org/p.png\" width=100 height=100><img src=\"data:image/png;base64,iVBORw0KGgo=\">\r\n")
	p := reparse([]byte("From: a@example.org\r\nSubject: s\r\n\r\n"), plain, msg.Options{})
	if len(p.Images) != 1 || !strings.HasPrefix(p.Images[0].Src, "data:") {
		t.Fatalf("pictures %+v", p.Images)
	}
}
