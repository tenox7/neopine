// Package eml is the store for messages that are not in a mailbox: the
// message files (.eml) of the command line, and a message that is
// attached to another message. It has one folder, INBOX, with the
// messages it was given, in their order.
//
// It only reads. No call changes a file, and every call that would
// change mail fails with ErrReadOnly. The flags the user sets (read,
// flagged) last for the session.
package eml

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/tenox7/neopine/internal/backend/mailfile"
	"github.com/tenox7/neopine/internal/mail"
)

// ErrReadOnly is the error of every call that would change the mail.
var ErrReadOnly = errors.New("a message file is read only in NeoPine: nothing changed")

const (
	// Inbox is the one folder of the store.
	Inbox = "INBOX"
	// MaxFile is the largest message file that is read. A larger file
	// is not a message NeoPine can show.
	MaxFile = 256 << 20
	// maxHead: the header of a message file is looked for in its first
	// bytes; the index needs no more.
	maxHead = 256 << 10
)

// Store holds messages from files or from memory.
type Store struct {
	mu    sync.Mutex
	items []*item
}

type item struct {
	path  string // the file; "" = raw is the message
	raw   []byte
	date  time.Time // when the header has no date: the time of the file
	size  int64
	flags mail.Flags // set in this session
}

// Files makes the store of message files. A file is read when its
// message is asked for, not before.
func Files(paths []string) *Store {
	s := &Store{}
	for _, p := range paths {
		s.items = append(s.items, &item{path: p, flags: mail.Flags{}})
	}
	return s
}

// Of makes a store of messages in memory: a message that is attached to
// another one. The store keeps the bytes; it does not copy or change
// them.
func Of(raw ...[]byte) *Store {
	s := &Store{}
	for _, r := range raw {
		s.items = append(s.items, &item{raw: r, size: int64(len(r)), flags: mail.Flags{}})
	}
	return s
}

// ReadOnly reports that the store never changes its mail.
func (s *Store) ReadOnly() bool { return true }

// Connect has nothing to open.
func (s *Store) Connect(context.Context) error { return nil }

// Close has nothing to close.
func (s *Store) Close() error { return nil }

func noFolder(name string) error { return fmt.Errorf("%s: %w", name, mail.ErrNoFolder) }

func isInbox(name string) bool { return name == Inbox || name == "inbox" || name == "Inbox" }

func (s *Store) folder() mail.Folder {
	f := mail.Folder{Name: Inbox, Delim: "/", Role: mail.RoleInbox, RoleSure: true, Messages: len(s.items)}
	for _, it := range s.items {
		if !it.flags.Has(mail.FlagSeen) {
			f.Unseen++
		}
	}
	return f
}

// Folders lists the one folder.
func (s *Store) Folders(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return []mail.Folder{s.folder()}, nil
}

// QuickSize: the size of a message is the size of its file.
func (s *Store) QuickSize() bool { return true }

// FolderSize returns the bytes of the messages.
func (s *Store) FolderSize(_ context.Context, name string) (int64, error) {
	if !isInbox(name) {
		return 0, noFolder(name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var n int64
	for _, it := range s.items {
		it.stat()
		n += it.size
	}
	return n, nil
}

// Status counts the messages.
func (s *Store) Status(_ context.Context, name string) (mail.Folder, error) {
	if !isInbox(name) {
		return mail.Folder{}, noFolder(name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.folder(), nil
}

// Open lists the messages: message n has the UID n.
func (s *Store) Open(_ context.Context, name string) (*mail.FolderState, error) {
	if !isInbox(name) {
		return nil, noFolder(name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := &mail.FolderState{Name: Inbox, UIDValidity: 1, ReadOnly: true, Flags: map[mail.UID]mail.Flags{}}
	for i, it := range s.items {
		uid := mail.UID(i + 1)
		st.UIDs = append(st.UIDs, uid)
		st.Flags[uid] = it.flags.Clone()
	}
	return st, nil
}

func (s *Store) find(name string, uid mail.UID) (*item, error) {
	if !isInbox(name) {
		return nil, noFolder(name)
	}
	if uid < 1 || int(uid) > len(s.items) {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	return s.items[uid-1], nil
}

// stat learns the size and the time of a file, once.
func (it *item) stat() {
	if it.path == "" || it.size != 0 {
		return
	}
	if fi, err := os.Stat(it.path); err == nil {
		it.size, it.date = fi.Size(), fi.ModTime()
	}
}

// head returns the header of the message: the bytes up to its first
// empty line, and not more than maxHead.
func (it *item) head() ([]byte, error) {
	if it.path == "" {
		raw := it.raw
		if end := mailfile.HeaderEnd(raw); end > 0 && end <= len(raw) {
			raw = raw[:end]
		}
		return raw[:min(len(raw), maxHead)], nil
	}
	f, err := os.Open(it.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out bytes.Buffer
	r := bufio.NewReader(io.LimitReader(f, maxHead))
	for {
		line, err := r.ReadBytes('\n')
		out.Write(line)
		if err != nil || len(bytes.TrimRight(line, "\r\n")) == 0 {
			break
		}
	}
	return out.Bytes(), nil
}

// read returns the whole message.
func (it *item) read() ([]byte, error) {
	if it.path == "" {
		return it.raw, nil
	}
	it.stat()
	if it.size > MaxFile {
		return nil, fmt.Errorf("%s: the file has %d MB, more than a message file can have here (%d MB)", filepath.Base(it.path), it.size>>20, MaxFile>>20)
	}
	f, err := os.Open(it.path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, MaxFile+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxFile {
		return nil, fmt.Errorf("%s: more than a message file can have here (%d MB)", filepath.Base(it.path), MaxFile>>20)
	}
	return raw, nil
}

func (it *item) envelope(uid mail.UID) *mail.Envelope {
	it.stat()
	head, err := it.head()
	e := mailfile.Envelope(uid, head, it.date, it.flags.Clone(), it.size)
	switch {
	case err != nil:
		e.Subject = fmt.Sprintf("(cannot read %s: %v)", filepath.Base(it.path), err)
	case e.Subject == "" && len(e.From) == 0 && it.path != "":
		e.Subject = "(" + filepath.Base(it.path) + ")" // not a mail message, or one with no header
	}
	e.Attachment = e.Attachment || mailfile.AttachmentHint(head)
	return e
}

// Envelopes reads the headers of the given messages.
func (s *Store) Envelopes(ctx context.Context, name string, uids []mail.UID) ([]*mail.Envelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*mail.Envelope, 0, len(uids))
	for _, uid := range uids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		it, err := s.find(name, uid)
		if errors.Is(err, mail.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, it.envelope(uid))
	}
	return out, nil
}

// Fetch reads one message.
func (s *Store) Fetch(_ context.Context, name string, uid mail.UID) (*mail.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	it, err := s.find(name, uid)
	if err != nil {
		return nil, err
	}
	raw, err := it.read()
	if err != nil {
		return nil, err
	}
	it.stat()
	return &mail.Message{Envelope: mailfile.Envelope(uid, raw, it.date, it.flags.Clone(), int64(len(raw))), Raw: raw}, nil
}

// SetFlags keeps a flag for the session. A \Deleted mark is refused:
// nothing can be removed here.
func (s *Store) SetFlags(_ context.Context, name string, uids []mail.UID, flags []mail.Flag, add bool) error {
	if add && slices.Contains(flags, mail.FlagDeleted) {
		return ErrReadOnly
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, uid := range uids {
		it, err := s.find(name, uid)
		if errors.Is(err, mail.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		for _, fl := range flags {
			if add {
				it.flags[fl] = true
			} else {
				delete(it.flags, fl)
			}
		}
	}
	return nil
}

// Search reads the messages and returns the ones that match.
func (s *Store) Search(ctx context.Context, name string, q mail.Query) ([]mail.UID, error) {
	if !isInbox(name) {
		return nil, noFolder(name)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.UID
	for i, it := range s.items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, err := it.read()
		if err != nil {
			continue
		}
		uid := mail.UID(i + 1)
		m := &mail.Message{Envelope: mailfile.Envelope(uid, raw, it.date, it.flags.Clone(), int64(len(raw))), Raw: raw}
		if mailfile.Matches(m, q) {
			out = append(out, uid)
		}
	}
	return out, nil
}

// The calls that would change mail.

func (s *Store) Copy(context.Context, string, []mail.UID, string) error { return ErrReadOnly }
func (s *Store) Move(context.Context, string, []mail.UID, string) error { return ErrReadOnly }
func (s *Store) Expunge(context.Context, string, []mail.UID) error      { return ErrReadOnly }
func (s *Store) Append(context.Context, string, []byte, []mail.Flag, time.Time) error {
	return ErrReadOnly
}
func (s *Store) CreateFolder(context.Context, string) error         { return ErrReadOnly }
func (s *Store) DeleteFolder(context.Context, string) error         { return ErrReadOnly }
func (s *Store) RenameFolder(context.Context, string, string) error { return ErrReadOnly }
