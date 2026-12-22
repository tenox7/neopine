// Package pst is the store for Outlook data files (.pst and .ost):
// account type "pst". It shows the folders and the messages of the file.
// It only reads: no call changes the file, and every call that would
// change mail fails with ErrReadOnly.
package pst

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
	pstfile "github.com/tenox7/neopine/internal/pst"
)

func init() {
	backend.RegisterStore("pst", New)
}

// ErrReadOnly is the error of every call that would change the file.
var ErrReadOnly = errors.New("an Outlook data file is read only in NeoPine: nothing changed")

const delim = "/"

// Store reads one Outlook data file.
type Store struct {
	path string

	mu      sync.Mutex
	f       *pstfile.File
	folders []*folder
	// marks are the flags the user changed in this session. The file
	// keeps its own: NeoPine does not write them.
	marks map[mail.UID]mail.Flags
}

type folder struct {
	name   string
	id     uint32
	info   pstfile.Folder
	list   []pstfile.Summary // nil until the folder is read
	byUID  map[mail.UID]int
	from   map[mail.UID]mail.Address // senders that the list did not have
	loaded bool
}

// New makes the store of an account: path is the file.
func New(acct *config.Account, _ backend.Env) (mail.Store, error) {
	if strings.TrimSpace(acct.Path) == "" {
		return nil, fmt.Errorf("account %q: no path of an Outlook data file (.pst)", acct.Name)
	}
	return &Store{path: config.ExpandHome(acct.Path), marks: map[mail.UID]mail.Flags{}}, nil
}

// ReadOnly reports that the store never changes its mail.
func (s *Store) ReadOnly() bool { return true }

// Connect opens the file and reads its folders.
func (s *Store) Connect(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.openLocked()
}

func (s *Store) openLocked() error {
	if s.f != nil {
		return nil
	}
	f, err := pstfile.Open(s.path)
	if err != nil {
		return fmt.Errorf("%s: %w", s.path, err)
	}
	list, err := f.Folders()
	if err != nil {
		f.Close()
		return fmt.Errorf("%s: %w", s.path, err)
	}
	s.f, s.folders = f, name(list)
	return nil
}

// name gives each folder its full name: the names of its parents and its
// own, with "/" between. A "/" in a name becomes "_", and a second folder
// of the same name gets a number.
func name(list []pstfile.Folder) []*folder {
	// The Inbox at the top is INBOX, when it is the folder that the
	// name INBOX opens (see inbox).
	first, rank := uint32(0), 0
	for _, fo := range list {
		if r := inboxRank(fo.Parent == 0, fo); r > rank {
			first, rank = fo.ID, r
		}
	}
	if rank != 6 && rank != 4 {
		first = 0
	}
	byID := make(map[uint32]*folder, len(list))
	used := map[string]bool{}
	var out []*folder
	for _, fo := range list {
		leaf := strings.TrimSpace(strings.Map(func(r rune) rune {
			if r == '/' || r < 0x20 || r == 0x7f {
				return '_'
			}
			return r
		}, fo.Name))
		if leaf == "" {
			leaf = "(no name)"
		}
		full := leaf
		if p := byID[fo.Parent]; p != nil {
			full = p.name + delim + leaf
		} else if fo.ID == first {
			full = "INBOX" // the name NeoPine opens first
		}
		for n, base := 2, full; used[strings.ToLower(full)]; n++ {
			full = fmt.Sprintf("%s (%d)", base, n)
		}
		used[strings.ToLower(full)] = true
		f := &folder{name: full, id: fo.ID, info: fo}
		byID[fo.ID] = f
		out = append(out, f)
	}
	return out
}

// Close closes the file.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.f == nil {
		return nil
	}
	err := s.f.Close()
	s.f, s.folders = nil, nil
	return err
}

// inbox is the folder that the name INBOX stands for: the folder Inbox
// at the top, else the first folder with that name. One with mail comes
// before an empty one: some files have an empty Inbox at the top and the
// mail of a person below it. A file with no Inbox gives its first folder
// with mail.
func (s *Store) inbox() *folder {
	var best *folder
	rank := 0
	for _, f := range s.folders {
		if r := inboxRank(f.info.Parent == 0, f.info); r > rank {
			best, rank = f, r
		}
	}
	return best
}

func inboxRank(top bool, fo pstfile.Folder) int {
	named := strings.EqualFold(strings.TrimSpace(fo.Name), "inbox")
	switch {
	case named && top && fo.Count > 0:
		return 6
	case named && fo.Count > 0:
		return 5
	case named && top:
		return 4
	case named:
		return 3
	case fo.Count > 0:
		return 2
	}
	return 1
}

func (s *Store) folder(name string) (*folder, error) {
	if err := s.openLocked(); err != nil {
		return nil, err
	}
	if name == "INBOX" {
		if f := s.inbox(); f != nil {
			return f, nil
		}
	}
	for _, f := range s.folders {
		if f.name == name {
			return f, nil
		}
	}
	for _, f := range s.folders {
		if strings.EqualFold(f.name, name) {
			return f, nil
		}
	}
	return nil, fmt.Errorf("%s: %w", name, mail.ErrNoFolder)
}

func (s *Store) status(f *folder) mail.Folder {
	out := mail.Folder{Name: f.name, Delim: delim, Messages: f.info.Count, Unseen: f.info.Unread,
		Role: mail.GuessRole(f.info.Name)}
	if f == s.inbox() {
		out.Role = mail.RoleInbox
	}
	if f.loaded {
		out.Messages, out.Unseen = len(f.list), 0
		for _, m := range f.list {
			if !s.flags(m).Has(mail.FlagSeen) {
				out.Unseen++
			}
		}
	}
	return out
}

// Folders lists the folders of the file.
func (s *Store) Folders(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.openLocked(); err != nil {
		return nil, err
	}
	out := make([]mail.Folder, 0, len(s.folders))
	for _, f := range s.folders {
		out = append(out, s.status(f))
	}
	return out, nil
}

// QuickSize: the table of a folder has the size of each message.
func (s *Store) QuickSize() bool { return true }

// FolderSize returns the bytes of the messages of a folder, as the file
// says them. It does not keep the list of a folder that is not open.
func (s *Store) FolderSize(_ context.Context, name string) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.folder(name)
	if err != nil {
		return 0, err
	}
	list := f.list
	if !f.loaded {
		if list, err = s.f.Messages(f.id); err != nil && f.info.Count > 0 {
			return 0, fmt.Errorf("%s: %w", name, err)
		}
	}
	var n int64
	for _, m := range list {
		n += m.Size
	}
	return n, nil
}

// Status gives the counts of one folder.
func (s *Store) Status(_ context.Context, name string) (mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.folder(name)
	if err != nil {
		return mail.Folder{}, err
	}
	return s.status(f), nil
}

// load reads the list of a folder once: the file does not change.
func (s *Store) load(name string) (*folder, error) {
	f, err := s.folder(name)
	if err != nil {
		return nil, err
	}
	if f.loaded {
		return f, nil
	}
	list, err := s.f.Messages(f.id)
	if err != nil && f.info.Count > 0 {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	// Oldest first, as mail comes in: the file keeps no order of its own.
	slices.SortStableFunc(list, func(a, b pstfile.Summary) int {
		if c := a.Date.Compare(b.Date); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
	f.list, f.byUID, f.loaded = list, make(map[mail.UID]int, len(list)), true
	f.from = map[mail.UID]mail.Address{}
	for i, m := range list {
		f.byUID[mail.UID(m.ID)] = i
	}
	return f, nil
}

// flags are the flags of a message: the ones of the file, changed by
// what the user did in this session.
func (s *Store) flags(m pstfile.Summary) mail.Flags {
	fl := mail.Flags{}
	if m.Flags&pstfile.FlagRead != 0 {
		fl[mail.FlagSeen] = true
	}
	if m.Flags&pstfile.FlagUnsent != 0 {
		fl[mail.FlagDraft] = true
	}
	if m.Flagged {
		fl[mail.FlagFlagged] = true
	}
	if m.Replied {
		fl[mail.FlagAnswered] = true
	}
	if m.Forward {
		fl[mail.FlagForwarded] = true
	}
	for k, on := range s.marks[mail.UID(m.ID)] {
		if on {
			fl[k] = true
		} else {
			delete(fl, k)
		}
	}
	return fl
}

// Open lists the messages of a folder.
func (s *Store) Open(_ context.Context, name string) (*mail.FolderState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load(name)
	if err != nil {
		return nil, err
	}
	st := &mail.FolderState{Name: f.name, Flags: make(map[mail.UID]mail.Flags, len(f.list)), UIDValidity: 1, ReadOnly: true}
	for _, m := range f.list {
		st.UIDs = append(st.UIDs, mail.UID(m.ID))
		st.Flags[mail.UID(m.ID)] = s.flags(m)
	}
	return st, nil
}

// names makes addresses of a list of names as Outlook shows it ("A; B").
func names(s string) []mail.Address {
	var out []mail.Address
	for _, n := range strings.Split(s, ";") {
		if n = strings.TrimSpace(n); n != "" {
			out = append(out, mail.Address{Name: n})
		}
	}
	return out
}

func (s *Store) envelope(f *folder, m pstfile.Summary) *mail.Envelope {
	uid := mail.UID(m.ID)
	e := &mail.Envelope{UID: uid, Date: m.Date, Subject: m.Subject, Flags: s.flags(m), Size: m.Size,
		To: names(m.To), Attachment: m.Flags&pstfile.FlagHasAttach != 0}
	switch a, ok := f.from[uid]; {
	case m.From != "":
		e.From = []mail.Address{{Name: m.From}}
	case ok:
		e.From = []mail.Address{a}
	default:
		// The list has no sender (an .ost of an IMAP account): the
		// message has. Read once.
		pa := s.f.From(m.ID)
		a = mail.Address{Name: pa.Name, Email: pa.Email}
		f.from[uid] = a
		e.From = []mail.Address{a}
	}
	if len(e.From) == 1 && e.From[0] == (mail.Address{}) {
		e.From = nil
	}
	return e
}

// Envelopes gives the index lines of messages. They come from the list
// of the folder: no message is read for them.
func (s *Store) Envelopes(_ context.Context, name string, uids []mail.UID) ([]*mail.Envelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load(name)
	if err != nil {
		return nil, err
	}
	out := make([]*mail.Envelope, 0, len(uids))
	for _, uid := range uids {
		if i, ok := f.byUID[uid]; ok {
			out = append(out, s.envelope(f, f.list[i]))
		}
	}
	return out, nil
}

// Fetch reads one item and gives it as an RFC 5322 message.
func (s *Store) Fetch(_ context.Context, name string, uid mail.UID) (*mail.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load(name)
	if err != nil {
		return nil, err
	}
	i, ok := f.byUID[uid]
	if !ok {
		return nil, mail.ErrNotFound
	}
	m, err := s.f.Message(uint32(uid))
	if err != nil {
		return nil, err
	}
	raw := build(uint32(uid), m)
	e := s.envelope(f, f.list[i])
	// The header has the addresses; the list of the folder has only names.
	if h, err := msg.ParseRaw(raw); err == nil && h != nil {
		if len(h.From) > 0 {
			e.From = h.From
		}
		if len(h.To) > 0 {
			e.To = h.To
		}
		e.Cc, e.ReplyTo, e.MessageID, e.InReplyTo = h.Cc, h.ReplyTo, h.MessageID, h.InReplyTo
		if e.Date.IsZero() {
			e.Date = h.Date
		}
	}
	e.Size = int64(len(raw))
	return &mail.Message{Envelope: e, Raw: raw}, nil
}

// SetFlags keeps a change of flags for this session only: the file is
// not written. A \Deleted mark is refused, because nothing can remove
// the message.
func (s *Store) SetFlags(_ context.Context, name string, uids []mail.UID, flags []mail.Flag, add bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load(name)
	if err != nil {
		return err
	}
	if add && slices.Contains(flags, mail.FlagDeleted) {
		return ErrReadOnly
	}
	for _, uid := range uids {
		if _, ok := f.byUID[uid]; !ok {
			continue
		}
		if s.marks[uid] == nil {
			s.marks[uid] = mail.Flags{}
		}
		for _, fl := range flags {
			s.marks[uid][fl] = add
		}
	}
	return nil
}

// Search finds the messages of a folder that match. A search in the text
// reads every message of the folder.
func (s *Store) Search(ctx context.Context, name string, q mail.Query) ([]mail.UID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.load(name)
	if err != nil {
		return nil, err
	}
	has := func(hay, needle string) bool {
		return needle == "" || strings.Contains(strings.ToLower(hay), strings.ToLower(needle))
	}
	var out []mail.UID
	for _, sum := range f.list {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fl := s.flags(sum)
		switch {
		case q.Unseen && fl.Has(mail.FlagSeen),
			q.Flagged && !fl.Has(mail.FlagFlagged),
			q.Deleted,
			!q.Since.IsZero() && sum.Date.Before(q.Since.Truncate(24*time.Hour)),
			!q.Before.IsZero() && !sum.Date.Before(q.Before.Truncate(24*time.Hour)),
			!has(sum.Subject, q.Subject):
			continue
		}
		if q.Text == "" && q.Body == "" && q.To == "" && has(sum.From, q.From) {
			out = append(out, mail.UID(sum.ID))
			continue
		}
		// The rest needs the message: the addresses and the text.
		m, err := s.f.Message(sum.ID)
		if err != nil {
			continue
		}
		from := m.From.Name + " " + m.From.Email + " " + sum.From
		var to strings.Builder
		for _, r := range m.Recipients {
			to.WriteString(r.Name + " " + r.Email + " ")
		}
		to.WriteString(m.DisplayTo + " " + m.DisplayCc)
		body := m.Text
		if strings.TrimSpace(body) == "" && m.HTML != "" {
			body, _ = msg.HTMLToText(m.HTML)
		}
		all := m.Subject + "\n" + from + "\n" + to.String() + "\n" + m.Headers + "\n" + body
		for _, a := range m.Attachments {
			all += "\n" + a.Name
		}
		if has(from, q.From) && has(to.String(), q.To) && has(body, q.Body) && has(all, q.Text) {
			out = append(out, mail.UID(sum.ID))
		}
	}
	return out, nil
}

// The calls that would change the file.

func (s *Store) Copy(context.Context, string, []mail.UID, string) error { return ErrReadOnly }
func (s *Store) Move(context.Context, string, []mail.UID, string) error { return ErrReadOnly }
func (s *Store) Expunge(context.Context, string, []mail.UID) error      { return ErrReadOnly }
func (s *Store) CreateFolder(context.Context, string) error             { return ErrReadOnly }
func (s *Store) DeleteFolder(context.Context, string) error             { return ErrReadOnly }
func (s *Store) RenameFolder(context.Context, string, string) error     { return ErrReadOnly }
func (s *Store) Append(context.Context, string, []byte, []mail.Flag, time.Time) error {
	return ErrReadOnly
}
