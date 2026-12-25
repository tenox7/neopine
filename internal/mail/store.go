package mail

import (
	"context"
	"errors"
	"time"
)

// Store is a mail backend: a set of folders that hold messages. IMAP, the
// demo store and maildir implement it. Every method may block on the
// network; the UI calls them off its event loop.
type Store interface {
	// Connect opens the session. Calling it again after an error reconnects.
	Connect(ctx context.Context) error
	// Close ends the session.
	Close() error

	// Folders lists every folder.
	Folders(ctx context.Context) ([]Folder, error)
	// Status returns the message and unseen counts of one folder.
	Status(ctx context.Context, folder string) (Folder, error)
	// Open selects a folder and returns its UIDs in arrival order.
	Open(ctx context.Context, folder string) (*FolderState, error)
	// Envelopes returns the envelopes of the given messages.
	Envelopes(ctx context.Context, folder string, uids []UID) ([]*Envelope, error)
	// Fetch returns one full message.
	Fetch(ctx context.Context, folder string, uid UID) (*Message, error)

	// SetFlags adds (add=true) or removes flags.
	SetFlags(ctx context.Context, folder string, uids []UID, flags []Flag, add bool) error
	// Copy copies messages to another folder of the same store.
	Copy(ctx context.Context, folder string, uids []UID, dest string) error
	// Move moves messages to another folder of the same store. It never
	// removes a message before its copy is safe. When the store cannot
	// remove the originals without also expunging other messages, it
	// leaves them flagged \Deleted and returns ErrLeftDeleted.
	Move(ctx context.Context, folder string, uids []UID, dest string) error
	// Expunge removes for good the given messages, which must be flagged
	// \Deleted. When the store cannot limit the expunge to them, it does
	// nothing and returns ErrExpungeAll. uids == nil removes every message
	// flagged \Deleted in the folder, also those flagged by other programs.
	Expunge(ctx context.Context, folder string, uids []UID) error
	// Append stores a raw message in a folder.
	Append(ctx context.Context, folder string, raw []byte, flags []Flag, date time.Time) error
	// Search returns the UIDs that match the query.
	Search(ctx context.Context, folder string, q Query) ([]UID, error)

	CreateFolder(ctx context.Context, name string) error
	DeleteFolder(ctx context.Context, name string) error
	RenameFolder(ctx context.Context, from, to string) error
}

// ReadOnlyStore is an optional Store interface: a store that never
// changes its mail (an Outlook data file). Every call that would change
// mail fails there, so the UI does not offer them.
type ReadOnlyStore interface {
	ReadOnly() bool
}

// Examiner is an optional Store interface: Examine makes the store open
// every folder read-only (IMAP EXAMINE). A store that only reads (the
// search of all folders) then changes nothing on the server, also not
// the \Recent flag that other programs show as new mail. Call it before
// Connect. A call that changes mail fails on such a store.
type Examiner interface {
	Examine()
}

// Watcher is an optional Store interface: it blocks until ctx is done and
// calls changed whenever the folder may have changed (IMAP IDLE).
type Watcher interface {
	Watch(ctx context.Context, folder string, changed func()) error
}

// ExpungeChecker is an optional Store interface. ExpungeAllOnly tells
// whether Expunge can only remove every \Deleted message of a folder (IMAP
// without UIDPLUS), so the UI can ask before it copies or removes anything.
type ExpungeChecker interface {
	ExpungeAllOnly(ctx context.Context) (bool, error)
}

// FolderSizer is an optional Store interface: the size of a folder, the
// bytes of all its messages (for mail in files: the bytes on the disk).
type FolderSizer interface {
	// QuickSize tells how FolderSize gets the number. True: the store
	// has it at hand (a file on the disk, STATUS=SIZE), so it can be
	// asked for every folder on the screen. False: the store must ask
	// for the size of every message, which takes long in a large folder.
	QuickSize() bool
	// FolderSize returns the size of a folder in bytes.
	FolderSize(ctx context.Context, folder string) (int64, error)
}

// Sender is a mail transport: SMTP, sendmail, or the demo loopback.
type Sender interface {
	Send(ctx context.Context, from string, rcpts []string, raw []byte) error
}

// Query is a search request. Empty fields match everything; Text matches
// headers and body.
type Query struct {
	Text    string
	From    string
	To      string
	Subject string
	Body    string
	Unseen  bool
	Flagged bool
	Deleted bool // flagged \Deleted
	Since   time.Time
	Before  time.Time
}

// Errors shared by backends.
var (
	ErrNotFound     = errors.New("not found")
	ErrNotSupported = errors.New("not supported by this backend")
	ErrNoFolder     = errors.New("no such folder")
	// ErrOffline: the server cannot be reached; only cached mail is shown.
	ErrOffline = errors.New("offline")
	// ErrLeftDeleted: Move copied the messages but could not remove the
	// originals safely, so they stay in the folder flagged \Deleted.
	ErrLeftDeleted = errors.New("copied; the originals stay marked deleted (the server cannot remove only them)")
	// ErrFolderChanged: the folder was made again on the server (a new
	// UIDVALIDITY), so the UIDs the caller has name other messages now.
	// Open the folder again.
	ErrFolderChanged = errors.New("the folder was made again on the server: nothing done, try again")
	// ErrExpungeAll: the server can only expunge every \Deleted message
	// of the folder at once.
	ErrExpungeAll = errors.New("the server can only expunge all deleted messages of the folder at once")
)

type uidValidityKey struct{}

// WithUIDValidity returns a context that says which UIDVALIDITY the UIDs
// of a call belong to. A store that has UIDVALIDITY (IMAP) then fails with
// ErrFolderChanged when the folder has another one now. Use it for a call
// that runs some time after the user chose the messages (a move that
// waited). 0 means: not known.
func WithUIDValidity(ctx context.Context, uv uint32) context.Context {
	if uv == 0 {
		return ctx
	}
	return context.WithValue(ctx, uidValidityKey{}, uv)
}

// UIDValidityOf returns the UIDVALIDITY given by WithUIDValidity, 0 when
// there is none.
func UIDValidityOf(ctx context.Context) uint32 {
	uv, _ := ctx.Value(uidValidityKey{}).(uint32)
	return uv
}
