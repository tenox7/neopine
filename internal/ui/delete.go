package ui

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

// Deleting mail. Nothing is removed for good without a question:
//
//   - delete_model = "trash" (default): D moves to the Trash folder. In the
//     Trash folder D only marks; X then asks and removes for good.
//     trash_folder = "local:Trash" moves to ~/mail/Trash of the local account.
//   - "mark": D flags \Deleted (Pine); X asks and removes for good.
//   - "remove": D asks, then removes for good at once.
//   - Gmail removes flagged mail at once, so there D asks like "remove"
//     wherever it would only flag.
//
// X removes only the messages NeoPine shows as deleted (UID EXPUNGE). When the
// server cannot do that, NeoPine says so and asks again before it expunges
// the whole folder. Quitting never expunges unless expunge_on_quit says so,
// and then only what was marked in this session, never Trash.
// Every removal for good goes through purge.go: the question, a copy, a log.

// TrashFolder returns the account's Trash folder: the one in the config,
// else the one the server marks as Trash. It does not guess from names:
// a wrong guess would put mail where the user does not look.
func (ac *Account) TrashFolder() string {
	if ac.Cfg.Trash != "" {
		return ac.Cfg.Trash
	}
	for _, f := range ac.Folders {
		if f.Role == mail.RoleTrash && f.RoleSure {
			return f.Name
		}
	}
	return ""
}

// deleteModel returns what D does in this account.
func (a *App) deleteModel(ac *Account) string { return a.cfg.DeleteModelFor(ac.Cfg) }

// deleteMsgs is D.
func (a *App) deleteMsgs(f *Folder, uids []mail.UID, advance bool) tea.Cmd {
	if f == nil || len(uids) == 0 {
		return nil
	}
	ac := f.acct
	model := a.deleteModel(ac)
	switch {
	case ac.isGmail() && (f.IsTrash() || model == config.DeleteMark):
		note := "Gmail removes mail marked deleted at once."
		if !f.IsTrash() {
			note = "Gmail acts at once on mail marked deleted (it archives, trashes or deletes it, as set in Gmail)."
		}
		return a.askRemove(f, uids, note)
	case f.IsTrash():
		cmd := a.setFlag(uids, mail.FlagDeleted, true, advance)
		a.Status("Marked for deletion. X removes %s for good", them(len(uids)))
		return cmd
	case model == config.DeleteMark:
		return a.setFlag(uids, mail.FlagDeleted, true, advance)
	case model == config.DeleteRemove:
		return a.askRemove(f, uids, "")
	}
	trash := ac.TrashFolder()
	if trash == "" {
		a.askTrash(ac, func(a *App) tea.Cmd { return a.deleteMsgs(f, uids, advance) })
		return nil
	}
	if name, ok := strings.CutPrefix(trash, config.LocalTrashPrefix); ok {
		return a.moveToLocal(f, uids, name)
	}
	if len(ac.Folders) > 0 && ac.Cfg.Type != "local" { // local: made at first use
		if _, ok := ac.FolderInfo(trash); !ok {
			a.Error("Trash folder %q is not on the server. Nothing deleted. Set it in Setup > Accounts > F", trash)
			return nil
		}
	}
	return a.moveMsgs(f, uids, trash, "Trash")
}

// moveMsgs moves messages and takes them out of the view at once. If the
// server fails, the reload brings them back.
func (a *App) moveMsgs(f *Folder, uids []mail.UID, dest, label string) tea.Cmd {
	ac, name := f.acct, f.name
	f.Remove(uids)
	text := fmt.Sprintf("%s moved to %s", capital(count(len(uids))), label)
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		err := ac.Store.Move(ctx, name, uids, dest)
		if errors.Is(err, mail.ErrLeftDeleted) {
			return opDoneMsg{text: fmt.Sprintf("%s copied to %s. The server cannot remove only them, so they stay marked deleted here", capital(count(len(uids))), label), reload: true}
		}
		if err != nil {
			err = fmt.Errorf("move to %s failed, nothing deleted: %w", label, err)
		}
		return opDoneMsg{text: text, err: err, reload: true}
	}
}

// askRemove asks, then removes messages for good (delete_model =
// "remove", and Gmail).
func (a *App) askRemove(f *Folder, uids []mail.UID, note string) tea.Cmd {
	a.confirmRemove(len(uids), fmt.Sprintf("%q", f.name), note, func(a *App) tea.Cmd {
		for _, u := range uids {
			f.SetFlag(u, mail.FlagDeleted, true)
		}
		f.marked = map[mail.UID]bool{}
		return a.purge(purgeJob{acct: f.acct, folder: f.name, uids: uids, flag: true, why: "delete"}, nil)
	}, nil)
	return nil
}

// expunge is X: remove for good what is marked deleted, after a question.
func (a *App) expunge() tea.Cmd {
	f := a.folder
	if f == nil {
		return nil
	}
	uids := f.Deleted()
	if len(uids) == 0 {
		a.Status("No messages are marked for deletion in %q", f.name)
		return nil
	}
	where := fmt.Sprintf("%q", f.name)
	if f.IsTrash() {
		where = "Trash"
	}
	a.confirmRemove(len(uids), where, "", func(a *App) tea.Cmd {
		return a.purge(purgeJob{acct: f.acct, folder: f.name, uids: uids, why: "expunge (X)"}, nil)
	}, nil)
	return nil
}

// askTrash runs when the Trash folder of an account is not known: the user
// picks it, NeoPine saves it in the config, then goes on.
func (a *App) askTrash(ac *Account, then func(a *App) tea.Cmd) {
	guess := ""
	for _, f := range ac.Folders {
		if f.Role == mail.RoleTrash {
			guess = f.Name
			break
		}
	}
	q := fmt.Sprintf("No Trash folder is set for %s. Nothing was deleted. Choose it now?", ac.Name())
	if guess != "" {
		q = fmt.Sprintf("No Trash folder is set for %s. Nothing was deleted. Use %q as Trash?", ac.Name(), guess)
	}
	keys := []Key{K("Y", "Yes"), K("L", "List"), K("N", "No")}
	if guess == "" {
		keys = []Key{K("L", "List"), K("N", "No")}
	}
	a.Choose(q, keys, func(a *App, k string) tea.Cmd {
		set := func(a *App, name string) tea.Cmd {
			ac.Cfg.Trash = name
			if err := a.cfg.Save(); err != nil {
				a.Error("Saving the config: %v", err)
				return nil
			}
			a.Status("Trash folder of %s is now %q", ac.Name(), name)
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

func count(n int) string {
	if n == 1 {
		return "1 message"
	}
	return fmt.Sprintf("%d messages", n)
}

func them(n int) string {
	if n == 1 {
		return "it"
	}
	return "them"
}

func capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[n:]
}
