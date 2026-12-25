package ui

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/msg"
)

// AccountsScreen lists the accounts: add, sign in, remove.
type AccountsScreen struct {
	baseScreen
	sel int
}

func newAccountsScreen() *AccountsScreen { return &AccountsScreen{} }

func (s *AccountsScreen) Title() string    { return "SETUP ACCOUNTS" }
func (s *AccountsScreen) Info(*App) string { return "" }

func (s *AccountsScreen) Keys(a *App) []Key {
	return []Key{
		K("?", "Help"), K("E", "Exit"), K("A", "Add"), K("D", "Delete"),
		K("L", "Sign in"), K("O", "Sign out"), K("C", "Connect"), K("Ret", "[Change]"),
		K("F", "FldrRoles"), K("V", "Folders"),
		K("P", "Prev"), K("N", "Next"),
	}
}

func (s *AccountsScreen) cur(a *App) *Account {
	if s.sel < 0 || s.sel >= len(a.accounts) {
		return nil
	}
	return a.accounts[s.sel]
}

func (s *AccountsScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	ac := s.cur(a)
	if ac != nil && !ac.inConfig() {
		switch k {
		case "d", "l", "o", "f", "enter", ">":
			a.Error("%q is %s of the command line: it has no settings, and it goes away when you quit", ac.Name(), ac.kind())
			return nil, true
		}
	}
	switch k {
	case "up", "p":
		s.sel = max(0, s.sel-1)
	case "down", "n":
		s.sel = min(len(a.accounts)-1, s.sel+1)
	case "a":
		return addAccountWizard(a), true
	case "e", "<", ",", "esc":
		a.Pop()
	case "d":
		if ac == nil {
			return nil, true
		}
		if a.sendsOf(ac) {
			a.Error("A message of %q waits to be sent. Remove the account when it is sent", ac.Name())
			return nil, true
		}
		a.Ask(fmt.Sprintf("Remove account %q from the config (mail on the server stays)?", ac.Name()), "", func(a *App) tea.Cmd {
			removeAccount(a, ac)
			return nil
		})
	case "l":
		if ac == nil {
			return nil, true
		}
		if ac.Cfg.Auth != "oauth2" {
			a.Error("%s does not use browser sign-in (auth = %s)", ac.Name(), ac.Cfg.Auth)
			return nil, true
		}
		return a.loginCmd(ac), true
	case "o":
		if ac == nil {
			return nil, true
		}
		if err := a.creds.Logout(ac.Cfg); err != nil {
			a.Error("%v", err)
		} else {
			if err := a.creds.RemoveSaved(ac.Cfg); err != nil {
				a.Error("%v", err)
				return nil, true
			}
			a.Status("Signed out of %s", ac.Name())
		}
	case "c":
		if ac == nil {
			return nil, true
		}
		a.Status("Connecting to %s...", ac.Name())
		return a.connectCmd(ac), true
	case "f":
		if ac == nil {
			return nil, true
		}
		if len(ac.Folders) == 0 {
			a.Error("The folders of %s are not loaded yet. C connects", ac.Name())
			return nil, true
		}
		a.Push(newRolesScreen(ac, a.deleteModel(ac)))
	case "enter", ">":
		if ac == nil {
			return nil, true
		}
		a.Push(editAccountForm(ac.Cfg))
	case "v":
		if ac == nil {
			return nil, true
		}
		fl := newFolderList(false)
		fl.only = ac
		a.Push(fl)
	default:
		return nil, false
	}
	return nil, true
}

func removeAccount(a *App, ac *Account) {
	for i, x := range a.accounts {
		if x == ac {
			a.accounts = append(a.accounts[:i], a.accounts[i+1:]...)
		}
	}
	for i, c := range a.cfg.Accounts {
		if c == ac.Cfg {
			a.cfg.Accounts = append(a.cfg.Accounts[:i], a.cfg.Accounts[i+1:]...)
		}
	}
	if ac.watches != nil {
		ac.stopWatches()
	}
	if err := a.creds.RemoveSaved(ac.Cfg); err != nil {
		a.debugf("keychain: %v", err)
	}
	// Moves that wait (D, V) go first, as at quit; then the store closes.
	moves := a.movesOf(ac)
	if st := ac.Store; st != nil {
		go func() {
			moves()
			st.Close()
		}()
	}
	if a.folder != nil && a.folder.acct == ac {
		a.folder, a.cur = nil, nil
	}
	if err := a.cfg.Save(); err != nil {
		a.Error("%v", err)
		return
	}
	a.Status("Account %q removed", ac.Name())
}

func (s *AccountsScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	if i := (ev.Y - 1) / 3; ev.Y >= 1 && i < len(a.accounts) {
		s.sel = i
	}
	return nil
}

func (s *AccountsScreen) View(a *App, w, h int) []string {
	th := a.th
	out := []string{""}
	if len(a.accounts) == 0 {
		return append(out, centered("[No accounts. A adds one.]", w))
	}
	for i, ac := range a.accounts {
		c := ac.Cfg
		st := "not connected"
		switch {
		case ac.Offline:
			st = "offline: showing cached mail"
		case ac.Connecting:
			st = "connecting"
		case ac.Connected:
			st = "connected"
		case ac.Err != nil:
			st = ac.Err.Error()
		}
		auth := c.Auth
		if c.Auth == "oauth2" {
			auth += " (" + c.OAuthProvider + ")"
			if a.creds.HasToken(c) {
				auth += ", signed in"
			} else {
				auth += ", not signed in"
			}
		}
		l1 := fmt.Sprintf("  %s <%s>  [%s]", c.Name, c.Email, c.Type)
		l2 := fmt.Sprintf("      store: %s   send: %s   auth: %s", orNone(firstNonEmpty(c.IMAP, c.Path)), orNone(firstNonEmpty(c.Sendmail, c.SMTP)), auth)
		l3 := "      status: " + st
		for j, l := range []string{l1, l2, l3} {
			l = msg.Truncate(th.T(l), w, th.Icons.More)
			if i == s.sel && j == 0 {
				l = th.Selected.Render(msg.Pad(l, w))
			} else if j > 0 {
				l = th.Dim.Render(l)
			}
			out = append(out, l)
		}
	}
	return out
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func (s *AccountsScreen) Help() string { return helpAccounts }

func removeRuntime(a *App, ac *Account) {
	for i, x := range a.accounts {
		if x == ac {
			a.accounts = append(a.accounts[:i], a.accounts[i+1:]...)
			break
		}
	}
	if a.folder != nil && a.folder.acct == ac {
		a.folder, a.cur = nil, nil
	}
}
