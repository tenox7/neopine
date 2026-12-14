package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"sort"
	"sync"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/endpoints"

	"github.com/tenox7/neopine/internal/config"
)

// ProviderFunc builds the OAuth2 configuration of an account, without the
// redirect URL (Login sets it).
type ProviderFunc func(acct *config.Account) (*oauth2.Config, error)

var (
	provMu    sync.RWMutex
	providers = map[string]ProviderFunc{}
)

// RegisterProvider adds an OAuth2 provider, selected by an account's
// oauth_provider setting.
func RegisterProvider(name string, fn ProviderFunc) {
	provMu.Lock()
	providers[name] = fn
	provMu.Unlock()
}

// Providers lists the registered provider names.
func Providers() []string {
	provMu.RLock()
	defer provMu.RUnlock()
	out := make([]string, 0, len(providers))
	for k := range providers {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// OAuthConfig returns the OAuth2 configuration of an account.
func OAuthConfig(acct *config.Account) (*oauth2.Config, error) {
	provMu.RLock()
	fn := providers[acct.OAuthProvider]
	provMu.RUnlock()
	if fn == nil {
		return nil, fmt.Errorf("account %q: unknown oauth_provider %q (have %v)", acct.Name, acct.OAuthProvider, Providers())
	}
	acct = withClient(acct)
	if acct.OAuthClientID == "" {
		return nil, fmt.Errorf("account %q: this NeoPine has no %s sign-in built in (see docs/oauth.md): build it with one, or set oauth_client_id", acct.Name, acct.OAuthProvider)
	}
	return fn(acct)
}

func init() {
	RegisterProvider("google", func(acct *config.Account) (*oauth2.Config, error) {
		return &oauth2.Config{
			ClientID:     acct.OAuthClientID,
			ClientSecret: acct.OAuthClientSecret,
			Endpoint:     endpoints.Google,
			Scopes:       scopes(acct, "https://mail.google.com/"),
		}, nil
	})
	RegisterProvider("microsoft", func(acct *config.Account) (*oauth2.Config, error) {
		tenant := acct.OAuthTenant
		if tenant == "" {
			tenant = "common"
		}
		ep := endpoints.AzureAD(tenant)
		if acct.OAuthClientSecret == "" {
			// A public client: send the client ID in the form, no secret.
			ep.AuthStyle = oauth2.AuthStyleInParams
		}
		return &oauth2.Config{
			ClientID:     acct.OAuthClientID,
			ClientSecret: acct.OAuthClientSecret,
			Endpoint:     ep,
			Scopes: scopes(acct,
				"https://outlook.office.com/IMAP.AccessAsUser.All",
				"https://outlook.office.com/SMTP.Send",
				"offline_access"),
		}, nil
	})
	RegisterProvider("custom", func(acct *config.Account) (*oauth2.Config, error) {
		if acct.OAuthAuthURL == "" || acct.OAuthTokenURL == "" {
			return nil, fmt.Errorf("account %q: custom oauth needs oauth_auth_url and oauth_token_url", acct.Name)
		}
		return &oauth2.Config{
			ClientID:     acct.OAuthClientID,
			ClientSecret: acct.OAuthClientSecret,
			Endpoint:     oauth2.Endpoint{AuthURL: acct.OAuthAuthURL, TokenURL: acct.OAuthTokenURL},
			Scopes:       acct.OAuthScopes,
		}, nil
	})
}

// scopes returns the account's scopes when set, else the defaults.
func scopes(acct *config.Account, dflt ...string) []string {
	if len(acct.OAuthScopes) > 0 {
		return acct.OAuthScopes
	}
	return dflt
}

// Login runs the browser authorization-code flow (with PKCE) and stores the
// token. openURL shows the login page to the user, usually OpenBrowser; the
// flow then waits for the browser to come back to a loopback address, or
// for ctx to be cancelled.
func (m *Manager) Login(ctx context.Context, acct *config.Account, openURL func(string) error) error {
	conf, err := OAuthConfig(acct)
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	defer ln.Close()
	host := "127.0.0.1"
	if acct.OAuthProvider == "microsoft" {
		host = "localhost" // Entra ID registers loopback redirects as localhost
	}
	conf.RedirectURL = fmt.Sprintf("http://%s:%d/", host, ln.Addr().(*net.TCPAddr).Port)

	verifier := oauth2.GenerateVerifier()
	state := randomHex(16)
	opts := []oauth2.AuthCodeOption{oauth2.AccessTypeOffline, oauth2.S256ChallengeOption(verifier)}
	if acct.Email != "" {
		opts = append(opts, oauth2.SetAuthURLParam("login_hint", acct.Email))
	}
	if acct.OAuthProvider == "google" {
		// Google only returns a refresh token on consent.
		opts = append(opts, oauth2.SetAuthURLParam("prompt", "consent"))
	}

	type result struct {
		code string
		err  error
	}
	done := make(chan result, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("state") == "" && q.Get("code") == "" && q.Get("error") == "" {
			http.NotFound(w, r) // favicon and the like
			return
		}
		var res result
		switch {
		case q.Get("state") != state:
			res.err = errors.New("oauth: state mismatch")
		case q.Get("error") != "":
			res.err = fmt.Errorf("oauth: %s: %s", q.Get("error"), q.Get("error_description"))
		case q.Get("code") == "":
			res.err = errors.New("oauth: no code in reply")
		default:
			res.code = q.Get("code")
		}
		writePage(w, res.err)
		select {
		case done <- res:
		default:
		}
	})}
	go srv.Serve(ln)
	defer srv.Close()

	if err := openURL(conf.AuthCodeURL(state, opts...)); err != nil {
		return err
	}

	var res result
	select {
	case <-ctx.Done():
		return ctx.Err()
	case res = <-done:
	}
	if res.err != nil {
		return res.err
	}
	tok, err := conf.Exchange(ctx, res.code, oauth2.VerifierOption(verifier))
	if err != nil {
		return fmt.Errorf("oauth: token exchange: %w", err)
	}
	if err := m.saveToken(acct, tok); err != nil {
		return err
	}
	m.newSource(acct, conf, tok)
	return nil
}

// writePage answers the browser after the redirect.
func writePage(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	msg := "NeoPine is signed in. You can close this tab and go back to the terminal."
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		msg = "NeoPine sign-in failed: " + err.Error()
	}
	fmt.Fprintf(w, `<!DOCTYPE html><html><head><title>NeoPine</title></head>
<body style="font-family:monospace;margin:3em"><h2>NeoPine</h2><p>%s</p></body></html>`, html.EscapeString(msg))
}

func randomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
