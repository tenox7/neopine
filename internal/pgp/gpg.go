// Package pgp signs, encrypts, checks and decrypts mail with the gpg
// program of the computer (GnuPG), as Mutt does. The keys are the user's
// own, in gpg's keyring; NeoPine keeps none and asks for no passphrase:
// gpg-agent and its pinentry do. NeoPine never asks the network for a
// key (no WKD, no key server): who writes to whom stays private.
package pgp

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// Errors of a gpg call.
var (
	// ErrPassphrase: the key needs its passphrase, and the call could not
	// ask (a call in the background). Ask again with the terminal.
	ErrPassphrase = errors.New("the key needs its passphrase")
	// ErrNoSecretKey: the message is for keys this keyring does not have.
	ErrNoSecretKey = errors.New("this keyring has no key for this message")
	// ErrCancelled: the user cancelled the passphrase question.
	ErrCancelled = errors.New("cancelled")
)

// GPG runs the gpg program.
type GPG struct {
	Path string // the program
	Home string // GNUPGHOME; "" = the user's own
	TTY  string // GPG_TTY: where pinentry asks; "" = the environment's
	// Extra: more arguments for a call that may ask (tests give the
	// passphrase so, with no pinentry).
	Extra []string
}

// FindGPG looks for gpg: the path given, else gpg, else gpg2.
func FindGPG(path string) (*GPG, error) {
	if path != "" {
		p, err := exec.LookPath(path)
		if err != nil {
			return nil, err
		}
		return &GPG{Path: p}, nil
	}
	for _, name := range []string{"gpg", "gpg2"} {
		if p, err := exec.LookPath(name); err == nil {
			return &GPG{Path: p}, nil
		}
	}
	return nil, errors.New("gpg is not installed")
}

// status is what gpg said on its status line ([GNUPG:] KEYWORD ARGS).
type status []string

func (s status) has(key string) bool {
	for _, l := range s {
		if l == key || strings.HasPrefix(l, key+" ") {
			return true
		}
	}
	return false
}

// args returns the words after key of the first line with it.
func (s status) args(key string) []string {
	for _, l := range s {
		if rest, ok := strings.CutPrefix(l, key+" "); ok {
			return strings.Fields(rest)
		}
	}
	return nil
}

// gpgErr finds why a call failed. 85 is GPG_ERR_NO_PIN_ENTRY (no way to
// ask for the passphrase), 99 GPG_ERR_CANCELED, 86 GPG_ERR_BAD_PASSPHRASE.
func (s status) gpgErr() error {
	for _, l := range s {
		f := strings.Fields(l)
		if len(f) < 3 || (f[0] != "ERROR" && f[0] != "FAILURE") {
			continue
		}
		code, err := strconv.ParseUint(f[len(f)-1], 10, 32)
		if err != nil {
			continue
		}
		switch code & 0xffff {
		case 85:
			return ErrPassphrase
		case 99, 198:
			return ErrCancelled
		case 86:
			return errors.New("bad passphrase")
		}
	}
	return nil
}

// run calls gpg with the common options. ask: pinentry may ask for a
// passphrase (the terminal is free); else a call that needs one fails
// with ErrPassphrase.
func (g *GPG) run(ctx context.Context, ask bool, stdin []byte, args ...string) (out []byte, st status, msg string, err error) {
	common := []string{"--batch", "--no-tty", "--status-fd", "2", "--with-colons", "--display-charset", "utf-8",
		"--no-auto-key-retrieve", "--auto-key-locate", "local", "--no-greeting"}
	if !ask {
		common = append(common, "--pinentry-mode", "error")
	} else {
		common = append(common, g.Extra...)
	}
	cmd := exec.CommandContext(ctx, g.Path, append(common, args...)...)
	cmd.Env = os.Environ()
	if g.Home != "" {
		cmd.Env = append(cmd.Env, "GNUPGHOME="+g.Home)
	}
	if g.TTY != "" {
		cmd.Env = append(cmd.Env, "GPG_TTY="+g.TTY)
	}
	cmd.Env = append(cmd.Env, "LC_ALL=C", "LANGUAGE=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdin = bytes.NewReader(stdin)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err = cmd.Run()
	sc := bufio.NewScanner(&stderr)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		l := sc.Text()
		if rest, ok := strings.CutPrefix(l, "[GNUPG:] "); ok {
			st = append(st, rest)
		} else if t := strings.TrimSpace(strings.TrimPrefix(l, "gpg: ")); t != "" && msg == "" {
			msg = t
		}
	}
	if ctx.Err() != nil {
		return nil, st, msg, ctx.Err()
	}
	return stdout.Bytes(), st, msg, err
}

// failed makes one error of a call that failed.
func failed(what string, st status, msg string, err error) error {
	if e := st.gpgErr(); e != nil {
		return e
	}
	if msg != "" {
		return fmt.Errorf("%s: %s", what, msg)
	}
	return fmt.Errorf("%s: %v", what, err)
}

// SigStatus is the result of a signature check.
type SigStatus int

const (
	SigNone    SigStatus = iota // no signature
	SigGood                     // good, by a key that is valid or not checked
	SigBad                      // the text was changed, or the signature is false
	SigNoKey                    // the key is not in the keyring: it cannot be checked
	SigExpired                  // good, but the key or the signature expired
	SigRevoked                  // good, but the key was revoked
	SigError                    // gpg could not check it
)

// Signature tells who signed and if the signature is good.
type Signature struct {
	Status SigStatus
	Signer string // the user ID of the key
	KeyID  string
	Valid  bool // the key is certified (trust full or ultimate)
	When   time.Time
	Err    string
}

// readSig reads the result of a check from the status lines.
func readSig(st status) Signature {
	var s Signature
	switch {
	case st.has("BADSIG"):
		s.Status = SigBad
		s.KeyID, s.Signer = idAndName(st.args("BADSIG"))
	case st.has("GOODSIG"):
		s.Status = SigGood
		s.KeyID, s.Signer = idAndName(st.args("GOODSIG"))
	case st.has("EXPKEYSIG"):
		s.Status = SigExpired
		s.KeyID, s.Signer = idAndName(st.args("EXPKEYSIG"))
	case st.has("EXPSIG"):
		s.Status = SigExpired
		s.KeyID, s.Signer = idAndName(st.args("EXPSIG"))
	case st.has("REVKEYSIG"):
		s.Status = SigRevoked
		s.KeyID, s.Signer = idAndName(st.args("REVKEYSIG"))
	case st.has("ERRSIG"):
		a := st.args("ERRSIG")
		s.Status = SigError
		if len(a) > 0 {
			s.KeyID = a[0]
		}
		if len(a) >= 6 && a[5] == "9" || st.has("NO_PUBKEY") {
			s.Status = SigNoKey
		}
	default:
		return s
	}
	s.Valid = st.has("TRUST_FULLY") || st.has("TRUST_ULTIMATE")
	if v := st.args("VALIDSIG"); len(v) >= 3 {
		if sec, err := strconv.ParseInt(v[2], 10, 64); err == nil {
			s.When = time.Unix(sec, 0)
		}
	}
	return s
}

func idAndName(a []string) (string, string) {
	if len(a) == 0 {
		return "", ""
	}
	return a[0], strings.Join(a[1:], " ")
}

// Text says the result in a few words.
func (s Signature) Text() string {
	who := s.Signer
	if who == "" {
		who = "key " + s.KeyID
	}
	switch s.Status {
	case SigGood:
		if s.Valid {
			return "good signature: " + who
		}
		return "good signature: " + who + " (the key is not certified)"
	case SigBad:
		return "BAD signature: the text was changed after " + who + " signed it"
	case SigNoKey:
		return "signed with key " + s.KeyID + ", which is not in your keyring: not checked"
	case SigExpired:
		return "good signature, but the key or the signature expired: " + who
	case SigRevoked:
		return "good signature, but the key was revoked: " + who
	case SigError:
		if s.Err != "" {
			return "the signature could not be checked: " + s.Err
		}
		return "the signature could not be checked"
	}
	return ""
}

// Verify checks a detached signature of data.
func (g *GPG) Verify(ctx context.Context, data, sig []byte) Signature {
	f, err := os.CreateTemp("", "neopine-sig-*.asc")
	if err != nil {
		return Signature{Status: SigError, Err: err.Error()}
	}
	defer os.Remove(f.Name())
	_, err = f.Write(sig)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return Signature{Status: SigError, Err: err.Error()}
	}
	_, st, msg, _ := g.run(ctx, false, data, "--verify", f.Name(), "-")
	s := readSig(st)
	if s.Status == SigNone {
		s = Signature{Status: SigError, Err: msg}
	}
	return s
}

// Clear checks a clear-signed text (inline PGP) and returns the text
// without the PGP lines.
func (g *GPG) Clear(ctx context.Context, data []byte) ([]byte, Signature) {
	out, st, msg, _ := g.run(ctx, false, data, "--decrypt")
	s := readSig(st)
	if s.Status == SigNone {
		s = Signature{Status: SigError, Err: msg}
	}
	return out, s
}

// Decrypt decrypts a message, and checks the signature in it, if any.
// ask: pinentry may ask for the passphrase.
func (g *GPG) Decrypt(ctx context.Context, data []byte, ask bool) ([]byte, Signature, error) {
	out, st, msg, err := g.run(ctx, ask, data, "--decrypt")
	sig := readSig(st)
	if st.has("DECRYPTION_OKAY") && err == nil {
		return out, sig, nil
	}
	if e := st.gpgErr(); e != nil {
		return nil, sig, e
	}
	// pkdecrypt_failed with another code than 17 (GPG_ERR_NO_SECKEY): a
	// secret key is here, but could not be used (pinentry failed).
	if allNoSecKey(st) {
		if a := st.args("ERROR pkdecrypt_failed"); a == nil || errCode(a) == 17 {
			return nil, sig, ErrNoSecretKey
		}
	}
	return nil, sig, failed("decryption failed", st, msg, err)
}

// errCode reads the gpg error code of a status line (its low 16 bits);
// 0 when there is none.
func errCode(args []string) uint64 {
	if len(args) == 0 {
		return 0
	}
	n, err := strconv.ParseUint(args[len(args)-1], 10, 32)
	if err != nil {
		return 0
	}
	return n & 0xffff
}

// allNoSecKey: every key the message is for is missing here.
func allNoSecKey(st status) bool {
	to, no := 0, 0
	for _, l := range st {
		switch {
		case strings.HasPrefix(l, "ENC_TO "):
			to++
		case strings.HasPrefix(l, "NO_SECKEY "):
			no++
		}
	}
	return to > 0 && no >= to
}

// hashNames: OpenPGP hash numbers, as micalg of RFC 3156 names them.
var hashNames = map[string]string{"1": "pgp-md5", "2": "pgp-sha1", "3": "pgp-ripemd160", "8": "pgp-sha256", "9": "pgp-sha384", "10": "pgp-sha512", "11": "pgp-sha224"}

// Sign makes a detached, armored signature of data with the key of
// signer (an address; "" = gpg's default key). micalg names its hash.
func (g *GPG) Sign(ctx context.Context, data []byte, signer string, ask bool) (sig []byte, micalg string, err error) {
	args := []string{"--armor", "--detach-sign", "--output", "-"}
	if signer != "" {
		args = append(args, "--local-user", "<"+signer+">")
	}
	out, st, msg, err := g.run(ctx, ask, data, args...)
	a := st.args("SIG_CREATED")
	if err != nil || len(a) < 3 {
		return nil, "", failed("signing failed", st, msg, err)
	}
	micalg = hashNames[a[2]]
	if micalg == "" {
		micalg = "pgp-sha256"
	}
	return out, micalg, nil
}

// Encrypt encrypts data for the recipients (hidden: their key IDs are
// not in the message, for Bcc), signed by signer when sign is set. trust:
// also keys the user has not certified (the user said yes to them).
func (g *GPG) Encrypt(ctx context.Context, data []byte, to, hidden []string, sign bool, signer string, trust, ask bool) ([]byte, error) {
	args := []string{"--armor", "--encrypt", "--output", "-"}
	if trust {
		args = append(args, "--trust-model", "always")
	}
	for _, r := range to {
		args = append(args, "--recipient", "<"+r+">")
	}
	for _, r := range hidden {
		args = append(args, "--hidden-recipient", "<"+r+">")
	}
	if sign {
		args = append(args, "--sign")
		if signer != "" {
			args = append(args, "--local-user", "<"+signer+">")
		}
	}
	out, st, msg, err := g.run(ctx, ask, data, args...)
	if err != nil || !st.has("END_ENCRYPTION") {
		if a := st.args("INV_RECP"); len(a) >= 2 {
			return nil, fmt.Errorf("no usable key for %s", strings.Join(a[1:], " "))
		}
		return nil, failed("encryption failed", st, msg, err)
	}
	return out, nil
}

// KeyState is what the keyring knows of the key of an address.
type KeyState int

const (
	KeyNone        KeyState = iota // no key that can encrypt
	KeyUncertified                 // a key, but the user has not certified it
	KeyValid                       // a certified key (full or ultimate)
)

// PublicKey tells if the keyring has a key that can encrypt to email.
func (g *GPG) PublicKey(ctx context.Context, email string) (KeyState, error) {
	out, _, _, err := g.run(ctx, false, nil, "--list-keys", "<"+email+">")
	if err != nil {
		return KeyNone, nil // gpg says "No public key" with an error
	}
	best := KeyNone
	var cur KeyState // the validity of the key being read
	var canEncrypt, uidOK bool
	flush := func() {
		if canEncrypt && uidOK && cur > best {
			best = cur
		}
		canEncrypt, uidOK = false, false
	}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Split(l, ":")
		if len(f) < 12 {
			continue
		}
		switch f[0] {
		case "pub":
			flush()
			cur = KeyNone
			if strings.Contains(f[11], "E") && f[1] != "e" && f[1] != "r" && f[1] != "d" && f[1] != "i" {
				cur = KeyUncertified
				canEncrypt = true
			}
		case "uid":
			if strings.Contains(strings.ToLower(f[9]), "<"+strings.ToLower(email)+">") || strings.EqualFold(f[9], email) {
				uidOK = f[1] != "r" && f[1] != "e" && f[1] != "i"
				if uidOK && cur != KeyNone && (f[1] == "f" || f[1] == "u") {
					cur = KeyValid
				}
			}
		}
	}
	flush()
	return best, nil
}

// SecretKey tells if the keyring has a secret key of email: it can sign.
func (g *GPG) SecretKey(ctx context.Context, email string) bool {
	out, _, _, err := g.run(ctx, false, nil, "--list-secret-keys", "<"+email+">")
	return err == nil && (bytes.Contains(out, []byte("\nsec:")) || bytes.HasPrefix(out, []byte("sec:")))
}
