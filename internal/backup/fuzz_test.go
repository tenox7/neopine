package backup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

// FuzzVerifyDamage: any change of a byte in a mail file of a backup is
// found by the check. A change in a state file is found too, or changes
// nothing the check tells. The damage never makes a run write outside the
// rules, and one full run makes the backup whole again.
func FuzzVerifyDamage(f *testing.F) {
	f.Add(uint16(0), uint16(0), byte(1), false)
	f.Add(uint16(3), uint16(40), byte(0x20), false)
	f.Add(uint16(1), uint16(5), byte(0xff), true)
	f.Add(uint16(7), uint16(200), byte(0x80), true)
	f.Fuzz(func(t *testing.T, which, at uint16, xor byte, state bool) {
		if xor == 0 {
			return
		}
		w := newFaultWorld(t)
		w.whole("backup", w.want)
		var keys []string
		for _, k := range w.mem.keys(func(k string) bool {
			return strings.HasPrefix(k, foldKey(stateDir)+"/") == state && !strings.HasSuffix(k, "runs.log")
		}) {
			if len(w.mem.data(k)) > 0 {
				keys = append(keys, k)
			}
		}
		key := keys[int(which)%len(keys)]
		data := w.mem.data(key)
		i := int(at) % len(data)
		data[i] ^= xor
		w.mem.setData(key, data)

		c, err := Verify(context.Background(), w.opts())
		if !state {
			// A mail file: the check must see it.
			if err != nil || c.OK() || c.Changed != 1 || c.Missing != 0 {
				t.Fatalf("byte %d of %s changed (xor %#x): the check says %+v %v", i, key, xor, c, err)
			}
		} else if err == nil && c.OK() && c.Copies != w.want {
			// A state file: when the check passes, it must have checked
			// all copies.
			t.Fatalf("byte %d of %s changed: the check passes with %d copies of %d", i, key, c.Copies, w.want)
		}
		if len(w.mem.faults) > 0 {
			t.Fatal(w.mem.faults)
		}
		// A full run repairs it: the backup holds all mail again, and the
		// check is good.
		o := w.opts()
		o.Full = true
		o.Format = FormatEML // the format file may be the damaged one
		res, err := Run(context.Background(), o)
		if err != nil || len(res.Problems) > 0 {
			t.Fatalf("full run after the damage to %s: %v %s", key, err, resText(res))
		}
		if want := 0; !state {
			want = 1
			if res.New != want {
				t.Fatalf("full run: %d new, want %d", res.New, want)
			}
		} else if res.New != 0 {
			t.Fatalf("damage to the state file %s made the run write %d messages again", key, res.New)
		}
		if c, err := Verify(context.Background(), w.opts()); err != nil || !c.OK() {
			t.Fatalf("after the full run: %+v %v", c, err)
		}
		if len(w.mem.faults) > 0 {
			t.Fatal(w.mem.faults)
		}
	})
}

// FuzzOddServer: a server that answers anything: any folder names, UIDs
// twice, UID 0, any UIDVALIDITY, any bytes as mail, errors, no answer.
// The backup does not crash, breaks no rule of the file system, and holds
// only bytes the server gave; what it tells about itself is true (the
// check passes).
func FuzzOddServer(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16})
	f.Add([]byte("INBOX\x00../x\x00\xff\xfe\x00CON\x00a/b/c\x00\x00\x00"))
	f.Add([]byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0})
	f.Add([]byte{255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 255, 200, 100, 50, 25, 12, 6, 3, 1})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 400 {
			return
		}
		r := &byteReader{b: data}
		mem := newMemFS()
		given := map[string]bool{} // IDs of the bytes the server gave
		names := []string{"INBOX", "../x", "/abs", "CON", "a/b", ".", "", "x.eml", "\xff", "é", "é", "inbox", strings.Repeat("n", 300)}
		o := &oddStore{fakeStore: newFake("odd")}
		calls := 0
		o.folders = func() ([]mail.Folder, error) {
			if r.next()%16 == 0 {
				return nil, errors.New("LIST failed")
			}
			var out []mail.Folder
			for i, n := 0, int(r.next()%6); i < n; i++ {
				b := r.next()
				out = append(out, mail.Folder{Name: names[int(b)%len(names)], Delim: []string{"/", ".", "", "\\"}[b%4], NoSelect: b%11 == 0})
			}
			return out, nil
		}
		o.open = func(string) (*mail.FolderState, error) {
			switch b := r.next(); {
			case b%13 == 0:
				return nil, errors.New("SELECT failed")
			case b%17 == 0:
				return nil, nil
			}
			st := &mail.FolderState{UIDValidity: uint32(r.next() % 3), Flags: map[mail.UID]mail.Flags{}}
			for i, n := 0, int(r.next()%8); i < n; i++ {
				uid := mail.UID(r.next() % 6)
				if r.next()%9 == 0 {
					uid = 4294967295
				}
				st.UIDs = append(st.UIDs, uid)
			}
			return st, nil
		}
		o.fetch = func(_ string, uid mail.UID) (*mail.Message, error) {
			if calls++; calls > 200 {
				return nil, errors.New("too many fetches")
			}
			switch b := r.next(); {
			case b%7 == 0:
				return nil, errors.New("FETCH failed")
			case b%11 == 0:
				return nil, fmt.Errorf("no such message: %w", mail.ErrNotFound)
			case b%13 == 0:
				return nil, nil
			case b%17 == 0:
				return &mail.Message{}, nil
			default:
				raw := []byte(fmt.Sprintf("Subject: %d\n\n%d %d\n", b%5, uid%3, r.next()%4))
				if b%19 == 0 {
					raw = []byte{b, 0, 0xff, '\n'}
				}
				given[exactID(raw)] = true
				m := &mail.Message{Raw: raw}
				if b%2 == 0 {
					m.Envelope = &mail.Envelope{Flags: mail.NewFlags(mail.FlagSeen, mail.FlagDeleted)}
				}
				return m, nil
			}
		}
		opts := Options{Dir: filepath.Join(t.TempDir(), "bk"), Sources: []Source{o.source(), o.source()}, syncEvery: 1,
			wrapFS: func(fsys) fsys { return mem }}
		for round := 0; round < 3; round++ {
			opts.Full = round == 2
			res, err := Run(context.Background(), opts)
			if err != nil || res == nil {
				t.Fatalf("round %d: %v", round, err)
			}
			if len(mem.faults) > 0 {
				t.Fatalf("round %d: %s", round, strings.Join(mem.faults, "; "))
			}
			got, err := readBackup(opts)
			if err != nil {
				t.Fatal(err)
			}
			copies := 0
			for _, folders := range got {
				for folder, ids := range folders {
					for _, id := range ids {
						copies++
						if !given[id] {
							t.Fatalf("round %d: folder %q holds a message the server never gave (%s)", round, folder, id)
						}
					}
				}
			}
			c, err := Verify(context.Background(), opts)
			if err != nil || !c.OK() || c.Extra != 0 || c.Copies != copies {
				t.Fatalf("round %d: verify %+v %v; the backup has %d copies", round, c, err, copies)
			}
		}
	})
}

// FuzzStat: any bytes as the format file and as the log of the runs.
func FuzzStat(f *testing.F) {
	f.Add(sealJSON(meta{V: 1, Format: "eml"}), []byte(`{"time":"2026-12-15T10:00:00Z","status":"ok","new":3}`+"\n"))
	f.Add([]byte("{}"), []byte(""))
	f.Add([]byte(""), []byte("\n\n\n"))
	f.Add(sealJSON(meta{V: 1, Format: "mbox"}), []byte(`{"time":"x"}`+"\n"+`[1,2]`+"\n"+`{"time":"2026-12-15T10:00:00Z","status":"errors","errors":-5,"new":-1}`))
	f.Fuzz(func(t *testing.T, metaData, log []byte) {
		if len(metaData)+len(log) > 1<<16 {
			return
		}
		dir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(dir, stateDir), 0o700); err != nil {
			t.Fatal(err)
		}
		os.WriteFile(filepath.Join(dir, filepath.FromSlash(metaFile)), metaData, 0o600)
		os.WriteFile(filepath.Join(dir, filepath.FromSlash(runLog)), log, 0o600)
		info := Stat(dir)
		if !info.Exists {
			if info.Format != "" || info.Last != nil {
				t.Fatalf("no backup, and %+v", info)
			}
			return
		}
		if FormatInfo(info.Format) == "" {
			t.Fatalf("format %q", info.Format)
		}
		if info.Last != nil {
			if info.Last.Time.IsZero() {
				t.Fatal("a last run with no time")
			}
			_ = info.Last.Line()
		}
	})
}
