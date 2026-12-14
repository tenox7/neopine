// Package auth supplies account credentials: passwords (from the config, a
// password command or the user at run time) and OAuth2 access tokens
// (browser login, stored refresh tokens). Manager implements
// backend.Credentials.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/zalando/go-keyring"
	"golang.org/x/oauth2"

	"github.com/tenox7/neopine/internal/config"
)

var (
	// ErrNeedPassword means no password is known: ask the user, then call
	// SetPassword.
	ErrNeedPassword = errors.New("password needed")
	// ErrNeedLogin means there is no usable OAuth2 token: call Login.
	ErrNeedLogin = errors.New("browser login needed")
)

// Manager holds credentials for every account.
type Manager struct {
	dir string
	// Keyring keeps passwords in the system keychain (macOS Keychain,
	// Secret Service on Linux, Windows Credential Manager).
	Keyring bool

	mu        sync.Mutex
	passwords map[string]string             // account name -> password
	typed     map[string]bool               // typed this session, not saved yet
	noKeyring map[string]bool               // the saved password failed: do not use it
	sources   map[string]oauth2.TokenSource // account name -> refreshing source
}

// keyringService names NeoPine's entries in the system keychain.
const keyringService = "neopine"

// NewManager makes a manager that keeps tokens under dir/tokens.
func NewManager(dir string) *Manager {
	return &Manager{
		dir:       dir,
		Keyring:   true,
		passwords: map[string]string{},
		typed:     map[string]bool{},
		noKeyring: map[string]bool{},
		sources:   map[string]oauth2.TokenSource{},
	}
}

// keyringUser is the keychain entry of an account: the login and the
// server, so renaming the account keeps it.
func keyringUser(acct *config.Account) string {
	host := acct.IMAP
	if host == "" {
		host = acct.SMTP
	}
	user := acct.Username
	if user == "" {
		user = acct.Email
	}
	return user + " " + host
}

// Password returns the account password: from the config, else from this
// session, else from the password command, else from the system keychain.
func (m *Manager) Password(acct *config.Account) (string, error) {
	if acct.Password != "" {
		return acct.Password, nil
	}
	m.mu.Lock()
	pw, ok := m.passwords[acct.Name]
	skip := m.noKeyring[acct.Name]
	m.mu.Unlock()
	if ok {
		return pw, nil
	}
	if acct.PasswordCmd != "" {
		out, err := exec.Command("sh", "-c", acct.PasswordCmd).Output()
		if err != nil {
			return "", fmt.Errorf("account %q: %w", acct.Name, cmdError(err))
		}
		pw := strings.TrimRight(string(out), "\r\n")
		m.mu.Lock()
		m.passwords[acct.Name] = pw
		m.mu.Unlock()
		return pw, nil
	}
	if m.Keyring && !skip {
		if pw, err := keyring.Get(keyringService, keyringUser(acct)); err == nil && pw != "" {
			m.mu.Lock()
			m.passwords[acct.Name] = pw
			m.mu.Unlock()
			return pw, nil
		}
	}
	return "", fmt.Errorf("account %q: %w", acct.Name, ErrNeedPassword)
}

// cmdError explains a failed password_cmd. It never shows the command or
// the shell's message about it: users put the password itself there.
func cmdError(err error) error {
	var ee *exec.ExitError
	if !errors.As(err, &ee) {
		return fmt.Errorf("password_cmd: %w", err)
	}
	switch ee.ExitCode() {
	case 126, 127:
		return errors.New("password_cmd: command not found. It must be a command that prints the password, not the password")
	}
	msg := strings.TrimSpace(string(ee.Stderr))
	if i := strings.IndexByte(msg, '\n'); i >= 0 {
		msg = msg[:i]
	}
	if msg == "" {
		return fmt.Errorf("password_cmd: %w", err)
	}
	if len(msg) > 120 {
		msg = msg[:120]
	}
	return fmt.Errorf("password_cmd: %w: %s", err, msg)
}

// SetPassword remembers a password the user typed. Remember saves it in
// the keychain once a login with it worked.
func (m *Manager) SetPassword(acct *config.Account, pw string) {
	m.mu.Lock()
	m.passwords[acct.Name] = pw
	m.typed[acct.Name] = true
	m.mu.Unlock()
}

// ForgetPassword drops the session password after a failed login. A
// keychain password is not deleted, only not used again this session; a
// new password that works replaces it.
func (m *Manager) ForgetPassword(acct *config.Account) {
	m.mu.Lock()
	delete(m.passwords, acct.Name)
	delete(m.typed, acct.Name)
	m.noKeyring[acct.Name] = true
	m.mu.Unlock()
}

// Remember saves a typed password in the keychain after it worked. It
// returns true when it saved one.
func (m *Manager) Remember(acct *config.Account) (bool, error) {
	m.mu.Lock()
	pw, typed := m.passwords[acct.Name], m.typed[acct.Name]
	delete(m.typed, acct.Name)
	m.mu.Unlock()
	if !typed || !m.Keyring || acct.Password != "" || acct.PasswordCmd != "" {
		return false, nil
	}
	if err := keyring.Set(keyringService, keyringUser(acct), pw); err != nil {
		return false, fmt.Errorf("saving the password in the keychain: %w", err)
	}
	m.mu.Lock()
	delete(m.noKeyring, acct.Name)
	m.mu.Unlock()
	return true, nil
}

// RemoveSaved deletes the account's password from the keychain and from
// this session (sign out, account removed).
func (m *Manager) RemoveSaved(acct *config.Account) error {
	m.mu.Lock()
	delete(m.passwords, acct.Name)
	delete(m.typed, acct.Name)
	m.mu.Unlock()
	if !m.Keyring {
		return nil
	}
	if err := keyring.Delete(keyringService, keyringUser(acct)); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return nil
}

// Token returns a valid OAuth2 access token, refreshing and saving it
// when it has expired.
func (m *Manager) Token(acct *config.Account) (string, error) {
	m.mu.Lock()
	ts := m.sources[acct.Name]
	m.mu.Unlock()
	if ts == nil {
		tok, err := m.loadToken(acct)
		if err != nil {
			return "", err
		}
		conf, err := OAuthConfig(acct)
		if err != nil {
			return "", err
		}
		ts = m.newSource(acct, conf, tok)
	}
	tok, err := ts.Token()
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) {
			// The refresh token was revoked or expired: log in again.
			m.mu.Lock()
			delete(m.sources, acct.Name)
			m.mu.Unlock()
			return "", fmt.Errorf("account %q: %w (%v)", acct.Name, ErrNeedLogin, err)
		}
		return "", fmt.Errorf("account %q: token refresh: %w", acct.Name, err)
	}
	return tok.AccessToken, nil
}

// HasToken reports whether a token is stored for the account.
func (m *Manager) HasToken(acct *config.Account) bool {
	_, err := os.Stat(m.tokenPath(acct))
	return err == nil
}

// Logout deletes the stored token of the account.
func (m *Manager) Logout(acct *config.Account) error {
	m.mu.Lock()
	delete(m.sources, acct.Name)
	m.mu.Unlock()
	err := os.Remove(m.tokenPath(acct))
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// newSource makes a refreshing token source that saves every new token and
// installs it for the account.
func (m *Manager) newSource(acct *config.Account, conf *oauth2.Config, tok *oauth2.Token) oauth2.TokenSource {
	ts := &savingSource{
		base: conf.TokenSource(context.Background(), tok),
		last: tok.AccessToken,
		save: func(t *oauth2.Token) error { return m.saveToken(acct, t) },
	}
	m.mu.Lock()
	m.sources[acct.Name] = ts
	m.mu.Unlock()
	return ts
}

// savingSource persists the token whenever the wrapped source refreshes it.
type savingSource struct {
	base oauth2.TokenSource
	save func(*oauth2.Token) error

	mu   sync.Mutex
	last string
}

func (s *savingSource) Token() (*oauth2.Token, error) {
	tok, err := s.base.Token()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if tok.AccessToken != s.last {
		s.last = tok.AccessToken
		if err := s.save(tok); err != nil {
			return nil, err
		}
	}
	return tok, nil
}

func (m *Manager) tokenPath(acct *config.Account) string {
	return filepath.Join(m.dir, "tokens", safeName(acct.Name)+".json")
}

func (m *Manager) loadToken(acct *config.Account) (*oauth2.Token, error) {
	data, err := os.ReadFile(m.tokenPath(acct))
	if os.IsNotExist(err) {
		return nil, fmt.Errorf("account %q: %w", acct.Name, ErrNeedLogin)
	}
	if err != nil {
		return nil, err
	}
	tok := new(oauth2.Token)
	if err := json.Unmarshal(data, tok); err != nil {
		return nil, fmt.Errorf("account %q: bad token file: %w", acct.Name, err)
	}
	return tok, nil
}

func (m *Manager) saveToken(acct *config.Account, tok *oauth2.Token) error {
	path := m.tokenPath(acct)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(tok, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// safeName turns an account name into a file name.
func safeName(name string) string {
	var b strings.Builder
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '.', r == '-', r == '_', r == '@', r == '+':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	s := strings.TrimLeft(b.String(), ".")
	if s == "" {
		s = "account"
	}
	return s
}
