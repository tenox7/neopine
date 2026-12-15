package mh

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// sequences is the parsed .mh_sequences file. Sequences NeoPine does not
// change keep their text as it was.
type sequences struct {
	list  []*sequence
	dirty bool
}

type sequence struct {
	name    string
	raw     string // the value as read
	nums    ranges
	changed bool
}

// parseSeqs reads "name: 1-3 5" lines; lines that start with a blank
// go on the line before.
func parseSeqs(data []byte) *sequences {
	s := &sequences{}
	var cur *sequence
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimRight(line, "\r")
		if line == "" {
			continue
		}
		if (line[0] == ' ' || line[0] == '\t') && cur != nil {
			cur.raw += " " + strings.TrimSpace(line)
			continue
		}
		name, val, ok := strings.Cut(line, ":")
		if !ok {
			cur = nil
			continue
		}
		cur = &sequence{name: strings.TrimSpace(name), raw: strings.TrimSpace(val)}
		s.list = append(s.list, cur)
	}
	for _, q := range s.list {
		q.nums = parseRanges(q.raw)
	}
	return s
}

// rng is the message numbers lo to hi.
type rng struct{ lo, hi int }

// ranges is a set of message numbers: sorted ranges that neither touch
// nor overlap. A range of any length takes the same memory, so a file
// that says "1-99999999" costs nothing.
type ranges []rng

func parseRanges(s string) ranges {
	var out ranges
	for _, f := range strings.Fields(s) {
		lo, hi, isRange := strings.Cut(f, "-")
		a, err := strconv.Atoi(lo)
		if err != nil || a < 0 {
			continue
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a {
				continue
			}
		}
		out = append(out, rng{a, b})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].lo < out[j].lo })
	merged := out[:0]
	for _, r := range out {
		if n := len(merged); n > 0 && r.lo <= merged[n-1].hi || n > 0 && merged[n-1].hi < math.MaxInt && r.lo == merged[n-1].hi+1 {
			merged[n-1].hi = max(merged[n-1].hi, r.hi)
			continue
		}
		merged = append(merged, r)
	}
	return merged
}

// find returns the place of the first range that ends at n or later.
func (rs ranges) find(n int) int {
	return sort.Search(len(rs), func(i int) bool { return rs[i].hi >= n })
}

func (rs ranges) has(n int) bool {
	i := rs.find(n)
	return i < len(rs) && rs[i].lo <= n
}

// add puts n in the set.
func (rs ranges) add(n int) ranges {
	if rs.has(n) {
		return rs
	}
	i := rs.find(n)
	joinPrev := i > 0 && rs[i-1].hi == n-1
	joinNext := i < len(rs) && n < math.MaxInt && rs[i].lo == n+1
	switch {
	case joinPrev && joinNext:
		rs[i-1].hi = rs[i].hi
		return append(rs[:i], rs[i+1:]...)
	case joinPrev:
		rs[i-1].hi = n
	case joinNext:
		rs[i].lo = n
	default:
		rs = append(rs, rng{})
		copy(rs[i+1:], rs[i:])
		rs[i] = rng{n, n}
	}
	return rs
}

// del takes n out of the set.
func (rs ranges) del(n int) ranges {
	if !rs.has(n) {
		return rs
	}
	i := rs.find(n)
	r := rs[i]
	switch {
	case r.lo == n && r.hi == n:
		return append(rs[:i], rs[i+1:]...)
	case r.lo == n:
		rs[i].lo = n + 1
	case r.hi == n:
		rs[i].hi = n - 1
	default:
		rs[i].hi = n - 1
		rs = append(rs, rng{})
		copy(rs[i+2:], rs[i+1:])
		rs[i+1] = rng{n + 1, r.hi}
	}
	return rs
}

func formatRanges(rs ranges) string {
	parts := make([]string, 0, len(rs))
	for _, r := range rs {
		if r.hi > r.lo {
			parts = append(parts, strconv.Itoa(r.lo)+"-"+strconv.Itoa(r.hi))
		} else {
			parts = append(parts, strconv.Itoa(r.lo))
		}
	}
	return strings.Join(parts, " ")
}

func (s *sequences) get(name string) *sequence {
	for _, q := range s.list {
		if q.name == name {
			return q
		}
	}
	return nil
}

func (s *sequences) has(name string, n int) bool {
	q := s.get(name)
	return q != nil && q.nums.has(n)
}

// set puts n in (on) or out of a sequence.
func (s *sequences) set(name string, n int, on bool) {
	q := s.get(name)
	if q == nil {
		if !on {
			return
		}
		q = &sequence{name: name}
		s.list = append(s.list, q)
	}
	if q.nums.has(n) == on {
		return
	}
	if on {
		q.nums = q.nums.add(n)
	} else {
		q.nums = q.nums.del(n)
	}
	q.changed, s.dirty = true, true
}

// removeNum takes a removed message out of every sequence, as nmh rmm does.
func (s *sequences) removeNum(n int) {
	for _, q := range s.list {
		if q.nums.has(n) {
			q.nums = q.nums.del(n)
			q.changed, s.dirty = true, true
		}
	}
}

// bytes writes the file; empty sequences are left out.
func (s *sequences) bytes() []byte {
	var b strings.Builder
	for _, q := range s.list {
		val := q.raw
		if q.changed {
			val = formatRanges(q.nums)
		}
		if val == "" {
			continue
		}
		b.WriteString(q.name + ": " + val + "\n")
	}
	return []byte(b.String())
}
