// Package backend is the plugin registry for mail stores and transports.
// A backend package registers a factory in its init function, the way
// database/sql drivers do; cmd/neopine imports the backends it wants to ship.
package backend

import (
	"fmt"
	"sort"
	"sync"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// Env is what a factory gets besides the account: shared services.
type Env struct {
	// Credentials returns a secret for the account: a password, or a fresh
	// OAuth2 access token. Backends call it on every (re)connect.
	Credentials Credentials
	// Debug, when set, receives protocol traces.
	Debug func(format string, args ...any)
}

// Credentials supplies authentication material for an account.
type Credentials interface {
	// Password returns the account password.
	Password(acct *config.Account) (string, error)
	// Token returns a valid OAuth2 access token.
	Token(acct *config.Account) (string, error)
}

// StoreFactory makes a Store for an account.
type StoreFactory func(acct *config.Account, env Env) (mail.Store, error)

// SenderFactory makes a Sender for an account.
type SenderFactory func(acct *config.Account, env Env) (mail.Sender, error)

var (
	mu      sync.RWMutex
	stores  = map[string]StoreFactory{}
	senders = map[string]SenderFactory{}
)

// RegisterStore registers a store factory for an account type
// ("imap", "demo", "maildir", ...).
func RegisterStore(kind string, f StoreFactory) {
	mu.Lock()
	defer mu.Unlock()
	stores[kind] = f
}

// RegisterSender registers a transport ("smtp", "sendmail", "demo", ...).
func RegisterSender(kind string, f SenderFactory) {
	mu.Lock()
	defer mu.Unlock()
	senders[kind] = f
}

// StoreKinds lists the registered store types.
func StoreKinds() []string {
	mu.RLock()
	defer mu.RUnlock()
	var out []string
	for k := range stores {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// storeKind maps provider presets onto the protocol backend.
func storeKind(acct *config.Account) string {
	switch acct.Type {
	case "gmail", "outlook", "office365", "microsoft", "fastmail", "icloud":
		return "imap"
	}
	return acct.Type
}

// Kind is the backend an account uses: "imap" for the presets of IMAP
// providers, else its type.
func Kind(acct *config.Account) string { return storeKind(acct) }

// NewStore makes the store for an account.
func NewStore(acct *config.Account, env Env) (mail.Store, error) {
	mu.RLock()
	f := stores[storeKind(acct)]
	mu.RUnlock()
	if f == nil {
		return nil, fmt.Errorf("account %q: unknown type %q (have %v)", acct.Name, acct.Type, StoreKinds())
	}
	return f(acct, env)
}

// NewSender makes the transport for an account: sendmail when configured,
// the demo loopback for demo accounts, else SMTP.
func NewSender(acct *config.Account, env Env) (mail.Sender, error) {
	kind := "smtp"
	switch {
	case acct.Sendmail != "":
		kind = "sendmail"
	case acct.Type == "demo":
		kind = "demo"
	case acct.SMTP == "":
		return nil, fmt.Errorf("account %q: no smtp server or sendmail command set", acct.Name)
	}
	mu.RLock()
	f := senders[kind]
	mu.RUnlock()
	if f == nil {
		return nil, fmt.Errorf("account %q: no %s transport", acct.Name, kind)
	}
	return f(acct, env)
}
