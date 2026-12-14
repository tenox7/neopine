package ui

import (
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

func TestRolesMissing(t *testing.T) {
	ac := &Account{Cfg: &config.Account{Type: "imap", Sent: "Sent", Drafts: "Drafts", Trash: "local:Trash"},
		Folders: []mail.Folder{{Name: "INBOX"}, {Name: "Sent"}, {Name: "Drafts"}}}
	if got := rolesMissing(ac); got != "" {
		t.Fatalf("local:Trash: %q", got)
	}
	ac.Cfg.Trash = "Bin"
	if got := rolesMissing(ac); !strings.Contains(got, `Trash folder "Bin"`) {
		t.Fatalf("missing Trash: %q", got)
	}
}
