package mh

import (
	"testing"
	"time"
)

// FuzzRanges checks the number sets of .mh_sequences against a map: a
// parsed text, then adds and removals.
func FuzzRanges(f *testing.F) {
	f.Add("1-3 5 7-8", []byte{4, 6, 2, 9, 1})
	f.Add("9223372036854775806-9223372036854775807 0 2-1", []byte{255, 0})
	f.Add("1-16777216 16777217-33554432 5", []byte{3, 200})
	f.Fuzz(func(t *testing.T, text string, ops []byte) {
		rs := parseRanges(text)
		check := func(model map[int]bool) {
			t.Helper()
			for i := 1; i < len(rs); i++ {
				if rs[i].lo <= rs[i-1].hi+1 || rs[i].lo > rs[i].hi {
					t.Fatalf("ranges not sorted apart: %v", rs)
				}
			}
			for n, on := range model {
				if rs.has(n) != on {
					t.Fatalf("has(%d) = %v, want %v (%v)", n, !on, on, rs)
				}
			}
			// Text out and in again gives the same set.
			if again := parseRanges(formatRanges(rs)); formatRanges(again) != formatRanges(rs) {
				t.Fatalf("format %q reads as %q", formatRanges(rs), formatRanges(again))
			}
		}
		model := map[int]bool{}
		for _, r := range rs {
			if r.hi-r.lo < 64 && r.hi < 1<<40 {
				for n := r.lo; n <= r.hi; n++ {
					model[n] = true
				}
			} else {
				model[r.lo], model[r.hi] = true, true
			}
		}
		check(model)
		for _, op := range ops {
			n := int(op & 0x3f)
			if op&0x40 != 0 {
				rs = rs.add(n)
				model[n] = true
			} else {
				rs = rs.del(n)
				model[n] = false
			}
			check(model)
		}
	})
}

// TestHugeSequence: a sequence file that names millions of messages must
// not take memory or time (it did: a map entry for each number).
func TestHugeSequence(t *testing.T) {
	start := time.Now()
	s := parseSeqs([]byte("unseen: 1-16777216 16777217-33554432 1-2147483647\nflagged: 0-9223372036854775807\n"))
	if !s.has("unseen", 33554432) || !s.has("flagged", 1<<62) || s.has("x", 1) {
		t.Fatal("has")
	}
	s.set("unseen", 5, false)
	if s.has("unseen", 5) || !s.has("unseen", 4) || !s.has("unseen", 6) {
		t.Fatal("set")
	}
	if got := string(s.bytes()); got != "unseen: 1-4 6-2147483647\nflagged: 0-9223372036854775807\n" {
		t.Fatalf("bytes %q", got)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("took %v", d)
	}
}
