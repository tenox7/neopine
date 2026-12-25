package ui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/backend/cache"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// Account is a configured account at run time: its store, its transport
// and its folder list.
type Account struct {
	Cfg       *config.Account
	Store     mail.Store
	Sender    mail.Sender
	senderErr error
	Folders   []mail.Folder

	Connected  bool
	Connecting bool
	Offline    bool // showing cached mail; the server is not reachable
	Err        error

	// mustCheckRoles: a new account; show the folder roles screen once
	// its folders are known. rolesAsked: shown already this session.
	mustCheckRoles, rolesAsked bool

	// leavesDeleted: the server could not finish a move (the originals
	// stayed marked deleted), so moves of this account do not wait.
	leavesDeleted bool

	watches map[string]context.CancelFunc // folder -> running IDLE
	counts  map[string]int                // last UIDNEXT (or count) of watched folders

	// The sizes of the folders, as far as they are known (sizes.go).
	sizes     map[string]folderSize
	sizeAsked map[string]bool // the folder list asked, the answer is on its way

	// Messages that are not in a mailbox (eml.go).
	// parent: this is the account of a message that is attached to a
	// message of parent. It is in no list of accounts.
	parent *Account
	// files: how many messages it has. viewFirst: the one message file
	// of the command line shows as soon as its folder is open.
	files     int
	viewFirst bool
}

// stopWatches ends every IDLE of the account.
func (ac *Account) stopWatches() {
	for name, cancel := range ac.watches {
		cancel()
		delete(ac.watches, name)
	}
}

// Name is the account name.
func (ac *Account) Name() string { return ac.Cfg.Name }

// FolderFor returns the folder name for a role: the configured one, else
// the one the server marks, else a common default.
func (ac *Account) FolderFor(role mail.Role) string {
	switch role {
	case mail.RoleInbox:
		return ac.Cfg.Inbox
	case mail.RoleSent:
		if ac.Cfg.Sent != "" {
			return ac.Cfg.Sent
		}
	case mail.RoleDrafts:
		if ac.Cfg.Drafts != "" {
			return ac.Cfg.Drafts
		}
	case mail.RoleTrash:
		if ac.Cfg.Trash != "" {
			return ac.Cfg.Trash
		}
	}
	for _, f := range ac.Folders {
		if f.Role == role {
			return f.Name
		}
	}
	switch role {
	case mail.RoleSent:
		return "Sent"
	case mail.RoleDrafts:
		return "Drafts"
	case mail.RoleTrash:
		return "Trash"
	case mail.RoleArchive:
		return "Archive"
	}
	return ""
}

// FolderInfo returns what the folder list knows about a folder.
func (ac *Account) FolderInfo(name string) (mail.Folder, bool) {
	for _, f := range ac.Folders {
		if f.Name == name {
			return f, true
		}
	}
	return mail.Folder{}, false
}

// folderName gives the folder a typed name means. A name in another case
// than the folder has ("archive" for Archive) is that folder: without
// this, a move made a second folder, or the server refused the name. A
// name the account has as it is typed stays; so does one that two folders
// match, and one that no folder matches (a new folder).
func (ac *Account) folderName(typed string) string {
	found := ""
	for _, f := range ac.Folders {
		if f.Name == typed {
			return typed
		}
		if f.NoSelect || !strings.EqualFold(f.Name, typed) {
			continue
		}
		if found != "" {
			return typed
		}
		found = f.Name
	}
	if found == "" {
		return typed
	}
	return found
}

// Address returns the account's From address.
func (ac *Account) Address(g config.General) mail.Address {
	name := ac.Cfg.FullName
	if name == "" {
		name = g.PersonalName
	}
	return mail.Address{Name: name, Email: ac.Cfg.Email}
}

// SavesSent reports whether the server files sent mail itself (Gmail does,
// so NeoPine must not append a second copy).
func (ac *Account) SavesSent() bool {
	return ac.Cfg.Type == "gmail" || strings.HasSuffix(ac.Cfg.SMTP, "gmail.com:587") || strings.HasSuffix(ac.Cfg.SMTP, "gmail.com:465")
}

// --- messages from background work ---

type connectedMsg struct {
	acct *Account
	err  error
}

type foldersMsg struct {
	acct    *Account
	folders []mail.Folder
	err     error
}

type folderOpenedMsg struct {
	acct   *Account
	name   string
	state  *mail.FolderState
	err    error
	reopen bool // a refresh of the open folder
	focus  bool // show the index when done
	seq    int  // App.reloadSeq when the open began
}

type envelopesMsg struct {
	acct   *Account
	folder string
	gen    int
	envs   []*mail.Envelope
	asked  []mail.UID
	err    error
}

type fetchedMsg struct {
	acct   *Account
	folder string
	uid    mail.UID
	raw    *mail.Message
	parsed *msg.Parsed
	pgp    *pgpState // signed or encrypted (pgp.go)
	err    error
}

type opDoneMsg struct {
	text    string
	err     error
	reload  bool // reopen the current folder
	folders *Account
}

type watchMsg struct {
	acct   *Account
	folder string
}

type loginDoneMsg struct {
	acct *Account
	err  error
}

type statusMsg struct {
	text string
	err  bool
}

type clearStatusMsg struct{ seq int }

type checkTickMsg struct{}

// --- background commands ---

const netTimeout = 2 * time.Minute

func ctxT() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), netTimeout)
}

func (a *App) newAccount(c *config.Account) *Account {
	env := backend.Env{Credentials: a.creds, Debug: a.debugf}
	ac := &Account{Cfg: c}
	st, err := backend.NewStore(c, env)
	if err != nil {
		ac.Err = err
		return ac
	}
	ac.Store = a.withCache(c, st)
	ac.Sender, ac.senderErr = backend.NewSender(c, env)
	return ac
}

// withCache puts the disk cache in front of a network store.
func (a *App) withCache(c *config.Account, st mail.Store) mail.Store {
	switch c.Type {
	case "demo", "maildir", "local", "pst", emlType:
		return st
	}
	if !config.Bool(a.cfg.General.Cache, true) {
		return st
	}
	sum := sha256.Sum256([]byte(c.Username + "\x00" + c.IMAP))
	dir := filepath.Join(config.CacheDir(), safeFileName(c.Name)+"-"+hex.EncodeToString(sum[:4]))
	cst, err := cache.Wrap(st, cache.Options{Dir: dir})
	if err != nil {
		a.debugf("cache for %s: %v", c.Name, err)
		a.Status("No mail cache for %s: %v", c.Name, err)
		return st
	}
	return cst
}

func (a *App) connectCmd(ac *Account) tea.Cmd {
	if ac.Store == nil {
		return nil
	}
	ac.Connecting = true
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		return connectedMsg{acct: ac, err: ac.Store.Connect(ctx)}
	}
}

func (a *App) foldersCmd(ac *Account) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		fs, err := ac.Store.Folders(ctx)
		return foldersMsg{acct: ac, folders: fs, err: err}
	}
}

// openCmd opens a folder. reopen: it is a refresh of the open folder.
// Else another folder opens, and the moves that wait go to the server
// first, so that folder shows them (U cannot undo them any more).
// opening is a folder the user asked for, while the store opens it.
type opening struct {
	acct *Account
	name string
}

func (a *App) openCmd(ac *Account, name string, reopen, focus bool) tea.Cmd {
	a.reloadSeq++
	seq := a.reloadSeq
	if !reopen {
		a.opening, a.openSeq = &opening{acct: ac, name: name}, seq
	}
	open := func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		st, err := ac.Store.Open(ctx, name)
		return folderOpenedMsg{acct: ac, name: name, state: st, err: err, reopen: reopen, focus: focus, seq: seq}
	}
	if reopen {
		return open
	}
	moves := a.startMoves(true)
	if moves == nil {
		return open
	}
	return func() tea.Msg {
		done := moves()
		return msgsMsg{open(), done}
	}
}

func (a *App) envelopesCmd(f *Folder, uids []mail.UID) tea.Cmd {
	ac, name, gen := f.acct, f.name, f.gen
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		envs, err := ac.Store.Envelopes(ctx, name, uids)
		return envelopesMsg{acct: ac, folder: name, gen: gen, envs: envs, asked: uids, err: err}
	}
}

func (a *App) fetchCmd(ac *Account, folder string, uid mail.UID) tea.Cmd {
	opts := msg.Options{PreferHTML: a.cfg.General.ShowHTML == "prefer-html"}
	plugins := a.plugins
	g := a.gpg
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		m, err := ac.Store.Fetch(ctx, folder, uid)
		if err != nil {
			return fetchedMsg{acct: ac, folder: folder, uid: uid, err: err}
		}
		p, err := msg.Parse(m.Raw, opts)
		// Signed or encrypted: checked or decrypted now, in the
		// background (no passphrase question: pgp.go).
		pctx, pcancel := context.WithTimeout(context.Background(), pgpTimeout)
		p, st := checkPGP(pctx, g, m.Raw, p, opts, false)
		pcancel()
		if err == nil && plugins != nil {
			if t, ferr := plugins.DisplayFilter(p.Text); ferr != nil {
				p.Note("[NeoPine: " + ferr.Error() + "]")
			} else if t != p.Text {
				p.Text, p.Styled = t, "" // a filter changed it: show its text
				p.ImagesToEnd()
			}
		}
		return fetchedMsg{acct: ac, folder: folder, uid: uid, raw: m, parsed: p, pgp: st, err: err}
	}
}

// op runs a store operation in the background and reports the result.
func (a *App) op(text string, reload bool, fn func(ctx context.Context) error) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		err := fn(ctx)
		return opDoneMsg{text: text, err: err, reload: reload}
	}
}

// syncWatches keeps IDLE running on the inbox of every connected
// account and on the open folder, and stops the rest.
func (a *App) syncWatches() {
	for _, ac := range a.accounts {
		want := map[string]bool{}
		if _, ok := ac.Store.(mail.Watcher); ok && ac.Connected && !ac.Offline && a.send != nil {
			want[ac.FolderFor(mail.RoleInbox)] = true
			if a.folder != nil && a.folder.acct == ac {
				want[a.folder.name] = true
			}
		}
		for name, cancel := range ac.watches {
			if !want[name] {
				cancel()
				delete(ac.watches, name)
			}
		}
		for name := range want {
			if _, ok := ac.watches[name]; !ok {
				a.startWatch(ac, name)
			}
		}
	}
}

func (a *App) startWatch(ac *Account, folder string) {
	w := ac.Store.(mail.Watcher)
	if ac.watches == nil {
		ac.watches = map[string]context.CancelFunc{}
	}
	ctx, cancel := context.WithCancel(context.Background())
	ac.watches[folder] = cancel
	send := a.send
	go func() {
		err := w.Watch(ctx, folder, func() { send(watchMsg{acct: ac, folder: folder}) })
		if err != nil && ctx.Err() == nil {
			a.debugf("watch %s/%s: %v", ac.Name(), folder, err)
		}
	}()
}

// watchedStatusMsg is the count of a watched folder that is not open.
type watchedStatusMsg struct {
	acct   *Account
	folder string
	count  int
	err    error
}

// checkFolder asks for the message count of a folder that is not open,
// to tell about new mail there.
func (a *App) checkFolder(ac *Account, folder string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		f, err := ac.Store.Status(ctx, folder)
		// UIDNEXT grows only when mail arrives; the count also drops when
		// mail is deleted, which would hide new mail.
		n := f.Messages
		if f.UIDNext > 0 {
			n = int(f.UIDNext)
		}
		return watchedStatusMsg{acct: ac, folder: folder, count: n, err: err}
	}
}

// watchedFolders are the folders checked for new mail: the inbox and the
// account's watch_folders.
func (ac *Account) watchedFolders() []string {
	return append([]string{ac.FolderFor(mail.RoleInbox)}, ac.Cfg.WatchFolders...)
}

// openInitial opens the inbox of the first account after it connects,
// or reloads the open folder of a reconnected account.
func (a *App) openInitial(ac *Account) tea.Cmd {
	if a.folder == nil && ac == a.accounts[0] {
		// Message files of the command line show at once.
		return a.openCmd(ac, ac.FolderFor(mail.RoleInbox), false, a.cfg.General.InitialScreen == "index" || ac.Cfg.Type == emlType)
	}
	if a.folder != nil && a.folder.acct == ac {
		return a.openCmd(ac, a.folder.name, true, false)
	}
	return nil
}

// syncOffline notes accounts whose store went offline during the session
// (the cache answers alone), so the next check reconnects them.
func (a *App) syncOffline() {
	for _, ac := range a.accounts {
		o, ok := ac.Store.(interface{ Offline() bool })
		if ok && o.Offline() && ac.Connected && !ac.Offline {
			ac.Offline = true
			a.Status("%s is offline: showing cached mail", ac.Name())
		}
	}
}

// handleAccountMsg updates the accounts and folders from background
// results. It returns true when the message was one of these.
func (a *App) handleAccountMsg(m tea.Msg) (tea.Cmd, bool) {
	switch m := m.(type) {
	case connectedMsg:
		ac := m.acct
		ac.Connecting = false
		wasOffline := ac.Offline
		if errors.Is(m.err, mail.ErrOffline) {
			// The cache answers; check the server again later.
			if !ac.Offline {
				a.Status("%s is offline: showing cached mail", ac.Name())
			}
			ac.Offline, ac.Err = true, m.err
			if !ac.Connected {
				ac.Connected = true
				return tea.Batch(a.foldersCmd(ac), a.openInitial(ac)), true
			}
			return nil, true
		}
		if m.err != nil {
			ac.Connected, ac.Err = false, m.err
			return a.authProblem(ac, m.err), true
		}
		ac.Connected, ac.Offline, ac.Err = true, false, nil
		if wasOffline {
			a.Status("%s is back online", ac.Name())
		}
		if saved, err := a.creds.Remember(ac.Cfg); err != nil {
			a.Error("%v", err)
		} else if saved {
			a.Status("Password for %s saved in the system keychain", ac.Name())
		}
		a.syncWatches()
		cmds := []tea.Cmd{a.foldersCmd(ac)}
		for _, name := range ac.watchedFolders() {
			cmds = append(cmds, a.checkFolder(ac, name))
		}
		cmds = append(cmds, a.openInitial(ac))
		return tea.Batch(cmds...), true

	case foldersMsg:
		if m.err != nil {
			a.Error("%s: %v", m.acct.Name(), m.err)
			return nil, true
		}
		ac := m.acct
		ac.Folders = m.folders
		ac.pruneSizes()
		missing := rolesMissing(ac)
		if ac.mustCheckRoles || !ac.rolesAsked && (needsRoles(ac.Cfg) || missing != "") {
			if _, open := a.top().(*RolesScreen); !open {
				ac.rolesAsked = true
				a.Push(newRolesScreen(ac, a.deleteModel(ac)))
				if missing != "" {
					a.Error("%s. Check the special folders of %s, then press A", missing, ac.Name())
				} else {
					a.Status("Check the special folders of %s, then press A", ac.Name())
				}
			}
		}
		return nil, true

	case folderOpenedMsg:
		if m.reopen {
			// A refresh. Drop it when the user opened another folder
			// meanwhile (it must not come back), or when moves ended
			// after it began (it may still list the moved mail).
			if a.folder == nil || a.folder.acct != m.acct || a.folder.name != m.name || m.seq < a.reloadMin {
				return nil, true
			}
		}
		if !m.reopen {
			if m.seq < a.openSeq {
				// The user asked for another folder after this one
				// (] ] ] in the index): the last one wins, in any order
				// the stores answer.
				return nil, true
			}
			a.opening = nil
		}
		if m.err != nil {
			if !m.reopen {
				a.hitWanted = nil
			}
			a.Error("Cannot open %q: %v", m.name, m.err)
			return nil, true
		}
		if m.reopen {
			if m.state.UIDValidity != a.folder.state.UIDValidity {
				a.dropMoves(m.acct, m.name) // their UIDs name other messages now
			}
			added := a.folder.Reload(m.state)
			if added > 0 {
				a.newMail(m.acct, m.name, added)
				return a.foldersCmd(m.acct), true
			}
			return nil, true
		}
		f := NewFolder(m.acct, m.name, m.state, a.cfg.General.SortOrder)
		if info, ok := m.acct.FolderInfo(m.name); ok {
			f.role = info.Role
		}
		a.folder = f
		a.cur = m.acct
		a.syncWatches()
		a.Status("Folder %q opened with %d message%s", f.DisplayName(), f.Count(), plural(f.Count()))
		if m.focus {
			a.showIndex()
		}
		// Moves made in the old folder while this one opened: U cannot
		// reach them any more, so they go now.
		cmd := a.startMoves(true)
		if m.acct.viewFirst {
			// The one message file of the command line: its text.
			m.acct.viewFirst = false
			if _, index := a.top().(*IndexScreen); index && f.Count() == 1 {
				cmd = tea.Batch(cmd, a.viewMessage(0))
			}
		}
		if h := a.hitWanted; h != nil {
			// A message of the search list (search.go).
			a.hitWanted = nil
			if h.acct == m.acct && h.folder == m.name {
				cmd = tea.Batch(cmd, a.showHit(*h))
			}
		}
		return cmd, true

	case envelopesMsg:
		f := a.folder
		if f == nil || f.acct != m.acct || f.name != m.folder || f.gen != m.gen {
			return nil, true
		}
		f.AddEnvelopes(m.envs, m.asked)
		if m.err != nil {
			a.Error("Fetching headers: %v", m.err)
		}
		return nil, true

	case opDoneMsg:
		if m.err != nil {
			a.syncOffline()
			a.Error("%v", m.err)
		} else if m.text != "" {
			a.Status("%s", m.text)
		}
		var cmds []tea.Cmd
		// After an error the view may show what the server did not do
		// (a D mark that failed): reload it.
		if (m.reload || m.err != nil) && a.folder != nil {
			cmds = append(cmds, a.openCmd(a.folder.acct, a.folder.name, true, false))
		}
		if a.cur != nil && a.cur.Store != nil {
			cmds = append(cmds, a.foldersCmd(a.cur))
		}
		return tea.Batch(cmds...), true

	case watchMsg:
		if a.folder != nil && a.folder.acct == m.acct && a.folder.name == m.folder {
			return a.openCmd(m.acct, m.folder, true, false), true
		}
		return a.checkFolder(m.acct, m.folder), true

	case watchedStatusMsg:
		ac := m.acct
		if m.err != nil || m.count < 0 {
			return nil, true
		}
		if ac.counts == nil {
			ac.counts = map[string]int{}
		}
		before, known := ac.counts[m.folder]
		ac.counts[m.folder] = m.count
		if known && m.count > before && !(a.folder != nil && a.folder.acct == ac && a.folder.name == m.folder) {
			a.newMail(ac, m.folder, m.count-before)
			return a.foldersCmd(ac), true
		}
		return nil, true

	case loginDoneMsg:
		if m.err != nil {
			a.Error("Sign-in failed: %v", m.err)
			return nil, true
		}
		a.Status("Signed in to %s", m.acct.Name())
		return a.connectCmd(m.acct), true

	case checkTickMsg:
		a.syncOffline()
		var cmds []tea.Cmd
		if a.folder != nil && a.folder.acct.Connected && !a.folder.acct.Offline {
			cmds = append(cmds, a.openCmd(a.folder.acct, a.folder.name, true, false))
		}
		for _, ac := range a.accounts {
			if !ac.Connecting && ac.Store != nil && (ac.Offline || !ac.Connected && ac.Err != nil && !isAuthErr(ac.Err)) {
				cmds = append(cmds, a.connectCmd(ac))
				continue
			}
			if ac.Connected && !ac.Offline {
				for _, name := range ac.watchedFolders() {
					if a.folder == nil || a.folder.acct != ac || a.folder.name != name {
						cmds = append(cmds, a.checkFolder(ac, name))
					}
				}
			}
		}
		cmds = append(cmds, a.checkTick())
		return tea.Batch(cmds...), true
	}
	return nil, false
}

// isLoginFailure tells a rejected password from other errors.
func isLoginFailure(err error) bool {
	l := strings.ToLower(err.Error())
	for _, w := range []string{"authenticationfailed", "authentication failed", "invalid credentials", "login failed", "auth failed", "535 ", "bad credentials", "[auth]"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

func isAuthErr(err error) bool {
	return errors.Is(err, auth.ErrNeedPassword) || errors.Is(err, auth.ErrNeedLogin)
}

// authProblem asks for a password or a browser sign-in when connecting
// needs one.
func (a *App) authProblem(ac *Account, err error) tea.Cmd {
	switch {
	case errors.Is(err, auth.ErrNeedPassword):
		p := a.Input(fmt.Sprintf("Password for %s (%s): ", ac.Name(), ac.Cfg.Username), "", func(a *App, v string) tea.Cmd {
			a.creds.SetPassword(ac.Cfg, v)
			a.Status("Connecting to %s...", ac.Name())
			return a.connectCmd(ac)
		})
		p.Input.Mask = true
		return nil
	case errors.Is(err, auth.ErrNeedLogin):
		a.Ask(fmt.Sprintf("Sign in to %s (%s) with your web browser?", ac.Name(), ac.Cfg.OAuthProvider), "y", func(a *App) tea.Cmd {
			return a.loginCmd(ac)
		})
		return nil
	}
	if isLoginFailure(err) && ac.Cfg.Auth != "oauth2" && ac.Cfg.Password == "" && ac.Cfg.PasswordCmd == "" {
		a.creds.ForgetPassword(ac.Cfg)
		a.Error("%s: login failed: %v", ac.Name(), err)
		return a.authProblem(ac, auth.ErrNeedPassword)
	}
	a.Error("%s: %v", ac.Name(), err)
	return nil
}

func (a *App) loginCmd(ac *Account) tea.Cmd {
	a.Status("Opening the browser to sign in to %s... (^C in the browser tab cancels)", ac.Name())
	browser, open := a.cfg.General.BrowserCommand, a.open
	send := a.send
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		err := a.creds.Login(ctx, ac.Cfg, func(u string) error {
			if send != nil {
				send(statusMsg{text: "Sign in in your browser. If it did not open, visit: " + u})
			}
			a.debugf("oauth url: %s", u)
			return open(u, browser)
		})
		return loginDoneMsg{acct: ac, err: err}
	}
}

func (a *App) checkTick() tea.Cmd {
	if a.noTimers {
		return nil
	}
	d := time.Duration(a.cfg.General.CheckInterval) * time.Second
	return tea.Tick(d, func(time.Time) tea.Msg { return checkTickMsg{} })
}

func (a *App) newMail(ac *Account, folder string, n int) {
	f := a.folder
	var from, subj string
	if f != nil && f.Count() > 0 {
		if e := f.EnvAt(f.Count() - 1); e != nil {
			from, subj = e.FromDisplay(), e.Subject
		}
	}
	a.Status("New mail in %q: %d message%s", folder, n, plural(n))
	a.bell = true
	a.plugins.Fire("new_mail", map[string]string{
		"ACCOUNT": ac.Name(), "FOLDER": folder, "COUNT": fmt.Sprint(n), "FROM": from, "SUBJECT": subj,
	})
}

func plural2(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return fmt.Sprintf(many, n)
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}
