package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tenox7/neopine/internal/backend/local"
	"github.com/tenox7/neopine/internal/backend/mailfile"
	"github.com/tenox7/neopine/internal/mail"
)

// FormatEML is the format of a new backup: one .eml file for each
// message, with every byte as the server gave it.
const FormatEML = "eml"

// Formats lists the formats a backup can have: eml, and every mailbox
// format NeoPine reads and writes (the ones of Pine).
func Formats() []string {
	out := []string{FormatEML}
	for _, name := range local.Formats() {
		if name != FormatEML {
			out = append(out, name)
		}
	}
	return out
}

// FormatInfo says in one line what a format is.
func FormatInfo(name string) string {
	switch name {
	case FormatEML:
		return "one .eml file for each message, every byte kept; any mail program opens them"
	case "maildir":
		return "one file for each message (Maildir), every byte kept; for mutt, Dovecot, NeoPine"
	case "mbox":
		return "one file for each folder; line ends become LF; for Pine, Thunderbird, Apple Mail"
	case "mmdf":
		return "one file for each folder (MMDF); line ends become LF; for Pine and Alpine"
	case "mh":
		return "one numbered file for each message (MH), every byte kept; for nmh, Pine, Alpine"
	case "mx":
		return "one numbered file for each message (MX), every byte kept; for Pine and Alpine"
	}
	return "Pine's " + strings.ToUpper(name) + " format, one file for each folder; line ends change; for Pine and Alpine"
}

// writer makes the mailboxes of one account in one format.
type writer interface {
	// id is the ID of a message from the server: of the bytes this
	// format keeps of it. The ID of a copy read from a mailbox is
	// exactID of what was read.
	id(raw []byte) string
	// suffix is the ending of a mailbox name (".mbox"); "" for eml.
	suffix() string
	// open opens the mailbox at rel (inside the backup folder). make =
	// false: a mailbox that does not exist gives fs.ErrNotExist.
	open(rel string, make bool) (box, error)
}

// box is the mailbox of one folder in the backup.
type box interface {
	// names lists the copies by file name, when each copy is a file
	// with a name (eml). named = false: this format has no names.
	names() (list []string, named bool, err error)
	// read returns the copy with this name.
	read(name string) ([]byte, error)
	// count is the number of copies.
	count() (int, error)
	// all calls fn with every copy. A copy that cannot be read (the
	// mailbox is damaged there) comes with its error and no bytes.
	all(fn func(raw []byte, err error) error) error
	// add writes one more copy. name is its file name, when it has one.
	// The copy lasts a power cut after sync.
	add(m *mail.Message, id string) (name string, err error)
	sync() error
	close() error
}

func newWriter(format string, f fsys, dir string) (writer, error) {
	if format == FormatEML {
		return &emlWriter{f: f}, nil
	}
	lf := local.Lookup(format)
	if lf == nil {
		return nil, fmt.Errorf("unknown backup format %q (have %s)", format, strings.Join(Formats(), ", "))
	}
	return &localWriter{f: f, dir: dir, format: lf}, nil
}

// ---- eml ----

type emlWriter struct{ f fsys }

func (w *emlWriter) id(raw []byte) string { return exactID(raw) }
func (w *emlWriter) suffix() string       { return "" }

func (w *emlWriter) open(rel string, make bool) (box, error) {
	if make {
		if err := w.f.MkdirAll(rel); err != nil {
			return nil, err
		}
	} else if fi, err := w.f.Lstat(rel); err != nil {
		return nil, err
	} else if !fi.IsDir() {
		return nil, fmt.Errorf("%s: not a directory", rel)
	}
	return &emlBox{f: w.f, dir: rel}, nil
}

// emlBox is a directory of .eml files. The directories of subfolders are
// in it too; their names never end in .eml (folderPath).
type emlBox struct {
	f     fsys
	dir   string
	wrote bool
}

func (b *emlBox) names() ([]string, bool, error) {
	ents, err := b.f.ReadDir(b.dir)
	if err != nil {
		return nil, true, err
	}
	var out []string
	for _, e := range ents {
		name := e.Name()
		switch {
		case isTemp(name):
			// Half a file, left by a run that was killed.
			_ = b.f.Remove(path.Join(b.dir, name))
		case e.Type().IsRegular() && validEmlName(name):
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out, true, nil
}

func (b *emlBox) read(name string) ([]byte, error) {
	if !validEmlName(name) {
		return nil, fmt.Errorf("bad file name %q", name)
	}
	return b.f.ReadFile(path.Join(b.dir, name))
}

func (b *emlBox) count() (int, error) {
	l, _, err := b.names()
	return len(l), err
}

func (b *emlBox) all(fn func(raw []byte, err error) error) error {
	l, _, err := b.names()
	if err != nil {
		return err
	}
	for _, name := range l {
		if err := fn(b.read(name)); err != nil {
			return err
		}
	}
	return nil
}

// headerLimit: the file name of a message comes from this much of its
// header at most.
const headerLimit = 256 << 10

func (b *emlBox) add(m *mail.Message, id string) (string, error) {
	head := m.Raw[:mailfile.HeaderEnd(m.Raw)]
	if len(head) > headerLimit {
		head = head[:headerLimit]
	}
	env := mailfile.Envelope(0, head, time.Time{}, nil, 0)
	date := env.Date
	if date.IsZero() && m.Envelope != nil {
		date = m.Envelope.Date // when the server got it
	}
	for n := 1; n <= 10000; n++ {
		name := emlName(date, env.Subject, id, n)
		err := writeNew(b.f, path.Join(b.dir, name), m.Raw, date, false)
		if errors.Is(err, fs.ErrExist) {
			continue // another copy has this name
		}
		if err != nil {
			return "", err
		}
		b.wrote = true
		return name, nil
	}
	return "", fmt.Errorf("no free file name for message %s", id)
}

func (b *emlBox) sync() error {
	if !b.wrote {
		return nil
	}
	b.wrote = false
	return b.f.SyncDir(b.dir)
}

func (b *emlBox) close() error { return b.sync() }

// ---- the mailbox formats of the local backend ----

type localWriter struct {
	f      fsys
	dir    string // the backup folder, as the system names it
	format local.Format
}

func (w *localWriter) id(raw []byte) string { return exactID(local.Normalize(w.format, raw)) }

func (w *localWriter) suffix() string { return "." + w.format.Name() }

// noLinks makes sure that no level of rel is a symbolic link: the format
// code works with full paths, and a link would lead it out of the backup
// folder.
func noLinks(f fsys, rel string) error {
	p := ""
	for _, c := range strings.Split(rel, "/") {
		p = path.Join(p, c)
		fi, err := f.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if fi.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symbolic link: the backup does not write through links", p)
		}
	}
	return nil
}

func (w *localWriter) open(rel string, make bool) (box, error) {
	if !validRel(rel) {
		return nil, fmt.Errorf("bad mailbox path %q", rel)
	}
	if err := noLinks(w.f, rel); err != nil {
		return nil, err
	}
	full := filepath.Join(w.dir, filepath.FromSlash(rel))
	_, err := w.f.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist) && !make:
		return nil, err
	case errors.Is(err, fs.ErrNotExist):
		if err := w.f.MkdirAll(path.Dir(rel)); err != nil {
			return nil, err
		}
		if err := w.format.Create(full); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	}
	tmp := path.Join(stateDir, "tmp")
	if err := w.f.MkdirAll(tmp); err != nil {
		return nil, err
	}
	mb, err := w.format.Open(full, local.Options{TempDir: filepath.Join(w.dir, filepath.FromSlash(tmp))})
	if err != nil {
		return nil, err
	}
	return &localBox{mb: mb}, nil
}

type localBox struct{ mb local.Mailbox }

func (b *localBox) names() ([]string, bool, error) { return nil, false, nil }

func (b *localBox) read(string) ([]byte, error) {
	return nil, errors.New("no file names in this format")
}

func (b *localBox) count() (int, error) {
	msgs, err := b.mb.Scan()
	return len(msgs), err
}

func (b *localBox) all(fn func(raw []byte, err error) error) error {
	msgs, err := b.mb.Scan()
	if err != nil {
		return err
	}
	for _, m := range msgs {
		if err := fn(b.mb.Read(m.UID)); err != nil {
			return err
		}
	}
	return nil
}

func (b *localBox) add(m *mail.Message, _ string) (string, error) {
	var fl mail.Flags
	date := time.Time{}
	if m.Envelope != nil {
		fl = m.Envelope.Flags.Clone()
		date = m.Envelope.Date
	}
	// A copy in a backup is never marked for removal: a mail program
	// that opens the backup must not expunge it.
	delete(fl, mail.FlagDeleted)
	if date.IsZero() || date.Year() < 1970 || date.Year() > 9999 {
		date = time.Now()
	}
	return "", b.mb.Append(m.Raw, fl, date)
}

func (b *localBox) sync() error  { return b.mb.Sync() }
func (b *localBox) close() error { return b.mb.Close() }
