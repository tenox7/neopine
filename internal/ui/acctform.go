package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/discover"
	"github.com/tenox7/neopine/internal/msg"
)

// AccountForm shows every setting of one account on one screen, like
// editing the account in config.toml, but with help for each line. It
// adds a new account or changes one. It works on a copy: S saves it.
type AccountForm struct {
	baseScreen
	c           *config.Account // the copy being edited
	orig        *config.Account // nil when adding
	sel, top, h int
	dirty       bool
	finding     bool
}

type formField struct {
	key, desc string
	choices   []string // cycle with Return; "" in the list = not set
	get       func(c *config.Account) string
	set       func(c *config.Account, v string)
	show      func(c *config.Account) bool // nil = always
}

var accountTypes = []string{"imap", "gmail", "outlook", "fastmail", "icloud", "local", "maildir", "pst", "demo"}

func isNet(c *config.Account) bool {
	return c.Type != "maildir" && c.Type != "demo" && c.Type != "local" && c.Type != "pst"
}

// isPST: an Outlook data file. NeoPine only reads it: no address, no
// sending, no folders of its own.
func isPST(c *config.Account) bool   { return c.Type == "pst" }
func isLocal(c *config.Account) bool { return c.Type == "local" }

// localFormats are the formats Pine (c-client) knows, and maildir.
var localFormats = []string{"", "mbox", "mmdf", "mbx", "mix", "mh", "mx", "tenex", "mtx", "maildir"}

func notPST(c *config.Account) bool { return c.Type != "pst" }

// notDemo: an account that sends mail and has an address (not the demo
// account, not an Outlook data file).
func notDemo(c *config.Account) bool { return c.Type != "demo" && c.Type != "pst" }
func isOAuth(c *config.Account) bool { return isNet(c) && c.Auth == "oauth2" }

// ownClient: the account needs (or has) an OAuth client of its own,
// because this NeoPine has none built in for the provider.
func ownClient(c *config.Account) bool {
	return isOAuth(c) && (c.OAuthClientID != "" || !auth.Builtin(c.OAuthProvider))
}

func text(get func(c *config.Account) *string) (func(*config.Account) string, func(*config.Account, string)) {
	return func(c *config.Account) string { return *get(c) }, func(c *config.Account, v string) { *get(c) = v }
}

func field(key, desc string, choices []string, p func(c *config.Account) *string, show func(*config.Account) bool) formField {
	g, s := text(p)
	return formField{key: key, desc: desc, choices: choices, get: g, set: s, show: show}
}

var formFields = []formField{
	{key: "type", desc: "imap, or a provider preset: gmail, outlook, fastmail, icloud; also local (Unix mail, as Pine), maildir, pst (an Outlook data file, read only), demo", choices: accountTypes,
		get: func(c *config.Account) string { return c.Type },
		set: setAccountType},
	field("email", "your address; F finds the servers from it", nil, func(c *config.Account) *string { return &c.Email }, notDemo),
	field("name", "name of the account in NeoPine (empty: the address)", nil, func(c *config.Account) *string { return &c.Name }, nil),
	field("full_name", "your name on mail from this account (empty: personal-name)", nil, func(c *config.Account) *string { return &c.FullName }, notDemo),

	field("imap", "IMAP server, host:port (993 = TLS, 143 = STARTTLS)", nil, func(c *config.Account) *string { return &c.IMAP }, isNet),
	field("imap_tls", "tls, starttls or none (empty: from the port)", []string{"", "tls", "starttls", "none"}, func(c *config.Account) *string { return &c.IMAPTLS }, isNet),
	field("username", "login name (empty: the address)", nil, func(c *config.Account) *string { return &c.Username }, isNet),
	field("auth", "password, or oauth2 (sign in with the browser)", []string{"password", "oauth2"}, func(c *config.Account) *string { return &c.Auth }, isNet),
	field("password_cmd", "command that prints the password (empty: ask once, keep in the keychain)", nil,
		func(c *config.Account) *string { return &c.PasswordCmd },
		func(c *config.Account) bool { return notDemo(c) && !isOAuth(c) }),
	field("oauth_provider", "google or microsoft", []string{"google", "microsoft"}, func(c *config.Account) *string { return &c.OAuthProvider }, isOAuth),
	field("oauth_client_id", "your OAuth client: Google Cloud > Credentials > Desktop app, or an Azure app", nil, func(c *config.Account) *string { return &c.OAuthClientID }, ownClient),
	field("oauth_client_secret", "the client secret, if it has one", nil, func(c *config.Account) *string { return &c.OAuthClientSecret }, ownClient),
	field("oauth_tenant", "microsoft: common, organizations or the tenant ID", nil, func(c *config.Account) *string { return &c.OAuthTenant },
		func(c *config.Account) bool { return isOAuth(c) && c.OAuthProvider == "microsoft" }),
	field("path", "the Maildir folder", nil, func(c *config.Account) *string { return &c.Path },
		func(c *config.Account) bool { return c.Type == "maildir" }),
	field("path", "the Outlook data file (.pst or .ost); NeoPine only reads it", nil, func(c *config.Account) *string { return &c.Path }, isPST),
	field("inbox_path", "system mailbox, the INBOX (empty: $MAIL, else /var/mail/USER)", nil, func(c *config.Account) *string { return &c.InboxPath }, isLocal),
	field("path", "folder directory, as Pine's mail/ (empty: ~/mail)", nil, func(c *config.Account) *string { return &c.Path }, isLocal),
	field("folder_format", "format of new folders", localFormats, func(c *config.Account) *string { return &c.FolderFormat }, isLocal),

	field("smtp", "SMTP server for sending, host:port (465 = TLS, 587 = STARTTLS)", nil, func(c *config.Account) *string { return &c.SMTP }, notDemo),
	field("smtp_tls", "tls, starttls or none (empty: from the port)", []string{"", "tls", "starttls", "none"}, func(c *config.Account) *string { return &c.SMTPTLS }, notDemo),
	field("smtp_username", "SMTP login (empty: the IMAP login)", nil, func(c *config.Account) *string { return &c.SMTPUser }, notDemo),
	field("sendmail", "send with this command instead of SMTP, e.g. /usr/sbin/sendmail -t -i", nil, func(c *config.Account) *string { return &c.Sendmail }, notDemo),

	field("sent_folder", "copies of sent mail (empty: chosen after connecting)", nil, func(c *config.Account) *string { return &c.Sent }, notDemo),
	field("drafts_folder", "postponed messages (empty: chosen after connecting)", nil, func(c *config.Account) *string { return &c.Drafts }, notDemo),
	field("trash_folder", "where D moves mail (empty: chosen after connecting; local:Trash = ~/mail/Trash of the local account)", nil, func(c *config.Account) *string { return &c.Trash }, notDemo),
	field("archive_folder", "optional", nil, func(c *config.Account) *string { return &c.Archive }, notDemo),
	field("junk_folder", "optional", nil, func(c *config.Account) *string { return &c.Junk }, notDemo),
	field("delete_model", "what D does: trash, mark, remove (empty: delete-model in Setup)", append([]string{""}, config.DeleteModels...),
		func(c *config.Account) *string { return &c.DeleteModel }, notPST),
	field("empty_trash_on_quit", "remove everything in Trash at quit: no, ask, yes (empty: empty-trash-on-quit in Setup)", []string{"", "no", "ask", "yes"},
		func(c *config.Account) *string { return &c.EmptyTrashOnQuit }, notPST),
	{key: "watch_folders", desc: "more folders to tell about new mail in, comma separated",
		get: func(c *config.Account) string { return strings.Join(c.WatchFolders, ", ") },
		set: func(c *config.Account, v string) {
			c.WatchFolders = nil
			for _, f := range strings.Split(v, ",") {
				if f = strings.TrimSpace(f); f != "" {
					c.WatchFolders = append(c.WatchFolders, f)
				}
			}
		}, show: notDemo},
	field("signature_file", "signature for this account (empty: the general one)", nil, func(c *config.Account) *string { return &c.Signature }, notDemo),
	{key: "insecure_skip_verify", desc: "accept any TLS certificate: only for test servers", choices: []string{"false", "true"},
		get: func(c *config.Account) string { return fmt.Sprint(c.Insecure) },
		set: func(c *config.Account, v string) { c.Insecure = v == "true" }, show: isNet},
}

// setAccountType changes the type. A provider preset fills in its
// servers; leaving a preset clears them.
func setAccountType(c *config.Account, v string) {
	if p := (&config.Account{Type: c.Type}); c.Type != v && c.Type != "imap" {
		p.ApplyPreset()
		if c.IMAP == p.IMAP {
			c.IMAP = ""
		}
		if c.SMTP == p.SMTP {
			c.SMTP = ""
		}
		if c.OAuthProvider == p.OAuthProvider {
			c.OAuthProvider = ""
		}
	}
	c.Type = v
	switch v {
	case "gmail", "outlook", "fastmail", "icloud":
		p := &config.Account{Type: v}
		p.ApplyPreset()
		c.IMAP, c.SMTP, c.IMAPTLS, c.SMTPTLS = p.IMAP, p.SMTP, "", ""
		c.Auth, c.OAuthProvider = p.Auth, p.OAuthProvider
	default:
		if c.Auth == "" || c.OAuthProvider == "" {
			c.Auth = "password"
		}
	}
}

// fillFromDiscovery puts what discover found into an account.
func fillFromDiscovery(c *config.Account, r *discover.Result) {
	switch r.Type {
	case "gmail", "outlook", "fastmail", "icloud":
		setAccountType(c, r.Type)
		return
	}
	c.Type = "imap"
	c.IMAP, c.IMAPTLS, c.SMTP, c.SMTPTLS, c.Username = r.IMAP, r.IMAPTLS, r.SMTP, r.SMTPTLS, r.Username
	c.Auth = r.Auth
	if c.Auth == "oauth2" {
		c.Auth = "password" // NeoPine knows OAuth2 only for Google and Microsoft
	}
}

func newAccountForm(c *config.Account, orig *config.Account) *AccountForm {
	if c.Type == "" {
		c.Type, c.Auth = "imap", "password"
	}
	return &AccountForm{c: c, orig: orig}
}

// editAccountForm opens the form on a copy of an account.
func editAccountForm(orig *config.Account) *AccountForm {
	c := *orig
	c.WatchFolders = append([]string(nil), orig.WatchFolders...)
	c.OAuthScopes = append([]string(nil), orig.OAuthScopes...)
	return newAccountForm(&c, orig)
}

func (s *AccountForm) visible() []*formField {
	var out []*formField
	for i := range formFields {
		f := &formFields[i]
		if f.show == nil || f.show(s.c) {
			out = append(out, f)
		}
	}
	return out
}

func (s *AccountForm) Title() string {
	if s.orig == nil {
		return "ADD ACCOUNT"
	}
	return "CHANGE ACCOUNT"
}

func (s *AccountForm) Info(*App) string {
	if s.dirty {
		return "not saved"
	}
	return ""
}

func (s *AccountForm) Help() string { return helpAccountForm }

func (s *AccountForm) Keys(a *App) []Key {
	return []Key{
		K("?", "Help"), K("E", "Exit"), K("C", "[Change]"), K("P", "Prev"),
		K("N", "Next"), K("D", "Default"), K("F", "Find servers"), K("S", "Save"),
	}
}

func (s *AccountForm) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	vis := s.visible()
	s.sel = min(s.sel, len(vis)-1)
	f := vis[s.sel]
	switch k {
	case "up", "p", "k", "ctrl+p":
		s.sel = max(0, s.sel-1)
	case "down", "n", "j", "ctrl+n", "tab":
		s.sel = min(len(vis)-1, s.sel+1)
	case "home":
		s.sel = 0
	case "end":
		s.sel = len(vis) - 1
	case "enter", "c", ">":
		return s.change(a, f), true
	case "d":
		s.setValue(f, "")
	case "f":
		return s.find(a), true
	case "s", "ctrl+x":
		return s.save(a), true
	case "e", "<", ",", "esc", "ctrl+c":
		if !s.dirty {
			a.Pop()
			return nil, true
		}
		a.Choose("Save the changes?", []Key{K("Y", "Yes"), K("N", "No")}, func(a *App, k string) tea.Cmd {
			if k == "y" {
				return s.save(a)
			}
			a.Pop()
			a.Status("Changes not saved")
			return nil
		})
	default:
		return nil, false
	}
	return nil, true
}

func (s *AccountForm) setValue(f *formField, v string) {
	if f.get(s.c) != v {
		f.set(s.c, v)
		s.dirty = true
	}
}

func (s *AccountForm) change(a *App, f *formField) tea.Cmd {
	if f.key == "type" {
		keys := map[string]string{"i": "imap", "g": "gmail", "o": "outlook", "f": "fastmail", "c": "icloud", "l": "local", "m": "maildir", "p": "pst", "d": "demo"}
		a.Choose("Account type:", []Key{K("I", "IMAP"), K("G", "Gmail"), K("O", "Outlook/365"), K("F", "Fastmail"),
			K("C", "iCloud"), K("L", "Local"), K("M", "Maildir"), K("P", "PST file"), K("D", "Demo")}, func(a *App, k string) tea.Cmd {
			s.setValue(f, keys[k])
			return nil
		})
		return nil
	}
	if len(f.choices) > 0 {
		cur := f.get(s.c)
		next := f.choices[0]
		for i, c := range f.choices {
			if c == cur {
				next = f.choices[(i+1)%len(f.choices)]
			}
		}
		s.setValue(f, next)
		return nil
	}
	if f.key == "oauth_client_id" && s.c.OAuthClientID == "" &&
		(s.c.OAuthProvider == "google" || s.c.OAuthProvider == "microsoft") {
		a.Push(newOAuthGuide(s.c.OAuthProvider, func(a *App, id, secret string) tea.Cmd {
			s.setValue(f, id)
			if secret != "" {
				s.c.OAuthClientSecret, s.dirty = secret, true
			}
			return nil
		}))
		return nil
	}
	a.Input(fmt.Sprintf("%s: ", f.key), f.get(s.c), func(a *App, v string) tea.Cmd {
		s.setValue(f, strings.TrimSpace(v))
		if f.key == "email" && s.c.IMAP == "" && isNet(s.c) && strings.Contains(s.c.Email, "@") {
			return s.find(a) // the servers follow from the address
		}
		return nil
	})
	return nil
}

type formFoundMsg struct {
	s   *AccountForm
	res *discover.Result
	err error
}

// find looks up the servers for the email address.
func (s *AccountForm) find(a *App) tea.Cmd {
	at := strings.LastIndex(s.c.Email, "@")
	if at <= 0 || at == len(s.c.Email)-1 {
		a.Error("Set the email address first")
		return nil
	}
	if s.finding {
		return nil
	}
	s.finding = true
	a.Status("Looking up mail servers for %s...", s.c.Email[at+1:])
	email, send := s.c.Email, a.send
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		f := &discover.Finder{Progress: func(step string) {
			if send != nil {
				send(statusMsg{text: step + "..."})
			}
		}}
		res, err := f.Find(ctx, email)
		return formFoundMsg{s: s, res: res, err: err}
	}
}

func (s *AccountForm) Update(a *App, m tea.Msg) tea.Cmd {
	if m, ok := m.(formFoundMsg); ok && m.s == s {
		s.finding = false
		if m.err != nil || m.res == nil {
			a.Error("No server settings found for %s. Type them in", s.c.Email)
			return nil
		}
		fillFromDiscovery(s.c, m.res)
		s.dirty = true
		if s.c.SMTP == "" && s.c.Type == "imap" {
			a.Status("Found the IMAP server (%s). Set the SMTP server", m.res.Source)
		} else {
			a.Status("Servers filled in from %s. Check them, then S saves", m.res.Source)
		}
	}
	return nil
}

// check finds what keeps the account from working.
func (s *AccountForm) check(a *App) error {
	c := s.c
	switch {
	case isPST(c) && strings.TrimSpace(c.Path) == "":
		return fmt.Errorf("path: no Outlook data file (.pst)")
	case isPST(c):
		// No address and no servers to check.
	case c.Type != "demo" && !strings.Contains(c.Email, "@"):
		return fmt.Errorf("email: %q is not an address", c.Email)
	case isNet(c) && c.IMAP == "":
		return fmt.Errorf("imap: no server")
	case isNet(c) && !strings.Contains(c.IMAP, ":"):
		return fmt.Errorf("imap: %q needs a port, e.g. %s:993", c.IMAP, c.IMAP)
	case c.SMTP != "" && !strings.Contains(c.SMTP, ":"):
		return fmt.Errorf("smtp: %q needs a port, e.g. %s:587", c.SMTP, c.SMTP)
	case c.Type == "maildir" && c.Path == "":
		return fmt.Errorf("path: no Maildir folder")
	case isLocal(c) && !slices.Contains(localFormats, c.FolderFormat):
		return fmt.Errorf("folder_format: %q is not one of %s", c.FolderFormat, strings.Join(localFormats[1:], ", "))
	case ownClient(c) && c.OAuthClientID == "":
		return fmt.Errorf("oauth_client_id: needed to sign in with the browser")
	}
	name := firstNonEmpty(c.Name, c.Email, c.Type)
	if isPST(c) && c.Name == "" {
		pc := *c
		pc.ApplyPreset() // the name of the file
		name = pc.Name
	}
	for _, o := range a.cfg.Accounts {
		if o != s.orig && o.Name == name {
			return fmt.Errorf("name: an account %q exists", name)
		}
	}
	return nil
}

func (s *AccountForm) save(a *App) tea.Cmd {
	if err := s.check(a); err != nil {
		a.Error("%v", err)
		return nil
	}
	if notDemo(s.c) && s.c.SMTP == "" && s.c.Sendmail == "" {
		a.Choose("No SMTP server or sendmail: this account cannot send. Save anyway?",
			[]Key{K("Y", "Yes"), K("N", "No")}, func(a *App, k string) tea.Cmd {
				if k != "y" {
					return nil
				}
				return s.commit(a)
			})
		a.prompt.Default = "n"
		return nil
	}
	return s.commit(a)
}

func (s *AccountForm) commit(a *App) tea.Cmd {
	c := s.c
	c.ApplyPreset()
	a.Pop()
	if s.orig == nil {
		return a.addAccount(c)
	}
	return a.replaceAccount(s.orig, c)
}

// addAccount saves a new account and connects it.
func (a *App) addAccount(c *config.Account) tea.Cmd {
	c.ApplyPreset()
	a.cfg.Accounts = append(a.cfg.Accounts, c)
	if err := a.cfg.Save(); err != nil {
		a.Error("%v", err)
		return nil
	}
	if pw, ok := a.pendingPW[c]; ok {
		delete(a.pendingPW, c)
		a.creds.SetPassword(c, pw)
	}
	ac := a.newAccount(c)
	// The demo account added at first run goes once a real one exists.
	for _, old := range a.accounts {
		if old.Cfg.Type == "demo" && old.Cfg.Name == "Demo" && c.Type != "demo" && a.cfg.Account("Demo") == nil {
			removeRuntime(a, old)
			break
		}
	}
	a.accounts = append(a.accounts, ac)
	if ac.Err != nil {
		a.Error("%v", ac.Err)
		return nil
	}
	ac.mustCheckRoles = needsRoles(c)
	a.Status("Account %q saved to %s; connecting...", c.Name, a.cfg.Path())
	return a.connectCmd(ac)
}

type accountClosedMsg struct{ old, c *config.Account }

// replaceAccount saves a changed account. The old connection closes
// first (it holds the mail cache), then the new one starts.
func (a *App) replaceAccount(orig, c *config.Account) tea.Cmd {
	for _, x := range a.accounts {
		if x.Cfg == orig && a.sendsOf(x) {
			// Its message goes with the old connection: change the
			// account when it is sent.
			a.Error("A message of %q waits to be sent. Save again when it is sent", x.Name())
			return nil
		}
	}
	for i, x := range a.cfg.Accounts {
		if x == orig {
			a.cfg.Accounts[i] = c
		}
	}
	if err := a.cfg.Save(); err != nil {
		a.Error("%v", err)
		return nil
	}
	var old *Account
	for _, x := range a.accounts {
		if x.Cfg == orig {
			old = x
		}
	}
	if old == nil {
		return func() tea.Msg { return accountClosedMsg{orig, c} }
	}
	old.stopWatches()
	if a.folder != nil && a.folder.acct == old {
		// Message screens hold the old connection: close them.
		a.folder = nil
		keep := a.stack[:0]
		for _, sc := range a.stack {
			switch sc.(type) {
			case *ViewerScreen, *AttachScreen:
				continue
			}
			keep = append(keep, sc)
		}
		a.stack = keep
	}
	if a.cur == old {
		a.cur = nil
	}
	a.Status("Account %q saved; connecting again...", c.Name)
	st := old.Store
	moves := a.movesOf(old) // moves that wait (D, V) go first, as at quit
	return func() tea.Msg {
		if st != nil {
			moves()
			done := make(chan struct{})
			go func() { st.Close(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
		return accountClosedMsg{orig, c}
	}
}

func (a *App) handleAccountClosed(m accountClosedMsg) tea.Cmd {
	ac := a.newAccount(m.c)
	ac.mustCheckRoles = needsRoles(m.c)
	replaced := false
	for i, x := range a.accounts {
		if x.Cfg == m.old {
			a.accounts[i], replaced = ac, true
		}
	}
	if !replaced {
		a.accounts = append(a.accounts, ac)
	}
	if ac.Err != nil {
		a.Error("%v", ac.Err)
		return nil
	}
	return a.connectCmd(ac)
}

func (s *AccountForm) Mouse(a *App, ev MouseEvent) tea.Cmd {
	vis := s.visible()
	switch ev.Kind {
	case MouseWheelUp:
		s.sel = max(0, s.sel-1)
	case MouseWheelDown:
		s.sel = min(len(vis)-1, s.sel+1)
	case MouseClick, MouseDouble:
		if i := s.top + ev.Y - 1; i >= 0 && i < len(vis) {
			if s.sel == i || ev.Kind == MouseDouble {
				s.sel = i
				return s.change(a, vis[i])
			}
			s.sel = i
		}
	}
	return nil
}

func (s *AccountForm) View(a *App, w, h int) []string {
	th := a.th
	vis := s.visible()
	s.sel = min(s.sel, len(vis)-1)
	s.h = h - 1
	if s.sel < s.top {
		s.top = s.sel
	}
	if s.sel >= s.top+s.h {
		s.top = s.sel - s.h + 1
	}
	out := []string{""}
	for i := s.top; i < min(len(vis), s.top+s.h); i++ {
		f := vis[i]
		v := f.get(s.c)
		if v == "" {
			v = "<No Value Set>"
		}
		if f.key == "oauth_client_secret" && v != "<No Value Set>" && i != s.sel {
			v = strings.Repeat("*", min(len(v), 12))
		}
		line := msg.Truncate(th.T(fmt.Sprintf("  %-20s = %s", f.key, v)), max(10, w/2+8), th.Icons.More)
		line = msg.Pad(line, max(0, w/2+8))
		desc := th.Dim.Render(msg.Truncate(th.T(f.desc), max(0, w-msg.Width(line)-1), th.Icons.More))
		if i == s.sel {
			out = append(out, th.Selected.Render(line)+" "+desc)
		} else {
			out = append(out, line+" "+desc)
		}
	}
	return out
}
