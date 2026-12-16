package backup

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
)

func id(n int) string { return exactID([]byte(fmt.Sprint("message ", n))) }

// sameState tells whether two states know the same.
func sameState(a, b *folderState) bool {
	return a.uv == b.uv && a.copies == b.copies && a.path == b.path &&
		reflect.DeepEqual(a.uids, b.uids) && reflect.DeepEqual(a.have, b.have) &&
		reflect.DeepEqual(a.files, b.files) && reflect.DeepEqual(a.flags, b.flags)
}

func stateText(s *folderState) string {
	return fmt.Sprintf("uv=%d copies=%d path=%q uids=%v have=%v files=%v flags=%v", s.uv, s.copies, s.path, s.uids, s.have, s.files, s.flags)
}

// checkState fails when a state does not agree with itself.
func checkState(t testing.TB, s *folderState) {
	t.Helper()
	sum := 0
	for id, n := range s.have {
		if n <= 0 || !validID(id) {
			t.Fatalf("have[%q] = %d", id, n)
		}
		sum += n
	}
	if sum != s.copies {
		t.Fatalf("copies = %d, the sum is %d", s.copies, sum)
	}
	if len(s.files) > s.copies {
		t.Fatalf("%d files, %d copies", len(s.files), s.copies)
	}
	perID := map[string]int{}
	for name, id := range s.files {
		if !validEmlName(name) {
			t.Fatalf("file name %q", name)
		}
		perID[id]++
	}
	for id, n := range perID {
		if n > s.have[id] {
			t.Fatalf("%d files of %s, %d copies", n, id, s.have[id])
		}
	}
	for name := range s.flags {
		if _, ok := s.files[name]; !ok {
			t.Fatalf("flags of a file that is not there: %q", name)
		}
	}
	for _, id := range s.uids {
		if !validID(id) {
			t.Fatalf("uid with ID %q", id)
		}
	}
	if s.path != "" && !validRel(s.path) {
		t.Fatalf("path %q", s.path)
	}
}

// sample makes a state file with every kind of line.
func sample(t testing.TB, f fsys) *folderState {
	t.Helper()
	if err := f.MkdirAll(stateDir + "/a"); err != nil {
		t.Fatal(err)
	}
	s := loadFolderState(f, "a", "INBOX", "")
	s.path = "INBOX"
	s.add(record{K: "v", UV: 7})
	s.add(record{K: "m", UV: 7, UID: 1, ID: id(1), File: "one.eml", Flags: "SF"})
	s.add(record{K: "m", UV: 7, UID: 2, ID: id(2), File: "two.eml"})
	s.add(record{K: "s", UV: 7, UID: 3, ID: id(1)})
	s.add(record{K: "o", ID: id(3), File: "three.eml", Flags: "R"})
	s.add(record{K: "m", UV: 7, UID: 4, ID: id(1), File: "one-2.eml"})
	s.add(record{K: "x", File: "two.eml"})
	s.add(record{K: "s", UV: 7, UID: 5, ID: noneID})
	s.add(record{K: "o", ID: badID, File: "bad.eml"})
	if err := s.flush(f); err != nil {
		t.Fatal(err)
	}
	checkState(t, s)
	return s
}

func TestStateFile(t *testing.T) {
	f := newMemFS()
	s := sample(t, f)
	if s.copies != 4 || len(s.uids) != 5 || s.have[id(1)] != 2 || s.files["two.eml"] != "" || s.flags["one.eml"] != "SF" {
		t.Fatalf("state: %s", stateText(s))
	}
	got := loadFolderState(f, "a", "INBOX", "")
	lines := got.lines
	if !sameState(s, got) || got.dirty || !got.onDisk || lines == 0 {
		t.Fatalf("read back:\n %s\n %s\n dirty=%v lines=%d", stateText(s), stateText(got), got.dirty, got.lines)
	}
	// More lines are added to the file.
	got.add(record{K: "m", UV: 7, UID: 9, ID: id(9), File: "nine.eml"})
	if err := got.flush(f); err != nil {
		t.Fatal(err)
	}
	again := loadFolderState(f, "a", "INBOX", "")
	if !sameState(got, again) || again.lines != lines+1 {
		t.Fatalf("after one more line: %s", stateText(again))
	}
	// Written again, short: the same state in fewer lines.
	again.dirty = true
	if err := again.flush(f); err != nil {
		t.Fatal(err)
	}
	short := loadFolderState(f, "a", "INBOX", "")
	if !sameState(again, short) || short.dirty || short.lines > lines+1 {
		t.Fatalf("short:\n %s\n %s\n lines=%d", stateText(again), stateText(short), short.lines)
	}
	checkState(t, short)
	// A new UIDVALIDITY forgets the UIDs and keeps the copies.
	short.add(record{K: "v", UV: 8})
	if len(short.uids) != 0 || short.copies != 5 {
		t.Fatalf("after a new UIDVALIDITY: %s", stateText(short))
	}
	// A line for another UIDVALIDITY tells nothing about the UIDs now.
	short.add(record{K: "s", UV: 7, UID: 1, ID: id(1)})
	if len(short.uids) != 0 {
		t.Fatalf("a line of an old UIDVALIDITY was used: %s", stateText(short))
	}
	if len(f.faults) > 0 {
		t.Fatal(f.faults)
	}
}

// TestStateOtherFolder: a state file is used only for its own folder.
func TestStateOtherFolder(t *testing.T) {
	f := newMemFS()
	sample(t, f)
	data := f.data(f.key(stateFileName("a", "INBOX")))
	// The same bytes under the name of another folder.
	w, _ := f.Create(stateFileName("a", "Sent"))
	w.Write(data)
	w.Close()
	got := loadFolderState(f, "a", "Sent", "")
	if got.copies != 0 || len(got.uids) != 0 || !got.dirty || got.path != "" {
		t.Fatalf("the state of INBOX was used for Sent: %s", stateText(got))
	}
}

// TestStateBadLines: lines that are wrong are not used.
func TestStateBadLines(t *testing.T) {
	s := newFolderState("x", "x", "f")
	for _, r := range []record{
		{K: "m", ID: "short"},
		{K: "m", ID: strings.Repeat("g", 32)},
		{K: "m", ID: strings.ToUpper(id(1))},
		{K: "m", ID: id(1), File: "../x.eml"},
		{K: "m", ID: id(1), File: "x"},
		{K: "m", ID: id(1), File: ".x.eml"},
		{K: "m", ID: id(1), File: "a/b.eml"},
		{K: "o", ID: ""},
		{K: "s", ID: "x"},
		{K: "x", File: "not-there.eml"},
		{K: "?"},
		{},
	} {
		if s.apply(r) {
			t.Errorf("line %+v was used", r)
		}
	}
	// The same file name twice is wrong too.
	if !s.apply(record{K: "o", ID: id(1), File: "a.eml"}) || s.apply(record{K: "o", ID: id(2), File: "a.eml"}) {
		t.Error("a file name twice")
	}
	checkState(t, s)
}

// TestStateCut: a state file cut at any byte gives the lines before the
// cut, and never a wrong line.
func TestStateCut(t *testing.T) {
	f := newMemFS()
	sample(t, f)
	key := f.key(stateFileName("a", "INBOX"))
	data := f.data(key)
	lines := bytes.SplitAfter(data, []byte("\n"))
	// prefix[n] is the state after the header and n lines.
	prefix := []*folderState{}
	for n := 0; n < len(lines); n++ {
		prefix = append(prefix, parseFolderState(bytes.Join(lines[:n+1], nil), "INBOX", "f"))
	}
	for cut := 0; cut <= len(data); cut++ {
		got := parseFolderState(data[:cut], "INBOX", "f")
		checkState(t, got)
		whole := bytes.Count(data[:cut], []byte("\n")) // lines before the cut, the header too
		if whole == 0 {
			if got.copies != 0 || len(got.uids) != 0 || got.onDisk {
				t.Fatalf("cut at %d (in the header): %s", cut, stateText(got))
			}
			continue
		}
		if !sameState(got, prefix[whole-1]) {
			t.Fatalf("cut at %d: %s\nwant %s", cut, stateText(got), stateText(prefix[whole-1]))
		}
		if dirty := cut < len(data) && data[cut-1] != '\n'; got.dirty != dirty {
			t.Fatalf("cut at %d: dirty = %v", cut, got.dirty)
		}
	}
}

// TestStateBitRot: any one bit of a state file that changes is seen. The
// state then holds the lines before it, and no line that is not true.
func TestStateBitRot(t *testing.T) {
	f := newMemFS()
	sample(t, f)
	data := f.data(f.key(stateFileName("a", "INBOX")))
	lines := bytes.SplitAfter(data, []byte("\n"))
	prefix := []*folderState{}
	for n := 0; n < len(lines); n++ {
		prefix = append(prefix, parseFolderState(bytes.Join(lines[:n+1], nil), "INBOX", "f"))
	}
	for i := range data {
		for bit := 0; bit < 8; bit++ {
			bad := append([]byte(nil), data...)
			bad[i] ^= 1 << bit
			got := parseFolderState(bad, "INBOX", "f")
			checkState(t, got)
			line := bytes.Count(data[:i], []byte("\n")) // the line of the changed byte
			if line == 0 {
				if got.copies != 0 || len(got.uids) != 0 {
					t.Fatalf("byte %d bit %d (header): %s", i, bit, stateText(got))
				}
				continue
			}
			if !sameState(got, prefix[line-1]) {
				t.Fatalf("byte %d bit %d (line %d): the change was not seen\n got %s\nwant %s", i, bit, line, stateText(got), stateText(prefix[line-1]))
			}
			if !got.dirty {
				t.Fatalf("byte %d bit %d: not marked to be written again", i, bit)
			}
		}
	}
}

func TestSeal(t *testing.T) {
	for _, s := range []string{"", "x", `{"k":"m"}`, "a #12345678", " #", strings.Repeat("y", 1000), "\x00\xff"} {
		line := seal([]byte(s))
		if line[len(line)-1] != '\n' {
			t.Fatalf("%q: no line end", s)
		}
		got, ok := unseal(line[:len(line)-1])
		if !ok || string(got) != s {
			t.Fatalf("unseal(seal(%q)) = %q, %v", s, got, ok)
		}
	}
	for _, s := range []string{"", "x", " #", " #1234567", "x #1234567g", "x #00000000", "x #123456789", `{"k":"m"} #`} {
		if _, ok := unseal([]byte(s)); ok {
			t.Errorf("unseal(%q) passed", s)
		}
	}
}

// TestStateCompact: a state file does not grow without end.
func TestStateCompact(t *testing.T) {
	f := newMemFS()
	f.MkdirAll(stateDir + "/a")
	s := loadFolderState(f, "a", "INBOX", "")
	s.path = "INBOX"
	s.add(record{K: "m", UV: 1, UID: 1, ID: id(1)})
	for round := 2; round < 40; round++ {
		// The folder gets new UIDs again and again.
		s.add(record{K: "v", UV: uint32(round)})
		for uid := 1; uid <= 100; uid++ {
			s.add(record{K: "s", UV: uint32(round), UID: uint32(uid), ID: id(1)})
		}
		if err := s.finish(f); err != nil {
			t.Fatal(err)
		}
		s = loadFolderState(f, "a", "INBOX", "")
		if s.lines > 2*(100+1)+compactAfter+200 {
			t.Fatalf("round %d: %d lines", round, s.lines)
		}
	}
	if len(s.uids) != 100 || s.copies != 1 || s.uv != 39 {
		t.Fatalf("state: uv=%d copies=%d uids=%d", s.uv, s.copies, len(s.uids))
	}
}

func TestFlagLetters(t *testing.T) {
	fl := mail.NewFlags(mail.FlagSeen, mail.FlagAnswered, mail.FlagFlagged, mail.FlagDeleted, mail.FlagDraft, mail.FlagForwarded, "Other")
	if got := flagLetters(fl); got != "SRFTDP" {
		t.Errorf("flagLetters = %q", got)
	}
	if got := flagLetters(nil); got != "" {
		t.Errorf("flagLetters(nil) = %q", got)
	}
}

// fuzzState reads data as a state file and checks what comes out.
func fuzzState(t *testing.T, data []byte) {
	s := parseFolderState(data, "INBOX", stateFileName("a", "INBOX"))
	checkState(t, s)
	if !s.onDisk {
		if s.copies != 0 || len(s.uids) != 0 || s.path != "" {
			t.Fatalf("a file with no good header gave: %s", stateText(s))
		}
		return
	}
	// Written again, the state is the same.
	m := newMemFS()
	m.MkdirAll(stateDir + "/a")
	if err := s.rewrite(m); err != nil {
		t.Fatal(err)
	}
	if len(m.faults) > 0 {
		t.Fatal(m.faults)
	}
	back := loadFolderState(m, "a", "INBOX", "")
	if !sameState(s, back) || back.dirty {
		t.Fatalf("written again:\n %s\n %s", stateText(s), stateText(back))
	}
}

// FuzzStateRaw: any bytes as a state file. The state that comes out
// agrees with itself, and written again it reads back the same.
func FuzzStateRaw(f *testing.F) {
	m := newMemFS()
	sample(f, m)
	good := m.data(m.key(stateFileName("a", "INBOX")))
	f.Add(good)
	f.Add(good[:len(good)/2])
	f.Add([]byte(""))
	f.Add([]byte("\n\n\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<16 {
			return
		}
		fuzzState(t, data)
	})
}

// FuzzState: any lines as a state file, each with a good check, so the
// fuzzer gets past the check to the lines themselves: wrong paths, wrong
// file names, lines in any order.
func FuzzState(f *testing.F) {
	head := `{"v":1,"folder":"INBOX","path":"INBOX"}`
	for _, lines := range [][]string{
		{head, `{"k":"v","uv":7}`, `{"k":"m","uv":7,"uid":1,"id":"` + id(1) + `","file":"one.eml","fl":"SF"}`, `{"k":"s","uv":7,"uid":2,"id":"` + id(1) + `"}`,
			`{"k":"o","id":"` + id(2) + `","file":"two.eml"}`, `{"k":"x","file":"one.eml"}`, `{"k":"r"}`, `{"k":"o","id":"` + badID + `"}`},
		{`{"v":1,"folder":"INBOX","path":"../../x"}`, `{"k":"m","id":"` + id(1) + `"}`},
		{`{"v":1,"folder":"INBOX","path":"/abs"}`},
		{`{"v":2,"folder":"INBOX","path":"INBOX"}`},
		{`{"v":1,"folder":"Sent","path":"INBOX"}`},
		{head, `{"k":"m","id":"` + id(1) + `","file":"../x.eml"}`},
		{head, `{"k":"m","id":"` + id(1) + `","file":"a.eml"}`, `{"k":"m","id":"` + id(2) + `","file":"a.eml"}`},
		{head, `{"k":"x","file":"a.eml"}`, `{"k":"x"}`, `{"k":"x","file":""}`},
		{head, `{"k":"m","uv":4294967295,"uid":4294967295,"id":"` + id(1) + `"}`, `{"k":"m","uid":-1,"id":"` + id(1) + `"}`},
		{head, `{"k":"m","id":"` + strings.Repeat("0", 32) + `"}`, `[]`, `null`, `1`, `"x"`, `{"k":["m"]}`},
		{head, `{"k":"o","id":"` + id(1) + `"}`, `{"k":"o","id":"` + id(1) + `"}`, `{"k":"r"}`, `{"k":"v","uv":0}`},
	} {
		f.Add(strings.Join(lines, "\n"))
	}
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 1<<15 {
			return
		}
		var data []byte
		for _, line := range strings.Split(text, "\n") {
			data = append(data, seal([]byte(line))...)
		}
		fuzzState(t, data)
	})
}

// FuzzSeal: a line passes only with the check that seal gave it.
func FuzzSeal(f *testing.F) {
	f.Add([]byte(`{"k":"m"}`), []byte(`{"k":"m"} #00000000`))
	f.Add([]byte(""), []byte(" #"))
	f.Fuzz(func(t *testing.T, line, any []byte) {
		if bytes.ContainsAny(line, "\n") {
			return
		}
		sealed := seal(line)
		got, ok := unseal(sealed[:len(sealed)-1])
		if !ok || !bytes.Equal(got, line) {
			t.Fatalf("unseal(seal(%q)) = %q %v", line, got, ok)
		}
		if got, ok := unseal(any); ok && !bytes.Equal(seal(got), append(any, '\n')) {
			t.Fatalf("unseal(%q) passed with %q", any, got)
		}
	})
}
