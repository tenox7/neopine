// Package imap is the IMAP mail store. It registers the "imap" account type
// (also used by the gmail, outlook, fastmail and icloud presets).
package imap

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"golang.org/x/text/unicode/norm"
	"io"
	"mime"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/emersion/go-message/charset"
	"github.com/emersion/go-sasl"
	"github.com/tenox7/neopine/third_party/go-imap"
	"github.com/tenox7/neopine/third_party/go-imap/imapclient"

	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

func init() {
	backend.RegisterStore("imap", New)
}

const dialTimeout = 30 * time.Second

// Store is an IMAP session. One connection serves every call, one at a time;
// Watch opens a second one for IDLE.
type Store struct {
	acct *config.Account
	env  backend.Env

	mu       sync.Mutex
	c        *imapclient.Client
	selected string            // folder selected on c, "" when none
	uv       map[string]uint32 // UIDVALIDITY of each folder at its last Open

	ns atomic.Pointer[namespace]
	// statusSize: the server of the last connect has STATUS=SIZE.
	// sizeRefused: it said so and then did not know the command.
	statusSize  atomic.Bool
	sizeRefused atomic.Bool
	// examine: folders open read-only (EXAMINE, mail.Examiner).
	examine atomic.Bool
}

// Examine makes the store open every folder read-only (mail.Examiner).
func (s *Store) Examine() { s.examine.Store(true) }

// namespace is the server's personal namespace (RFC 2342). Some servers
// (Courier; Cyrus with altnamespace off) keep every folder under "INBOX."
// and refuse others. NeoPine shows names without that prefix and adds it
// back in every command, so "Sent" is "INBOX.Sent" on the server.
type namespace struct {
	prefix  string          // "INBOX." or ""
	other   []string        // prefixes of shared namespaces: left as they are
	outside map[string]bool // listed folders without the prefix: left as they are
}

// learnNamespace asks the server for its namespaces, after a connect.
func (s *Store) learnNamespace(c *imapclient.Client) {
	ns := &namespace{}
	if old := s.ns.Load(); old != nil {
		ns.outside = old.outside
	}
	caps := c.Caps()
	if caps.Has(imap.CapNamespace) || caps.Has(imap.CapIMAP4rev2) {
		if d, err := c.Namespace().Wait(); err == nil && d != nil {
			if len(d.Personal) > 0 {
				ns.prefix = d.Personal[0].Prefix
			}
			for _, o := range append(d.Other, d.Shared...) {
				if o.Prefix != "" {
					ns.other = append(ns.other, o.Prefix)
				}
			}
		}
	}
	s.ns.Store(ns)
}

// short is the name NeoPine shows for a server folder name.
func (s *Store) short(name string) string {
	ns := s.ns.Load()
	if ns == nil || ns.prefix == "" || len(name) <= len(ns.prefix) || !strings.HasPrefix(name, ns.prefix) {
		return name
	}
	if rest := name[len(ns.prefix):]; !strings.EqualFold(rest, "INBOX") {
		return rest
	}
	return name
}

// full is the server folder name for a name NeoPine shows (or the user typed).
func (s *Store) full(name string) string {
	ns := s.ns.Load()
	if ns == nil || ns.prefix == "" || name == "" || strings.EqualFold(name, "INBOX") ||
		strings.HasPrefix(name, ns.prefix) || ns.outside[name] {
		return name
	}
	for _, o := range ns.other {
		if strings.HasPrefix(name, o) {
			return name
		}
	}
	return ns.prefix + name
}

var (
	_ mail.Store       = (*Store)(nil)
	_ mail.Watcher     = (*Store)(nil)
	_ mail.FolderSizer = (*Store)(nil)
)

// New makes an IMAP store for the account. It does not connect.
func New(acct *config.Account, env backend.Env) (mail.Store, error) {
	if acct.IMAP == "" {
		return nil, fmt.Errorf("account %q: imap server not set", acct.Name)
	}
	return &Store{acct: acct, env: env}, nil
}

// Connect opens the session, replacing a broken one.
func (s *Store) Connect(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dropLocked()
	_, err := s.connLocked(ctx)
	return err
}

// Close logs out.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.c == nil {
		return nil
	}
	_ = s.c.Logout().Wait()
	err := s.c.Close()
	s.c, s.selected = nil, ""
	return err
}

func (s *Store) dropLocked() {
	if s.c != nil {
		_ = s.c.Close()
	}
	s.c, s.selected = nil, ""
}

func (s *Store) connLocked(ctx context.Context) (*imapclient.Client, error) {
	if s.c != nil {
		select {
		case <-s.c.Closed():
			s.c, s.selected = nil, ""
		default:
			return s.c, nil
		}
	}
	c, err := dial(ctx, s.acct, s.env, nil)
	if err != nil {
		return nil, err
	}
	s.c = c
	s.statusSize.Store(c.Caps().Has(imap.CapStatusSize))
	s.learnNamespace(c)
	return c, nil
}

// do runs fn on the connection with folder selected (none when folder is
// ""). On a broken connection it reconnects and tries once more. Cancelling
// ctx closes the connection, which aborts the command in flight.
func (s *Store) do(ctx context.Context, folder string, fn func(c *imapclient.Client) error) error {
	return s.doSel(ctx, folder, false, fn)
}

// doSel is do; with fresh it selects folder again even when it is
// selected, so a new UIDVALIDITY shows (some servers, Courier, do not tell
// a session that another one deleted its folder and made it again).
func (s *Store) doSel(ctx context.Context, folder string, fresh bool, fn func(c *imapclient.Client) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fresh {
		s.selected = ""
	}
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		c, err := s.connLocked(ctx)
		if err != nil {
			return err
		}
		stop := context.AfterFunc(ctx, func() { c.Close() })
		err = s.selectLocked(ctx, c, folder)
		if err == nil {
			err = fn(c)
		}
		stop()
		if ctx.Err() != nil {
			s.dropLocked()
			return ctx.Err()
		}
		if err == nil || attempt > 0 || !connBroken(c, err) {
			return err
		}
		s.dropLocked()
	}
}

// selectLocked selects folder. When the folder has a new UIDVALIDITY since
// its last Open (another program deleted it and made it again), the UIDs
// of the caller name other messages: it fails with mail.ErrFolderChanged
// until Open is called again.
//
// A caller whose UIDs are older than the last Open (a move that waited)
// gives their UIDVALIDITY in ctx (mail.WithUIDValidity): it must be the
// one of the last Open and the one the server has now.
func (s *Store) selectLocked(ctx context.Context, c *imapclient.Client, folder string) error {
	if folder == "" {
		return nil
	}
	asked := mail.UIDValidityOf(ctx)
	if have, ok := s.uv[folder]; ok && asked != 0 && asked != have {
		return fmt.Errorf("%s: %w", folder, mail.ErrFolderChanged)
	}
	if folder == s.selected {
		return nil
	}
	s.selected = ""
	data, err := c.Select(s.full(folder), &imap.SelectOptions{ReadOnly: s.examine.Load()}).Wait()
	if err != nil {
		return err
	}
	if want, ok := s.uv[folder]; ok && data.UIDValidity != want {
		return fmt.Errorf("%s: %w", folder, mail.ErrFolderChanged)
	}
	if asked != 0 && data.UIDValidity != asked {
		return fmt.Errorf("%s: %w", folder, mail.ErrFolderChanged)
	}
	s.selected = folder
	return nil
}

// connBroken tells transport failures, worth a reconnect, from IMAP NO/BAD
// replies.
func connBroken(c *imapclient.Client, err error) bool {
	var ierr *imap.Error
	if errors.As(err, &ierr) {
		return false
	}
	select {
	case <-c.Closed():
		return true
	default:
	}
	var nerr net.Error
	return errors.As(err, &nerr) || errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, net.ErrClosed)
}

// Folders lists every folder, with counts when the server returns them
// cheaply (LIST-STATUS).
func (s *Store) Folders(ctx context.Context) ([]mail.Folder, error) {
	var list []*imap.ListData
	err := s.do(ctx, "", func(c *imapclient.Client) error {
		opts := &imap.ListOptions{}
		caps := c.Caps()
		if caps.Has(imap.CapSpecialUse) {
			opts.ReturnSpecialUse = true
		}
		if caps.Has(imap.CapListStatus) || caps.Has(imap.CapIMAP4rev2) {
			opts.ReturnStatus = &imap.StatusOptions{NumMessages: true, NumUnseen: true}
		}
		var err error
		list, err = c.List("", "*", opts).Collect()
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]mail.Folder, 0, len(list))
	if ns := s.ns.Load(); ns != nil && ns.prefix != "" {
		n := *ns
		n.outside = map[string]bool{}
		for _, ld := range list {
			if !strings.HasPrefix(ld.Mailbox, ns.prefix) {
				n.outside[ld.Mailbox] = true
			}
		}
		s.ns.Store(&n)
	}
	for _, ld := range list {
		if slices.Contains(ld.Attrs, imap.MailboxAttrNonExistent) {
			continue
		}
		r, sure := role(ld)
		f := mail.Folder{
			Name:     s.short(ld.Mailbox),
			NoSelect: slices.Contains(ld.Attrs, imap.MailboxAttrNoSelect),
			Role:     r,
			RoleSure: sure,
			Messages: -1,
			Unseen:   -1,
		}
		if ld.Delim != 0 {
			f.Delim = string(ld.Delim)
		}
		if st := ld.Status; st != nil {
			if st.NumMessages != nil {
				f.Messages = int(*st.NumMessages)
			}
			if st.NumUnseen != nil {
				f.Unseen = int(*st.NumUnseen)
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// role maps special-use attributes (RFC 6154, and Gmail's old XLIST
// names), then common names, to a folder role. sure is true when the
// server said it.
func role(ld *imap.ListData) (r mail.Role, sure bool) {
	for _, a := range ld.Attrs {
		switch imap.MailboxAttr(strings.ToLower(string(a))) {
		case "\\sent":
			return mail.RoleSent, true
		case "\\drafts":
			return mail.RoleDrafts, true
		case "\\trash":
			return mail.RoleTrash, true
		case "\\junk", "\\spam":
			return mail.RoleJunk, true
		case "\\archive":
			return mail.RoleArchive, true
		case "\\all", "\\allmail":
			return mail.RoleAll, true
		case "\\flagged", "\\starred":
			return mail.RoleFlagged, true
		}
	}
	if strings.EqualFold(ld.Mailbox, "INBOX") {
		return mail.RoleInbox, true
	}
	leaf := ld.Mailbox
	if ld.Delim != 0 {
		if i := strings.LastIndex(leaf, string(ld.Delim)); i >= 0 {
			leaf = leaf[i+1:]
		}
	}
	return mail.GuessRole(leaf), false
}

// Status returns the counts of one folder.
func (s *Store) Status(ctx context.Context, folder string) (mail.Folder, error) {
	f := mail.Folder{Name: folder, Messages: -1, Unseen: -1}
	err := s.do(ctx, "", func(c *imapclient.Client) error {
		if folder != "" && folder == s.selected {
			return selectedStatus(c, &f)
		}
		st, err := c.Status(s.full(folder), &imap.StatusOptions{NumMessages: true, NumUnseen: true, UIDNext: true}).Wait()
		if err != nil {
			return err
		}
		f.UIDNext = uint32(st.UIDNext)
		if st.NumMessages != nil {
			f.Messages = int(*st.NumMessages)
		}
		if st.NumUnseen != nil {
			f.Unseen = int(*st.NumUnseen)
		}
		return nil
	})
	return f, err
}

// QuickSize tells whether the server gives the size of a folder in one
// answer (STATUS=SIZE, RFC 8438). It is known after the connect.
func (s *Store) QuickSize() bool { return s.statusSize.Load() && !s.sizeRefused.Load() }

// FolderSize returns the bytes of all messages of a folder: from STATUS
// when the server has STATUS=SIZE, else the sum of the sizes of the
// messages (the folder is selected for that, and one line comes for
// each message).
func (s *Store) FolderSize(ctx context.Context, folder string) (int64, error) {
	var size int64
	known := false
	err := s.do(ctx, "", func(c *imapclient.Client) error {
		known = false
		if !c.Caps().Has(imap.CapStatusSize) || s.sizeRefused.Load() {
			return nil
		}
		st, err := c.Status(s.full(folder), &imap.StatusOptions{Size: true}).Wait()
		var refused *imap.Error
		if errors.As(err, &refused) {
			// The server refused: STATUS for the selected folder (UW),
			// or a folder that is not there. Count: that says which.
			if refused.Type == imap.StatusResponseTypeBad {
				s.sizeRefused.Store(true) // it does not know SIZE: do not ask again
			}
			return nil
		}
		if err != nil {
			return err
		}
		if st.Size != nil {
			size, known = *st.Size, true
		}
		return nil
	})
	if err != nil || known {
		return size, err
	}
	err = s.do(ctx, folder, func(c *imapclient.Client) error {
		size = 0
		// The count of a folder that was selected before may be old.
		if err := c.Noop().Wait(); err != nil {
			return err
		}
		if mb := c.Mailbox(); mb == nil || mb.NumMessages == 0 {
			return nil
		}
		var all imap.SeqSet
		all.AddRange(1, 0) // 1:*
		cmd := c.Fetch(all, &imap.FetchOptions{RFC822Size: true})
		for m := cmd.Next(); m != nil; m = cmd.Next() {
			for it := m.Next(); it != nil; it = m.Next() {
				if sz, ok := it.(imapclient.FetchItemDataRFC822Size); ok {
					size += sz.Size
				}
			}
		}
		return cmd.Close()
	})
	return size, err
}

// selectedStatus counts the selected folder. RFC 3501 says a client should
// not send STATUS for it, and UW imapd refuses ("CLIENT BUG DETECTED"):
// NOOP brings the count up to date, SEARCH counts the unseen, and the
// newest UID + 1 stands for UIDNEXT.
func selectedStatus(c *imapclient.Client, f *mail.Folder) error {
	if err := c.Noop().Wait(); err != nil {
		return err
	}
	mb := c.Mailbox()
	if mb == nil {
		return errors.New("no folder selected")
	}
	f.Messages = int(mb.NumMessages)
	caps := c.Caps()
	opts := &imap.SearchOptions{}
	esearch := caps.Has(imap.CapESearch) || caps.Has(imap.CapIMAP4rev2)
	if esearch {
		opts.ReturnCount = true
	}
	res, err := c.UIDSearch(&imap.SearchCriteria{NotFlag: []imap.Flag{imap.FlagSeen}}, opts).Wait()
	if err != nil {
		return err
	}
	if esearch {
		f.Unseen = int(res.Count)
	} else {
		f.Unseen = len(res.AllUIDs())
	}
	if mb.NumMessages == 0 {
		return nil
	}
	var last imap.SeqSet
	last.AddNum(0) // "*", the newest message
	msgs, err := c.Fetch(last, &imap.FetchOptions{UID: true}).Collect()
	if err != nil {
		return err
	}
	if len(msgs) > 0 {
		f.UIDNext = uint32(msgs[0].UID) + 1
	}
	return nil
}

// Open selects the folder (again, to see new mail) and returns every UID
// with its flags, in arrival order.
func (s *Store) Open(ctx context.Context, folder string) (*mail.FolderState, error) {
	st := &mail.FolderState{Name: folder, Flags: map[mail.UID]mail.Flags{}}
	err := s.do(ctx, "", func(c *imapclient.Client) error {
		s.selected = ""
		data, err := c.Select(s.full(folder), &imap.SelectOptions{ReadOnly: s.examine.Load()}).Wait()
		if err != nil {
			return err
		}
		s.selected = folder
		st.UIDValidity = data.UIDValidity
		if s.uv == nil {
			s.uv = map[string]uint32{}
		}
		s.uv[folder] = data.UIDValidity
		if mb := c.Mailbox(); mb != nil {
			st.ReadOnly = mb.ReadOnly
		}
		if data.NumMessages == 0 {
			return nil
		}
		var all imap.SeqSet
		all.AddRange(1, 0) // 1:*
		msgs, err := c.Fetch(all, &imap.FetchOptions{UID: true, Flags: true}).Collect()
		if err != nil {
			return err
		}
		slices.SortFunc(msgs, func(a, b *imapclient.FetchMessageBuffer) int {
			return int(a.SeqNum) - int(b.SeqNum)
		})
		st.UIDs = make([]mail.UID, 0, len(msgs))
		for _, m := range msgs {
			uid := mail.UID(m.UID)
			st.UIDs = append(st.UIDs, uid)
			st.Flags[uid] = flags(m.Flags)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return st, nil
}

// envelopeItems are the FETCH items an index line needs.
var envelopeItems = imap.FetchOptions{
	UID:           true,
	Envelope:      true,
	Flags:         true,
	RFC822Size:    true,
	InternalDate:  true,
	BodyStructure: &imap.FetchItemBodyStructure{Extended: true},
}

// Envelopes fetches index data, returned in the order of uids. Messages that
// no longer exist are left out.
func (s *Store) Envelopes(ctx context.Context, folder string, uids []mail.UID) ([]*mail.Envelope, error) {
	if len(uids) == 0 {
		return nil, nil
	}
	byUID := map[mail.UID]*mail.Envelope{}
	err := s.do(ctx, folder, func(c *imapclient.Client) error {
		opts := envelopeItems
		msgs, err := c.Fetch(uidSet(uids), &opts).Collect()
		if err != nil {
			return err
		}
		for _, m := range msgs {
			e := envelope(m)
			byUID[e.UID] = e
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := make([]*mail.Envelope, 0, len(uids))
	for _, u := range uids {
		if e := byUID[u]; e != nil {
			out = append(out, e)
		}
	}
	return out, nil
}

// Fetch returns the whole message without setting \Seen.
func (s *Store) Fetch(ctx context.Context, folder string, uid mail.UID) (*mail.Message, error) {
	section := &imap.FetchItemBodySection{Peek: true}
	var msg *mail.Message
	err := s.do(ctx, folder, func(c *imapclient.Client) error {
		opts := envelopeItems
		opts.BodySection = []*imap.FetchItemBodySection{section}
		msgs, err := c.Fetch(uidSet([]mail.UID{uid}), &opts).Collect()
		if err != nil {
			return err
		}
		if len(msgs) == 0 {
			return fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
		}
		msg = &mail.Message{Envelope: envelope(msgs[0]), Raw: msgs[0].FindBodySection(section)}
		return nil
	})
	return msg, err
}

// SetFlags adds or removes flags.
func (s *Store) SetFlags(ctx context.Context, folder string, uids []mail.UID, fl []mail.Flag, add bool) error {
	if len(uids) == 0 || len(fl) == 0 {
		return nil
	}
	op := imap.StoreFlagsDel
	if add {
		op = imap.StoreFlagsAdd
	}
	// A \Deleted mark selects again first, as Expunge: it must go on the
	// message the user saw, not on a new one with the same UID.
	fresh := add && slices.Contains(fl, mail.FlagDeleted)
	return s.doSel(ctx, folder, fresh, func(c *imapclient.Client) error {
		return c.Store(uidSet(uids), &imap.StoreFlags{Op: op, Silent: true, Flags: imapFlags(fl)}, nil).Close()
	})
}

// Copy copies messages to dest.
func (s *Store) Copy(ctx context.Context, folder string, uids []mail.UID, dest string) error {
	return s.do(ctx, folder, func(c *imapclient.Client) error {
		_, err := c.Copy(uidSet(uids), s.full(dest)).Wait()
		return err
	})
}

// Move moves messages to dest (COPY, STORE \Deleted, EXPUNGE when the
// server lacks MOVE).
func (s *Store) Move(ctx context.Context, folder string, uids []mail.UID, dest string) error {
	// Select again first (see Expunge).
	return s.doSel(ctx, folder, true, func(c *imapclient.Client) error {
		set := uidSet(uids)
		caps := c.Caps()
		if caps.Has(imap.CapMove) || caps.Has(imap.CapIMAP4rev2) {
			_, err := c.Move(set, s.full(dest)).Wait()
			return err
		}
		// No MOVE: copy, and only when the copy is done, flag the
		// originals. imapclient's own fallback sends all three commands
		// at once (so a failed COPY still expunges) and uses a plain
		// EXPUNGE, which also removes what other programs flagged.
		if _, err := c.Copy(set, s.full(dest)).Wait(); err != nil {
			return err
		}
		if err := c.Store(set, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close(); err != nil {
			return err
		}
		if !canUIDExpunge(caps) {
			return mail.ErrLeftDeleted
		}
		return c.UIDExpunge(set).Close()
	})
}

func canUIDExpunge(caps imap.CapSet) bool {
	return caps.Has(imap.CapUIDPlus) || caps.Has(imap.CapIMAP4rev2)
}

// Expunge removes the given \Deleted messages (UID EXPUNGE, from UIDPLUS).
// Without UIDPLUS it can only expunge everything, so it does that only
// when uids is nil.
func (s *Store) Expunge(ctx context.Context, folder string, uids []mail.UID) error {
	// Select again first: the UIDs must still name the messages the user
	// saw (selectLocked checks UIDVALIDITY).
	return s.doSel(ctx, folder, true, func(c *imapclient.Client) error {
		if uids == nil {
			return c.Expunge().Close()
		}
		if len(uids) == 0 {
			return nil
		}
		if !canUIDExpunge(c.Caps()) {
			return mail.ErrExpungeAll
		}
		return c.UIDExpunge(uidSet(uids)).Close()
	})
}

// ExpungeAllOnly tells whether Expunge can only remove every \Deleted
// message (no UIDPLUS).
func (s *Store) ExpungeAllOnly(ctx context.Context) (bool, error) {
	var all bool
	err := s.do(ctx, "", func(c *imapclient.Client) error {
		all = !canUIDExpunge(c.Caps())
		return nil
	})
	return all, err
}

// Append stores a message in folder.
func (s *Store) Append(ctx context.Context, folder string, raw []byte, fl []mail.Flag, date time.Time) error {
	return s.do(ctx, "", func(c *imapclient.Client) error {
		cmd := c.Append(s.full(folder), int64(len(raw)), &imap.AppendOptions{Flags: imapFlags(fl), Time: date})
		if _, err := cmd.Write(raw); err != nil {
			cmd.Close()
			return err
		}
		if err := cmd.Close(); err != nil {
			return err
		}
		_, err := cmd.Wait()
		return err
	})
}

// Search runs UID SEARCH on the server.
func (s *Store) Search(ctx context.Context, folder string, q mail.Query) ([]mail.UID, error) {
	crit := &imap.SearchCriteria{Since: q.Since, Before: q.Before}
	if q.Text != "" {
		crit.Text = []string{q.Text}
	}
	if q.Body != "" {
		crit.Body = []string{q.Body}
	}
	for _, h := range []struct{ key, val string }{{"From", q.From}, {"To", q.To}, {"Subject", q.Subject}} {
		if h.val != "" {
			crit.Header = append(crit.Header, imap.SearchCriteriaHeaderField{Key: h.key, Value: h.val})
		}
	}
	if q.Unseen {
		crit.NotFlag = append(crit.NotFlag, imap.FlagSeen)
	}
	if q.Flagged {
		crit.Flag = append(crit.Flag, imap.FlagFlagged)
	}
	if q.Deleted {
		crit.Flag = append(crit.Flag, imap.FlagDeleted)
	}
	var out []mail.UID
	err := s.do(ctx, folder, func(c *imapclient.Client) error {
		data, err := c.UIDSearch(crit, nil).Wait()
		if err != nil {
			return err
		}
		for _, u := range data.AllUIDs() {
			out = append(out, mail.UID(u))
		}
		return nil
	})
	return out, err
}

// CreateFolder makes a folder.
func (s *Store) CreateFolder(ctx context.Context, name string) error {
	tries := 0
	return s.do(ctx, "", func(c *imapclient.Client) error {
		tries++
		err := c.Create(s.full(name), nil).Wait()
		if err != nil && tries > 1 && s.exists(c, name) {
			return nil // the first try worked; its reply was lost
		}
		return err
	})
}

// exists tells whether the server lists folder name (after a retry: did
// the first try work?).
func (s *Store) exists(c *imapclient.Client, name string) bool {
	full := s.full(name)
	list, err := c.List("", full, nil).Collect()
	if err != nil {
		return false
	}
	// % and * in a name are wildcards to LIST: compare the names.
	for _, d := range list {
		if d.Mailbox == full || norm.NFC.String(d.Mailbox) == norm.NFC.String(full) {
			return true
		}
	}
	return false
}

// DeleteFolder removes a folder.
func (s *Store) DeleteFolder(ctx context.Context, name string) error {
	tries := 0
	return s.do(ctx, "", func(c *imapclient.Client) error {
		if err := s.leave(c, name); err != nil {
			return err
		}
		delete(s.uv, name)
		tries++
		err := c.Delete(s.full(name)).Wait()
		if err != nil && tries > 1 && !s.exists(c, name) {
			return nil // the first try worked; its reply was lost
		}
		return err
	})
}

// leave makes sure folder is not selected: UW imapd refuses to delete or
// rename the selected folder. An unknown selection ("") may be folder too.
// It never sends CLOSE (that expunges): UNSELECT, else EXAMINE INBOX.
func (s *Store) leave(c *imapclient.Client, folder string) error {
	if s.selected != folder && s.selected != "" {
		return nil
	}
	s.selected = ""
	if c.Caps().Has(imap.CapUnselect) {
		_ = c.Unselect().Wait() // BAD when nothing is selected: fine
		return nil
	}
	if strings.EqualFold(folder, "INBOX") {
		return nil
	}
	_, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait()
	return err
}

// RenameFolder renames a folder.
func (s *Store) RenameFolder(ctx context.Context, from, to string) error {
	tries := 0
	return s.do(ctx, "", func(c *imapclient.Client) error {
		if err := s.leave(c, from); err != nil {
			return err
		}
		delete(s.uv, from)
		delete(s.uv, to)
		tries++
		err := c.Rename(s.full(from), s.full(to), nil).Wait()
		if err != nil && tries > 1 && !s.exists(c, from) && s.exists(c, to) {
			return nil // the first try worked; its reply was lost
		}
		return err
	})
}

// Watch calls changed whenever folder may have changed. It uses IDLE on a
// second connection when the server has it, else polls with NOOP. It
// reconnects after errors and returns when ctx is done, or at once on an
// authentication problem the user must fix.
func (s *Store) Watch(ctx context.Context, folder string, changed func()) error {
	backoff := 5 * time.Second
	for {
		err := s.watchOnce(ctx, folder, changed)
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, auth.ErrNeedPassword) || errors.Is(err, auth.ErrNeedLogin) {
			return err
		}
		if s.env.Debug != nil {
			s.env.Debug("imap watch %s: %v; retry in %v", folder, err, backoff)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, 2*time.Minute)
	}
}

func (s *Store) watchOnce(ctx context.Context, folder string, changed func()) error {
	handler := &imapclient.UnilateralDataHandler{
		Expunge: func(uint32) { changed() },
		Mailbox: func(d *imapclient.UnilateralDataMailbox) {
			if d.NumMessages != nil {
				changed()
			}
		},
		Fetch: func(m *imapclient.FetchMessageData) {
			_, _ = m.Collect() // the reader waits until the items are consumed
			changed()
		},
	}
	c, err := dial(ctx, s.acct, s.env, handler)
	if err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	if _, err := c.Select(s.full(folder), &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		return err
	}
	if !c.Caps().Has(imap.CapIdle) {
		t := time.NewTicker(60 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-c.Closed():
				return errors.New("connection closed")
			case <-t.C:
				if err := c.Noop().Wait(); err != nil {
					return err
				}
			}
		}
	}
	idle, err := c.Idle() // restarts itself before servers time it out
	if err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		_ = idle.Close()
		return ctx.Err()
	case <-c.Closed():
		return errors.New("connection closed")
	}
}

// dial connects, authenticates and returns a ready client.
func dial(ctx context.Context, acct *config.Account, env backend.Env, handler *imapclient.UnilateralDataHandler) (*imapclient.Client, error) {
	host, port, err := net.SplitHostPort(acct.IMAP)
	if err != nil {
		return nil, fmt.Errorf("account %q: imap %q: %w", acct.Name, acct.IMAP, err)
	}
	mode := acct.IMAPTLS
	if mode == "" {
		mode = "tls"
		if port == "143" {
			mode = "starttls"
		}
	}
	tlsConf := &tls.Config{ServerName: host, InsecureSkipVerify: acct.Insecure}
	var dw *debugWriter
	opts := &imapclient.Options{
		TLSConfig:             tlsConf,
		WordDecoder:           &mime.WordDecoder{CharsetReader: charset.Reader},
		UnilateralDataHandler: handler,
	}
	if env.Debug != nil {
		dw = &debugWriter{debug: env.Debug, prefix: "imap " + acct.Name + ": "}
		opts.DebugWriter = dw
	}

	d := &net.Dialer{Timeout: dialTimeout}
	var conn net.Conn
	switch mode {
	case "tls":
		td := &tls.Dialer{NetDialer: d, Config: tlsConf}
		conn, err = td.DialContext(ctx, "tcp", acct.IMAP)
	case "starttls", "none":
		conn, err = d.DialContext(ctx, "tcp", acct.IMAP)
	default:
		return nil, fmt.Errorf("account %q: imap_tls %q: want tls, starttls or none", acct.Name, mode)
	}
	if err != nil {
		return nil, err
	}

	var c *imapclient.Client
	if mode == "starttls" {
		c, err = imapclient.NewStartTLS(conn, opts)
		if err != nil {
			return nil, err
		}
	} else {
		c = imapclient.New(conn, opts)
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	if err := c.WaitGreeting(); err != nil {
		c.Close()
		return nil, err
	}
	if c.State() == imap.ConnStateAuthenticated { // PREAUTH
		return c, nil
	}
	if dw != nil {
		dw.mute.Store(true) // keep secrets out of the trace
		defer dw.mute.Store(false)
	}
	if err := authenticate(c, acct, env); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func authenticate(c *imapclient.Client, acct *config.Account, env backend.Env) error {
	if acct.Auth != "oauth2" {
		pw, err := env.Credentials.Password(acct)
		if err != nil {
			return err
		}
		if err := c.Login(acct.Username, pw).Wait(); err != nil {
			return fmt.Errorf("account %q: login: %w", acct.Name, err)
		}
		return nil
	}
	tok, err := env.Credentials.Token(acct)
	if err != nil {
		return err
	}
	var sc sasl.Client
	caps := c.Caps()
	if caps.Has(imap.AuthCap("XOAUTH2")) || !caps.Has(imap.AuthCap(sasl.OAuthBearer)) {
		sc = auth.NewXOAuth2Client(acct.Username, tok)
	} else {
		sc = sasl.NewOAuthBearerClient(&sasl.OAuthBearerOptions{Username: acct.Username, Token: tok})
	}
	if err := c.Authenticate(sc); err != nil {
		return fmt.Errorf("account %q: oauth2 login: %w", acct.Name, err)
	}
	return nil
}

// debugWriter forwards protocol traces to env.Debug.
type debugWriter struct {
	debug  func(format string, args ...any)
	prefix string
	mute   atomic.Bool
}

func (w *debugWriter) Write(p []byte) (int, error) {
	if w.mute.Load() {
		w.debug("%s<authentication hidden>", w.prefix)
		return len(p), nil
	}
	w.debug("%s%s", w.prefix, bytes.TrimRight(p, "\r\n"))
	return len(p), nil
}

// envelope converts FETCH data to a mail.Envelope.
func envelope(m *imapclient.FetchMessageBuffer) *mail.Envelope {
	e := &mail.Envelope{
		UID:   mail.UID(m.UID),
		Flags: flags(m.Flags),
		Size:  m.RFC822Size,
		Date:  m.InternalDate,
	}
	if env := m.Envelope; env != nil {
		if !env.Date.IsZero() {
			e.Date = env.Date
		}
		e.Subject = env.Subject
		e.From = addrs(env.From)
		e.To = addrs(env.To)
		e.Cc = addrs(env.Cc)
		e.ReplyTo = addrs(env.ReplyTo)
		if env.MessageID != "" {
			e.MessageID = "<" + env.MessageID + ">"
		}
		if len(env.InReplyTo) > 0 {
			e.InReplyTo = "<" + env.InReplyTo[0] + ">"
		}
	}
	if m.BodyStructure != nil {
		e.Attachment = hasAttachment(m.BodyStructure)
	}
	return e
}

func hasAttachment(bs imap.BodyStructure) bool {
	found := false
	bs.Walk(func(_ []int, part imap.BodyStructure) bool {
		sp, ok := part.(*imap.BodyStructureSinglePart)
		if !ok {
			return !found
		}
		if d := sp.Disposition(); d != nil && strings.EqualFold(d.Value, "attachment") {
			found = true
		} else if !strings.EqualFold(sp.Type, "text") && sp.Filename() != "" {
			found = true
		}
		return !found
	})
	return found
}

func addrs(list []imap.Address) []mail.Address {
	var out []mail.Address
	for _, a := range list {
		if a.IsGroupStart() || a.IsGroupEnd() {
			continue
		}
		out = append(out, mail.Address{Name: a.Name, Email: a.Addr()})
	}
	return out
}

// systemFlags maps IMAP system flags, which are case-insensitive, to
// their canonical spelling.
var systemFlags = map[string]mail.Flag{}

func init() {
	for _, f := range []mail.Flag{mail.FlagSeen, mail.FlagAnswered, mail.FlagFlagged, mail.FlagDeleted, mail.FlagDraft, mail.FlagForwarded} {
		systemFlags[strings.ToLower(string(f))] = f
	}
}

func flags(list []imap.Flag) mail.Flags {
	fs := make(mail.Flags, len(list))
	for _, f := range list {
		if c, ok := systemFlags[strings.ToLower(string(f))]; ok {
			fs[c] = true
			continue
		}
		fs[mail.Flag(f)] = true
	}
	return fs
}

func imapFlags(list []mail.Flag) []imap.Flag {
	out := make([]imap.Flag, len(list))
	for i, f := range list {
		out[i] = imap.Flag(f)
	}
	return out
}

func uidSet(uids []mail.UID) imap.UIDSet {
	var set imap.UIDSet
	for _, u := range uids {
		set.AddNum(imap.UID(u))
	}
	return set
}
