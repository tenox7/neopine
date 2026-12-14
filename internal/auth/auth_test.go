package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/tenox7/neopine/internal/config"
)

// TestMain keeps every test away from the real system keychain.
func TestMain(m *testing.M) {
	keyring.MockInit()
	os.Exit(m.Run())
}

func TestPassword(t *testing.T) {
	m := NewManager(t.TempDir())
	acct := &config.Account{Name: "a", Username: "u", IMAP: "imap.example.com:993"}
	if _, err := m.Password(acct); !errors.Is(err, ErrNeedPassword) {
		t.Fatalf("got %v, want ErrNeedPassword", err)
	}
	m.SetPassword(acct, "typed")
	if pw, _ := m.Password(acct); pw != "typed" {
		t.Fatalf("got %q", pw)
	}
	if saved, err := m.Remember(acct); !saved || err != nil {
		t.Fatalf("remember: %v %v", saved, err)
	}
	if saved, _ := m.Remember(acct); saved {
		t.Fatal("saved twice")
	}

	// A new session finds it in the keychain.
	m2 := NewManager(t.TempDir())
	if pw, err := m2.Password(acct); err != nil || pw != "typed" {
		t.Fatalf("keychain: %q %v", pw, err)
	}
	// After a failed login the keychain password is not used again,
	// but it is kept.
	m2.ForgetPassword(acct)
	if _, err := m2.Password(acct); !errors.Is(err, ErrNeedPassword) {
		t.Fatalf("after forget: %v", err)
	}
	if pw, _ := NewManager(t.TempDir()).Password(acct); pw != "typed" {
		t.Fatal("forget deleted the keychain entry")
	}
	if err := m2.RemoveSaved(acct); err != nil {
		t.Fatal(err)
	}
	if _, err := NewManager(t.TempDir()).Password(acct); !errors.Is(err, ErrNeedPassword) {
		t.Fatalf("after remove: %v", err)
	}

	acct.PasswordCmd = "echo from-cmd"
	if pw, err := m.Password(acct); err != nil || pw != "typed" {
		t.Fatalf("session first: %q %v", pw, err)
	}
	m.ForgetPassword(acct)
	if pw, err := m.Password(acct); err != nil || pw != "from-cmd" {
		t.Fatalf("got %q %v", pw, err)
	}
	acct.Password = "plain"
	if pw, _ := m.Password(acct); pw != "plain" {
		t.Fatalf("got %q", pw)
	}
}

// A password put in password_cmd by mistake must not show in the error.
func TestPasswordCmdError(t *testing.T) {
	m := NewManager(t.TempDir())
	m.Keyring = false
	acct := &config.Account{Name: "a", PasswordCmd: "s3cretNotACommand"}
	_, err := m.Password(acct)
	if err == nil || strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("got %v", err)
	}
	acct.PasswordCmd = "echo 'no such entry' >&2; exit 1"
	if _, err := m.Password(acct); err == nil || !strings.Contains(err.Error(), "no such entry") {
		t.Fatalf("got %v", err)
	}
}

// fakeProvider serves a token endpoint that hands out numbered tokens.
func fakeProvider(t *testing.T) (*httptest.Server, *atomic.Int32) {
	var n atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			if r.Form.Get("code") != "the-code" || r.Form.Get("code_verifier") == "" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
		case "refresh_token":
			if r.Form.Get("refresh_token") != "refresh" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "access-" + string(rune('0'+n.Add(1))),
			"refresh_token": "refresh",
			"token_type":    "Bearer",
			"expires_in":    3600,
		})
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func TestLoginAndToken(t *testing.T) {
	srv, _ := fakeProvider(t)
	dir := t.TempDir()
	acct := &config.Account{
		Name: "work mail", Email: "me@example.com", Auth: "oauth2",
		OAuthProvider: "custom", OAuthClientID: "id",
		OAuthAuthURL: srv.URL + "/auth", OAuthTokenURL: srv.URL + "/token",
	}
	m := NewManager(dir)
	if _, err := m.Token(acct); !errors.Is(err, ErrNeedLogin) {
		t.Fatalf("got %v, want ErrNeedLogin", err)
	}

	// The "browser" follows the auth URL straight back to the redirect.
	browser := func(authURL string) error {
		u, err := url.Parse(authURL)
		if err != nil {
			return err
		}
		q := u.Query()
		if q.Get("code_challenge") == "" || q.Get("login_hint") != "me@example.com" {
			t.Errorf("auth url %s", authURL)
		}
		go func() {
			back := q.Get("redirect_uri") + "?code=the-code&state=" + url.QueryEscape(q.Get("state"))
			resp, err := http.Get(back)
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.Login(ctx, acct, browser); err != nil {
		t.Fatal(err)
	}
	if tok, err := m.Token(acct); err != nil || tok != "access-1" {
		t.Fatalf("token %q %v", tok, err)
	}
	if !m.HasToken(acct) {
		t.Fatal("token not saved")
	}
	if fi, err := os.Stat(m.tokenPath(acct)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file: %v %v", fi, err)
	}

	// A new manager reads the saved token; an expired one is refreshed
	// and saved again.
	var saved map[string]any
	data, _ := os.ReadFile(m.tokenPath(acct))
	json.Unmarshal(data, &saved)
	saved["expiry"] = time.Now().Add(-time.Hour)
	data, _ = json.Marshal(saved)
	os.WriteFile(m.tokenPath(acct), data, 0o600)

	m2 := NewManager(dir)
	tok, err := m2.Token(acct)
	if err != nil || tok != "access-2" {
		t.Fatalf("refreshed token %q %v", tok, err)
	}
	data, _ = os.ReadFile(m.tokenPath(acct))
	if !strings.Contains(string(data), "access-2") {
		t.Fatal("refreshed token not saved")
	}

	if err := m2.Logout(acct); err != nil || m2.HasToken(acct) {
		t.Fatalf("logout: %v", err)
	}
}

func TestLoginStateMismatch(t *testing.T) {
	srv, _ := fakeProvider(t)
	acct := &config.Account{
		Name: "a", OAuthProvider: "custom", OAuthClientID: "id",
		OAuthAuthURL: srv.URL + "/auth", OAuthTokenURL: srv.URL + "/token",
	}
	m := NewManager(t.TempDir())
	browser := func(authURL string) error {
		u, _ := url.Parse(authURL)
		go func() {
			resp, err := http.Get(u.Query().Get("redirect_uri") + "?code=the-code&state=forged")
			if err == nil {
				resp.Body.Close()
			}
		}()
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := m.Login(ctx, acct, browser); err == nil || !strings.Contains(err.Error(), "state") {
		t.Fatalf("got %v, want state mismatch", err)
	}
}

func TestLoginCancel(t *testing.T) {
	srv, _ := fakeProvider(t)
	acct := &config.Account{
		Name: "a", OAuthProvider: "custom", OAuthClientID: "id",
		OAuthAuthURL: srv.URL + "/auth", OAuthTokenURL: srv.URL + "/token",
	}
	ctx, cancel := context.WithCancel(context.Background())
	err := NewManager(t.TempDir()).Login(ctx, acct, func(string) error { cancel(); return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v, want context.Canceled", err)
	}
}

func TestProviders(t *testing.T) {
	acct := &config.Account{Name: "g", OAuthProvider: "google"}
	if _, err := OAuthConfig(acct); err == nil {
		t.Fatal("want error for missing client id")
	}
	acct.OAuthClientID = "id"
	conf, err := OAuthConfig(acct)
	if err != nil || conf.Scopes[0] != "https://mail.google.com/" {
		t.Fatalf("google: %+v %v", conf, err)
	}
	acct.OAuthProvider = "microsoft"
	conf, err = OAuthConfig(acct)
	if err != nil || !strings.Contains(conf.Endpoint.TokenURL, "/common/") {
		t.Fatalf("microsoft: %+v %v", conf, err)
	}
}

func TestXOAuth2(t *testing.T) {
	mech, ir, err := NewXOAuth2Client("u@example.com", "tok").Start()
	if err != nil || mech != "XOAUTH2" || string(ir) != "user=u@example.com\x01auth=Bearer tok\x01\x01" {
		t.Fatalf("%s %q %v", mech, ir, err)
	}
}

func TestSafeName(t *testing.T) {
	if got := safeName("../Work Mail"); got != "_Work_Mail" {
		t.Fatalf("got %q", got)
	}
}

func TestBuiltinClient(t *testing.T) {
	acct := &config.Account{Name: "g", OAuthProvider: "google"}
	if Builtin("google") {
		t.Skip("this build has a Google client")
	}
	if _, err := OAuthConfig(acct); err == nil {
		t.Fatal("no client: want an error")
	}
	GoogleClientID, GoogleClientSecret = "neopine-id", "neopine-secret"
	defer func() { GoogleClientID, GoogleClientSecret = "", "" }()
	conf, err := OAuthConfig(acct)
	if err != nil || conf.ClientID != "neopine-id" || conf.ClientSecret != "neopine-secret" {
		t.Fatalf("built-in: %v %+v", err, conf)
	}
	if acct.OAuthClientID != "" {
		t.Fatal("OAuthConfig changed the account")
	}
	acct.OAuthClientID = "own-id"
	conf, err = OAuthConfig(acct)
	if err != nil || conf.ClientID != "own-id" || conf.ClientSecret != "" {
		t.Fatalf("own client must win, without NeoPine's secret: %v %+v", err, conf)
	}
}
