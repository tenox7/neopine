package ui

import (
	"testing"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// Two accounts with the same address: the message goes out through the
// account it was written in, not the first one in the list.
func TestSendingAccountSameAddress(t *testing.T) {
	one := &Account{Cfg: &config.Account{Name: "one", Email: "me@x.test"}}
	two := &Account{Cfg: &config.Account{Name: "two", Email: "me@x.test"}}
	other := &Account{Cfg: &config.Account{Name: "other", Email: "other@x.test"}}
	a := &App{accounts: []*Account{one, two, other}}
	d := &msg.Draft{From: mail.Address{Email: "ME@x.test"}}
	if got := (&ComposeScreen{acct: two}).sendingAccount(a, d); got != two {
		t.Fatalf("got %s, want two", got.Cfg.Name)
	}
	// From changed to another account's address: that account sends.
	d.From.Email = "other@x.test"
	if got := (&ComposeScreen{acct: two}).sendingAccount(a, d); got != other {
		t.Fatalf("got %s, want other", got.Cfg.Name)
	}
}
