package ui

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"mime"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// A message being written is saved to a local file every few seconds,
// so a crash, a closed terminal or a lost connection does not lose it.
// The file goes when the message is sent or postponed. Like Pine, C then
// asks "Continue interrupted composition?". A cancelled message goes to
// dead.letter.

const autosaveEvery = 5 * time.Second

// Headers only in NeoPine's own copies (interrupted and postponed
// messages), never sent: Bcc, which Build leaves out, the message the
// draft answers or forwards, so that sending it later still flags it,
// and the line ends the editor made, so that the paragraphs still flow
// when the draft is opened again (Editor.FlowMark).
const (
	bccHeader   = "X-Neopine-Bcc"
	replyHeader = "X-Neopine-Reply"
	flowHeader  = "X-Neopine-Flow"
)

// localHeaders adds bccHeader and replyHeader to a draft.
func (s *ComposeScreen) localHeaders(d *msg.Draft) {
	h := map[string]string{}
	for k, v := range d.Headers {
		h[k] = v
	}
	if len(d.Bcc) > 0 {
		h[bccHeader] = mail.FormatList(d.Bcc)
	}
	if r := s.reply; r != nil && r.acct != nil && r.msgID != "" {
		kind := "answered"
		if r.forward {
			kind = "forwarded"
		}
		h[replyHeader] = mime.FormatMediaType(kind, map[string]string{
			"account": r.acct.Name(), "folder": r.folder,
			"uid": strconv.FormatUint(uint64(r.uid), 10), "msgid": r.msgID})
	}
	if mark := s.body.FlowMark(); mark != "" {
		h[flowHeader] = mark
	}
	d.Headers = h
}

// restoreFlow gives the composer that just opened the line ends the
// editor made before the message was saved (flowHeader).
func (a *App) restoreFlow(p *msg.Parsed) {
	if s, ok := a.top().(*ComposeScreen); ok {
		if mark, _ := p.Header.Text(flowHeader); mark != "" {
			s.body.SetFlowMark(mark)
		}
	}
}

// replyFrom reads replyHeader back; nil when there is none or its
// account is gone.
func (a *App) replyFrom(p *msg.Parsed) *replyInfo {
	v, _ := p.Header.Text(replyHeader)
	kind, params, err := mime.ParseMediaType(v)
	if err != nil {
		return nil
	}
	uid, err := strconv.ParseUint(params["uid"], 10, 32)
	if err != nil || uid == 0 || params["msgid"] == "" {
		return nil
	}
	for _, ac := range a.accounts {
		if ac.Name() == params["account"] {
			return &replyInfo{acct: ac, folder: params["folder"], uid: mail.UID(uid),
				msgID: params["msgid"], forward: kind == "forwarded", resumed: true}
		}
	}
	return nil
}

func interruptedDir() string { return filepath.Join(config.Dir(), "interrupted") }

// deadLetter is where the last cancelled message goes.
func deadLetter() string { return filepath.Join(config.Dir(), "dead.letter") }

func newSaveID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

func (s *ComposeScreen) savePath() string {
	return filepath.Join(interruptedDir(), s.saveID+".eml")
}

type autosaveMsg struct{ s *ComposeScreen }

func (s *ComposeScreen) autosaveTick(a *App) tea.Cmd {
	if a.noTimers {
		return nil
	}
	return tea.Tick(autosaveEvery, func(time.Time) tea.Msg { return autosaveMsg{s} })
}

// autosave writes the message when it changed since the last save.
func (s *ComposeScreen) autosave(a *App) {
	var key strings.Builder
	for _, f := range s.fields {
		key.WriteString(f.edit.Value() + "\x00")
	}
	key.WriteString(s.body.Value())
	fmt.Fprintf(&key, "\x00%d", len(s.attach))
	k := key.String()
	if k == s.saveKey {
		return
	}
	s.saveKey = k
	empty := s.body.Empty() && len(s.attach) == 0
	for _, f := range s.fields {
		if f.name != "From" && strings.TrimSpace(f.edit.Value()) != "" {
			empty = false
		}
	}
	if empty {
		return
	}
	d, _ := s.build(a)
	s.localHeaders(d)
	raw, err := d.Build()
	if err != nil {
		a.debugf("autosave: %v", err)
		return
	}
	if err := os.MkdirAll(interruptedDir(), 0o700); err != nil {
		a.debugf("autosave: %v", err)
		return
	}
	tmp := s.savePath() + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		a.debugf("autosave: %v", err)
		return
	}
	if err := os.Rename(tmp, s.savePath()); err != nil {
		a.debugf("autosave: %v", err)
	}
}

// dropSaved removes the local copy once the message is safe elsewhere.
func (s *ComposeScreen) dropSaved() {
	os.Remove(s.savePath())
	s.saveKey = ""
}

// toDeadLetter keeps a cancelled message in dead.letter.
func (s *ComposeScreen) toDeadLetter(a *App) {
	s.saveKey = ""
	s.autosave(a)
	if _, err := os.Stat(s.savePath()); err == nil {
		if err := os.Rename(s.savePath(), deadLetter()); err != nil {
			a.debugf("dead.letter: %v", err)
		}
	}
}

// interrupted lists the saved messages, newest first.
func interrupted() []string {
	list, _ := filepath.Glob(filepath.Join(interruptedDir(), "*.eml"))
	sort.Sort(sort.Reverse(sort.StringSlice(list)))
	return list
}

// composeNew is C: it offers an interrupted message first. A message
// that waits to be sent is not interrupted: U takes it back.
func (a *App) composeNew(d *msg.Draft) tea.Cmd {
	list := slices.DeleteFunc(interrupted(), a.outboxCopy)
	if len(list) == 0 {
		return a.Compose(d, nil)
	}
	q := "Continue interrupted composition (answering \"n\" won't erase it)?"
	if len(list) > 1 {
		q = fmt.Sprintf("Continue the newest of %d interrupted compositions (\"n\" won't erase them)?", len(list))
	}
	a.Choose(q, []Key{K("Y", "Yes"), K("N", "No")}, func(a *App, k string) tea.Cmd {
		if k != "y" {
			return a.Compose(d, nil)
		}
		cmd := a.resumeInterrupted(list[0])
		if s, ok := a.top().(*ComposeScreen); ok && len(d.Attachments) > 0 {
			// The files that started this message go with the old one.
			s.attach = append(s.attach, d.Attachments...)
		}
		return cmd
	})
	a.prompt.Default = "y"
	return nil
}

func (a *App) resumeInterrupted(path string) tea.Cmd {
	raw, err := os.ReadFile(path)
	if err != nil {
		a.Error("%v", err)
		return nil
	}
	p, err := msg.Parse(raw, msg.Options{})
	if err != nil {
		a.Error("Reading %s: %v", path, err)
		return nil
	}
	cmd := a.Compose(draftFrom(p), a.replyFrom(p))
	a.restoreFlow(p)
	if s, ok := a.top().(*ComposeScreen); ok {
		s.saveID = strings.TrimSuffix(filepath.Base(path), ".eml")
		s.saveKey = ""
	}
	return cmd
}

// draftFrom turns a parsed message back into a draft to edit.
func draftFrom(p *msg.Parsed) *msg.Draft {
	d := &msg.Draft{To: p.To, Cc: p.Cc, Subject: p.Subject, Body: p.PlainBody(), InReplyTo: p.InReplyTo, References: p.References}
	if len(p.From) > 0 {
		d.From = p.From[0]
	}
	if bcc, _ := p.Header.Text(bccHeader); bcc != "" {
		d.Bcc = parseAddrs(bcc)
	}
	for _, at := range p.Attachments {
		d.Attachments = append(d.Attachments, msg.Attachment{Name: at.Name(), Type: at.Type, Data: at.Body})
	}
	return d
}
