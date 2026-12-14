package config

import "testing"

// TestExample keeps docs/config.example.toml valid.
func TestExample(t *testing.T) {
	c, err := Load("../../docs/config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Accounts) != 2 || c.Accounts[0].IMAP != "imap.gmail.com:993" || len(c.Hooks) != 1 || len(c.Commands) != 2 {
		t.Fatalf("unexpected: %d accounts, imap %q, %d hooks, %d commands", len(c.Accounts), c.Accounts[0].IMAP, len(c.Hooks), len(c.Commands))
	}
}
