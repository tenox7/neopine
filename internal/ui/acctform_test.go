package ui

import (
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/discover"
)

func TestSetAccountType(t *testing.T) {
	c := &config.Account{Type: "imap", IMAP: "mine.example.com:993"}
	setAccountType(c, "gmail")
	if c.IMAP != "imap.gmail.com:993" || c.Auth != "oauth2" || c.OAuthProvider != "google" {
		t.Fatalf("gmail preset: %+v", c)
	}
	setAccountType(c, "imap")
	if c.IMAP != "" || c.SMTP != "" || c.Auth != "password" {
		t.Fatalf("leaving the preset kept its servers: %+v", c)
	}
	c.IMAP = "typed.example.com:993"
	setAccountType(c, "maildir")
	setAccountType(c, "imap")
	if c.IMAP != "typed.example.com:993" {
		t.Fatalf("a typed server was lost: %q", c.IMAP)
	}
}

func TestFillFromDiscovery(t *testing.T) {
	c := &config.Account{Email: "a@example.com"}
	fillFromDiscovery(c, &discover.Result{Type: "imap", IMAP: "imap.example.com:993", IMAPTLS: "tls",
		SMTP: "smtp.example.com:587", SMTPTLS: "starttls", Auth: "oauth2"})
	if c.Type != "imap" || c.IMAP != "imap.example.com:993" || c.SMTPTLS != "starttls" || c.Auth != "password" {
		t.Fatalf("got %+v", c)
	}
	fillFromDiscovery(c, &discover.Result{Type: "outlook"})
	if c.Type != "outlook" || !strings.Contains(c.IMAP, "office365") {
		t.Fatalf("outlook: %+v", c)
	}
}

func TestFormCheck(t *testing.T) {
	ta := newTestApp(t, "")
	for _, tc := range []struct {
		c    config.Account
		want string
	}{
		{config.Account{Type: "imap", Email: "nope"}, "email"},
		{config.Account{Type: "imap", Email: "a@b.c"}, "imap: no server"},
		{config.Account{Type: "imap", Email: "a@b.c", IMAP: "imap.b.c"}, "needs a port"},
		{config.Account{Type: "maildir", Email: "a@b.c"}, "path"},
		{config.Account{Type: "gmail", Email: "a@b.c", IMAP: "imap.gmail.com:993", Auth: "oauth2"}, "oauth_client_id"},
		{config.Account{Type: "demo", Name: t.Name()}, "exists"},
		{config.Account{Type: "imap", Email: "a@b.c", IMAP: "imap.b.c:993"}, ""},
	} {
		c := tc.c
		err := newAccountForm(&c, nil).check(ta.a)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%+v: got %v, want %q", tc.c, err, tc.want)
		}
	}
}

// TestFormChangesAccount renames the account in the form and checks the
// config and the running account.
func TestFormChangesAccount(t *testing.T) {
	ta := newTestApp(t, "")
	orig := ta.ac.Cfg
	ta.a.Push(editAccountForm(orig))
	form := ta.a.top().(*AccountForm)
	form.c.Name = t.Name() + "-renamed"
	form.c.DeleteModel = config.DeleteMark
	form.dirty = true
	ta.key("s")
	if _, ok := ta.a.top().(*AccountForm); ok {
		t.Fatal("the form is still open")
	}
	cfg, err := config.Load(ta.a.cfg.Path())
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Accounts) != 1 || cfg.Accounts[0].Name != t.Name()+"-renamed" || cfg.Accounts[0].DeleteModel != "mark" {
		t.Fatalf("saved config: %+v", cfg.Accounts[0])
	}
	if len(ta.a.accounts) != 1 || ta.a.accounts[0].Cfg.Name != t.Name()+"-renamed" || !ta.a.accounts[0].Connected {
		t.Fatalf("running account: %+v", ta.a.accounts[0])
	}
	if orig.Name != t.Name() {
		t.Fatal("the form changed the old account in place")
	}
}

// TestOAuthGuide: with no built-in client, Return on oauth_client_id shows
// the steps; C takes the ID and the secret, and a wrong ID is refused.
func TestOAuthGuide(t *testing.T) {
	if auth.Builtin("google") {
		t.Skip("this build has a Google client")
	}
	ta := newTestApp(t, "")
	c := &config.Account{Type: "gmail", Email: "x@gmail.com"}
	c.ApplyPreset()
	ta.a.Push(newAccountForm(c, nil))
	form := ta.a.top().(*AccountForm)
	for i, f := range form.visible() {
		if f.key == "oauth_client_id" {
			form.sel = i
		}
	}
	ta.key("enter")
	if _, ok := ta.a.top().(*OAuthGuide); !ok {
		t.Fatalf("no guide: top is %T", ta.a.top())
	}
	typeIn := func(s string) {
		for _, r := range s {
			ta.key(string(r))
		}
		ta.key("enter")
	}
	ta.key("c")
	typeIn("GOCSPX-secret") // the secret in the ID line
	if form.c.OAuthClientID != "" || ta.a.top() == Screen(form) {
		t.Fatal("a wrong client ID was taken")
	}
	ta.key("c")
	typeIn("123-abc.apps.googleusercontent.com")
	typeIn("GOCSPX-secret")
	if ta.a.top() != Screen(form) {
		t.Fatalf("guide still open: top is %T", ta.a.top())
	}
	if form.c.OAuthClientID != "123-abc.apps.googleusercontent.com" || form.c.OAuthClientSecret != "GOCSPX-secret" || !form.dirty {
		t.Fatalf("form got %q %q dirty=%v", form.c.OAuthClientID, form.c.OAuthClientSecret, form.dirty)
	}
}
