// Package maildir is a local Maildir++ store: the root maildir is INBOX and
// every subfolder is a ".Name" maildir beside it, "." separating levels.
package maildir

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/backend/mailfile"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

func init() {
	backend.RegisterStore("maildir", New)
}

const delim = "."

// Store is a Maildir++ tree. UIDs are assigned per session, in arrival
// order, and stay stable while NeoPine runs.
type Store struct {
	root string

	mu      sync.Mutex
	folders map[string]*index
}

// index maps the session UIDs of one folder to message files.
type index struct {
	next  mail.UID
	byKey map[string]mail.UID // file key (name without the info part) -> UID
	files map[mail.UID]string // UID -> current path
}

var _ mail.Store = (*Store)(nil)
var _ mail.FolderSizer = (*Store)(nil)

// New makes a maildir store rooted at acct.Path.
func New(acct *config.Account, _ backend.Env) (mail.Store, error) {
	if acct.Path == "" {
		return nil, fmt.Errorf("account %q: maildir path not set", acct.Name)
	}
	return &Store{root: config.Expand(acct.Path), folders: map[string]*index{}}, nil
}

// Connect checks that the root is a maildir, creating it when missing.
func (s *Store) Connect(context.Context) error {
	return makeMaildir(s.root)
}

// Close does nothing: there is no session.
func (s *Store) Close() error { return nil }

func makeMaildir(dir string) error {
	for _, sub := range []string{"cur", "new", "tmp"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return err
		}
	}
	return nil
}

// dir returns the maildir of a folder.
func (s *Store) dir(folder string) (string, error) {
	if strings.EqualFold(folder, "INBOX") {
		return s.root, nil
	}
	if folder == "" || strings.ContainsAny(folder, "/\\") || strings.HasPrefix(folder, delim) ||
		strings.Contains(folder, "..") {
		return "", fmt.Errorf("bad folder name %q", folder)
	}
	return filepath.Join(s.root, delim+folder), nil
}

func isMaildir(dir string) bool {
	fi, err := os.Stat(filepath.Join(dir, "cur"))
	return err == nil && fi.IsDir()
}

// Folders lists INBOX and every subfolder with its counts.
func (s *Store) Folders(context.Context) ([]mail.Folder, error) {
	ents, err := os.ReadDir(s.root)
	if err != nil {
		return nil, err
	}
	names := []string{"INBOX"}
	for _, e := range ents {
		n := e.Name()
		if !e.IsDir() || len(n) < 2 || n[0] != '.' || n == ".." {
			continue
		}
		if d, err := s.dir(n[1:]); err != nil || d == s.root {
			continue // a name NeoPine cannot use ("..x", ".INBOX")
		}
		if isMaildir(filepath.Join(s.root, n)) {
			names = append(names, n[1:])
		}
	}
	sort.Strings(names[1:])
	out := make([]mail.Folder, 0, len(names))
	for _, n := range names {
		f, err := s.status(n)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, nil
}

// Status counts the messages of one folder.
func (s *Store) Status(_ context.Context, folder string) (mail.Folder, error) {
	return s.status(folder)
}

// QuickSize: the size of a folder is the size of its files.
func (s *Store) QuickSize() bool { return true }

// FolderSize returns the bytes of the message files of a folder.
func (s *Store) FolderSize(_ context.Context, folder string) (int64, error) {
	dir, err := s.dir(folder)
	if err != nil {
		return 0, err
	}
	if !isMaildir(dir) {
		return 0, fmt.Errorf("%s: %w", folder, mail.ErrNoFolder)
	}
	var n int64
	for _, sub := range []string{"new", "cur"} {
		ents, err := os.ReadDir(filepath.Join(dir, sub))
		if err != nil {
			return 0, err
		}
		for _, e := range ents {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			// A message another program took away meanwhile has no size.
			if fi, err := e.Info(); err == nil && fi.Mode().IsRegular() {
				n += fi.Size()
			}
		}
	}
	return n, nil
}

func (s *Store) status(folder string) (mail.Folder, error) {
	dir, err := s.dir(folder)
	if err != nil {
		return mail.Folder{}, err
	}
	if !isMaildir(dir) {
		return mail.Folder{}, fmt.Errorf("%s: %w", folder, mail.ErrNoFolder)
	}
	f := mail.Folder{Name: folder, Delim: delim, Role: role(folder)}
	for _, sub := range []string{"new", "cur"} {
		ents, err := os.ReadDir(filepath.Join(dir, sub))
		if err != nil {
			return f, err
		}
		for _, e := range ents {
			if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			f.Messages++
			if sub == "new" || !parseFlags(e.Name()).Has(mail.FlagSeen) {
				f.Unseen++
			}
		}
	}
	return f, nil
}

func role(folder string) mail.Role {
	leaf := folder
	if i := strings.LastIndex(leaf, delim); i >= 0 {
		leaf = leaf[i+1:]
	}
	switch strings.ToLower(leaf) {
	case "inbox":
		if strings.EqualFold(folder, "INBOX") {
			return mail.RoleInbox
		}
	case "sent", "sent items", "sent mail", "sent messages", "sent-mail":
		return mail.RoleSent
	case "drafts", "draft":
		return mail.RoleDrafts
	case "trash", "deleted items", "deleted messages":
		return mail.RoleTrash
	case "junk", "spam":
		return mail.RoleJunk
	case "archive", "archives":
		return mail.RoleArchive
	}
	return mail.RoleNone
}

// Open scans the folder, moves new mail into cur and returns the UIDs.
func (s *Store) Open(_ context.Context, folder string) (*mail.FolderState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.scanLocked(folder)
	if err != nil {
		return nil, err
	}
	st := &mail.FolderState{Name: folder, Flags: map[mail.UID]mail.Flags{}}
	for uid, path := range idx.files {
		st.UIDs = append(st.UIDs, uid)
		st.Flags[uid] = parseFlags(path)
	}
	slices.Sort(st.UIDs)
	return st, nil
}

// scanLocked rereads a folder: files moved from new to cur, UIDs given to
// files not seen before (oldest first), vanished files dropped.
func (s *Store) scanLocked(folder string) (*index, error) {
	dir, err := s.dir(folder)
	if err != nil {
		return nil, err
	}
	if !isMaildir(dir) {
		return nil, fmt.Errorf("%s: %w", folder, mail.ErrNoFolder)
	}
	// Mail in new/ has been seen by a client now: it belongs in cur/.
	list, err := mailfile.MaildirScan(dir)
	if err != nil {
		return nil, err
	}
	type file struct {
		name  string
		mtime time.Time
	}
	files := make([]file, 0, len(list))
	for _, f := range list {
		files = append(files, file{f.Name, f.Info.ModTime()})
	}
	sort.Slice(files, func(i, j int) bool {
		if !files[i].mtime.Equal(files[j].mtime) {
			return files[i].mtime.Before(files[j].mtime)
		}
		return files[i].name < files[j].name
	})

	idx := s.folders[folder]
	if idx == nil {
		idx = &index{next: 1, byKey: map[string]mail.UID{}}
		s.folders[folder] = idx
	}
	idx.files = make(map[mail.UID]string, len(files))
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		k := key(f.name)
		uid, ok := idx.byKey[k]
		if !ok {
			uid = idx.next
			idx.next++
			idx.byKey[k] = uid
		}
		seen[k] = true
		idx.files[uid] = filepath.Join(dir, "cur", f.name)
	}
	for k := range idx.byKey {
		if !seen[k] {
			delete(idx.byKey, k)
		}
	}
	return idx, nil
}

// pathLocked finds the file of a message, rescanning when another program
// renamed it.
func (s *Store) pathLocked(folder string, uid mail.UID) (string, error) {
	if idx := s.folders[folder]; idx != nil {
		if p, ok := idx.files[uid]; ok {
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	idx, err := s.scanLocked(folder)
	if err != nil {
		return "", err
	}
	if p, ok := idx.files[uid]; ok {
		return p, nil
	}
	return "", fmt.Errorf("message %d: %w", uid, mail.ErrNotFound)
}

// Envelopes parses the headers of the given messages, in the order asked.
func (s *Store) Envelopes(_ context.Context, folder string, uids []mail.UID) ([]*mail.Envelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*mail.Envelope, 0, len(uids))
	for _, uid := range uids {
		p, err := s.pathLocked(folder, uid)
		if errors.Is(err, mail.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		out = append(out, envelope(uid, p, raw))
	}
	return out, nil
}

// Fetch reads one message.
func (s *Store) Fetch(_ context.Context, folder string, uid mail.UID) (*mail.Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.pathLocked(folder, uid)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	return &mail.Message{Envelope: envelope(uid, p, raw), Raw: raw}, nil
}

// envelope parses the header of a message file.
func envelope(uid mail.UID, path string, raw []byte) *mail.Envelope {
	var date time.Time
	if fi, err := os.Stat(path); err == nil {
		date = fi.ModTime()
	}
	return mailfile.Envelope(uid, raw, date, parseFlags(path), int64(len(raw)))
}

// Maildir info letters, in the ASCII order the spec wants.
var flagLetters = []struct {
	c byte
	f mail.Flag
}{
	{'D', mail.FlagDraft},
	{'F', mail.FlagFlagged},
	{'P', mail.FlagForwarded},
	{'R', mail.FlagAnswered},
	{'S', mail.FlagSeen},
	{'T', mail.FlagDeleted},
}

// key is the file name without its info part.
func key(name string) string {
	name = filepath.Base(name)
	if i := strings.Index(name, ":"); i >= 0 {
		return name[:i]
	}
	return name
}

func parseFlags(name string) mail.Flags {
	fs := mail.Flags{}
	name = filepath.Base(name)
	i := strings.Index(name, ":2,")
	if i < 0 {
		return fs
	}
	for _, c := range []byte(name[i+3:]) {
		for _, fl := range flagLetters {
			if fl.c == c {
				fs[fl.f] = true
			}
		}
	}
	return fs
}

func infoSuffix(fs mail.Flags) string { return info("", fs) }

// info is the ":2,LETTERS" part of a file name with the flags fs. Letters
// of name that NeoPine does not know (other programs' keywords, lower
// case) stay.
func info(name string, fs mail.Flags) string {
	var b []byte
	for _, fl := range flagLetters {
		if fs.Has(fl.f) {
			b = append(b, fl.c)
		}
	}
	if i := strings.Index(filepath.Base(name), ":2,"); i >= 0 {
		for _, c := range []byte(filepath.Base(name)[i+3:]) {
			if (c < 'A' || c > 'Z') && c != '/' && !slices.Contains(b, c) {
				b = append(b, c)
			}
		}
	}
	slices.Sort(b)
	return ":2," + string(b)
}

// SetFlags renames the files to carry the new flags.
func (s *Store) SetFlags(_ context.Context, folder string, uids []mail.UID, fl []mail.Flag, add bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, uid := range uids {
		p, err := s.pathLocked(folder, uid)
		if err != nil {
			return err
		}
		fs := parseFlags(p)
		for _, f := range fl {
			if add {
				fs[f] = true
			} else {
				delete(fs, f)
			}
		}
		np := filepath.Join(filepath.Dir(p), key(p)+info(p, fs))
		if np == p {
			continue
		}
		if err := mailfile.Rename(p, np); err != nil {
			return err
		}
		s.folders[folder].files[uid] = np
	}
	return nil
}

// Copy copies messages, flags included, into dest.
func (s *Store) Copy(_ context.Context, folder string, uids []mail.UID, dest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ddir, err := s.dir(dest)
	if err != nil {
		return err
	}
	if !isMaildir(ddir) {
		return fmt.Errorf("%s: %w", dest, mail.ErrNoFolder)
	}
	for _, uid := range uids {
		p, err := s.pathLocked(folder, uid)
		if err != nil {
			return err
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if _, err := deliver(ddir, raw, parseFlags(p)); err != nil {
			return err
		}
	}
	return nil
}

// Move renames messages into dest.
func (s *Store) Move(_ context.Context, folder string, uids []mail.UID, dest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ddir, err := s.dir(dest)
	if err != nil {
		return err
	}
	if !isMaildir(ddir) {
		return fmt.Errorf("%s: %w", dest, mail.ErrNoFolder)
	}
	sdir, err := s.dir(folder)
	if err != nil {
		return err
	}
	if sdir == ddir {
		return fmt.Errorf("cannot move %s into itself", dest)
	}
	for _, uid := range uids {
		p, err := s.pathLocked(folder, uid)
		if err != nil {
			return err
		}
		// Never over a file of the same name in dest: that message
		// would be lost. Such a message gets a new name.
		np := filepath.Join(ddir, "cur", filepath.Base(p))
		err = mailfile.Rename(p, np)
		if errors.Is(err, fs.ErrExist) {
			raw, rerr := os.ReadFile(p)
			if rerr != nil {
				return rerr
			}
			if _, err = deliver(ddir, raw, parseFlags(p)); err == nil {
				err = os.Remove(p)
			}
		}
		if err != nil {
			return err
		}
		mailfile.SyncDir(filepath.Join(ddir, "cur"))
		idx := s.folders[folder]
		delete(idx.files, uid)
		delete(idx.byKey, key(p))
	}
	return nil
}

// Expunge deletes the given messages flagged \Deleted (maildir "T"), or
// all of them when uids is nil.
func (s *Store) Expunge(_ context.Context, folder string, uids []mail.UID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	idx, err := s.scanLocked(folder)
	if err != nil {
		return err
	}
	for uid, p := range idx.files {
		if !parseFlags(p).Has(mail.FlagDeleted) || (uids != nil && !slices.Contains(uids, uid)) {
			continue
		}
		if err := os.Remove(p); err != nil {
			return err
		}
		delete(idx.files, uid)
		delete(idx.byKey, key(p))
	}
	return nil
}

// Append delivers a message into folder; date becomes its arrival time.
func (s *Store) Append(_ context.Context, folder string, raw []byte, fl []mail.Flag, date time.Time) error {
	dir, err := s.dir(folder)
	if err != nil {
		return err
	}
	if !isMaildir(dir) {
		return fmt.Errorf("%s: %w", folder, mail.ErrNoFolder)
	}
	p, err := deliver(dir, raw, mail.NewFlags(fl...))
	if err != nil {
		return err
	}
	if !date.IsZero() {
		_ = os.Chtimes(p, date, date) // the mtime orders maildir messages
	}
	return nil
}

var deliveries atomic.Int64

// deliver writes raw through tmp/ into cur/ under a unique name and returns
// the new path. The file and cur are on disk (fsync) when it returns: the
// caller may then remove the original.
func deliver(dir string, raw []byte, fl mail.Flags) (string, error) {
	host, _ := os.Hostname()
	host = strings.NewReplacer("/", `\057`, ":", `\072`).Replace(host)
	now := time.Now()
	name := fmt.Sprintf("%d.M%06dP%dQ%d.%s", now.Unix(), now.Nanosecond()/1000, os.Getpid(), deliveries.Add(1), host)
	if err := os.MkdirAll(filepath.Join(dir, "tmp"), 0o700); err != nil {
		return "", err
	}
	tmp := filepath.Join(dir, "tmp", name)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return "", err
	}
	p := filepath.Join(dir, "cur", name+infoSuffix(fl))
	if err := mailfile.Rename(tmp, p); err != nil {
		os.Remove(tmp)
		return "", err
	}
	mailfile.SyncDir(filepath.Join(dir, "cur"))
	return p, nil
}

// Search scans the messages for the query, case-insensitively.
func (s *Store) Search(ctx context.Context, folder string, q mail.Query) ([]mail.UID, error) {
	st, err := s.Open(ctx, folder)
	if err != nil {
		return nil, err
	}
	var out []mail.UID
	for _, uid := range st.UIDs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		m, err := s.Fetch(ctx, folder, uid)
		if errors.Is(err, mail.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if mailfile.Matches(m, q) {
			out = append(out, uid)
		}
	}
	return out, nil
}

// CreateFolder makes a Maildir++ subfolder.
func (s *Store) CreateFolder(_ context.Context, name string) error {
	dir, err := s.dir(name)
	if err != nil {
		return err
	}
	if dir == s.root {
		return errors.New("INBOX always exists")
	}
	if err := makeMaildir(dir); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, "maildirfolder"), os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return f.Close()
}

// DeleteFolder removes a subfolder and its messages.
func (s *Store) DeleteFolder(_ context.Context, name string) error {
	dir, err := s.dir(name)
	if err != nil {
		return err
	}
	if dir == s.root {
		return errors.New("cannot delete INBOX")
	}
	if !isMaildir(dir) {
		return fmt.Errorf("%s: %w", name, mail.ErrNoFolder)
	}
	s.mu.Lock()
	delete(s.folders, name)
	s.mu.Unlock()
	return os.RemoveAll(dir)
}

// RenameFolder renames a subfolder and the folders below it.
func (s *Store) RenameFolder(_ context.Context, from, to string) error {
	src, err := s.dir(from)
	if err != nil {
		return err
	}
	dst, err := s.dir(to)
	if err != nil {
		return err
	}
	if src == s.root || dst == s.root {
		return errors.New("cannot rename INBOX")
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("%s: already exists", to)
	}
	if !isMaildir(src) {
		return fmt.Errorf("%s: %w", from, mail.ErrNoFolder)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ents, err := os.ReadDir(s.root)
	if err != nil {
		return err
	}
	// All names are checked before anything moves: a rename that stops
	// half way would leave folders under the wrong names.
	prefix := delim + from + delim
	moves := [][2]string{}
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), prefix) {
			child := delim + to + delim + strings.TrimPrefix(e.Name(), prefix)
			if _, err := os.Lstat(filepath.Join(s.root, child)); err == nil {
				return fmt.Errorf("%s: already exists", child[1:])
			}
			moves = append(moves, [2]string{filepath.Join(s.root, e.Name()), filepath.Join(s.root, child)})
		}
	}
	moves = append(moves, [2]string{src, dst})
	for _, m := range moves {
		if err := os.Rename(m[0], m[1]); err != nil {
			return err
		}
	}
	for name := range s.folders {
		if name == from || strings.HasPrefix(name, from+delim) {
			delete(s.folders, name)
		}
	}
	return nil
}
