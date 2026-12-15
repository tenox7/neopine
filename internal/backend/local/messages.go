package local

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tenox7/neopine/internal/backend/mailfile"
	"github.com/tenox7/neopine/internal/mail"
)

// Open reads a folder and returns its UIDs.
func (s *Store) Open(_ context.Context, name string) (*mail.FolderState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.open(name)
	if err != nil {
		return nil, err
	}
	if err := s.scan(b); err != nil {
		return nil, err
	}
	st := &mail.FolderState{Name: name, Flags: make(map[mail.UID]mail.Flags, len(b.msgs)),
		UIDValidity: s.validity, ReadOnly: b.mb.ReadOnly()}
	for _, m := range b.msgs {
		st.UIDs = append(st.UIDs, m.UID)
		st.Flags[m.UID] = m.Flags.Clone()
	}
	return st, nil
}

// known returns the open mailbox of a folder, scanned at least once.
func (s *Store) known(name string) (*box, error) {
	b, err := s.open(name)
	if err != nil {
		return nil, err
	}
	if b.msgs == nil {
		if err := s.scan(b); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// Envelopes parses the headers of the given messages.
func (s *Store) Envelopes(_ context.Context, name string, uids []mail.UID) ([]*mail.Envelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.known(name)
	if err != nil {
		return nil, err
	}
	out := make([]*mail.Envelope, 0, len(uids))
	for _, uid := range uids {
		m, ok := b.find(uid)
		if !ok {
			continue
		}
		h, err := b.mb.Header(uid)
		if errors.Is(err, mail.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		e := mailfile.Envelope(uid, h, m.Date, m.Flags.Clone(), m.Size)
		e.Attachment = e.Attachment || mailfile.AttachmentHint(h)
		out = append(out, e)
	}
	return out, nil
}

// Fetch reads one message.
func (s *Store) Fetch(_ context.Context, name string, uid mail.UID) (*mail.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.known(name)
	if err != nil {
		return nil, err
	}
	return s.fetch(b, uid)
}

func (s *Store) fetch(b *box, uid mail.UID) (*mail.Message, error) {
	m, ok := b.find(uid)
	if !ok {
		return nil, fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
	}
	raw, err := b.mb.Read(uid)
	if err != nil {
		return nil, err
	}
	return &mail.Message{Envelope: mailfile.Envelope(uid, raw, m.Date, m.Flags.Clone(), int64(len(raw))), Raw: raw}, nil
}

// SetFlags changes flags.
func (s *Store) SetFlags(_ context.Context, name string, uids []mail.UID, flags []mail.Flag, add bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.known(name)
	if err != nil {
		return err
	}
	if err := b.mb.SetFlags(uids, flags, add); err != nil {
		return err
	}
	for i := range b.msgs {
		if !slices.Contains(uids, b.msgs[i].UID) {
			continue
		}
		fs := b.msgs[i].Flags.Clone()
		for _, f := range flags {
			if add {
				fs[f] = true
			} else {
				delete(fs, f)
			}
		}
		b.msgs[i].Flags = fs
	}
	return s.changed(b)
}

// dest opens a folder to copy into. The account's own folders (Sent,
// Drafts, Trash...) are made when missing.
func (s *Store) dest(name string) (*box, error) {
	b, err := s.open(name)
	if errors.Is(err, mail.ErrNoFolder) && s.ownFolder(name) {
		if err := s.create(name); err != nil {
			return nil, err
		}
		b, err = s.open(name)
	}
	return b, err
}

func (s *Store) ownFolder(name string) bool {
	a := s.acct
	for _, f := range []string{a.Sent, a.Drafts, a.Trash, a.Archive, a.Junk, a.SaveDefault} {
		if f != "" && f == name {
			return true
		}
	}
	return false
}

// copyLocked appends the messages to dest.
func (s *Store) copyLocked(b *box, uids []mail.UID, dest string) error {
	d, err := s.dest(dest)
	if err != nil {
		return err
	}
	if d == b {
		return fmt.Errorf("cannot copy %s into itself", dest)
	}
	for _, uid := range uids {
		m, ok := b.find(uid)
		if !ok {
			return fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
		}
		raw, err := b.mb.Read(uid)
		if err != nil {
			return err
		}
		if err := d.mb.Append(raw, m.Flags.Clone(), m.Date); err != nil {
			return err
		}
	}
	return nil
}

// Copy copies messages, flags included, into another folder.
func (s *Store) Copy(_ context.Context, name string, uids []mail.UID, dest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.known(name)
	if err != nil {
		return err
	}
	return s.copyLocked(b, uids, dest)
}

// Move copies messages into dest, then removes them here. The copies are
// on disk before anything is removed.
func (s *Store) Move(_ context.Context, name string, uids []mail.UID, dest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.known(name)
	if err != nil {
		return err
	}
	if err := s.copyLocked(b, uids, dest); err != nil {
		return err
	}
	return s.remove(b, uids, false)
}

// remove takes messages out of a mailbox.
func (s *Store) remove(b *box, uids []mail.UID, now bool) error {
	if err := b.mb.Remove(uids); err != nil {
		return err
	}
	b.setMsgs(slices.DeleteFunc(b.msgs, func(m Msg) bool { return slices.Contains(uids, m.UID) }))
	if now {
		return s.syncNow(b)
	}
	return s.changed(b)
}

// Expunge removes for good the given messages flagged \Deleted, or all
// of them when uids is nil. It writes the mailbox at once.
func (s *Store) Expunge(_ context.Context, name string, uids []mail.UID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.known(name)
	if err != nil {
		return err
	}
	if err := s.scan(b); err != nil {
		return err
	}
	var gone []mail.UID
	for _, m := range b.msgs {
		if m.Flags.Has(mail.FlagDeleted) && (uids == nil || slices.Contains(uids, m.UID)) {
			gone = append(gone, m.UID)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	return s.remove(b, gone, true)
}

// Append stores a message in a folder.
func (s *Store) Append(_ context.Context, name string, raw []byte, flags []mail.Flag, date time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.dest(name)
	if err != nil {
		return err
	}
	if date.IsZero() {
		date = time.Now()
	}
	return b.mb.Append(raw, mail.NewFlags(flags...), date)
}

// Search reads the messages and returns those that match.
func (s *Store) Search(ctx context.Context, name string, q mail.Query) ([]mail.UID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := s.open(name)
	if err != nil {
		return nil, err
	}
	if err := s.scan(b); err != nil {
		return nil, err
	}
	var out []mail.UID
	for _, m := range b.msgs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		msg, err := s.fetch(b, m.UID)
		if errors.Is(err, mail.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if mailfile.Matches(msg, q) {
			out = append(out, m.UID)
		}
	}
	return out, nil
}

// Watch looks at the folder every few seconds and tells when its
// messages changed (new mail, another program).
func (s *Store) Watch(ctx context.Context, name string, changed func()) error {
	t := time.NewTicker(pollEvery)
	defer t.Stop()
	last := ""
	for {
		s.mu.Lock()
		sig := ""
		b, err := s.open(name)
		if err == nil {
			if err = s.scan(b); err == nil {
				sig = signature(b.msgs)
			}
		}
		s.mu.Unlock()
		if err != nil && !errors.Is(err, mail.ErrNoFolder) {
			return err
		}
		if last != "" && sig != last {
			changed()
		}
		last = sig
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func signature(msgs []Msg) string {
	if len(msgs) == 0 {
		return "0"
	}
	return fmt.Sprintf("%d:%d:%d", len(msgs), msgs[0].UID, msgs[len(msgs)-1].UID)
}

// --- folder changes ---

// CreateFolder makes a folder in the format of folder_format. A name
// that ends in / makes a directory for folders.
func (s *Store) CreateFolder(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.HasSuffix(name, Delim) {
		p, err := s.path(strings.TrimSuffix(name, Delim))
		if err != nil {
			return err
		}
		return os.MkdirAll(p, 0o700)
	}
	return s.create(name)
}

func (s *Store) create(name string) error {
	if isInbox(name) {
		return errors.New("INBOX always exists")
	}
	p, err := s.path(name)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(p); err == nil {
		return fmt.Errorf("%s: already exists", name)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	return Lookup(s.format).Create(p)
}

// DeleteFolder removes a folder and its messages, or an empty directory.
func (s *Store) DeleteFolder(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isInbox(name) {
		return errors.New("cannot delete INBOX")
	}
	p, err := s.path(name)
	if err != nil {
		return err
	}
	if !s.inRoot(p) {
		return fmt.Errorf("%s: NeoPine deletes only folders in %s", name, s.root)
	}
	f, err := Detect(p)
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s: %w", name, mail.ErrNoFolder)
	}
	if err != nil {
		return err
	}
	if b := s.boxes[name]; b != nil {
		_ = s.closeBox(b)
		delete(s.boxes, name)
	}
	if f == nil {
		return os.Remove(p) // a directory: only when empty
	}
	return f.Delete(p)
}

// RenameFolder renames a folder, with the folders below it.
func (s *Store) RenameFolder(_ context.Context, from, to string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if isInbox(from) || isInbox(to) {
		return errors.New("cannot rename INBOX")
	}
	src, err := s.path(from)
	if err != nil {
		return err
	}
	dst, err := s.path(to)
	if err != nil {
		return err
	}
	if !s.inRoot(src) || !s.inRoot(dst) {
		return fmt.Errorf("NeoPine renames only folders in %s", s.root)
	}
	if _, err := Detect(src); errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s: %w", from, mail.ErrNoFolder)
	} else if err != nil {
		return fmt.Errorf("%s: %w", from, err) // not a mailbox: a file of another program
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%s: already exists", to)
	}
	for n, b := range s.boxes {
		if n == from || strings.HasPrefix(n, from+Delim) {
			if err := s.closeBox(b); err != nil {
				return err
			}
			delete(s.boxes, n)
		}
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	return os.Rename(src, dst)
}
