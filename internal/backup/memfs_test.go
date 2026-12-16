package backup

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
)

// memFS is a backup folder in memory, for tests: fast (no disk, no
// fsync), and it can fail. It checks what the backup does with it:
//
//   - every path is inside the folder and safe on every file system;
//   - a file gets its name (Link, Rename) only after its content is
//     synced, so a power cut never leaves half a file under a good name;
//   - like macOS and Windows, it takes names that differ only by case or
//     by Unicode spelling as one name (fold).
type memFS struct {
	mu    sync.Mutex
	files map[string]*memFile // key -> file
	dirs  map[string]string   // key -> name as made
	fold  bool

	ops     int   // calls so far
	failAt  int   // this call fails (0: none)
	failErr error // with this error
	dieAt   int   // this call and every later one fail: the program was killed
	dead    bool
	noLinks bool // Link is not supported (FAT)

	faults []string // rules the backup broke
}

type memFile struct {
	name   string // as made
	data   []byte
	synced bool
	mod    time.Time
}

var errDead = errors.New("memfs: the program was killed")

func newMemFS() *memFS {
	return &memFS{files: map[string]*memFile{}, dirs: map[string]string{"": ""}, fold: true, failErr: syscall.ENOSPC}
}

func (m *memFS) key(name string) string {
	name = path.Clean(name)
	if name == "." {
		name = ""
	}
	if m.fold {
		return foldKey(name)
	}
	return name
}

func (m *memFS) fault(format string, args ...any) {
	m.faults = append(m.faults, fmt.Sprintf(format, args...))
}

// check looks at a path the backup uses.
func (m *memFS) check(op, name string) {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") || !utf8.ValidString(name) {
		m.fault("%s %q: bad path", op, name)
		return
	}
	if len(name) > 2*maxRelPath+len(stateDir)+200 {
		m.fault("%s %q: path of %d bytes", op, name, len(name))
	}
	for i, c := range strings.Split(name, "/") {
		ok := validComponent(c)
		if !ok && (c == stateDir && i == 0 || isTemp(c)) {
			ok = validComponent(strings.TrimPrefix(c, "."))
		}
		if !ok {
			m.fault("%s %q: unsafe name %q", op, name, c)
		}
	}
}

// step counts a call and tells whether it fails.
func (m *memFS) step(op, name string) error {
	m.check(op, name)
	if m.dead {
		return errDead
	}
	m.ops++
	if m.dieAt > 0 && m.ops >= m.dieAt {
		m.dead = true
		return errDead
	}
	if m.failAt > 0 && m.ops == m.failAt {
		return &fs.PathError{Op: op, Path: name, Err: m.failErr}
	}
	return nil
}

func (m *memFS) parentOK(name string) bool {
	_, ok := m.dirs[m.key(path.Dir(name))]
	return ok
}

func (m *memFS) MkdirAll(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.step("mkdir", name); err != nil {
		return err
	}
	p := ""
	for _, c := range strings.Split(path.Clean(name), "/") {
		p = path.Join(p, c)
		if _, isFile := m.files[m.key(p)]; isFile {
			return &fs.PathError{Op: "mkdir", Path: p, Err: syscall.ENOTDIR}
		}
		if _, ok := m.dirs[m.key(p)]; !ok {
			m.dirs[m.key(p)] = p
		}
	}
	return nil
}

type memW struct {
	m    *memFS
	f    *memFile
	name string
}

func (w *memW) Write(p []byte) (int, error) {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	if w.m.dead {
		return 0, errDead
	}
	w.m.ops++
	switch {
	case w.m.dieAt > 0 && w.m.ops >= w.m.dieAt:
		// Killed in the middle of the write: half of it is in the file.
		w.m.dead = true
		w.f.data = append(w.f.data, p[:len(p)/2]...)
		w.f.synced = false
		return len(p) / 2, errDead
	case w.m.failAt > 0 && w.m.ops == w.m.failAt:
		w.f.data = append(w.f.data, p[:len(p)/2]...)
		w.f.synced = false
		return len(p) / 2, &fs.PathError{Op: "write", Path: w.name, Err: w.m.failErr}
	}
	w.f.data = append(w.f.data, p...)
	w.f.synced = false
	return len(p), nil
}

func (w *memW) Sync() error {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	if err := w.m.step("sync", w.name); err != nil {
		return err
	}
	w.f.synced = true
	return nil
}

func (w *memW) Close() error {
	w.m.mu.Lock()
	defer w.m.mu.Unlock()
	if w.m.dead {
		return errDead
	}
	return nil
}

func (m *memFS) Create(name string) (wfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.step("create", name); err != nil {
		return nil, err
	}
	k := m.key(name)
	if _, ok := m.files[k]; ok {
		return nil, &fs.PathError{Op: "create", Path: name, Err: fs.ErrExist}
	}
	if _, ok := m.dirs[k]; ok || !m.parentOK(name) {
		return nil, &fs.PathError{Op: "create", Path: name, Err: fs.ErrNotExist}
	}
	f := &memFile{name: path.Base(name), mod: time.Now()}
	m.files[k] = f
	return &memW{m: m, f: f, name: name}, nil
}

func (m *memFS) Append(name string) (wfile, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.step("append", name); err != nil {
		return nil, err
	}
	k := m.key(name)
	f, ok := m.files[k]
	if !ok {
		if _, isDir := m.dirs[k]; isDir || !m.parentOK(name) {
			return nil, &fs.PathError{Op: "append", Path: name, Err: fs.ErrNotExist}
		}
		f = &memFile{name: path.Base(name), mod: time.Now()}
		m.files[k] = f
	}
	return &memW{m: m, f: f, name: name}, nil
}

func (m *memFS) ReadFile(name string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.step("read", name); err != nil {
		return nil, err
	}
	f, ok := m.files[m.key(name)]
	if !ok {
		return nil, &fs.PathError{Op: "read", Path: name, Err: fs.ErrNotExist}
	}
	return append([]byte(nil), f.data...), nil
}

func (m *memFS) ReadHead(name string, n int) ([]byte, error) {
	data, err := m.ReadFile(name)
	if err != nil {
		return nil, err
	}
	return data[:min(n, len(data))], nil
}

type memEntry struct {
	name string
	dir  bool
	size int64
	mod  time.Time
}

func (e memEntry) Name() string               { return e.name }
func (e memEntry) IsDir() bool                { return e.dir }
func (e memEntry) Info() (fs.FileInfo, error) { return e, nil }
func (e memEntry) Size() int64                { return e.size }
func (e memEntry) ModTime() time.Time         { return e.mod }
func (e memEntry) Sys() any                   { return nil }
func (e memEntry) Type() fs.FileMode          { return e.Mode().Type() }
func (e memEntry) Mode() fs.FileMode {
	if e.dir {
		return fs.ModeDir | 0o700
	}
	return 0o600
}

func (m *memFS) ReadDir(name string) ([]fs.DirEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.step("readdir", name); err != nil {
		return nil, err
	}
	k := m.key(name)
	if _, ok := m.dirs[k]; !ok {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	var out []fs.DirEntry
	for fk, f := range m.files {
		if path.Dir(fk) == k || k == "" && !strings.Contains(fk, "/") {
			out = append(out, memEntry{name: f.name, size: int64(len(f.data)), mod: f.mod})
		}
	}
	for dk, d := range m.dirs {
		if dk != "" && (path.Dir(dk) == k || k == "" && !strings.Contains(dk, "/")) {
			out = append(out, memEntry{name: path.Base(d), dir: true})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}

func (m *memFS) Lstat(name string) (fs.FileInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.step("lstat", name); err != nil {
		return nil, err
	}
	k := m.key(name)
	if f, ok := m.files[k]; ok {
		return memEntry{name: f.name, size: int64(len(f.data)), mod: f.mod}, nil
	}
	if d, ok := m.dirs[k]; ok {
		return memEntry{name: path.Base(d), dir: true}, nil
	}
	return nil, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrNotExist}
}

func (m *memFS) Link(oldname, newname string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.check("link", newname)
	if err := m.step("link", oldname); err != nil {
		return err
	}
	if m.noLinks {
		return &fs.PathError{Op: "link", Path: newname, Err: syscall.EPERM}
	}
	f, ok := m.files[m.key(oldname)]
	if !ok {
		return &fs.PathError{Op: "link", Path: oldname, Err: fs.ErrNotExist}
	}
	nk := m.key(newname)
	if _, ok := m.files[nk]; ok {
		return &fs.PathError{Op: "link", Path: newname, Err: fs.ErrExist}
	}
	if _, ok := m.dirs[nk]; ok || !m.parentOK(newname) {
		return &fs.PathError{Op: "link", Path: newname, Err: fs.ErrExist}
	}
	if !f.synced {
		m.fault("link %s -> %s: the content is not synced yet", oldname, newname)
	}
	m.files[nk] = &memFile{name: path.Base(newname), data: f.data, synced: f.synced, mod: f.mod}
	return nil
}

func (m *memFS) Rename(oldname, newname string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.check("rename", newname)
	if err := m.step("rename", oldname); err != nil {
		return err
	}
	ok0 := m.key(oldname)
	f, ok := m.files[ok0]
	if !ok {
		return &fs.PathError{Op: "rename", Path: oldname, Err: fs.ErrNotExist}
	}
	nk := m.key(newname)
	if _, ok := m.dirs[nk]; ok || !m.parentOK(newname) {
		return &fs.PathError{Op: "rename", Path: newname, Err: fs.ErrExist}
	}
	if !f.synced {
		m.fault("rename %s -> %s: the content is not synced yet", oldname, newname)
	}
	delete(m.files, ok0)
	f.name = path.Base(newname)
	m.files[nk] = f
	return nil
}

func (m *memFS) Remove(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.step("remove", name); err != nil {
		return err
	}
	k := m.key(name)
	if f, ok := m.files[k]; ok {
		// The backup removes only its temporary files.
		if !isTemp(f.name) {
			m.fault("remove %s: the backup removed a file that is not temporary", name)
		}
		delete(m.files, k)
		return nil
	}
	return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrNotExist}
}

func (m *memFS) Chtimes(name string, t time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.step("chtimes", name); err != nil {
		return err
	}
	if f, ok := m.files[m.key(name)]; ok {
		f.mod = t
		return nil
	}
	return &fs.PathError{Op: "chtimes", Path: name, Err: fs.ErrNotExist}
}

func (m *memFS) SyncDir(name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.step("syncdir", name)
}

// revive is the start of the next program after a kill: the faults are
// off, the files are as they were left.
func (m *memFS) revive() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dead, m.dieAt, m.failAt, m.ops = false, 0, 0, 0
}

// names lists the files, sorted.
func (m *memFS) names() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.files))
	for k, f := range m.files {
		out = append(out, path.Join(path.Dir(k), f.name))
	}
	sort.Strings(out)
	return out
}

// tamper changes the backup as a person, a broken disk or a power cut
// could: it is not the backup that does this, so no rule is checked.
func (m *memFS) delete(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.files, key)
}

func (m *memFS) setData(key string, data []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f, ok := m.files[key]; ok {
		f.data = data
	}
}

func (m *memFS) data(key string) []byte {
	m.mu.Lock()
	defer m.mu.Unlock()
	if f, ok := m.files[key]; ok {
		return append([]byte(nil), f.data...)
	}
	return nil
}

// keys lists the keys of the files whose name matches keep.
func (m *memFS) keys(keep func(key string) bool) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for k := range m.files {
		if keep(k) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}
