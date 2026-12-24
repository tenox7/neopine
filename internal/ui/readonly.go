package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
)

// readOnly reports an account whose mail NeoPine never changes: an
// Outlook data file (type pst), message files, an attached message
// (eml.go).
func (ac *Account) readOnly() bool {
	if ac == nil || ac.Store == nil {
		return false
	}
	r, ok := ac.Store.(mail.ReadOnlyStore)
	return ok && r.ReadOnly()
}

// where is what names the place of the account's mail for the user: its
// address, or the file of an Outlook data file.
func (ac *Account) where() string {
	switch {
	case ac.Cfg.Type == "pst", ac.Cfg.Type == emlType && ac.files == 1 && ac.parent == nil:
		return ac.Cfg.Path
	case ac.Cfg.Type == emlType:
		return ac.kind()
	}
	return ac.Cfg.Email
}

// writable is the account that takes mail when the current one is read
// only: the first that is not. nil when there is none.
func (a *App) writable() *Account {
	for _, ac := range a.accounts {
		if !ac.readOnly() {
			return ac
		}
	}
	return nil
}

// refuse tells the user that a command does nothing in a read-only
// account, and reports true then.
func (a *App) refuse(ac *Account) bool {
	if !ac.readOnly() {
		return false
	}
	a.Error("<%s> is %s: NeoPine only reads it. V copies messages to another account", ac.Name(), ac.kind())
	return true
}

var lastCopyFolder = map[*Account]string{}

// copyOut is V in a read-only account: the messages are copied to a
// folder of the first account that takes mail. The file stays as it is.
func (a *App) copyOut(f *Folder, uids []mail.UID) tea.Cmd {
	src, dst := f.acct, a.writableFor(f.acct)
	if dst == nil {
		a.Error("<%s> is %s, and there is no other account to copy to. Add one: S, A, A", src.Name(), src.kind())
		return nil
	}
	dflt := lastCopyFolder[dst]
	if dflt == "" {
		dflt = dst.Cfg.SaveDefault
	}
	if dflt == "" {
		dflt = dst.FolderFor(mail.RoleArchive)
	}
	label := fmt.Sprintf("COPY to folder in <%s> [%s] : ", dst.Name(), dflt)
	if len(uids) > 1 {
		label = fmt.Sprintf("COPY %d messages to folder in <%s> [%s] : ", len(uids), dst.Name(), dflt)
	}
	var p *Prompt
	p = a.Input(label, "", func(a *App, v string) tea.Cmd {
		dest := dst.folderName(strings.TrimSpace(v))
		if dest == "" {
			dest = dflt
		}
		if dest == "" {
			return nil
		}
		lastCopyFolder[dst] = dest
		_, known := dst.FolderInfo(dest)
		create := !known && len(dst.Folders) > 0
		name, n := f.name, len(uids)
		f.marked = map[mail.UID]bool{}
		a.Status("Copying %d message%s to %q in <%s>...", n, plural(n), dest, dst.Name())
		text := fmt.Sprintf("%d message%s copied to %q in <%s>", n, plural(n), dest, dst.Name())
		copy := func() tea.Msg {
			// Many messages to a server take time: more than one command gets.
			ctx, cancel := context.WithTimeout(context.Background(), netTimeout+time.Duration(n)*10*time.Second)
			defer cancel()
			done, err := copyAcross(ctx, src, name, uids, dst, dest, create)
			if err != nil && done > 0 {
				err = fmt.Errorf("%d of %d copied, then: %w", done, n, err)
			}
			return opDoneMsg{text: text, err: err}
		}
		// Then the folder list of that account: its counts, and the
		// folder when it is new.
		return tea.Sequence(copy, a.foldersCmd(dst))
	})
	p.Extra = []Key{K("^T", "To Fldrs"), K("Tab", "Complete")}
	p.OnKey = func(a *App, k string) (tea.Cmd, bool) {
		switch k {
		case "tab":
			completeFolder(dst, p.Input)
			return nil, true
		case "ctrl+t":
			a.prompt = nil
			a.Push(newFolderPicker(dst, func(a *App, name string) tea.Cmd {
				a.prompt = p
				p.Input.Set(name)
				return nil
			}))
			return nil, true
		}
		return nil, false
	}
	return nil
}

// copyAcross copies messages to a folder of another account: it reads
// each one and appends it there, with its flags and its date. It returns
// how many are copied. The source is only read.
func copyAcross(ctx context.Context, src *Account, folder string, uids []mail.UID, dst *Account, dest string, create bool) (done int, err error) {
	if err := dst.Store.Connect(ctx); err != nil {
		return 0, err
	}
	if create {
		if err := dst.Store.CreateFolder(ctx, dest); err != nil {
			return 0, err
		}
	}
	for _, uid := range uids {
		m, err := src.Store.Fetch(ctx, folder, uid)
		if err != nil {
			return done, err
		}
		var flags []mail.Flag
		date := time.Now()
		if e := m.Envelope; e != nil {
			for f, on := range e.Flags {
				if on && f != mail.FlagDeleted {
					flags = append(flags, f)
				}
			}
			if !e.Date.IsZero() {
				date = e.Date
			}
		}
		err = dst.Store.Append(ctx, dest, m.Raw, flags, date)
		if errors.Is(err, mail.ErrNoFolder) && !create {
			// The folder list did not know that it is missing.
			if err = dst.Store.CreateFolder(ctx, dest); err == nil {
				create = true
				err = dst.Store.Append(ctx, dest, m.Raw, flags, date)
			}
		}
		if err != nil {
			return done, err
		}
		done++
	}
	return done, nil
}
