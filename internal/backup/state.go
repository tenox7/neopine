package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/tenox7/neopine/internal/mail"
)

// The state of a backup is in DIR/.neopine-backup. It says what the
// backup holds, so the next run gets only new mail. The mail itself is
// outside it, in one directory for each account.
//
// The state is a help, never the truth: when it is lost, cut or wrong, the
// next run reads the mail again and finds what the backup holds (the IDs
// of the copies). The backup then takes more time, and loses nothing.

const (
	stateDir     = ".neopine-backup"
	metaFile     = stateDir + "/backup.json"
	stateVersion = 1
	stateSuffix  = ".state"
)

// meta is DIR/.neopine-backup/backup.json: one format for one backup.
type meta struct {
	V      int    `json:"v"`
	Format string `json:"format"`
}

// acctMeta is account.json in the state directory of an account.
type acctMeta struct {
	V       int    `json:"v"`
	Account string `json:"account"`
}

// header is the first line of the state file of a folder.
type header struct {
	V      int    `json:"v"`
	Folder string `json:"folder"`
	Path   string `json:"path"` // the mailbox, inside the account directory
}

// record is one more line: something the backup did.
//
//	m  a copy of message UID was written (File: its name, eml only)
//	s  message UID is the message ID; the backup has it, no copy written
//	o  a copy was found in the mailbox that no line told about
//	x  the copy File is not in the mailbox any more
//	r  forget every copy (lines o with what the mailbox holds follow)
//	v  the folder has UIDVALIDITY UV now: forget every UID
type record struct {
	K     string `json:"k"`
	UV    uint32 `json:"uv,omitempty"`
	UID   uint32 `json:"uid,omitempty"`
	ID    string `json:"id,omitempty"`
	File  string `json:"file,omitempty"`
	Flags string `json:"fl,omitempty"` // the flags when the copy was made: S R F T D P
}

// Each line of a state file ends in " #" and a CRC-32 of the line before
// it. A line that a broken disk changed does not pass, and the backup
// reads that mail again: a wrong line could say that the backup has a
// message it does not have.
var crcTable = crc32.MakeTable(crc32.Castagnoli)

// seal adds the check and the line end to a line.
func seal(line []byte) []byte {
	return fmt.Appendf(line, " #%08x\n", crc32.Checksum(line, crcTable))
}

// unseal returns the line without its check; ok = false: the check is
// missing or wrong.
func unseal(line []byte) ([]byte, bool) {
	i := bytes.LastIndex(line, []byte(" #"))
	if i < 0 || len(line)-i != 10 {
		return nil, false
	}
	// The check as seal writes it: no other spelling of the number.
	if string(line[i+2:]) != fmt.Sprintf("%08x", crc32.Checksum(line[:i], crcTable)) {
		return nil, false
	}
	return line[:i], true
}

// sealJSON is a small state file: one sealed line.
func sealJSON(v any) []byte {
	line, _ := json.Marshal(v)
	return seal(line)
}

// unsealJSON reads a file that sealJSON made. ok = false: it is damaged.
func unsealJSON(data []byte, v any) bool {
	line, ok := unseal(bytes.TrimRight(data, "\r\n"))
	return ok && json.Unmarshal(line, v) == nil
}

// folderState is what the backup knows about one folder.
type folderState struct {
	name string // the folder on the server
	path string // its mailbox in the backup
	file string // the state file

	uv     uint32
	uids   map[mail.UID]string // UID (of uv) -> ID
	have   map[string]int      // ID -> copies in the mailbox
	files  map[string]string   // eml: file name -> ID
	flags  map[string]string   // eml: file name -> flags when the copy was made
	copies int                 // all copies

	onDisk  bool   // the state file exists and starts with the header
	lines   int    // record lines in the file
	pending []byte // lines not written yet
	dirty   bool   // write the file again, short, when the folder is done
}

func newFolderState(name, mailbox, file string) *folderState {
	return &folderState{name: name, path: mailbox, file: file,
		uids: map[mail.UID]string{}, have: map[string]int{}, files: map[string]string{}, flags: map[string]string{}}
}

func validID(id string) bool {
	if len(id) != idLen {
		return false
	}
	for i := 0; i < len(id); i++ {
		if c := id[i]; !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

// apply changes the state as record r says. It tells whether r was good.
func (s *folderState) apply(r record) bool {
	switch r.K {
	case "v":
		s.uv = r.UV
		s.uids = map[mail.UID]string{}
	case "m", "o":
		if !validID(r.ID) || r.File != "" && (!validEmlName(r.File) || s.files[r.File] != "") {
			return false
		}
		s.have[r.ID]++
		s.copies++
		if r.File != "" {
			s.files[r.File] = r.ID
			if r.Flags != "" {
				s.flags[r.File] = r.Flags
			}
		}
		if r.K == "m" && r.UV == s.uv {
			s.uids[mail.UID(r.UID)] = r.ID
		}
	case "s":
		if !validID(r.ID) {
			return false
		}
		if r.UV == s.uv {
			s.uids[mail.UID(r.UID)] = r.ID
		}
	case "x":
		id, ok := s.files[r.File]
		if !ok {
			return false
		}
		delete(s.files, r.File)
		delete(s.flags, r.File)
		s.drop(id)
	case "r":
		s.have = map[string]int{}
		s.files = map[string]string{}
		s.flags = map[string]string{}
		s.copies = 0
	default:
		return false
	}
	return true
}

func (s *folderState) drop(id string) {
	if s.have[id] > 1 {
		s.have[id]--
	} else {
		delete(s.have, id)
	}
	if s.copies > 0 {
		s.copies--
	}
}

// add does what r says and keeps the line for the file.
func (s *folderState) add(r record) {
	if !s.apply(r) {
		return
	}
	line, err := json.Marshal(r)
	if err != nil {
		return
	}
	s.pending = append(s.pending, seal(line)...)
}

func (s *folderState) headerLine() []byte {
	line, _ := json.Marshal(header{V: stateVersion, Folder: strings.ToValidUTF8(s.name, badRune), Path: s.path})
	return seal(line)
}

// stateFileName is the state file of a folder: a hash of its name, so any
// folder name gives a safe file name.
func stateFileName(acctDir, folder string) string {
	return path.Join(stateDir, acctDir, "f-"+nameHash(folder, 2*hashLen)+stateSuffix)
}

// readHeader reads the first line of a state file.
func readHeader(data []byte) (header, []byte, bool) {
	var h header
	i := bytes.IndexByte(data, '\n')
	if i < 0 {
		return h, nil, false
	}
	line, ok := unseal(data[:i])
	if !ok || json.Unmarshal(line, &h) != nil || h.V != stateVersion || !validRel(h.Path) {
		return header{}, nil, false
	}
	return h, data[i+1:], true
}

// loadFolderState reads the state of a folder. It never fails: a file
// that is missing, cut or wrong gives the part that is good, or an empty
// state.
func loadFolderState(f fsys, acctDir, name, mailbox string) *folderState {
	file := stateFileName(acctDir, name)
	data, err := f.ReadFile(file)
	if err != nil {
		s := newFolderState(name, mailbox, file)
		// No file: a new folder. A file that cannot be read is written
		// again when the folder is done.
		s.dirty = !errors.Is(err, fs.ErrNotExist)
		return s
	}
	return parseFolderState(data, name, file)
}

// parseFolderState reads the text of a state file.
func parseFolderState(data []byte, name, file string) *folderState {
	s := newFolderState(name, "", file)
	h, rest, ok := readHeader(data)
	if !ok || h.Folder != strings.ToValidUTF8(name, badRune) {
		s.dirty = true
		return s
	}
	s.path = h.Path
	s.onDisk = true
	for len(rest) > 0 {
		i := bytes.IndexByte(rest, '\n')
		if i < 0 {
			s.dirty = true // the last line was cut (a crash while it was written)
			break
		}
		var r record
		line, ok := unseal(rest[:i])
		if !ok || json.Unmarshal(line, &r) != nil || !s.apply(r) {
			// A line that is wrong: what follows may be wrong too.
			s.dirty = true
			break
		}
		s.lines++
		rest = rest[i+1:]
	}
	return s
}

// flush writes the lines that wait to the state file and syncs it.
func (s *folderState) flush(f fsys) error {
	if len(s.pending) == 0 && s.onDisk {
		return nil
	}
	if !s.onDisk || s.dirty {
		return s.rewrite(f)
	}
	w, err := f.Append(s.file)
	if err != nil {
		return err
	}
	_, err = w.Write(s.pending)
	if err == nil {
		err = w.Sync()
	}
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		// Part of the lines may be in the file: write it again next time.
		s.dirty = true
		return err
	}
	s.lines += bytes.Count(s.pending, []byte{'\n'})
	s.pending = nil
	return nil
}

// compactAfter: a state file with this many more lines than it needs is
// written again, short.
const compactAfter = 1000

// finish writes the state when the folder is done.
func (s *folderState) finish(f fsys) error {
	if s.lines+bytes.Count(s.pending, []byte{'\n'}) > 2*(len(s.uids)+s.copies)+compactAfter {
		s.dirty = true
	}
	return s.flush(f)
}

// rewrite writes the whole state as a new, short file.
func (s *folderState) rewrite(f fsys) error {
	var b bytes.Buffer
	b.Write(s.headerLine())
	n := 0
	put := func(r record) {
		line, _ := json.Marshal(r)
		b.Write(seal(line))
		n++
	}
	if s.uv != 0 {
		put(record{K: "v", UV: s.uv})
	}
	// Copies not yet given to a UID line, by ID.
	free := map[string][]string{}
	left := map[string]int{}
	for id, c := range s.have {
		left[id] = c
	}
	names := make([]string, 0, len(s.files))
	for name := range s.files {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		free[s.files[name]] = append(free[s.files[name]], name)
	}
	take := func(id string) (string, bool) {
		if left[id] == 0 {
			return "", false
		}
		left[id]--
		name := ""
		if l := free[id]; len(l) > 0 {
			name, free[id] = l[0], l[1:]
		}
		return name, true
	}
	uids := make([]mail.UID, 0, len(s.uids))
	for uid := range s.uids {
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	for _, uid := range uids {
		id := s.uids[uid]
		if name, ok := take(id); ok {
			put(record{K: "m", UV: s.uv, UID: uint32(uid), ID: id, File: name, Flags: s.flags[name]})
		} else {
			put(record{K: "s", UV: s.uv, UID: uint32(uid), ID: id})
		}
	}
	ids := make([]string, 0, len(left))
	for id := range left {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		for {
			name, ok := take(id)
			if !ok {
				break
			}
			put(record{K: "o", ID: id, File: name, Flags: s.flags[name]})
		}
	}
	if err := f.MkdirAll(path.Dir(s.file)); err != nil {
		return err
	}
	if err := writeNew(f, s.file, b.Bytes(), zeroTime, true); err != nil {
		return err
	}
	_ = f.SyncDir(path.Dir(s.file))
	s.onDisk, s.dirty, s.pending, s.lines = true, false, nil, n
	return nil
}

var zeroTime time.Time

// flagLetters is the short form of the flags in a state line.
func flagLetters(fl mail.Flags) string {
	var b strings.Builder
	for _, p := range []struct {
		f mail.Flag
		c byte
	}{{mail.FlagSeen, 'S'}, {mail.FlagAnswered, 'R'}, {mail.FlagFlagged, 'F'}, {mail.FlagDeleted, 'T'}, {mail.FlagDraft, 'D'}, {mail.FlagForwarded, 'P'}} {
		if fl.Has(p.f) {
			b.WriteByte(p.c)
		}
	}
	return b.String()
}
