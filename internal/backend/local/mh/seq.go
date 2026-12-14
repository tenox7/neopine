package mh

import (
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
	nums    map[int]bool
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

func parseRanges(s string) map[int]bool {
	out := map[int]bool{}
	for _, f := range strings.Fields(s) {
		lo, hi, isRange := strings.Cut(f, "-")
		a, err := strconv.Atoi(lo)
		if err != nil {
			continue
		}
		b := a
		if isRange {
			if b, err = strconv.Atoi(hi); err != nil || b < a || b-a > 1<<24 {
				continue
			}
		}
		for i := a; i <= b; i++ {
			out[i] = true
		}
	}
	return out
}

func formatRanges(nums map[int]bool) string {
	list := make([]int, 0, len(nums))
	for n, on := range nums {
		if on {
			list = append(list, n)
		}
	}
	sort.Ints(list)
	var parts []string
	for i := 0; i < len(list); {
		j := i
		for j+1 < len(list) && list[j+1] == list[j]+1 {
			j++
		}
		if j > i {
			parts = append(parts, strconv.Itoa(list[i])+"-"+strconv.Itoa(list[j]))
		} else {
			parts = append(parts, strconv.Itoa(list[i]))
		}
		i = j + 1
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
	return q != nil && q.nums[n]
}

// set puts n in (on) or out of a sequence.
func (s *sequences) set(name string, n int, on bool) {
	q := s.get(name)
	if q == nil {
		if !on {
			return
		}
		q = &sequence{name: name, nums: map[int]bool{}}
		s.list = append(s.list, q)
	}
	if q.nums[n] == on {
		return
	}
	if on {
		q.nums[n] = true
	} else {
		delete(q.nums, n)
	}
	q.changed, s.dirty = true, true
}

// removeNum takes a removed message out of every sequence, as nmh rmm does.
func (s *sequences) removeNum(n int) {
	for _, q := range s.list {
		if q.nums[n] {
			delete(q.nums, n)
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
