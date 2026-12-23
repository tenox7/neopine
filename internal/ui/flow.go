package ui

import (
	"encoding/base64"
	"fmt"
	"hash/crc32"
	"strings"

	"github.com/tenox7/neopine/internal/msg"
)

// Auto justify of the composer's editor (Editor.flow).
//
// The text is lines, as pico has them: a mail has real line ends. But
// the editor remembers which line ends it made itself, when a word did
// not fit (Editor.soft), and which the user made with Return. Lines
// that are joined by soft line ends are one paragraph that flows: a
// change in it lays it out again, as a word processor does. A soft line
// end stands for the one space that was there.
//
// A line end of the user is never taken away by this: a greeting, the
// lines of an address, a list, the signature stay lines of their own,
// and two paragraphs are never joined. Text that came from another
// place (the quoted message, a paste, a file) has only line ends of the
// user, so it does not change until the user writes in it.
//
// The rules of a new layout (flowLines): every character stays, in its
// order. A line end takes the place of one space, the last one before
// the word that goes down; more spaces at that place stay at the end of
// the line above. Spaces at the end of a line do not count for its
// width. So the cursor has one place in the text before and after, and
// reflow keeps it there.

// flowMarkLines is the longest text whose soft line ends are kept in a
// draft (FlowMark): its mark is one header line.
const flowMarkLines = 2000

// fixSoft makes soft as long as lines. The code keeps them together; if
// it ever does not, every line end is one of the user: that is always
// safe.
func (e *Editor) fixSoft() {
	if len(e.soft) != len(e.lines) {
		e.soft = make([]bool, len(e.lines))
	}
	if n := len(e.soft); n > 0 {
		e.soft[n-1] = false
	}
}

// splice puts lines, with their line ends, in the place of the lines
// from to to-1.
func (e *Editor) splice(from, to int, lines [][]rune, soft []bool) {
	e.fixSoft()
	e.lines = append(e.lines[:from:from], append(lines, e.lines[to:]...)...)
	e.soft = append(e.soft[:from:from], append(soft, e.soft[to:]...)...)
	if len(e.lines) == 0 {
		e.lines, e.soft = [][]rune{nil}, []bool{false}
	}
	e.soft[len(e.soft)-1] = false
}

// run gives the first and the last line of the paragraph of a line: the
// lines joined to it by soft line ends.
func (e *Editor) run(row int) (first, last int) {
	e.fixSoft()
	first, last = row, row
	for first > 0 && e.soft[first-1] {
		first--
	}
	for last < len(e.lines)-1 && e.soft[last] {
		last++
	}
	return first, last
}

// reflow lays the paragraph of the cursor out again, and keeps the
// cursor at its place in the text. false: nothing is laid out here
// (auto justify is off, or the text is quoted).
func (e *Editor) reflow() bool {
	if !e.flow || e.fill <= 10 {
		return false
	}
	first, last := e.run(e.row)
	if msg.QuoteDepth(string(e.lines[first])) > 0 {
		return false // the words of another person stay as they came
	}
	if first == last && runesWidth(trimSpaces(e.lines[first])) <= e.fill {
		return true // one line that fits: most keys end here
	}
	// The text of the paragraph, and the place of the cursor in it.
	var t []rune
	cur := 0
	for i := first; i <= last; i++ {
		if i > first {
			t = append(t, ' ')
		}
		if i == e.row {
			cur = len(t) + min(e.col, len(e.lines[i]))
		}
		t = append(t, e.lines[i]...)
	}
	cut := flowLines(t, e.fill)
	same := len(cut) == last-first+1
	for k := 0; same && k < len(cut); k++ {
		same = cut[k][1]-cut[k][0] == len(e.lines[first+k])
	}
	if same {
		return true
	}
	lines, soft := make([][]rune, len(cut)), make([]bool, len(cut))
	for k, c := range cut {
		lines[k] = append([]rune(nil), t[c[0]:c[1]]...)
		soft[k] = true
	}
	soft[len(soft)-1] = e.soft[last]
	e.splice(first, last+1, lines, soft)
	for k, c := range cut {
		if cur <= c[1] || k == len(cut)-1 {
			e.row, e.col = first+k, min(max(0, cur-c[0]), len(lines[k]))
			break
		}
	}
	return true
}

// reflowJoined is reflow after text was taken away. A line that stands
// alone only got shorter: it stays as it is, also when it is longer
// than the fill column (a line that was pasted so).
func (e *Editor) reflowJoined() {
	if first, last := e.run(e.row); last > first {
		e.reflow()
	}
}

func trimSpaces(l []rune) []rune {
	for len(l) > 0 && l[len(l)-1] == ' ' {
		l = l[:len(l)-1]
	}
	return l
}

// flowLines cuts the text of a paragraph into lines of at most fill
// cells. It gives the start and the end of each line in t; the space at
// the end of a line (not of the last one) is the line end.
//
// A word that does not fit goes to the next line. The first word of a
// line always stays, also when it is longer than the line. No line
// starts with ">" when another cut is there: such a line is quoted text
// for every mail program.
func flowLines(t []rune, fill int) [][2]int {
	var out [][2]int
	start := 0
	for {
		i := start
		for i < len(t) && t[i] == ' ' {
			i++ // spaces at the start stay with the first word
		}
		w := runesWidth(t[start:i])
		var words []int // where the second and later words of the line start
		brk := -1
		for first := true; i < len(t); first = false {
			j := i
			for j < len(t) && t[j] != ' ' {
				j++
			}
			ww := runesWidth(t[i:j])
			if !first && w+ww > fill {
				brk = i
				break
			}
			k := j
			for k < len(t) && t[k] == ' ' {
				k++
			}
			if k == len(t) {
				break // spaces at the end of the text stay there
			}
			w += ww + (k - j)
			words = append(words, k)
			i = k
		}
		if brk < 0 {
			return append(out, [2]int{start, len(t)})
		}
		for c := len(words) - 1; c >= 0; c-- {
			if t[words[c]] != '>' {
				brk = words[c]
				break
			}
		}
		out = append(out, [2]int{start, brk - 1})
		start = brk
	}
}

// FlowMark gives the soft line ends of the text as a short text, for a
// header line of a draft: a draft that is opened again flows as before.
// "" = there are none to keep.
func (e *Editor) FlowMark() string {
	e.fixSoft()
	n := e.flowLen()
	if !e.flow || n > flowMarkLines {
		return ""
	}
	bits := make([]byte, (n+7)/8)
	some := false
	for i := 0; i < n; i++ {
		if e.soft[i] {
			bits[i/8] |= 1 << (i % 8)
			some = true
		}
	}
	if !some {
		return ""
	}
	return fmt.Sprintf("1 %d %08x %s", n, e.flowSum(n), base64.RawStdEncoding.EncodeToString(bits))
}

// SetFlowMark takes the soft line ends of a FlowMark, when the mark is
// of this text: the same count of lines and the same check sum. A mark
// that does not fit changes nothing.
func (e *Editor) SetFlowMark(mark string) {
	e.fixSoft()
	f := strings.Fields(mark)
	if len(f) != 4 || f[0] != "1" || !e.flow {
		return
	}
	n := e.flowLen()
	if f[1] != fmt.Sprint(n) || f[2] != fmt.Sprintf("%08x", e.flowSum(n)) {
		return
	}
	bits, err := base64.RawStdEncoding.DecodeString(f[3])
	if err != nil || len(bits) != (n+7)/8 {
		return
	}
	for i := 0; i < n; i++ {
		e.soft[i] = bits[i/8]&(1<<(i%8)) != 0
	}
	e.checkSoft()
}

// checkSoft takes away soft line ends that cannot be: next to an empty
// line or to quoted text.
func (e *Editor) checkSoft() {
	e.fixSoft()
	fixed := func(i int) bool {
		s := string(e.lines[i])
		return strings.TrimSpace(s) == "" || msg.QuoteDepth(s) > 0
	}
	for i := 0; i < len(e.soft)-1; i++ {
		if e.soft[i] && (fixed(i) || fixed(i+1)) {
			e.soft[i] = false
		}
	}
}

// flowLen is the count of lines without the empty ones at the end, and
// flowSum a check sum of those lines without the spaces at their ends:
// a message that was saved and read again can differ in these.
func (e *Editor) flowLen() int {
	n := len(e.lines)
	for n > 0 && len(trimSpaces(e.lines[n-1])) == 0 {
		n--
	}
	return n
}

func (e *Editor) flowSum(n int) uint32 {
	h := crc32.NewIEEE()
	for _, l := range e.lines[:n] {
		h.Write([]byte(string(trimSpaces(l))))
		h.Write([]byte{'\n'})
	}
	return h.Sum32()
}
