package ui

import (
	"context"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/backend/eml"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// Messages that are not in a mailbox: the message files (.eml) of the
// command line, and a message that is attached to another message. Both
// show in the normal message view, with their text, pictures, links and
// attachments.
//
// Their store (backend/eml) only reads, so the rules of a read-only
// account hold (readonly.go): nothing is deleted or moved, V copies the
// message to a folder of an account, R and F write with an account.
//
// The message files are an account for this run, first in the list; the
// config does not get it. An attached message has an account of its own
// that is in no list (Account.parent): only its viewer knows it.

// emlType is the type of these accounts. It is not a type of the config.
const emlType = "eml"

// isMessageFile tells whether a file name is that of a message file.
func isMessageFile(name string) bool {
	return strings.EqualFold(filepath.Ext(name), ".eml")
}

// isMessagePart tells whether a part of a message is a message: by its
// type, or by the name of its file (some programs attach a .eml file
// with a general type).
func isMessagePart(p *msg.Part) bool {
	if p == nil {
		return false
	}
	switch p.Type {
	case "message/rfc822", "message/global":
		return true
	}
	return isMessageFile(p.Name()) && !strings.HasPrefix(p.Type, "multipart/")
}

// attachedMessages are the parts of a message that are messages.
func attachedMessages(p *msg.Parsed) []*msg.Part {
	var out []*msg.Part
	for _, at := range p.Attachments {
		if isMessagePart(at) {
			out = append(out, at)
		}
	}
	return out
}

// fileAccount makes the account of the message files of the command
// line.
func (a *App) fileAccount(paths []string) *Account {
	name := "Message files"
	if len(paths) == 1 {
		name = strings.TrimSuffix(filepath.Base(paths[0]), filepath.Ext(paths[0]))
	}
	c := &config.Account{Name: name, Type: emlType, Path: paths[0]}
	c.ApplyPreset()
	return &Account{Cfg: c, Store: eml.Files(paths), files: len(paths), viewFirst: len(paths) == 1}
}

// kind names what a read-only account is, for the messages that say why
// a command does nothing.
func (ac *Account) kind() string {
	switch {
	case ac.parent != nil:
		return "an attached message"
	case ac.Cfg.Type == emlType:
		return plural2(ac.files, "a message file", "message files")
	}
	return "an Outlook data file"
}

// inConfig reports an account that the user can set up: not the message
// files of the command line.
func (ac *Account) inConfig() bool { return ac.Cfg.Type != emlType }

// writableFor is the account that takes mail in place of a read-only
// one: for an attached message the account of the message that holds
// it, else the first account that takes mail. nil when there is none.
func (a *App) writableFor(ac *Account) *Account {
	if ac != nil && ac.parent != nil && !ac.parent.readOnly() {
		return ac.parent
	}
	return a.writable()
}

// viewAttached shows a message that is a part of another message, in
// the message view. of is the account of the message that holds it.
func (a *App) viewAttached(p *msg.Part, of *Account) tea.Cmd {
	st := eml.Of(p.Body)
	state, err := st.Open(context.Background(), eml.Inbox)
	if err != nil {
		a.Error("%v", err)
		return nil
	}
	for of != nil && of.parent != nil {
		of = of.parent // a message in an attached message: the account of the first one
	}
	c := &config.Account{Name: firstNonEmpty(p.Name(), "attached message"), Type: emlType}
	c.ApplyPreset()
	ac := &Account{Cfg: c, Store: st, Connected: true, parent: of, files: 1}
	ac.Folders, _ = st.Folders(context.Background())
	f := NewFolder(ac, eml.Inbox, state, "")
	f.role = mail.RoleInbox
	f.cur = 0
	v := newViewer(f, state.UIDs[0])
	v.attached = true
	a.Push(v)
	return v.load(a)
}

// attachedKey handles the keys of the message view that do another
// thing for an attached message, or nothing. The message is in no
// folder: the commands for a message of a folder must not reach the
// folder that is open behind it.
func (s *ViewerScreen) attachedKey(a *App, k string) (handled bool) {
	switch k {
	case "<", ",", "esc":
		a.Pop() // back to the list of attachments
	case "n", "p", "left", "right":
		a.Status("An attached message has no next or previous message. < goes back")
	case "d", "delete", "u", "*", "ctrl+t", "alt+u", "x", spamKey, "z":
		a.Error("This is an attached message: the command is for a message of a folder. V copies it to a folder")
	default:
		return false
	}
	return true
}

// attachedKeys is the key menu of an attached message.
func attachedKeys(keys []Key) []Key {
	out := keys[:0:0]
	for _, k := range keys {
		switch k.Label {
		case "P", "N", "D", "U", "*", "^T", "Z", spamKey:
			continue
		case "<":
			k.Name = "Back"
		case "V":
			k.Name = "CopyTo"
		}
		out = append(out, k)
	}
	return out
}
