package ui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// Report spam: the ! key in the index and in the message text.
//
// No mail provider has a call for it that an IMAP client can use. What
// there is, is the standard signal: the keyword $Junk on the message and
// a move into the Junk folder. A server can learn from one or the other
// (Dovecot from the move, JMAP servers from the keyword). In the Junk
// folder ! is the reverse: $NotJunk, and the message goes to INBOX.
//
// The report is a move as V makes one: it waits undo_seconds, U takes it
// back, and nothing is told to the server before the wait ends. Nothing
// is removed. In the mark model (Pine) a copy goes to Junk and the
// original is marked deleted, as V does there.

// spamKind is what a move tells the server about its messages.
type spamKind int

const (
	spamNone    spamKind = iota
	spamJunk             // the user reports spam
	spamNotJunk          // the user says: not spam
)

// spamKey is the key of the command, for the lines that name it.
const spamKey = "!"

// flags gives the keywords a report sets and the ones it takes away.
// $Junk and $NotJunk are never both on a message. $Phishing goes with
// $Junk, so "not spam" takes it away too.
func (k spamKind) flags() (set, unset []mail.Flag) {
	switch k {
	case spamJunk:
		return []mail.Flag{mail.FlagJunk}, []mail.Flag{mail.FlagNotJunk}
	case spamNotJunk:
		return []mail.Flag{mail.FlagNotJunk}, []mail.Flag{mail.FlagJunk, mail.FlagPhishing}
	}
	return nil, nil
}

// markSpam puts the keywords of a report on the messages. The error is
// for the status line only: a server that takes no keywords still gets
// the move, which is the other half of the signal.
func markSpam(ctx context.Context, st mail.Store, folder string, uids []mail.UID, k spamKind) error {
	set, unset := k.flags()
	if len(set) == 0 || len(uids) == 0 {
		return nil
	}
	if err := st.SetFlags(ctx, folder, uids, set, true); err != nil {
		return err
	}
	return st.SetFlags(ctx, folder, uids, unset, false)
}

// JunkFolder returns the account's Junk folder: the one in the config,
// else the one the server marks as Junk. As for Trash, it does not guess
// from names: mail in a wrong folder is mail the user does not find, and
// many servers empty the Junk folder after some days.
func (ac *Account) JunkFolder() string {
	if ac.Cfg.Junk != "" {
		return ac.Cfg.Junk
	}
	for _, f := range ac.Folders {
		if f.Role == mail.RoleJunk && f.RoleSure {
			return f.Name
		}
	}
	return ""
}

// IsJunk tells whether the folder is the Junk folder of its account.
func (f *Folder) IsJunk() bool {
	return f.acct.JunkFolder() == f.name || f.role == mail.RoleJunk
}

// spamName is the name of the ! key in the key menu.
func spamName(f *Folder) string {
	if f != nil && f.IsJunk() {
		return "NotSpam"
	}
	return "Spam"
}

// reportSpam is the ! key: the messages are reported as spam and go to
// the Junk folder. In the Junk folder they are reported as not spam and
// go to INBOX.
func (a *App) reportSpam(f *Folder, uids []mail.UID) tea.Cmd {
	if f == nil || len(uids) == 0 {
		return nil
	}
	ac := f.acct
	if a.refuse(ac) {
		return nil
	}
	kind, dest, label := spamJunk, ac.JunkFolder(), "Junk as spam"
	if f.IsJunk() {
		kind, dest, label = spamNotJunk, ac.FolderFor(mail.RoleInbox), "INBOX as not spam"
		if dest == "" {
			dest = "INBOX"
		}
	} else if dest == "" {
		a.askJunk(ac, func(a *App) tea.Cmd { return a.reportSpam(f, uids) })
		return nil
	}
	if dest == f.name {
		a.Error("The message is in %q already", dest)
		return nil
	}
	if len(ac.Folders) > 0 && ac.Cfg.Type != "local" { // local: made at first use
		if _, ok := ac.FolderInfo(dest); !ok {
			a.Error("Folder %q is not on the server. Nothing moved. Set the Junk folder in Setup > Accounts > F", dest)
			return nil
		}
	}
	if a.deleteModel(ac) != config.DeleteMark {
		return a.queueMove(f, &move{uids: uids, dest: dest, label: label, key: spamKey, spam: kind})
	}
	// Pine's model: nothing leaves a folder before X. A copy goes to the
	// other folder and the original is marked deleted, as V does it.
	name := f.name
	for _, uid := range uids {
		f.SetFlag(uid, mail.FlagDeleted, true)
	}
	a.markDeleted(ac, name, uids, true)
	f.marked = map[mail.UID]bool{}
	text := fmt.Sprintf("%s copied to %s and marked deleted", capital(count(len(uids))), label)
	return a.op(text, false, func(ctx context.Context) error {
		_ = markSpam(ctx, ac.Store, name, uids, kind)
		if err := ac.Store.Copy(ctx, name, uids, dest); err != nil {
			return err
		}
		return ac.Store.SetFlags(ctx, name, uids, []mail.Flag{mail.FlagDeleted}, true)
	})
}

// askJunk runs when the Junk folder of an account is not known: the user
// picks it, NeoPine saves it in the config, then goes on.
func (a *App) askJunk(ac *Account, then func(a *App) tea.Cmd) {
	guess := ""
	for _, f := range ac.Folders {
		if f.Role == mail.RoleJunk && !f.NoSelect {
			guess = f.Name
			break
		}
	}
	q := fmt.Sprintf("No Junk folder is set for %s. Nothing was moved. Choose it now?", ac.Name())
	keys := []Key{K("L", "List"), K("N", "No")}
	if guess != "" {
		q = fmt.Sprintf("No Junk folder is set for %s. Nothing was moved. Use %q as Junk?", ac.Name(), guess)
		keys = []Key{K("Y", "Yes"), K("L", "List"), K("N", "No")}
	}
	a.Choose(q, keys, func(a *App, k string) tea.Cmd {
		set := func(a *App, name string) tea.Cmd {
			ac.Cfg.Junk = name
			if err := a.cfg.Save(); err != nil {
				a.Error("Saving the config: %v", err)
				return nil
			}
			a.Status("Junk folder of %s is now %q", ac.Name(), name)
			return then(a)
		}
		switch k {
		case "y":
			if guess != "" {
				return set(a, guess)
			}
		case "l":
			a.Push(newFolderPicker(ac, set))
		}
		return nil
	})
}

// firstLine is the first line of a text, not longer than a status line
// should carry.
func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if r := []rune(s); len(r) > 80 {
		s = string(r[:80]) + "..."
	}
	return s
}
