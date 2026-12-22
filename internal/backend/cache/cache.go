// Package cache keeps a disk copy of what a mail.Store returns, so NeoPine
// starts fast and can show mail it has seen when the server cannot be
// reached.
//
// Folder lists, folder states (UIDs, flags, UIDVALIDITY) and envelopes go
// in a bbolt database; message bodies go in files. The server stays the
// truth: every Open syncs the cache with it, and a new UIDVALIDITY drops
// the folder's cache.
//
// When a call fails with a network error, the store goes offline: it then
// serves reads from the cache without asking the server, and refuses
// changes with mail.ErrOffline. Only Connect goes back to the server; call
// it to go back online.
package cache

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"go.etcd.io/bbolt"

	"github.com/tenox7/neopine/internal/mail"
)

// Options set up a cache.
type Options struct {
	Dir     string // one directory for each account
	MaxBody int64  // bodies larger than this are not kept; 0 = 25 MiB
}

// lockTimeout is how long Wrap waits for another NeoPine to let go of the
// database. Tests make it shorter.
var lockTimeout = time.Second

// Store is the caching store. Wrap returns it, or a variant that also
// implements mail.Watcher.
type Store struct {
	inner   mail.Store
	db      *bbolt.DB
	dir     string
	maxBody int64
	offline atomic.Bool
}

// watchStore is a Store whose inner store can watch folders.
type watchStore struct{ *Store }

// Watch passes through to the inner store.
func (w watchStore) Watch(ctx context.Context, folder string, changed func()) error {
	return w.inner.(mail.Watcher).Watch(ctx, folder, changed)
}

// Wrap puts a cache in front of inner. It fails when the cache cannot be
// opened, for example when another NeoPine uses it; then use inner as is.
func Wrap(inner mail.Store, o Options) (mail.Store, error) {
	if o.Dir == "" {
		return nil, errors.New("cache: no directory")
	}
	if err := os.MkdirAll(o.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("cache: %w", err)
	}
	path := filepath.Join(o.Dir, "cache.db")
	db, err := bbolt.Open(path, 0o600, &bbolt.Options{Timeout: lockTimeout})
	if err != nil {
		if errors.Is(err, bbolt.ErrTimeout) {
			return nil, fmt.Errorf("cache %s: in use by another program", path)
		}
		return nil, fmt.Errorf("cache %s: %w", path, err)
	}
	err = db.Update(func(tx *bbolt.Tx) error {
		_, err := tx.CreateBucketIfNotExists(bktTop)
		return err
	})
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("cache %s: %w", path, err)
	}
	if o.MaxBody <= 0 {
		o.MaxBody = 25 << 20
	}
	s := &Store{inner: inner, db: db, dir: o.Dir, maxBody: o.MaxBody}
	if _, ok := inner.(mail.Watcher); ok {
		return watchStore{s}, nil
	}
	return s, nil
}

// Offline tells whether the store serves only cached mail.
func (s *Store) Offline() bool { return s.offline.Load() }

// Unwrap returns the store behind the cache.
func (s *Store) Unwrap() mail.Store { return s.inner }

// --- errors ---

// isNetErr tells network failures (worth going offline for) from server
// replies and login errors.
func isNetErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, mail.ErrOffline) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) {
		return true
	}
	for _, e := range []error{io.EOF, io.ErrUnexpectedEOF, net.ErrClosed, context.DeadlineExceeded} {
		if errors.Is(err, e) {
			return true
		}
	}
	for _, e := range netErrnos {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// offlineErr wraps err so that errors.Is(err, mail.ErrOffline) holds.
func offlineErr(err error) error {
	if err == nil || errors.Is(err, mail.ErrOffline) {
		if err == nil {
			return mail.ErrOffline
		}
		return err
	}
	return fmt.Errorf("%w: %w", mail.ErrOffline, err)
}

// failed records a network error: with a usable cache the store goes
// offline. It returns the error to give the caller.
func (s *Store) failed(err error) error {
	if !isNetErr(err) {
		return err
	}
	if s.hasFolders() {
		s.offline.Store(true)
	}
	return offlineErr(err)
}

// --- database layout ---
//
//	top bucket "neopine":         "folders" -> JSON []mail.Folder
//	bucket "f:<folder>":      "uidvalidity" -> 4 bytes, "uids" -> 4 bytes each
//	  sub-bucket "env":       UID -> JSON envelope (flags left out)
//	  sub-bucket "flags":     UID -> "f" + flags joined by spaces
//	  sub-bucket "body":      UID -> body size (a body file exists)

var (
	bktTop   = []byte("neopine")
	keyList  = []byte("folders")
	keyUV    = []byte("uidvalidity")
	keyUIDs  = []byte("uids")
	bktEnv   = []byte("env")
	bktFlags = []byte("flags")
	bktBody  = []byte("body")
)

func folderKey(name string) []byte { return []byte("f:" + name) }

func uidKey(u mail.UID) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], uint32(u))
	return b[:]
}

func keyUID(k []byte) mail.UID { return mail.UID(binary.BigEndian.Uint32(k)) }

func packUIDs(uids []mail.UID) []byte {
	b := make([]byte, 4*len(uids))
	for i, u := range uids {
		binary.BigEndian.PutUint32(b[4*i:], uint32(u))
	}
	return b
}

func unpackUIDs(b []byte) []mail.UID {
	out := make([]mail.UID, len(b)/4)
	for i := range out {
		out[i] = mail.UID(binary.BigEndian.Uint32(b[4*i:]))
	}
	return out
}

func encodeFlags(fs mail.Flags) []byte {
	list := make([]string, 0, len(fs))
	for f, on := range fs {
		if on {
			list = append(list, string(f))
		}
	}
	sort.Strings(list)
	return []byte("f" + strings.Join(list, " "))
}

func decodeFlags(b []byte) mail.Flags {
	fs := mail.Flags{}
	if len(b) < 1 {
		return fs
	}
	for _, f := range strings.Fields(string(b[1:])) {
		fs[mail.Flag(f)] = true
	}
	return fs
}

// sub returns a sub-bucket of the folder bucket, making it when writable.
func sub(fb *bbolt.Bucket, name []byte) *bbolt.Bucket {
	if fb == nil {
		return nil
	}
	if b := fb.Bucket(name); b != nil {
		return b
	}
	if !fb.Writable() {
		return nil
	}
	b, err := fb.CreateBucket(name)
	if err != nil {
		return nil
	}
	return b
}

func uidValidity(fb *bbolt.Bucket) uint32 {
	if fb == nil {
		return 0
	}
	if v := fb.Get(keyUV); len(v) == 4 {
		return binary.BigEndian.Uint32(v)
	}
	return 0
}

// --- body files ---

func (s *Store) folderDir(folder string) string {
	h := sha1.Sum([]byte(folder))
	return filepath.Join(s.dir, "bodies", hex.EncodeToString(h[:8]))
}

func (s *Store) bodyPath(folder string, uv uint32, uid mail.UID) string {
	return filepath.Join(s.folderDir(folder), strconv.FormatUint(uint64(uv), 10), strconv.FormatUint(uint64(uid), 10)+".eml")
}

// writeFile writes atomically: a temporary file renamed into place.
func writeFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(f.Name(), 0o600)
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// --- cache reads and writes ---

func (s *Store) hasFolders() bool {
	ok := false
	s.db.View(func(tx *bbolt.Tx) error {
		ok = tx.Bucket(bktTop).Get(keyList) != nil
		return nil
	})
	return ok
}

func (s *Store) cachedFolders() ([]mail.Folder, bool) {
	var list []mail.Folder
	ok := false
	s.db.View(func(tx *bbolt.Tx) error {
		if v := tx.Bucket(bktTop).Get(keyList); v != nil {
			ok = json.Unmarshal(v, &list) == nil
		}
		return nil
	})
	return list, ok
}

func (s *Store) saveFolders(list []mail.Folder) {
	b, err := json.Marshal(list)
	if err != nil {
		return
	}
	s.db.Update(func(tx *bbolt.Tx) error {
		return tx.Bucket(bktTop).Put(keyList, b)
	})
}

// cachedState returns the folder state saved at the last Open.
func (s *Store) cachedState(folder string) (*mail.FolderState, bool) {
	var st *mail.FolderState
	s.db.View(func(tx *bbolt.Tx) error {
		fb := tx.Bucket(folderKey(folder))
		if fb == nil || fb.Get(keyUIDs) == nil {
			return nil
		}
		st = &mail.FolderState{Name: folder, UIDValidity: uidValidity(fb), Flags: map[mail.UID]mail.Flags{}}
		st.UIDs = unpackUIDs(fb.Get(keyUIDs))
		if b := fb.Bucket(bktFlags); b != nil {
			b.ForEach(func(k, v []byte) error {
				st.Flags[keyUID(k)] = decodeFlags(v)
				return nil
			})
		}
		return nil
	})
	return st, st != nil
}

// syncState saves a fresh folder state from the server. A new
// UIDVALIDITY drops the folder's cache; UIDs that are gone are pruned.
func (s *Store) syncState(st *mail.FolderState) {
	var gone []mail.UID
	var oldUV uint32
	dropAll := false
	s.db.Update(func(tx *bbolt.Tx) error {
		fb, err := tx.CreateBucketIfNotExists(folderKey(st.Name))
		if err != nil {
			return err
		}
		oldUV = uidValidity(fb)
		if oldUV != 0 && oldUV != st.UIDValidity {
			dropAll = true
			for _, n := range [][]byte{bktEnv, bktFlags, bktBody} {
				if fb.Bucket(n) != nil {
					if err := fb.DeleteBucket(n); err != nil {
						return err
					}
				}
			}
		}
		live := make(map[mail.UID]bool, len(st.UIDs))
		for _, u := range st.UIDs {
			live[u] = true
		}
		// Prune UIDs that are gone.
		seen := map[mail.UID]bool{}
		for _, n := range [][]byte{bktEnv, bktFlags, bktBody} {
			b := fb.Bucket(n)
			if b == nil {
				continue
			}
			var dead [][]byte
			b.ForEach(func(k, _ []byte) error {
				if !live[keyUID(k)] {
					dead = append(dead, slices.Clone(k))
				}
				return nil
			})
			for _, k := range dead {
				if bytes.Equal(n, bktBody) && !seen[keyUID(k)] {
					seen[keyUID(k)] = true
					gone = append(gone, keyUID(k))
				}
				if err := b.Delete(k); err != nil {
					return err
				}
			}
		}
		// Save flags; skip unchanged ones to keep the write small.
		if fl := sub(fb, bktFlags); fl != nil {
			for uid, fs := range st.Flags {
				v := encodeFlags(fs)
				if !bytes.Equal(fl.Get(uidKey(uid)), v) {
					if err := fl.Put(uidKey(uid), v); err != nil {
						return err
					}
				}
			}
		}
		var uv [4]byte
		binary.BigEndian.PutUint32(uv[:], st.UIDValidity)
		if err := fb.Put(keyUV, uv[:]); err != nil {
			return err
		}
		return fb.Put(keyUIDs, packUIDs(st.UIDs))
	})
	if dropAll {
		os.RemoveAll(s.folderDir(st.Name))
		return
	}
	for _, uid := range gone {
		os.Remove(s.bodyPath(st.Name, oldUV, uid))
	}
}

// cachedEnvelopes returns the cached envelopes of uids, flags overlaid.
func (s *Store) cachedEnvelopes(folder string, uids []mail.UID) map[mail.UID]*mail.Envelope {
	out := map[mail.UID]*mail.Envelope{}
	s.db.View(func(tx *bbolt.Tx) error {
		fb := tx.Bucket(folderKey(folder))
		eb := sub(fb, bktEnv)
		if eb == nil {
			return nil
		}
		fl := sub(fb, bktFlags)
		for _, uid := range uids {
			v := eb.Get(uidKey(uid))
			if v == nil {
				continue
			}
			e := &mail.Envelope{}
			if json.Unmarshal(v, e) != nil {
				continue
			}
			e.UID = uid
			e.Flags = mail.Flags{}
			if fl != nil {
				if fv := fl.Get(uidKey(uid)); fv != nil {
					e.Flags = decodeFlags(fv)
				}
			}
			out[uid] = e
		}
		return nil
	})
	return out
}

// saveEnvelopes stores envelopes and their (fresh) flags.
func (s *Store) saveEnvelopes(folder string, envs []*mail.Envelope) {
	if len(envs) == 0 {
		return
	}
	s.db.Update(func(tx *bbolt.Tx) error {
		fb, err := tx.CreateBucketIfNotExists(folderKey(folder))
		if err != nil {
			return err
		}
		eb, fl := sub(fb, bktEnv), sub(fb, bktFlags)
		if eb == nil || fl == nil {
			return errors.New("cache: no bucket")
		}
		for _, e := range envs {
			if e == nil {
				continue
			}
			c := *e
			c.Flags = nil
			b, err := json.Marshal(&c)
			if err != nil {
				continue
			}
			if err := eb.Put(uidKey(e.UID), b); err != nil {
				return err
			}
			if e.Flags != nil {
				if err := fl.Put(uidKey(e.UID), encodeFlags(e.Flags)); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// changeFlags adds or removes flags in the cache.
func (s *Store) changeFlags(folder string, uids []mail.UID, flags []mail.Flag, add bool) {
	s.db.Update(func(tx *bbolt.Tx) error {
		fb := tx.Bucket(folderKey(folder))
		fl := sub(fb, bktFlags)
		if fl == nil {
			return nil
		}
		for _, uid := range uids {
			fs := decodeFlags(fl.Get(uidKey(uid)))
			for _, f := range flags {
				if add {
					fs[f] = true
				} else {
					delete(fs, f)
				}
			}
			if err := fl.Put(uidKey(uid), encodeFlags(fs)); err != nil {
				return err
			}
		}
		return nil
	})
}

// removeUIDs drops messages from a folder's cache. With onlyDeleted, it
// drops only those whose cached flags have \Deleted (or are unknown).
func (s *Store) removeUIDs(folder string, uids []mail.UID, onlyDeleted bool) {
	var uv uint32
	var removed []mail.UID
	s.db.Update(func(tx *bbolt.Tx) error {
		fb := tx.Bucket(folderKey(folder))
		if fb == nil {
			return nil
		}
		uv = uidValidity(fb)
		fl := fb.Bucket(bktFlags)
		drop := map[mail.UID]bool{}
		for _, uid := range uids {
			if onlyDeleted && fl != nil {
				if v := fl.Get(uidKey(uid)); v != nil && !decodeFlags(v).Has(mail.FlagDeleted) {
					continue
				}
			}
			drop[uid] = true
		}
		for uid := range drop {
			removed = append(removed, uid)
			for _, n := range [][]byte{bktEnv, bktFlags, bktBody} {
				if b := fb.Bucket(n); b != nil {
					if err := b.Delete(uidKey(uid)); err != nil {
						return err
					}
				}
			}
		}
		if v := fb.Get(keyUIDs); v != nil {
			list := slices.DeleteFunc(unpackUIDs(v), func(u mail.UID) bool { return drop[u] })
			return fb.Put(keyUIDs, packUIDs(list))
		}
		return nil
	})
	for _, uid := range removed {
		os.Remove(s.bodyPath(folder, uv, uid))
	}
}

// deletedUIDs lists the cached UIDs flagged \Deleted.
func (s *Store) deletedUIDs(folder string) []mail.UID {
	var out []mail.UID
	s.db.View(func(tx *bbolt.Tx) error {
		fl := sub(tx.Bucket(folderKey(folder)), bktFlags)
		if fl == nil {
			return nil
		}
		return fl.ForEach(func(k, v []byte) error {
			if decodeFlags(v).Has(mail.FlagDeleted) {
				out = append(out, keyUID(k))
			}
			return nil
		})
	})
	return out
}

// dropFolder forgets everything about a folder.
func (s *Store) dropFolder(folder string) {
	s.db.Update(func(tx *bbolt.Tx) error {
		if tx.Bucket(folderKey(folder)) != nil {
			return tx.DeleteBucket(folderKey(folder))
		}
		return nil
	})
	os.RemoveAll(s.folderDir(folder))
}

// cachedBody returns a cached message, if any.
func (s *Store) cachedBody(folder string, uid mail.UID) (*mail.Message, bool) {
	var uv uint32
	has := false
	s.db.View(func(tx *bbolt.Tx) error {
		fb := tx.Bucket(folderKey(folder))
		uv = uidValidity(fb)
		if b := sub(fb, bktBody); b != nil {
			has = b.Get(uidKey(uid)) != nil
		}
		return nil
	})
	if !has || uv == 0 {
		return nil, false
	}
	raw, err := os.ReadFile(s.bodyPath(folder, uv, uid))
	if err != nil {
		return nil, false
	}
	env := s.cachedEnvelopes(folder, []mail.UID{uid})[uid]
	if env == nil {
		return nil, false
	}
	return &mail.Message{Envelope: env, Raw: raw}, true
}

// saveBody keeps a fetched message, when the folder's UIDVALIDITY is known.
func (s *Store) saveBody(folder string, m *mail.Message) {
	if m == nil || m.Envelope == nil || int64(len(m.Raw)) > s.maxBody {
		return
	}
	var uv uint32
	s.db.View(func(tx *bbolt.Tx) error {
		uv = uidValidity(tx.Bucket(folderKey(folder)))
		return nil
	})
	if uv == 0 {
		return
	}
	uid := m.Envelope.UID
	if writeFile(s.bodyPath(folder, uv, uid), m.Raw) != nil {
		return
	}
	s.saveEnvelopes(folder, []*mail.Envelope{m.Envelope})
	s.db.Update(func(tx *bbolt.Tx) error {
		fb := tx.Bucket(folderKey(folder))
		if fb == nil || uidValidity(fb) != uv {
			return nil
		}
		b := sub(fb, bktBody)
		if b == nil {
			return nil
		}
		return b.Put(uidKey(uid), []byte(strconv.Itoa(len(m.Raw))))
	})
}

// --- mail.Store ---

// Connect connects the inner store. When the server cannot be reached and
// the cache has mail, the store goes offline and the error wraps
// mail.ErrOffline.
func (s *Store) Connect(ctx context.Context) error {
	err := s.inner.Connect(ctx)
	if err == nil {
		s.offline.Store(false)
		return nil
	}
	if isNetErr(err) && s.hasFolders() {
		s.offline.Store(true)
		return offlineErr(err)
	}
	return err
}

// Close closes the inner store and the cache.
func (s *Store) Close() error {
	err := s.inner.Close()
	if cerr := s.db.Close(); err == nil {
		err = cerr
	}
	return err
}

func (s *Store) Folders(ctx context.Context) ([]mail.Folder, error) {
	if !s.Offline() {
		list, err := s.inner.Folders(ctx)
		if err == nil {
			s.saveFolders(list)
			return list, nil
		}
		if err = s.failed(err); !s.Offline() {
			return nil, err
		}
	}
	list, ok := s.cachedFolders()
	if !ok {
		return nil, mail.ErrOffline
	}
	return list, nil
}

// QuickSize: as the server store says; offline there are no sizes.
func (s *Store) QuickSize() bool {
	fs, ok := s.inner.(mail.FolderSizer)
	return ok && !s.Offline() && fs.QuickSize()
}

// FolderSize asks the server. The cache has not every message, so
// offline there is no size.
func (s *Store) FolderSize(ctx context.Context, folder string) (int64, error) {
	fs, ok := s.inner.(mail.FolderSizer)
	if !ok {
		return 0, mail.ErrNotSupported
	}
	if s.Offline() {
		return 0, mail.ErrOffline
	}
	n, err := fs.FolderSize(ctx, folder)
	if err != nil {
		return 0, s.failed(err)
	}
	return n, nil
}

func (s *Store) Status(ctx context.Context, folder string) (mail.Folder, error) {
	if !s.Offline() {
		f, err := s.inner.Status(ctx, folder)
		if err == nil {
			return f, nil
		}
		if err = s.failed(err); !s.Offline() {
			return mail.Folder{}, err
		}
	}
	f := mail.Folder{Name: folder, Messages: -1, Unseen: -1}
	found := false
	if list, ok := s.cachedFolders(); ok {
		for _, c := range list {
			if c.Name == folder {
				f, found = c, true
				break
			}
		}
	}
	if st, ok := s.cachedState(folder); ok {
		f.Messages, f.Unseen, found = len(st.UIDs), 0, true
		for _, u := range st.UIDs {
			if !st.Flags[u].Has(mail.FlagSeen) {
				f.Unseen++
			}
		}
	}
	if !found {
		return mail.Folder{}, mail.ErrOffline
	}
	return f, nil
}

func (s *Store) Open(ctx context.Context, folder string) (*mail.FolderState, error) {
	if !s.Offline() {
		st, err := s.inner.Open(ctx, folder)
		if err == nil {
			s.syncState(st)
			return st, nil
		}
		if err = s.failed(err); !s.Offline() {
			return nil, err
		}
	}
	st, ok := s.cachedState(folder)
	if !ok {
		return nil, fmt.Errorf("%q is not in the cache: %w", folder, mail.ErrOffline)
	}
	st.ReadOnly = true
	return st, nil
}

func (s *Store) Envelopes(ctx context.Context, folder string, uids []mail.UID) ([]*mail.Envelope, error) {
	have := s.cachedEnvelopes(folder, uids)
	var missing []mail.UID
	for _, u := range uids {
		if have[u] == nil {
			missing = append(missing, u)
		}
	}
	var ferr error
	if len(missing) > 0 {
		if s.Offline() {
			ferr = mail.ErrOffline
		} else {
			got, err := s.inner.Envelopes(ctx, folder, missing)
			if err != nil {
				ferr = s.failed(err)
			} else {
				s.saveEnvelopes(folder, got)
				for _, e := range got {
					if e != nil {
						have[e.UID] = e
					}
				}
			}
		}
	}
	if ferr != nil && (len(have) == 0 || !errors.Is(ferr, mail.ErrOffline)) {
		return nil, ferr
	}
	out := make([]*mail.Envelope, 0, len(uids))
	for _, u := range uids {
		if e := have[u]; e != nil {
			out = append(out, e)
		}
	}
	return out, nil
}

func (s *Store) Fetch(ctx context.Context, folder string, uid mail.UID) (*mail.Message, error) {
	if m, ok := s.cachedBody(folder, uid); ok {
		return m, nil
	}
	if s.Offline() {
		return nil, fmt.Errorf("message not in the cache: %w", mail.ErrOffline)
	}
	m, err := s.inner.Fetch(ctx, folder, uid)
	if err != nil {
		return nil, s.failed(err)
	}
	s.saveBody(folder, m)
	return m, nil
}

// online runs a change on the server; offline it refuses.
func (s *Store) online(fn func() error) error {
	if s.Offline() {
		return mail.ErrOffline
	}
	if err := fn(); err != nil {
		return s.failed(err)
	}
	return nil
}

func (s *Store) SetFlags(ctx context.Context, folder string, uids []mail.UID, flags []mail.Flag, add bool) error {
	err := s.online(func() error { return s.inner.SetFlags(ctx, folder, uids, flags, add) })
	if err == nil {
		s.changeFlags(folder, uids, flags, add)
	}
	return err
}

func (s *Store) Copy(ctx context.Context, folder string, uids []mail.UID, dest string) error {
	return s.online(func() error { return s.inner.Copy(ctx, folder, uids, dest) })
}

func (s *Store) Move(ctx context.Context, folder string, uids []mail.UID, dest string) error {
	err := s.online(func() error { return s.inner.Move(ctx, folder, uids, dest) })
	switch {
	case err == nil:
		s.removeUIDs(folder, uids, false)
	case errors.Is(err, mail.ErrLeftDeleted):
		s.changeFlags(folder, uids, []mail.Flag{mail.FlagDeleted}, true)
	}
	return err
}

// ExpungeAllOnly asks the inner store (mail.ExpungeChecker).
func (s *Store) ExpungeAllOnly(ctx context.Context) (bool, error) {
	c, ok := s.inner.(mail.ExpungeChecker)
	if !ok {
		return false, nil
	}
	var all bool
	err := s.online(func() error {
		var err error
		all, err = c.ExpungeAllOnly(ctx)
		return err
	})
	return all, err
}

func (s *Store) Expunge(ctx context.Context, folder string, uids []mail.UID) error {
	err := s.online(func() error { return s.inner.Expunge(ctx, folder, uids) })
	if err != nil {
		return err
	}
	if uids == nil {
		s.removeUIDs(folder, s.deletedUIDs(folder), false)
	} else {
		s.removeUIDs(folder, uids, true)
	}
	return nil
}

func (s *Store) Append(ctx context.Context, folder string, raw []byte, flags []mail.Flag, date time.Time) error {
	return s.online(func() error { return s.inner.Append(ctx, folder, raw, flags, date) })
}

func (s *Store) Search(ctx context.Context, folder string, q mail.Query) ([]mail.UID, error) {
	var out []mail.UID
	err := s.online(func() error {
		var err error
		out, err = s.inner.Search(ctx, folder, q)
		return err
	})
	return out, err
}

func (s *Store) CreateFolder(ctx context.Context, name string) error {
	return s.online(func() error { return s.inner.CreateFolder(ctx, name) })
}

func (s *Store) DeleteFolder(ctx context.Context, name string) error {
	err := s.online(func() error { return s.inner.DeleteFolder(ctx, name) })
	if err == nil {
		s.dropFolder(name)
	}
	return err
}

func (s *Store) RenameFolder(ctx context.Context, from, to string) error {
	err := s.online(func() error { return s.inner.RenameFolder(ctx, from, to) })
	if err == nil {
		s.dropFolder(from)
		s.dropFolder(to)
	}
	return err
}
