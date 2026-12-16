package local

import (
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tenox7/neopine/internal/mail"
)

// Format is a mailbox format, such as mbox or MH. A format package
// registers its formats in its init function; cmd/neopine imports the
// format packages it ships.
type Format interface {
	// Name is the word used in the config: mbox, mmdf, mbx, mh...
	Name() string
	// Dir tells whether a mailbox of this format is a directory.
	Dir() bool
	// Detect tells whether path holds a mailbox of this format. For a
	// file, head is its start (up to 512 bytes, not empty). For a
	// directory, head is nil.
	Detect(path string, head []byte) bool
	// Create makes a new, empty mailbox at path, which does not exist.
	Create(path string) error
	// Delete removes the mailbox at path and its messages. A directory
	// mailbox that also holds subfolders must stay, with only its
	// messages removed, or Delete fails.
	Delete(path string) error
	// Open opens the mailbox at path.
	Open(path string, opt Options) (Mailbox, error)
}

// Normalizer is an optional Format interface, for a format that does not
// keep every byte of a message: it changes line ends, or takes header
// lines of its own out. Normalize returns the message as Read gives it
// back after Append. A format without it gives back the bytes it got.
type Normalizer interface {
	Normalize(raw []byte) []byte
}

// Normalize returns raw as a mailbox of format f gives it back.
func Normalize(f Format, raw []byte) []byte {
	if n, ok := f.(Normalizer); ok {
		return n.Normalize(raw)
	}
	return raw
}

// Options are given to Format.Open.
type Options struct {
	// TempDir is a folder of NeoPine's own. A format that rewrites a
	// file in place first writes the new part there (see Rewrite).
	TempDir string
	// Missing tells that the mailbox file may not exist yet (the system
	// inbox before the first mail). It is then empty, and the first
	// Append creates it.
	Missing bool
}

// Msg is one message as Scan returns it.
type Msg struct {
	UID   mail.UID
	Flags mail.Flags
	Date  time.Time // arrival time ("internal date")
	Size  int64     // size of what Read returns
}

// Mailbox is one open mailbox. The Store calls its methods one at a time.
//
// UIDs are given by the mailbox: numbers that grow in arrival order and
// stay the same while NeoPine runs. A UID is never used again for another
// message, also when other programs change the mailbox.
//
// Safety: Append and SetFlags must have the data on disk (fsync) when
// they return, or keep it for Sync. Remove may wait for Sync, but it
// must never remove other messages, also when the file changed since
// Scan (mail delivered, another program wrote it).
type Mailbox interface {
	// Scan rereads the mailbox when it changed and returns its messages,
	// oldest first. Removed messages are not in the list, also when
	// Remove waits for Sync.
	Scan() ([]Msg, error)
	// Header returns the header block of a message (blank line included).
	Header(uid mail.UID) ([]byte, error)
	// Read returns the whole message, without the format's own data
	// (mbox From line and Status headers).
	Read(uid mail.UID) ([]byte, error)
	// SetFlags adds (add=true) or removes flags.
	SetFlags(uids []mail.UID, flags []mail.Flag, add bool) error
	// Append adds a message. It is on disk when Append returns.
	Append(raw []byte, flags mail.Flags, date time.Time) error
	// Remove takes messages out of the mailbox for good. The store calls
	// it only for messages that are safe in another folder, or flagged
	// \Deleted and expunged by the user.
	Remove(uids []mail.UID) error
	// Sync writes the changes that wait in memory. Formats that write at
	// once return nil.
	Sync() error
	// ReadOnly tells that the mailbox cannot be changed.
	ReadOnly() bool
	// Close syncs and closes.
	Close() error
}

var (
	regMu   sync.RWMutex
	formats = map[string]Format{}
)

// detectOrder: the formats with a sure mark first. mbox last of the
// files: its test (a "From " line) is the weakest.
var detectOrder = []string{"mbx", "mtx", "tenex", "mmdf", "mbox", "mix", "mx", "maildir", "mh"}

// Register adds a format.
func Register(f Format) {
	regMu.Lock()
	defer regMu.Unlock()
	formats[f.Name()] = f
}

// Lookup returns the format with this name.
func Lookup(name string) Format {
	regMu.RLock()
	defer regMu.RUnlock()
	return formats[strings.ToLower(name)]
}

// Formats lists the registered format names.
func Formats() []string {
	regMu.RLock()
	defer regMu.RUnlock()
	var out []string
	for n := range formats {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func ordered() []Format {
	regMu.RLock()
	defer regMu.RUnlock()
	var out []Format
	for _, n := range detectOrder {
		if f := formats[n]; f != nil {
			out = append(out, f)
		}
	}
	var rest []string
	for n := range formats {
		if !slices.Contains(detectOrder, n) {
			rest = append(rest, n)
		}
	}
	sort.Strings(rest)
	for _, n := range rest {
		out = append(out, formats[n])
	}
	return out
}

// errNotMailbox: the path exists but is no mailbox NeoPine knows.
var errNotMailbox = fmt.Errorf("not a mailbox in a format NeoPine knows")

// Detect finds the format of the mailbox at path. An empty file is an
// empty mbox, as in Pine. A directory that is no mailbox gives
// (nil, nil): it only holds folders.
func Detect(path string) (Format, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if fi.IsDir() {
		for _, f := range ordered() {
			if f.Dir() && f.Detect(path, nil) {
				return f, nil
			}
		}
		return nil, nil
	}
	if !fi.Mode().IsRegular() {
		return nil, errNotMailbox
	}
	head, err := readHead(path)
	if err != nil {
		return nil, err
	}
	if len(head) == 0 {
		if f := Lookup("mbox"); f != nil {
			return f, nil
		}
		return nil, errNotMailbox
	}
	for _, f := range ordered() {
		if !f.Dir() && f.Detect(path, head) {
			return f, nil
		}
	}
	return nil, errNotMailbox
}

func readHead(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, 512)
	n, _ := f.Read(buf)
	return buf[:n], nil
}

// IsDigits tells whether s is a decimal number, like MH and MX message
// file names.
func IsDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// hidden names are format data, not folders.
func hidden(name string) bool { return strings.HasPrefix(name, ".") }

// skipChild tells whether a directory inside a mailbox directory is the
// format's own (maildir cur, new, tmp) and not a subfolder.
func skipChild(f Format, name string) bool {
	if f != nil && f.Name() == "maildir" {
		return name == "cur" || name == "new" || name == "tmp"
	}
	return false
}
