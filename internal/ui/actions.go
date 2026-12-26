package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/addrbook"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/plugin"
)

// --- message cache and "with message" helper ---

type cachedMsg struct {
	raw    *mail.Message
	parsed *msg.Parsed
	imgs   *imageSet // its pictures, when the viewer showed it (images.go)
	pgp    *pgpState // signed or encrypted: what gpg found (pgp.go)
}

type msgKey struct {
	acct   *Account
	folder string
	uid    mail.UID
}

var msgCache = map[msgKey]cachedMsg{}
var msgCacheOrder []msgKey

func cachePut(k msgKey, c cachedMsg) {
	if _, ok := msgCache[k]; !ok {
		msgCacheOrder = append(msgCacheOrder, k)
	}
	msgCache[k] = c
	for len(msgCacheOrder) > 30 {
		delete(msgCache, msgCacheOrder[0])
		msgCacheOrder = msgCacheOrder[1:]
	}
}

// withMsgMsg carries a fetched message to a continuation.
type withMsgMsg struct {
	fetchedMsg
	then func(a *App, c cachedMsg) tea.Cmd
}

// withMessage runs then with the parsed message, fetching it if needed.
func (a *App) withMessage(f *Folder, uid mail.UID, then func(a *App, c cachedMsg) tea.Cmd) tea.Cmd {
	if f == nil || uid == 0 {
		a.Error("No message")
		return nil
	}
	k := msgKey{f.acct, f.name, uid}
	if c, ok := msgCache[k]; ok {
		return then(a, c)
	}
	fetch := a.fetchCmd(f.acct, f.name, uid)
	return func() tea.Msg {
		m := fetch().(fetchedMsg)
		return withMsgMsg{fetchedMsg: m, then: then}
	}
}

func (a *App) handleWithMsg(m withMsgMsg) tea.Cmd {
	if m.err != nil {
		a.Error("Cannot fetch message: %v", m.err)
		return nil
	}
	c := cachedMsg{raw: m.raw, parsed: m.parsed, pgp: m.pgp}
	cachePut(msgKey{m.acct, m.folder, m.uid}, c)
	return m.then(a, c)
}

// --- viewing ---

func (a *App) viewMessage(i int) tea.Cmd {
	f := a.folder
	if f == nil || i < 0 || i >= f.Count() {
		return nil
	}
	f.cur = i
	f.keepNew = 0 // a message that is opened is read
	v := newViewer(f, f.UIDAt(i))
	if _, ok := a.top().(*ViewerScreen); ok {
		a.Replace(v)
	} else {
		a.Push(v)
	}
	return v.load(a)
}

// --- flags ---

func (a *App) setFlag(uids []mail.UID, flag mail.Flag, on bool, advance bool) tea.Cmd {
	f := a.folder
	if f == nil || len(uids) == 0 {
		return nil
	}
	for _, uid := range uids {
		f.SetFlag(uid, flag, on)
	}
	if flag == mail.FlagSeen {
		// Unread by hand stays unread while the cursor is on it.
		f.keepNew = 0
		if cur := f.UIDAt(f.cur); !on && slices.Contains(uids, cur) {
			f.keepNew = cur
		}
	}
	if flag == mail.FlagDeleted {
		a.markDeleted(f.acct, f.name, uids, on)
	}
	n := len(uids)
	if advance && len(f.marked) == 0 && f.cur < f.Count()-1 {
		f.cur++
	}
	aggregate := len(f.marked) > 0
	f.marked = map[mail.UID]bool{}
	what := map[mail.Flag]string{mail.FlagDeleted: "deleted", mail.FlagFlagged: "flagged", mail.FlagSeen: "seen"}[flag]
	if !on {
		what = map[mail.Flag]string{mail.FlagDeleted: "undeleted", mail.FlagFlagged: "unflagged", mail.FlagSeen: "unseen"}[flag]
	}
	text := ""
	if aggregate {
		text = fmt.Sprintf("%d messages %s", n, what)
	} else if flag == mail.FlagDeleted && on {
		text = "Message marked for deletion (X expunges)"
	}
	ac, name := f.acct, f.name
	return a.op(text, false, func(ctx context.Context) error {
		return ac.Store.SetFlags(ctx, name, uids, []mail.Flag{flag}, on)
	})
}

func (a *App) markSeen(f *Folder, uid mail.UID) tea.Cmd {
	if f.Flags(uid).Has(mail.FlagSeen) {
		return nil
	}
	f.SetFlag(uid, mail.FlagSeen, true)
	ac, name := f.acct, f.name
	return a.op("", false, func(ctx context.Context) error {
		return ac.Store.SetFlags(ctx, name, []mail.UID{uid}, []mail.Flag{mail.FlagSeen}, true)
	})
}

// --- reply and forward ---

func (a *App) replyTo(f *Folder, uid mail.UID) tea.Cmd {
	return a.withMessage(f, uid, func(a *App, c cachedMsg) tea.Cmd {
		if a.notDecrypted(c) {
			return nil
		}
		p := c.parsed
		build := func(a *App, all, include bool) tea.Cmd {
			ac := f.acct
			d := msg.Reply(p, msg.ReplyOptions{All: all, Include: include, Me: a.myAddresses(), From: ac.Address(a.cfg.General)})
			cmd := a.Compose(d, newReplyInfo(f, uid, p, false))
			a.encryptAnswer(c)
			return cmd
		}
		askAll := func(a *App, include bool) tea.Cmd {
			others := len(p.To) + len(p.Cc)
			if others <= 1 {
				return build(a, false, include)
			}
			a.Choose("Reply to all recipients?", []Key{K("Y", "Yes"), K("N", "No")}, func(a *App, k string) tea.Cmd {
				return build(a, k == "y", include)
			})
			return nil
		}
		a.Choose("Include original message in Reply?", []Key{K("Y", "Yes"), K("N", "No")}, func(a *App, k string) tea.Cmd {
			return askAll(a, k == "y")
		})
		a.prompt.Default = "y"
		return nil
	})
}

func (a *App) forward(f *Folder, uid mail.UID) tea.Cmd {
	return a.withMessage(f, uid, func(a *App, c cachedMsg) tea.Cmd {
		if a.notDecrypted(c) {
			return nil
		}
		d := msg.Forward(c.parsed, f.acct.Address(a.cfg.General))
		cmd := a.Compose(d, newReplyInfo(f, uid, c.parsed, true))
		a.encryptAnswer(c)
		return cmd
	})
}

// composeToKey is ComposeTo: a new message to the sender of a message,
// or to its recipients when the message is the user's own.
// The letters of the index and of the message text are all in use.
const composeToKey = "@"

// composeTo starts a new, empty message to the sender of a message: C
// with the To line filled. It is not a reply: no text and no subject of
// the message, and nothing links the two.
func (a *App) composeTo(f *Folder, uid mail.UID) tea.Cmd {
	if f == nil || uid == 0 {
		a.Error("No message")
		return nil
	}
	if e := f.envs[uid]; e != nil {
		if to, _ := writeTo(a, f, e.From, e.To); len(to) > 0 {
			return a.composeToAddrs(f, e.From, e.To)
		}
	}
	// The index line of some stores has the name of the sender only (an
	// Outlook data file): the message has the address.
	return a.withMessage(f, uid, func(a *App, c cachedMsg) tea.Cmd {
		return a.composeToAddrs(f, c.parsed.From, c.parsed.To)
	})
}

// writeTo gives the addresses @ writes to: the sender, or the To line of
// a message the user sent (Sent, Drafts, or from the user's address), as
// the index shows "To:" for it. own says which.
func writeTo(a *App, f *Folder, from, to []mail.Address) (addrs []mail.Address, own bool) {
	if (f != nil && (f.role == mail.RoleSent || f.role == mail.RoleDrafts)) || isFromMe(a, &mail.Envelope{From: from}) {
		return senders(to), true
	}
	return senders(from), false
}

// senders gives the addresses of an address line that a mail can go to.
func senders(from []mail.Address) []mail.Address {
	var out []mail.Address
	for _, ad := range from {
		if strings.Contains(ad.Email, "@") {
			out = append(out, ad)
		}
	}
	return out
}

func (a *App) composeToAddrs(f *Folder, from, rcpt []mail.Address) tea.Cmd {
	to, own := writeTo(a, f, from, rcpt)
	if len(to) == 0 {
		if own {
			a.Error("This message has no address in its To line to write to")
		} else {
			a.Error("This message has no address of a sender to write to")
		}
		return nil
	}
	// Not composeNew: an interrupted message is not offered here, as R
	// does not offer it. It waits for the next C.
	cmd := a.Compose(&msg.Draft{To: to}, nil)
	if s, ok := a.top().(*ComposeScreen); ok {
		s.focusOn("Subject") // the To line is done: the subject is next
	}
	return cmd
}

func (a *App) resumeDraft(f *Folder, uid mail.UID) tea.Cmd {
	return a.withMessage(f, uid, func(a *App, c cachedMsg) tea.Cmd {
		d := draftFrom(c.parsed)
		reply := a.replyFrom(c.parsed)
		// The draft is replaced by whatever is sent or postponed next. It
		// is only marked deleted, so it is not lost if NeoPine stops.
		f.SetFlag(uid, mail.FlagDeleted, true)
		ac, name := f.acct, f.name
		cmd := a.op("", false, func(ctx context.Context) error {
			return ac.Store.SetFlags(ctx, name, []mail.UID{uid}, []mail.Flag{mail.FlagDeleted}, true)
		})
		open := a.Compose(d, reply)
		a.restoreFlow(c.parsed)
		return tea.Batch(cmd, open)
	})
}

// --- move to a folder, export, pipe ---

var lastMoveFolder = map[*Account]string{}

// moveTo is the V key (Pine: S, Save): it asks for a folder and moves
// the messages there. In the mark model it copies them and marks the
// originals deleted.
func (a *App) moveTo(f *Folder, uids []mail.UID, deleteAfter bool) tea.Cmd {
	if f == nil || len(uids) == 0 {
		return nil
	}
	ac := f.acct
	if ac.readOnly() {
		return a.copyOut(f, uids) // nothing can leave an Outlook data file or a message file
	}
	dflt := lastMoveFolder[ac]
	if dflt == "" {
		dflt = ac.Cfg.SaveDefault
	}
	if dflt == "" {
		dflt = ac.FolderFor(mail.RoleArchive)
	}
	label := fmt.Sprintf("MOVE to folder in <%s> [%s] : ", ac.Name(), dflt)
	if len(uids) > 1 {
		label = fmt.Sprintf("MOVE %d messages to folder in <%s> [%s] : ", len(uids), ac.Name(), dflt)
	}
	var p *Prompt
	p = a.Input(label, "", func(a *App, v string) tea.Cmd {
		dest := ac.folderName(strings.TrimSpace(v))
		if dest == "" {
			dest = dflt
		}
		if dest == f.name {
			a.Error("Cannot move to the folder the message is in")
			return nil
		}
		lastMoveFolder[ac] = dest
		name := f.name
		create := false
		if _, ok := ac.FolderInfo(dest); !ok && len(ac.Folders) > 0 {
			create = true
		}
		if deleteAfter && a.deleteModel(ac) != config.DeleteMark {
			// The server copies first, then removes. It
			// waits as D does (moves.go), so U can undo it.
			return a.queueMove(f, &move{uids: uids, dest: dest, create: create, label: fmt.Sprintf("%q", dest), key: "V"})
		}
		if deleteAfter {
			// Pine: the original is marked deleted; quit can remove it
			// (expunge_on_quit) like a D mark.
			for _, uid := range uids {
				f.SetFlag(uid, mail.FlagDeleted, true)
			}
			a.markDeleted(ac, name, uids, true)
		}
		f.marked = map[mail.UID]bool{}
		n := len(uids)
		text := fmt.Sprintf("%d message%s copied to %q", n, plural(n), dest)
		if deleteAfter {
			text += " and marked deleted"
		}
		return a.op(text, false, func(ctx context.Context) error {
			if create {
				if err := ac.Store.CreateFolder(ctx, dest); err != nil {
					return err
				}
			}
			if err := ac.Store.Copy(ctx, name, uids, dest); err != nil {
				return err
			}
			if deleteAfter {
				return ac.Store.SetFlags(ctx, name, uids, []mail.Flag{mail.FlagDeleted}, true)
			}
			return nil
		})
	})
	p.Extra = []Key{K("^T", "To Fldrs"), K("Tab", "Complete")}
	p.OnKey = func(a *App, k string) (tea.Cmd, bool) {
		switch k {
		case "tab":
			completeFolder(ac, p.Input)
			return nil, true
		case "ctrl+t":
			a.prompt = nil
			a.Push(newFolderPicker(ac, func(a *App, name string) tea.Cmd {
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

// completeFolder completes a folder name in a field. The case of the
// typed text does not count, and the field gets the case of the folder.
func completeFolder(ac *Account, e *LineEdit) {
	val := e.Value()
	v := []rune(val)
	var match []string
	for _, f := range ac.Folders {
		if f.NoSelect {
			continue
		}
		if f.Name == val {
			return // a whole name as the folder has it
		}
		if n := []rune(f.Name); len(n) >= len(v) && strings.EqualFold(string(n[:len(v)]), val) {
			match = append(match, f.Name)
		}
	}
	if len(match) == 0 {
		return
	}
	sort.Strings(match)
	common := []rune(match[0])
	for _, m := range match[1:] {
		n := 0
		for _, r := range m {
			if n == len(common) || !strings.EqualFold(string(common[n]), string(r)) {
				break
			}
			n++
		}
		common = common[:n]
	}
	if len(common) >= len(v) && string(common) != val {
		e.Set(string(common))
	}
}

func (a *App) gotoFolder() tea.Cmd {
	ac := a.Account()
	if ac == nil {
		a.Error("No account")
		return nil
	}
	var p *Prompt
	p = a.Input(fmt.Sprintf("GOTO folder in <%s> [INBOX] : ", ac.Name()), "", func(a *App, v string) tea.Cmd {
		name := ac.folderName(strings.TrimSpace(v))
		if name == "" {
			name = ac.FolderFor(mail.RoleInbox)
		}
		a.Status("Opening %q...", name)
		return a.openCmd(ac, name, false, true)
	})
	p.Extra = []Key{K("^T", "To Fldrs"), K("Tab", "Complete")}
	p.OnKey = func(a *App, k string) (tea.Cmd, bool) {
		switch k {
		case "tab":
			completeFolder(ac, p.Input)
			return nil, true
		case "ctrl+t":
			a.prompt = nil
			a.Push(newFolderList(false))
			return nil, true
		}
		return nil, false
	}
	return nil
}

func (a *App) export(f *Folder, uid mail.UID) tea.Cmd {
	return a.withMessage(f, uid, func(a *App, c cachedMsg) tea.Cmd {
		dir := a.saveDir()
		name := safeFileName(c.parsed.Subject)
		if name == "" {
			name = "message"
		}
		def := filepath.Join(dir, name+".eml")
		p := a.Input("EXPORT (copy message) to file: ", def, func(a *App, v string) tea.Cmd {
			path := expandPath(v, def)
			if err := os.WriteFile(path, c.raw.Raw, 0o600); err != nil {
				a.Error("%v", err)
				return nil
			}
			a.Status("Message exported to %s", path)
			return nil
		})
		_ = p
		return nil
	})
}

func (a *App) saveDir() string {
	if d := config.Expand(a.cfg.General.SaveDir); d != "" {
		return d
	}
	home, _ := os.UserHomeDir()
	if d := filepath.Join(home, "Downloads"); dirExists(d) {
		return d
	}
	return home
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func safeFileName(s string) string {
	s = strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|$~`, r) || r < 32 || r == 0x7f {
			return '_'
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > 60 {
		s = string(r[:60]) // whole characters
	}
	return strings.TrimLeft(s, ".") // no hidden file, no ".."
}

// expandPath is config.Expand for a path the user typed. A default made
// from mail (a subject, an attachment name) that the user did not change
// is used as it is: "$HOME" in a name must not pick another folder.
func expandPath(v, def string) string {
	v = strings.TrimSpace(v)
	if v == def {
		return v
	}
	return config.Expand(v)
}

func (a *App) pipe(f *Folder, uid mail.UID) tea.Cmd {
	return a.withMessage(f, uid, func(a *App, c cachedMsg) tea.Cmd {
		a.Input("Pipe message to command: ", "", func(a *App, v string) tea.Cmd {
			command := strings.TrimSpace(v)
			if command == "" {
				return nil
			}
			raw := string(c.raw.Raw)
			vars := msgVars(f, c)
			return func() tea.Msg {
				out, err := plugin.Run(command, raw, vars)
				if err != nil {
					return execDoneMsg{err: err}
				}
				return showTextMsg{title: "PIPE OUTPUT", text: out}
			}
		})
		return nil
	})
}

type showTextMsg struct{ title, text string }

func msgVars(f *Folder, c cachedMsg) map[string]string {
	p := c.parsed
	return map[string]string{
		"ACCOUNT": f.acct.Name(), "FOLDER": f.name, "SUBJECT": p.Subject,
		"FROM": mail.FormatDisplay(p.From), "MESSAGE_ID": p.MessageID,
	}
}

// --- address book ---

func (a *App) takeAddr(e *mail.Envelope) tea.Cmd {
	if e == nil || len(e.From) == 0 {
		a.Error("No address to take")
		return nil
	}
	if a.book == nil {
		a.Error("No address book")
		return nil
	}
	from := e.From[0]
	nick := strings.ToLower(strings.Fields(from.Display() + " x")[0])
	nick = strings.Trim(nick, `"'<>,.`)
	a.Input(fmt.Sprintf("Nickname for %s: ", from.DisplayString()), nick, func(a *App, v string) tea.Cmd {
		v = strings.TrimSpace(v)
		if v == "" {
			return nil
		}
		a.book.Add(&addrbook.Entry{Nick: v, FullName: from.Name, Addrs: []string{from.Email}})
		if err := a.book.Save(); err != nil {
			a.Error("%v", err)
			return nil
		}
		a.Status("Added %q to the address book", v)
		return nil
	})
	return nil
}

// --- searching and sorting ---

func (a *App) whereIs(f *Folder, s *IndexScreen) tea.Cmd {
	a.Input("Word to search for: ", "", func(a *App, v string) tea.Cmd {
		word := strings.TrimSpace(v)
		if word == "" {
			return nil
		}
		// Search the loaded headers first, then ask the server.
		low := strings.ToLower(word)
		for k := 1; k <= f.Count(); k++ {
			i := (f.cur + k) % f.Count()
			if e := f.EnvAt(i); e != nil && (strings.Contains(strings.ToLower(e.Subject), low) || strings.Contains(strings.ToLower(mail.FormatDisplay(e.From)), low)) {
				f.cur = i
				return nil
			}
		}
		ac, name := f.acct, f.name
		return func() tea.Msg {
			ctx, cancel := ctxT()
			defer cancel()
			uids, err := ac.Store.Search(ctx, name, mail.Query{Text: word})
			return searchDoneMsg{word: word, uids: uids, err: err, jump: true}
		}
	})
	return nil
}

func (a *App) selectMatching(f *Folder) tea.Cmd {
	a.Input("Mark messages containing: ", "", func(a *App, v string) tea.Cmd {
		word := strings.TrimSpace(v)
		if word == "" {
			return nil
		}
		ac, name := f.acct, f.name
		return func() tea.Msg {
			ctx, cancel := ctxT()
			defer cancel()
			uids, err := ac.Store.Search(ctx, name, mail.Query{Text: word})
			return searchDoneMsg{word: word, uids: uids, err: err}
		}
	})
	return nil
}

type searchDoneMsg struct {
	word string
	uids []mail.UID
	err  error
	jump bool
	// filter: the search is for the filter of this folder (filter.go).
	filter *Folder
}

func (a *App) handleSearch(m searchDoneMsg) {
	if m.filter != nil {
		a.filterAnswer(m)
		return
	}
	f := a.folder
	if m.err != nil {
		a.Error("Search: %v", m.err)
		return
	}
	if f == nil || len(m.uids) == 0 {
		a.Status("%q not found", m.word)
		return
	}
	if m.jump {
		hit := map[mail.UID]bool{}
		for _, u := range m.uids {
			hit[u] = true
		}
		for k := 1; k <= f.Count(); k++ {
			i := (f.cur + k) % f.Count()
			if hit[f.UIDAt(i)] {
				f.cur = i
				return
			}
		}
		return
	}
	// Only messages the index shows: not ones whose move waits.
	shown := make(map[mail.UID]bool, len(f.order))
	for _, u := range f.order {
		shown[u] = true
	}
	n := 0
	for _, u := range m.uids {
		if shown[u] {
			f.marked[u] = true
			n++
		}
	}
	if n == 0 {
		a.Status("%q not found", m.word)
		return
	}
	a.Status("%d message%s marked; D, U, V, ! and * now work on all of them", n, plural(n))
}

func (a *App) sortPrompt(f *Folder) tea.Cmd {
	keys := []Key{K("A", "Arrival"), K("D", "Date"), K("S", "Subject"), K("F", "From"), K("Z", "siZe"), K("T", "Thread"), K("R", "Reverse")}
	a.Choose("Choose type of sort, or 'R' to reverse current sort:", keys, func(a *App, k string) tea.Cmd {
		by := map[string]string{"a": "arrival", "d": "date", "s": "subject", "f": "from", "z": "size", "t": "thread"}[k]
		if k == "r" {
			f.SetSort(f.sortBy, !f.reverse)
		} else {
			f.SetSort(by, false)
		}
		if f.needsAll() && !f.sorted {
			a.Status("Sorting: loading every header first...")
		} else {
			a.Status("Sorted by %s%s", f.sortBy, map[bool]string{true: ", reversed"}[f.reverse])
		}
		a.saveSort(f) // after the status: an error must show
		return nil
	})
	return nil
}

// saveSort keeps the sort of f as the default (sort in config.toml), for
// the next folder and the next start. Without a config file (the demo
// account) it lasts only this session: a new file would skip the setup.
func (a *App) saveSort(f *Folder) {
	order := f.sortBy
	if f.reverse {
		order = "reverse-" + order
	}
	if a.cfg.General.SortOrder == order {
		return
	}
	a.cfg.General.SortOrder = order
	if !a.cfg.Exists() {
		return
	}
	if err := a.cfg.Save(); err != nil {
		a.Error("Saving the sort in the config: %v", err)
	}
}

// --- user commands from the config ([[command]]) ---

func userKeys(a *App, context string) []Key {
	var out []Key
	for _, c := range a.plugins.Commands(context) {
		label := c.Label
		if label == "" {
			label = strings.Fields(c.Command + " cmd")[0]
		}
		out = append(out, Key{Label: keyLabel(c.Key), Name: label, Bind: c.Key})
	}
	return out
}

func keyLabel(k string) string {
	if strings.HasPrefix(k, "ctrl+") && len(k) == 6 {
		return "^" + strings.ToUpper(k[5:])
	}
	return strings.ToUpper(k)
}

func (a *App) runUserCommand(k string) (tea.Cmd, bool) {
	context := "index"
	f := a.folder
	if v, ok := a.top().(*ViewerScreen); ok {
		context = "view"
		if v.attached {
			f = v.f // the attached message, not the one of the open folder
		}
	}
	for _, c := range a.plugins.Commands(context) {
		if c.Key != k {
			continue
		}
		cmd := c
		if !cmd.Pipe || f == nil {
			return a.runExternal(cmd, nil, nil), true
		}
		return a.withMessage(f, f.UIDAt(f.cur), func(a *App, m cachedMsg) tea.Cmd {
			return a.runExternal(cmd, m.raw.Raw, msgVars(f, m))
		}), true
	}
	return nil, false
}

func (a *App) runExternal(c config.Command, input []byte, vars map[string]string) tea.Cmd {
	if !c.Interactive {
		return func() tea.Msg {
			out, err := plugin.Run(c.Command, string(input), vars)
			if err != nil {
				return execDoneMsg{err: err}
			}
			if strings.TrimSpace(out) == "" {
				return execDoneMsg{text: "Command finished"}
			}
			return showTextMsg{title: strings.ToUpper(c.Label), text: out}
		}
	}
	command := c.Command
	env := plugin.Env(vars)
	path := ""
	if input != nil {
		var err error
		if path, err = tmpFile("neopine-*.eml", input); err != nil {
			a.Error("%v", err)
			return nil
		}
		env = append(env, "NEOPINE_FILE="+path)
		command += ` < "$NEOPINE_FILE"`
	}
	cmd := exec.Command("sh", "-c", command)
	cmd.Env = env
	return a.execTerm(cmd, func(err error) tea.Msg {
		if path != "" {
			os.Remove(path)
		}
		return execDoneMsg{err: err}
	})
}
