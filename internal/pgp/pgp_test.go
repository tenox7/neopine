package pgp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The tests use keyrings of their own in a temporary folder (GNUPGHOME):
// never the user's keys. Every key is made here: alice (no passphrase),
// bob (passphrase "pw": a call in the background cannot use it), dave
// (only the public key, not certified), and erin in a second keyring.

var (
	home, erinHome string
	gpgPath        string
)

func TestMain(m *testing.M) {
	code := func() int {
		g, err := FindGPG("")
		if err != nil {
			fmt.Println("no gpg: the pgp tests are skipped")
			return m.Run()
		}
		gpgPath = g.Path
		// A short path: gpg-agent's socket must fit in 104 bytes.
		home, err = os.MkdirTemp("", "npg")
		if err != nil {
			panic(err)
		}
		erinHome, err = os.MkdirTemp("", "npg")
		if err != nil {
			panic(err)
		}
		for _, h := range []string{home, erinHome} {
			if err := noPinentry(h); err != nil {
				panic(err)
			}
		}
		defer func() {
			for _, h := range []string{home, erinHome} {
				exec.Command("gpgconf", "--homedir", h, "--kill", "gpg-agent").Run()
				os.RemoveAll(h)
			}
		}()
		for _, k := range []struct{ h, uid, pass string }{
			{home, "Alice <alice@example.org>", ""}, {home, "Bob <bob@example.org>", "pw"},
			{erinHome, "Erin <erin@example.org>", ""}, {erinHome, "Dave <dave@example.org>", ""},
		} {
			if err := makeKey(k.h, k.uid, k.pass); err != nil {
				panic(err)
			}
		}
		// dave's public key goes into the first keyring, not certified.
		pub, err := gpgIn(erinHome, nil, "--armor", "--export", "dave@example.org")
		if err != nil {
			panic(err)
		}
		if _, err := gpgIn(home, pub, "--import"); err != nil {
			panic(err)
		}
		return m.Run()
	}()
	os.Exit(code)
}

// noPinentry gives a test keyring a pinentry that always fails: no test
// opens a window or asks in the terminal.
func noPinentry(h string) error {
	return os.WriteFile(filepath.Join(h, "gpg-agent.conf"), []byte("pinentry-program /usr/bin/false\nallow-loopback-pinentry\n"), 0o600)
}

func gpgIn(h string, stdin []byte, args ...string) ([]byte, error) {
	cmd := exec.Command(gpgPath, append([]string{"--batch", "--homedir", h}, args...)...)
	cmd.Stdin = bytes.NewReader(stdin)
	var errb bytes.Buffer
	cmd.Stderr = &errb
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("gpg %v: %v: %s", args, err, errb.String())
	}
	return out, nil
}

func makeKey(h, uid, pass string) error {
	if _, err := gpgIn(h, nil, "--pinentry-mode", "loopback", "--passphrase", pass, "--quick-gen-key", uid, "ed25519", "sign", "never"); err != nil {
		return err
	}
	email := uid[strings.Index(uid, "<")+1 : len(uid)-1]
	out, err := gpgIn(h, nil, "--with-colons", "--list-keys", email)
	if err != nil {
		return err
	}
	fpr := ""
	for _, l := range strings.Split(string(out), "\n") {
		if f := strings.Split(l, ":"); f[0] == "fpr" && fpr == "" {
			fpr = f[9]
		}
	}
	_, err = gpgIn(h, nil, "--pinentry-mode", "loopback", "--passphrase", pass, "--quick-add-key", fpr, "cv25519", "encr", "never")
	return err
}

func testGPG(t *testing.T, h string) *GPG {
	t.Helper()
	if gpgPath == "" {
		t.Skip("gpg is not installed")
	}
	return &GPG{Path: gpgPath, Home: h}
}

func ctx(t *testing.T) context.Context {
	c, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return c
}

func TestSignVerify(t *testing.T) {
	g := testGPG(t, home)
	data := Canonical([]byte("Content-Type: text/plain\n\nHello -- \nFrom here\n"))
	sig, micalg, err := g.Sign(ctx(t), data, "alice@example.org", false)
	if err != nil {
		t.Fatal(err)
	}
	if micalg != "pgp-sha256" && micalg != "pgp-sha512" {
		t.Fatalf("micalg %q", micalg)
	}
	s := g.Verify(ctx(t), data, sig)
	if s.Status != SigGood || !s.Valid || s.Signer != "Alice <alice@example.org>" || s.When.IsZero() {
		t.Fatalf("%+v", s)
	}
	if !strings.HasPrefix(s.Text(), "good signature: Alice") {
		t.Fatalf("text %q", s.Text())
	}
	bad := bytes.Replace(data, []byte("Hello"), []byte("Hallo"), 1)
	if s := g.Verify(ctx(t), bad, sig); s.Status != SigBad || !strings.Contains(s.Text(), "BAD") {
		t.Fatalf("changed text: %+v", s)
	}
	// A key this keyring does not have.
	e := testGPG(t, erinHome)
	esig, _, err := e.Sign(ctx(t), data, "erin@example.org", false)
	if err != nil {
		t.Fatal(err)
	}
	if s := g.Verify(ctx(t), data, esig); s.Status != SigNoKey || s.KeyID == "" {
		t.Fatalf("unknown key: %+v", s)
	}
	if s := g.Verify(ctx(t), data, []byte("not a signature")); s.Status != SigError {
		t.Fatalf("junk: %+v", s)
	}
}

func TestEncryptDecrypt(t *testing.T) {
	g := testGPG(t, home)
	data := []byte("Content-Type: text/plain; charset=utf-8\r\n\r\nSecret plan: zażółć\r\n")
	enc, err := g.Encrypt(ctx(t), data, []string{"alice@example.org"}, nil, true, "alice@example.org", false, false)
	if err != nil {
		t.Fatal(err)
	}
	plain, sig, err := g.Decrypt(ctx(t), enc, false)
	if err != nil || !bytes.Equal(plain, data) {
		t.Fatalf("%v: %q", err, plain)
	}
	if sig.Status != SigGood || sig.Signer != "Alice <alice@example.org>" {
		t.Fatalf("signature in it: %+v", sig)
	}
	// For a key this keyring does not have.
	e := testGPG(t, erinHome)
	enc, err = e.Encrypt(ctx(t), data, []string{"erin@example.org"}, nil, false, "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.Decrypt(ctx(t), enc, false); !errors.Is(err, ErrNoSecretKey) {
		t.Fatalf("not for this keyring: %v", err)
	}
	// A key with a passphrase, in the background.
	enc, err = g.Encrypt(ctx(t), data, []string{"bob@example.org"}, nil, false, "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := g.Decrypt(ctx(t), enc, false); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("passphrase: %v", err)
	}
	if _, _, err := g.Sign(ctx(t), data, "bob@example.org", false); !errors.Is(err, ErrPassphrase) {
		t.Fatalf("sign with a passphrase: %v", err)
	}
}

func TestKeys(t *testing.T) {
	g := testGPG(t, home)
	for email, want := range map[string]KeyState{"alice@example.org": KeyValid, "ALICE@example.org": KeyValid, "dave@example.org": KeyUncertified, "nobody@example.org": KeyNone, "lice@example.org": KeyNone} {
		if got, err := g.PublicKey(ctx(t), email); err != nil || got != want {
			t.Errorf("%s: %v %v, want %v", email, got, err, want)
		}
	}
	if !g.SecretKey(ctx(t), "alice@example.org") || g.SecretKey(ctx(t), "dave@example.org") {
		t.Fatal("secret keys")
	}
	data := []byte("x")
	if _, err := g.Encrypt(ctx(t), data, []string{"dave@example.org"}, nil, false, "", false, false); err == nil {
		t.Fatal("encrypted to a key that is not certified")
	}
	enc, err := g.Encrypt(ctx(t), data, []string{"alice@example.org"}, []string{"dave@example.org"}, false, "", true, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Encrypt(ctx(t), data, []string{"nobody@example.org"}, nil, false, "", true, false); err == nil || !strings.Contains(err.Error(), "nobody@example.org") {
		t.Fatalf("no key: %v", err)
	}
	// dave is hidden: his key ID is not in the message.
	out, err := gpgIn(home, enc, "--list-packets")
	if err == nil && strings.Count(string(out), ":pubkey enc packet:") != 2 {
		t.Fatalf("packets:\n%s", out)
	}
}

// A message as NeoPine sends it: multipart/signed, read back by Find.
func TestSignedMIME(t *testing.T) {
	g := testGPG(t, home)
	part := Canonical([]byte("Content-Type: text/plain; charset=utf-8\nContent-Transfer-Encoding: quoted-printable\n\nSigned text.=20\n-- \nAlice\n"))
	sig, micalg, err := g.Sign(ctx(t), part, "alice@example.org", false)
	if err != nil {
		t.Fatal(err)
	}
	ct, body := SignedBody(part, sig, micalg)
	raw := append([]byte("From: alice@example.org\r\nSubject: s\r\nMIME-Version: 1.0\r\nContent-Type: "+ct+"\r\n\r\n"), body...)
	for name, m := range map[string][]byte{"crlf": raw, "lf": bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))} {
		f := Find(m)
		if f.Kind != Signed || !bytes.Equal(f.Signed, part) {
			t.Fatalf("%s: %v %q", name, f.Kind, f.Signed)
		}
		if s := g.Verify(ctx(t), f.Signed, f.Sig); s.Status != SigGood {
			t.Fatalf("%s: %+v", name, s)
		}
	}
	// Inside a multipart/mixed with a footer a list added.
	mixed := "From: list@example.org\r\nContent-Type: multipart/mixed; boundary=\"outer\"\r\n\r\n--outer\r\nContent-Type: " + ct + "\r\n\r\n" + string(body) +
		"\r\n--outer\r\nContent-Type: text/plain\r\n\r\nList footer\r\n--outer--\r\n"
	if f := Find([]byte(mixed)); f.Kind != Signed || g.Verify(ctx(t), f.Signed, f.Sig).Status != SigGood {
		t.Fatalf("in mixed: %+v", f)
	}
}

func TestEncryptedMIME(t *testing.T) {
	g := testGPG(t, home)
	part := []byte("Content-Type: text/plain; charset=utf-8\r\n\r\nHidden.\r\n")
	enc, err := g.Encrypt(ctx(t), part, []string{"alice@example.org"}, nil, false, "", false, false)
	if err != nil {
		t.Fatal(err)
	}
	ct, body := EncryptedBody(enc)
	// A folded Content-Type, as mail programs write it.
	outer := []byte("From: alice@example.org\r\nSubject: secret\r\nMIME-Version: 1.0\r\nContent-Type: " + strings.ReplaceAll(ct, "; ", ";\r\n\t") + "\r\n\r\n" + string(body))
	f := Find(outer)
	if f.Kind != Encrypted {
		t.Fatalf("%+v", f)
	}
	plain, _, err := g.Decrypt(ctx(t), f.Data, false)
	if err != nil {
		t.Fatal(err)
	}
	msg := string(Decrypted(outer, plain))
	if !strings.Contains(msg, "Subject: secret\r\n") || strings.Count(msg, "Content-Type:") != 1 || !strings.HasSuffix(msg, "Hidden.\r\n") || strings.Contains(msg, "multipart/encrypted") {
		t.Fatalf("decrypted message:\n%s", msg)
	}
	// Plain text that is not a MIME part.
	msg = string(Decrypted(outer, []byte("Just text\r\n")))
	if !strings.Contains(msg, "Content-Type: text/plain; charset=utf-8\r\n\r\nJust text") {
		t.Fatalf("text:\n%s", msg)
	}
}

func TestParts(t *testing.T) {
	body := []byte("preamble\r\n--b \r\nA\r\n\r\n--b\r\nB\r\n--b-- \r\nepilogue\r\n--b\r\nC\r\n")
	ps := parts(body, "b")
	if len(ps) != 2 || string(ps[0]) != "A\r\n" || string(ps[1]) != "B" {
		t.Fatalf("%q", ps)
	}
	if ps := parts([]byte("--bx\nA\n--b\nB\n--b--\n"), "b"); len(ps) != 1 || string(ps[0]) != "B" {
		t.Fatalf("a longer boundary: %q", ps)
	}
	for _, c := range []struct {
		text string
		want Kind
	}{
		{"Hi\n-----BEGIN PGP SIGNED MESSAGE-----\nHash: SHA256\n", InlineSigned},
		{"-----BEGIN PGP MESSAGE-----\r\n", InlineEncrypted},
		{"quote: -----BEGIN PGP MESSAGE-----", None},
	} {
		if got := InlineKind([]byte(c.text)); got != c.want {
			t.Errorf("%q: %v", c.text, got)
		}
	}
}

func FuzzFind(f *testing.F) {
	f.Add([]byte("Content-Type: multipart/signed; protocol=\"application/pgp-signature\"; boundary=x\r\n\r\n--x\r\nA\r\n--x\r\nContent-Type: application/pgp-signature\r\n\r\nS\r\n--x--\r\n"))
	f.Add([]byte("Content-Type: multipart/mixed; boundary=o\n\n--o\nContent-Type: multipart/encrypted; protocol=\"application/pgp-encrypted\"; boundary=i\n\n--i\n\n--i\nContent-Transfer-Encoding: base64\n\nQUJD\n--i--\n--o--\n"))
	f.Fuzz(func(t *testing.T, raw []byte) {
		fd := Find(raw)
		if fd.Kind == Signed && len(fd.Signed) > 2*len(raw)+2 {
			t.Fatal("the signed part is larger than the message")
		}
		_ = Decrypted(raw, raw)
		_ = InlineKind(raw)
	})
}
