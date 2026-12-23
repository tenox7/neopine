package ui

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/plugin"
)

// replyInfo links a draft to the message it answers or forwards.
type replyInfo struct {
	acct    *Account
	folder  string
	uid     mail.UID
	msgID   string // the original's Message-ID
	forward bool
	// resumed: from a postponed draft. The UID may be stale then, so the
	// flag is set only if the message there still has msgID.
	resumed bool
}

// sameMsgID compares two Message-IDs, with or without angle brackets.
func sameMsgID(x, y string) bool {
	x, y = strings.Trim(x, "<> \t"), strings.Trim(y, "<> \t")
	return x != "" && x == y
}

// newReplyInfo links a reply or forward to message uid of folder f.
func newReplyInfo(f *Folder, uid mail.UID, p *msg.Parsed, forward bool) *replyInfo {
	return &replyInfo{acct: f.acct, folder: f.name, uid: uid, msgID: p.MessageID, forward: forward}
}

type hdrKind int

const (
	hdrAddr hdrKind = iota
	hdrText
	hdrAttach
)

type hdrField struct {
	name string
	kind hdrKind
	edit *LineEdit
	rich bool // shown only with rich headers (^R)
}

// ComposeScreen is Pine's COMPOSE MESSAGE: headers, then pico.
type ComposeScreen struct {
	baseScreen
	acct       *Account
	fields     []*hdrField
	focus      int // index into visible fields; len(visible) = body
	body       *Editor
	attach     []msg.Attachment
	reply      *replyInfo
	draft      *msg.Draft
	rich       bool
	sending    bool
	rows       map[int]int // body row -> visible field index
	saveID     string      // local copy: interrupted/<saveID>.eml
	saveKey    string      // what was saved last
	bodyY      int         // first row of the body text
	curX, curY int
	sp         spellState // the spell check of the text (spell.go)
}

// Fetch runs after every update: new words of the text wait for the
// spell checker.
func (s *ComposeScreen) Fetch(a *App) tea.Cmd { return s.spellLater(a) }

// Compose opens the composer with a draft.
func (a *App) Compose(d *msg.Draft, reply *replyInfo) tea.Cmd {
	ac := a.Account()
	if ac.readOnly() {
		// An Outlook data file or a message file sends nothing and
		// keeps no drafts: the first account that does writes the
		// message.
		ro := ac
		if ac = a.writable(); ac == nil {
			a.Error("This account is %s: it sends no mail. Add an account that does: S, A, A", ro.kind())
			return nil
		}
	}
	if ac == nil {
		a.Error("No account is configured; set one up with S(etup) A(ccounts)")
		return nil
	}
	if d.From.Email == "" {
		d.From = ac.Address(a.cfg.General)
	}
	s := &ComposeScreen{acct: ac, reply: reply, draft: d, attach: d.Attachments, saveID: newSaveID()}
	field := func(name string, kind hdrKind, v string, rich bool) {
		s.fields = append(s.fields, &hdrField{name: name, kind: kind, edit: NewLineEdit(v), rich: rich})
	}
	field("From", hdrAddr, d.From.DisplayString(), true)
	field("To", hdrAddr, mail.FormatDisplay(d.To), false)
	field("Cc", hdrAddr, mail.FormatDisplay(d.Cc), false)
	field("Bcc", hdrAddr, mail.FormatDisplay(d.Bcc), true)
	field("Attchmnt", hdrAttach, "", false)
	field("Subject", hdrText, d.Subject, false)
	body := d.Body
	if sig := a.signature(ac); sig != "" && !strings.Contains(body, "\n-- \n") {
		if reply != nil && !reply.forward {
			body = "\n\n-- \n" + sig + body
		} else {
			body += "\n\n-- \n" + sig
		}
	}
	s.body = NewEditor(body, a.cfg.General.FillColumn)
	s.body.flow = config.Bool(a.cfg.General.AutoJustify, true)
	if len(d.To) > 0 {
		s.focus = len(s.visible()) // the body
	} else {
		s.focus = 0
	}
	a.Push(s)
	return s.autosaveTick(a)
}

func (a *App) signature(ac *Account) string {
	path := ac.Cfg.Signature
	if path == "" {
		path = a.cfg.General.SignatureFile
	}
	if path == "" {
		path = "~/.signature"
	}
	data, err := os.ReadFile(config.Expand(path))
	if err != nil {
		return ""
	}
	return strings.TrimRight(string(data), "\n") + "\n"
}

func (s *ComposeScreen) visible() []*hdrField {
	var out []*hdrField
	for _, f := range s.fields {
		if !f.rich || s.rich {
			out = append(out, f)
		}
	}
	return out
}

func (s *ComposeScreen) inBody() bool { return s.focus >= len(s.visible()) }

// focusOn puts the cursor on a header line of the message.
func (s *ComposeScreen) focusOn(name string) {
	for i, f := range s.visible() {
		if f.name == name {
			s.focus = i
		}
	}
}

func (s *ComposeScreen) cur() *hdrField {
	v := s.visible()
	if s.focus < len(v) {
		return v[s.focus]
	}
	return nil
}

func (s *ComposeScreen) Title() string { return "COMPOSE MESSAGE" }

func (s *ComposeScreen) Info(a *App) string {
	if s.inBody() {
		l, c, n := s.body.Position()
		return fmt.Sprintf("Line %d of %d, col %d", l, n, c)
	}
	return folderInfo(a)
}

func (s *ComposeScreen) Keys(a *App) []Key {
	if s.inBody() {
		return []Key{
			K("^G", "Get Help"), K("^C", "Cancel"), K("^X", "Send"), K("^J", "Justify"),
			K("^R", "Read File"), K("^W", "Where is"), K("^Y", "Prev Pg"), K("^V", "Next Pg"),
			K("^K", "Cut Text"), K("^U", "UnCut Text"), K("^O", "Postpone"), {Label: "^_", Name: "Alt Edit", Bind: "ctrl+_"},
		}
	}
	keys := []Key{
		K("^G", "Get Help"), K("^C", "Cancel"), K("^X", "Send"), K("^D", "Del Char"),
		K("^R", "Rich Hdr"), K("^J", "Attach"), K("^Y", "PrvPg/Top"), K("^V", "NxtPg/End"),
		K("^K", "Cut Line"), K("^U", "UnDel Line"), K("^O", "Postpone"), K("^T", "To AddrBk"),
	}
	if f := s.cur(); f != nil && f.kind == hdrAttach {
		keys[8] = K("^K", "Del Attch")
	}
	return keys
}

func (s *ComposeScreen) HandleKey(a *App, k string, m tea.KeyPressMsg) (tea.Cmd, bool) {
	switch k {
	case "ctrl+x":
		return s.send(a), true
	case "ctrl+c":
		return s.cancel(a), true
	case "ctrl+o":
		return s.postpone(a), true
	case "ctrl+g", "f1":
		a.Push(newHelp(s.Title(), helpCompose))
		return nil, true
	case "ctrl+_", "ctrl+/", "ctrl+7":
		return s.altEdit(a), true
	}
	if s.inBody() {
		return s.bodyKey(a, k, m), true
	}
	return s.headerKey(a, k, m), true
}

func (s *ComposeScreen) bodyKey(a *App, k string, m tea.KeyPressMsg) tea.Cmd {
	switch k {
	case "up", "ctrl+p":
		if s.body.row == 0 && s.body.top == 0 {
			lay := s.body.layout()
			if vr, _ := s.body.cursorVisual(lay); vr == 0 {
				s.focus = len(s.visible()) - 1
				return nil
			}
		}
	case "ctrl+w":
		a.Input("Search: ", "", func(a *App, v string) tea.Cmd {
			if !s.body.Search(v) {
				a.Status("%q not found", v)
			}
			return nil
		})
		return nil
	case "ctrl+r":
		p := a.Input("File to insert from home directory: ", "", func(a *App, v string) tea.Cmd {
			data, err := os.ReadFile(config.Expand(strings.TrimSpace(v)))
			if err != nil {
				a.Error("%v", err)
				return nil
			}
			s.body.Insert(string(data))
			a.Status("Inserted %d lines", strings.Count(string(data), "\n"))
			return nil
		})
		p.Extra = []Key{K("Tab", "Complete")}
		p.OnKey = pathCompleter(p)
		return nil
	case "ctrl+t":
		return s.spell(a)
	}
	s.body.HandleKey(m)
	return nil
}

func (s *ComposeScreen) headerKey(a *App, k string, m tea.KeyPressMsg) tea.Cmd {
	f := s.cur()
	next := func() {
		if f.kind == hdrAddr && a.book != nil {
			if v := f.edit.Value(); v != "" {
				f.edit.Set(a.book.Expand(v))
			}
		}
		s.focus++
	}
	switch k {
	case "enter", "down", "ctrl+n":
		next()
	case "tab":
		if f.kind == hdrAddr && s.complete(a, f) {
			return nil
		}
		next()
	case "up", "ctrl+p", "shift+tab":
		if s.focus > 0 {
			s.focus--
		}
	case "ctrl+y":
		s.focus = 0
	case "ctrl+v":
		s.focus = len(s.visible())
	case "ctrl+r":
		cur := s.cur()
		s.rich = !s.rich
		for i, v := range s.visible() {
			if v == cur {
				s.focus = i
			}
		}
	case "ctrl+j":
		return s.attachFile(a)
	case "ctrl+k":
		if f.kind == hdrAttach {
			if n := len(s.attach); n > 0 {
				a.Status("Removed attachment %q", s.attach[n-1].Name)
				s.attach = s.attach[:n-1]
			}
			return nil
		}
		f.edit.Set("")
	case "ctrl+u":
	case "ctrl+t":
		if f.kind != hdrAddr {
			return nil
		}
		a.Push(newAddrBook(func(a *App, addr string) tea.Cmd {
			v := strings.TrimSpace(f.edit.Value())
			if v != "" && !strings.HasSuffix(v, ",") {
				v += ", "
			}
			f.edit.Set(v + addr)
			return nil
		}))
	default:
		if f.kind == hdrAttach {
			if m.Text != "" {
				a.Status("Use ^J to attach a file (or drop it on the window), ^K to remove the last one")
			}
			return nil
		}
		f.edit.HandleKey(m)
	}
	return nil
}

// complete expands the last word of an address field from the address
// book; it reports whether it changed something.
func (s *ComposeScreen) complete(a *App, f *hdrField) bool {
	if a.book == nil {
		return false
	}
	v := f.edit.Value()
	parts := mail.SplitList(v)
	if len(parts) == 0 || strings.HasSuffix(strings.TrimSpace(v), ",") {
		return false
	}
	last := parts[len(parts)-1]
	if strings.ContainsAny(last, "@<") {
		return false
	}
	matches := a.book.Complete(last)
	if len(matches) == 0 {
		a.Status("No address book entry matches %q", last)
		return true
	}
	parts[len(parts)-1] = matches[0].Address()
	f.edit.Set(strings.Join(parts, ", "))
	if len(matches) > 1 {
		var names []string
		for _, e := range matches[1:min(6, len(matches))] {
			names = append(names, e.Nick)
		}
		a.Status("Also matches: %s", strings.Join(names, ", "))
	}
	return true
}

func pathCompleter(p *Prompt) func(a *App, k string) (tea.Cmd, bool) {
	return func(a *App, k string) (tea.Cmd, bool) {
		if k != "tab" {
			return nil, false
		}
		v := config.Expand(p.Input.Value())
		if v == "" {
			v, _ = os.UserHomeDir()
			v += "/"
		}
		matches, _ := filepath.Glob(v + "*")
		switch len(matches) {
		case 0:
			a.Status("No file matches")
		case 1:
			m := matches[0]
			if dirExists(m) {
				m += "/"
			}
			p.Input.Set(m)
		default:
			common := matches[0]
			for _, m := range matches[1:] {
				for !strings.HasPrefix(m, common) {
					common = common[:len(common)-1]
				}
			}
			p.Input.Set(common)
			var names []string
			for _, m := range matches[:min(8, len(matches))] {
				names = append(names, filepath.Base(m))
			}
			a.Status("%s", strings.Join(names, "  "))
		}
		return nil, true
	}
}

func (s *ComposeScreen) attachFile(a *App) tea.Cmd {
	home, _ := os.UserHomeDir()
	initial := home + "/"
	p := a.Input("File to attach: ", initial, func(a *App, v string) tea.Cmd {
		path := config.Expand(strings.TrimSpace(v))
		at, err := msg.LoadAttachment(path)
		if err != nil {
			// A file dropped on a terminal with no paste mode is
			// typed here, in the terminal's quoting.
			if files := typedDrop(v, initial); len(files) > 0 {
				s.attachFiles(a, files)
				return nil
			}
			a.Error("%v", err)
			return nil
		}
		s.attach = append(s.attach, at)
		a.Status("Attached %s (%s)", at.Name, humanSize(int64(len(at.Data))))
		return nil
	})
	p.Extra = []Key{K("Tab", "Complete")}
	p.OnKey = pathCompleter(p)
	p.OnPaste = s.dropInPrompt
	return nil
}

// pasteText puts pasted text where the cursor is.
func (s *ComposeScreen) pasteText(text string) {
	if s.inBody() {
		s.body.Insert(text)
	} else if f := s.cur(); f != nil && f.kind != hdrAttach {
		f.edit.Insert(text)
	}
}

// build turns the screen into a draft.
func (s *ComposeScreen) build(a *App) (*msg.Draft, error) {
	d := *s.draft
	get := func(name string) string {
		for _, f := range s.fields {
			if f.name == name {
				if f.kind == hdrAddr && a.book != nil {
					return a.book.Expand(f.edit.Value())
				}
				return f.edit.Value()
			}
		}
		return ""
	}
	var err error
	parse := func(name string) []mail.Address {
		list, e := mail.ParseList(get(name))
		if e != nil && err == nil {
			err = fmt.Errorf("%s: %w", name, e)
		}
		for _, ad := range list {
			if ad.Email == "" && err == nil {
				err = fmt.Errorf("%s: %q is not an address or a nickname", name, ad.Name)
			}
		}
		return list
	}
	from := parse("From")
	if len(from) > 0 {
		d.From = from[0]
	}
	d.To, d.Cc, d.Bcc = parse("To"), parse("Cc"), parse("Bcc")
	d.Subject = get("Subject")
	d.Body = s.body.Value()
	d.Attachments = s.attach
	if d.Headers == nil {
		d.Headers = map[string]string{}
	}
	d.Headers["User-Agent"] = "NeoPine/" + Version
	return &d, err
}

// sendingAccount picks the account whose address is the From. When more
// accounts have that address, the one the message was written in wins.
func (s *ComposeScreen) sendingAccount(a *App, d *msg.Draft) *Account {
	if s.acct != nil && strings.EqualFold(s.acct.Cfg.Email, d.From.Email) {
		return s.acct
	}
	for _, ac := range a.accounts {
		if strings.EqualFold(ac.Cfg.Email, d.From.Email) {
			return ac
		}
	}
	return s.acct
}

// deliver sends a built message and keeps a copy of it in the folder
// fcc ("" = no copy). sent tells if the message went out: an error with
// sent = true is about the copy.
func deliver(ctx context.Context, ac *Account, d *msg.Draft, raw []byte, fcc string) (sent bool, err error) {
	if err := ac.Sender.Send(ctx, d.From.Email, d.Recipients(), raw); err != nil {
		return false, err
	}
	if fcc == "" || ac.Store == nil {
		return true, nil
	}
	if err := ac.Store.Append(ctx, fcc, raw, []mail.Flag{mail.FlagSeen}, time.Now()); err != nil {
		// Try once more after creating the folder.
		if ac.Store.CreateFolder(ctx, fcc) == nil {
			err = ac.Store.Append(ctx, fcc, raw, []mail.Flag{mail.FlagSeen}, time.Now())
		}
		if err != nil {
			return true, fmt.Errorf("sent, but saving a copy to %q failed: %w", fcc, err)
		}
	}
	return true, nil
}

type sentMsg struct {
	screen *ComposeScreen
	acct   *Account
	fcc    string
	err    error
	n      int
}

func (s *ComposeScreen) send(a *App) tea.Cmd {
	d, err := s.build(a)
	if err != nil {
		a.Error("%v", err)
		return nil
	}
	if len(d.Recipients()) == 0 {
		a.Error("No recipients specified!")
		s.focus = 1
		return nil
	}
	ask := "Send message?"
	if strings.TrimSpace(d.Subject) == "" {
		ask = "No Subject. Send message anyway?"
	}
	filters := a.plugins.SendFilters()
	doSend := func(a *App, filter string) tea.Cmd {
		ac := s.sendingAccount(a, d)
		if ac.Sender == nil {
			a.Error("%s cannot send mail: %v", ac.Name(), ac.senderErr)
			return nil
		}
		s.sending = true
		a.Status("Sending mail...")
		fcc := ""
		if !ac.SavesSent() {
			fcc = ac.FolderFor(mail.RoleSent)
		}
		return func() tea.Msg {
			if filter != "" {
				out, err := plugin.Run(filter, d.Body, map[string]string{"SUBJECT": d.Subject})
				if err != nil {
					return sentMsg{screen: s, acct: ac, err: fmt.Errorf("send filter: %w", err)}
				}
				d.Body = out
			}
			raw, err := d.Build()
			if err != nil {
				return sentMsg{screen: s, acct: ac, err: err}
			}
			ctx, cancel := ctxT()
			defer cancel()
			sent, err := deliver(ctx, ac, d, raw, fcc)
			switch {
			case !sent:
				return sentMsg{screen: s, acct: ac, err: err}
			case err != nil:
				return sentMsg{screen: s, acct: ac, fcc: "", n: len(d.Recipients()), err: err}
			}
			return sentMsg{screen: s, acct: ac, fcc: fcc, n: len(d.Recipients())}
		}
	}
	if len(filters) > 0 {
		keys := []Key{K("Y", "Yes"), K("N", "No")}
		names := map[string]string{}
		for i, f := range filters {
			k := fmt.Sprint(i + 1)
			keys = append(keys, K(k, f.Name))
			names[k] = f.Command
		}
		a.Choose(ask+" (or a number to send through a filter)", keys, func(a *App, k string) tea.Cmd {
			switch {
			case k == "y":
				return doSend(a, "")
			case names[k] != "":
				return doSend(a, names[k])
			}
			return nil
		})
		return nil
	}
	a.Ask(ask, "y", func(a *App) tea.Cmd { return doSend(a, "") })
	return nil
}

func (s *ComposeScreen) Update(a *App, m tea.Msg) tea.Cmd {
	switch m := m.(type) {
	case sentMsg:
		if m.screen != s {
			return nil
		}
		s.sending = false
		if m.err != nil && m.n == 0 {
			a.Error("Send failed: %v", m.err)
			return nil
		}
		// Done: leave the composer.
		s.dropSaved()
		for i, sc := range a.stack {
			if sc == s {
				a.stack = append(a.stack[:i], a.stack[i+1:]...)
				break
			}
		}
		var cmds []tea.Cmd
		if r := s.reply; r != nil && r.acct != nil && r.acct.Store != nil {
			flag := mail.FlagAnswered
			if r.forward {
				flag = mail.FlagForwarded
			}
			if f := a.folder; f != nil && f.acct == r.acct && f.name == r.folder {
				if e := f.envs[r.uid]; !r.resumed || (e != nil && sameMsgID(e.MessageID, r.msgID)) {
					f.SetFlag(r.uid, flag, true)
				}
			}
			cmds = append(cmds, a.op("", false, func(ctx context.Context) error {
				if r.resumed {
					envs, err := r.acct.Store.Envelopes(ctx, r.folder, []mail.UID{r.uid})
					if err != nil || len(envs) != 1 || !sameMsgID(envs[0].MessageID, r.msgID) {
						return nil // moved or gone: flag nothing
					}
				}
				return r.acct.Store.SetFlags(ctx, r.folder, []mail.UID{r.uid}, []mail.Flag{flag}, true)
			}))
		}
		switch {
		case m.err != nil:
			a.Error("%v", m.err)
		case m.fcc != "":
			a.Status("Message sent and copied to %q", m.fcc)
		default:
			a.Status("Message sent")
		}
		a.plugins.Fire(plugin.EventSent, map[string]string{"ACCOUNT": m.acct.Name()})
		if a.folder != nil && a.folder.acct == m.acct {
			cmds = append(cmds, a.openCmd(m.acct, a.folder.name, true, false))
		}
		return tea.Batch(cmds...)
	case autosaveMsg:
		if m.s != s || s.dropped(a) {
			return nil
		}
		s.autosave(a)
		return s.autosaveTick(a)
	case spellTickMsg:
		if m.s != s || m.seq != s.sp.seq || s.dropped(a) {
			return nil
		}
		return s.spellCheck(a)
	case spellDoneMsg:
		if m.s == s {
			s.spellDone(a, m)
		}
		return nil
	case postponedMsg:
		if m.s != s {
			return nil
		}
		if m.err != nil {
			a.Error("Postpone to %q failed: %v. The message stays open", m.drafts, m.err)
			return nil
		}
		s.dropSaved()
		for i, sc := range a.stack {
			if sc == s {
				a.stack = append(a.stack[:i], a.stack[i+1:]...)
				break
			}
		}
		a.Status("Composition postponed to %q", m.drafts)
		return nil
	case tea.PasteMsg:
		if a.top() != s {
			return nil
		}
		s.pasteText(m.Content)
	case editDoneMsg:
		if m.screen != s {
			return nil
		}
		os.Remove(m.path)
		if m.err != nil {
			a.Error("Editor: %v", m.err)
			return nil
		}
		s.body.SetEdited(strings.TrimRight(m.text, "\n"))
		s.spellReset() // ^T can teach the checker words
		s.focus = len(s.visible())
		a.Status("Text from the editor")
	}
	return nil
}

func (s *ComposeScreen) cancel(a *App) tea.Cmd {
	leave := func(a *App) tea.Cmd {
		s.toDeadLetter(a)
		a.Pop()
		if _, err := os.Stat(deadLetter()); err == nil && !(s.body.Empty() && len(s.attach) == 0) {
			a.Status("Message cancelled. The text is in %s", deadLetter())
		} else {
			a.Status("Message cancelled")
		}
		return nil
	}
	if s.body.Empty() && len(s.attach) == 0 {
		return leave(a)
	}
	a.Ask("Cancel message (it goes to dead.letter, not to the server)?", "", leave)
	return nil
}

// dropped tells whether the composer has left the screen stack.
func (s *ComposeScreen) dropped(a *App) bool {
	for _, sc := range a.stack {
		if sc == s {
			return false
		}
	}
	return true
}

type postponedMsg struct {
	s      *ComposeScreen
	drafts string
	err    error
}

func (s *ComposeScreen) postpone(a *App) tea.Cmd {
	d, _ := s.build(a)
	ac := s.sendingAccount(a, d)
	if ac.Store == nil {
		a.Error("No store to postpone to")
		return nil
	}
	drafts := ac.FolderFor(mail.RoleDrafts)
	s.localHeaders(d)
	raw, err := d.Build()
	if err != nil {
		a.Error("%v", err)
		return nil
	}
	// The composer stays open until the server has the draft.
	s.autosave(a)
	a.Status("Postponing to %q...", drafts)
	return func() tea.Msg {
		ctx, cancel := ctxT()
		defer cancel()
		err := ac.Store.Append(ctx, drafts, raw, []mail.Flag{mail.FlagDraft, mail.FlagSeen}, time.Now())
		if err != nil && ac.Store.CreateFolder(ctx, drafts) == nil {
			err = ac.Store.Append(ctx, drafts, raw, []mail.Flag{mail.FlagDraft, mail.FlagSeen}, time.Now())
		}
		return postponedMsg{s: s, drafts: drafts, err: err}
	}
}

type editDoneMsg struct {
	screen *ComposeScreen
	path   string
	text   string
	err    error
}

func editorCommand(a *App) string {
	for _, e := range []string{a.cfg.General.Editor, os.Getenv("VISUAL"), os.Getenv("EDITOR")} {
		if e != "" {
			return e
		}
	}
	return "vi"
}

// altEdit edits the body with an external editor (pico's ^_).
func (s *ComposeScreen) altEdit(a *App) tea.Cmd {
	path, err := tmpFile("neopine-*.txt", []byte(s.body.Value()+"\n"))
	if err != nil {
		a.Error("%v", err)
		return nil
	}
	cmd := exec.Command("sh", "-c", editorCommand(a)+` "$1"`, "sh", path)
	return a.execTerm(cmd, func(err error) tea.Msg {
		data, rerr := os.ReadFile(path)
		if err == nil {
			err = rerr
		}
		return editDoneMsg{screen: s, path: path, text: string(data), err: err}
	})
}

// spell runs a spell checker over the body (pico's ^T).
func (s *ComposeScreen) spell(a *App) tea.Cmd {
	var checker string
	for _, c := range []string{"aspell", "hunspell", "ispell"} {
		if p, err := exec.LookPath(c); err == nil {
			checker = p
			break
		}
	}
	if checker == "" {
		a.Error("No spell checker found (aspell, hunspell or ispell)")
		return nil
	}
	path, err := tmpFile("neopine-*.txt", []byte(s.body.Value()+"\n"))
	if err != nil {
		a.Error("%v", err)
		return nil
	}
	args := []string{path}
	if strings.HasSuffix(checker, "aspell") {
		args = []string{"check", path}
	}
	cmd := exec.Command(checker, args...)
	return a.execTerm(cmd, func(err error) tea.Msg {
		data, rerr := os.ReadFile(path)
		if err == nil {
			err = rerr
		}
		return editDoneMsg{screen: s, path: path, text: string(data), err: err}
	})
}

func (s *ComposeScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	switch ev.Kind {
	case MouseWheelUp:
		if s.inBody() {
			s.body.Scroll(-3)
		}
	case MouseWheelDown:
		if s.inBody() {
			s.body.Scroll(3)
		}
	case MouseClick, MouseDouble:
		if i, ok := s.rows[ev.Y]; ok {
			s.focus = i
			if f := s.cur(); f != nil {
				f.edit.SetCursorX(ev.X - 10)
			}
			return nil
		}
		if ev.Y >= s.bodyY {
			s.focus = len(s.visible())
			s.body.Click(ev.X, ev.Y-s.bodyY)
		}
	}
	return nil
}

func (s *ComposeScreen) View(a *App, w, h int) []string {
	th := a.th
	out := []string{}
	s.rows = map[int]int{}
	const lw = 10 // "Subject : "
	for i, f := range s.visible() {
		label := fmt.Sprintf("%-8s: ", f.name)
		var value string
		cur := 0
		if f.kind == hdrAttach {
			var names []string
			for j, at := range s.attach {
				names = append(names, fmt.Sprintf("%d. %s (%s)", j+1, at.Name, humanSize(int64(len(at.Data)))))
			}
			value = msg.Truncate(th.T(strings.Join(names, "; ")), w-lw, th.Icons.More)
		} else {
			value, cur = f.edit.Render(th, w-lw)
		}
		s.rows[len(out)] = i
		if i == s.focus {
			s.curX, s.curY = lw+cur, len(out)
		}
		out = append(out, th.HeaderName.Render(label)+value)
	}
	sep := "----- Message Text -----"
	if s.sending {
		sep = "----- Sending... -----"
	}
	out = append(out, th.Rule.Render(sep))
	s.bodyY = len(out)
	bodyLines, cx, cy := s.body.Render(th, w-1, max(1, h-len(out)))
	out = append(out, bodyLines...)
	if s.inBody() {
		s.curX, s.curY = cx, s.bodyY+cy
	}
	return out
}

func (s *ComposeScreen) Cursor(a *App) (int, int, bool) {
	if a.prompt != nil {
		return 0, 0, false
	}
	return s.curX, s.curY, true
}

func (s *ComposeScreen) Help() string { return helpCompose }
