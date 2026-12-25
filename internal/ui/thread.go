package ui

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/mail"
)

// The thread sort of the index: $ then T (sort = "thread").
//
// A reply goes under the message it answers (its In-Reply-To names the
// Message-ID of that message), and the subject column draws the tree. A
// reply whose message is not in the folder (it answers a message of the
// Sent folder, or one that was deleted) goes under the oldest message with
// the same subject, when its subject starts with "Re:". The replies of a
// message are in date order. The threads are in the order of their
// newest message, so the thread with the newest mail is last (first with
// reverse-thread), as the newest message is in the date sort.
//
// H collapses the thread under the cursor to its first message, and
// expands it again. The commands work on the lines the index shows, as
// with a filter: on a collapsed thread they work on its first message
// only, never on the replies it hides. X expunges only the messages that
// show.

// treeMaxDepth is the deepest level the tree draws; deeper replies are
// drawn at this level.
const treeMaxDepth = 10

// treeNode is the place of a message in its thread.
type treeNode struct {
	parent mail.UID // 0: the first message of a thread
	depth  int
	bars   []bool // for each level above it: the tree goes on below there
	last   bool   // the last reply of its parent
	size   int    // the first message of a thread: the messages of the thread
	// folded: the first message of a collapsed thread: the replies it
	// hides.
	folded []mail.UID
}

// threaded tells whether the index shows threads now.
func (f *Folder) threaded() bool { return f.tree != nil }

// normID is a Message-ID without its angle brackets and spaces: one form
// for the Message-ID and the In-Reply-To header of every store.
func normID(id string) string {
	id = strings.TrimSpace(id)
	if i := strings.IndexByte(id, '<'); i >= 0 {
		if j := strings.IndexByte(id[i:], '>'); j > 0 {
			return strings.TrimSpace(id[i+1 : i+j])
		}
	}
	return strings.Trim(id, "<> ")
}

// isRe tells whether a subject is that of a reply.
func isRe(subject string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(subject)), "re:")
}

// threadSort lays the messages out as threads. It sets f.tree, f.folds
// and f.order. Every envelope of uids must be loaded.
func (f *Folder) threadSort(uids []mail.UID) {
	before := func(a, b mail.UID) bool {
		ea, eb := f.envs[a], f.envs[b]
		if !ea.Date.Equal(eb.Date) {
			return ea.Date.Before(eb.Date)
		}
		return a < b
	}
	byID := make(map[string]mail.UID, len(uids))
	for _, u := range uids {
		if id := normID(f.envs[u].MessageID); id != "" {
			if old, ok := byID[id]; !ok || u < old {
				byID[id] = u // two copies of one message: the first one
			}
		}
	}
	// The parent of each reply. An In-Reply-To that would make a loop
	// (mail that names each other) is not used.
	parent := make(map[mail.UID]mail.UID, len(uids))
	for _, u := range uids {
		id := normID(f.envs[u].InReplyTo)
		p, ok := byID[id]
		if id == "" || !ok || p == u {
			continue
		}
		loop := false
		for q, n := p, 0; q != 0 && n <= len(uids); q, n = parent[q], n+1 {
			if q == u {
				loop = true
				break
			}
		}
		if !loop {
			parent[u] = p
		}
	}
	// A reply whose message is not here: under the oldest first message
	// of a thread with the same subject.
	var roots []mail.UID
	for _, u := range uids {
		if _, ok := parent[u]; !ok {
			roots = append(roots, u)
		}
	}
	slices.SortStableFunc(roots, func(a, b mail.UID) int { return cmpBy(before, a, b) })
	first := map[string]mail.UID{}
	for _, u := range roots {
		subj := f.envs[u].Subject
		base := strings.ToLower(baseSubject(subj))
		if base == "" {
			continue
		}
		if r, ok := first[base]; ok {
			if isRe(subj) {
				parent[u] = r // r is a first message, older than u: no loop
			}
			continue
		}
		first[base] = u
	}

	kids := map[mail.UID][]mail.UID{}
	roots = roots[:0]
	for _, u := range uids {
		if p, ok := parent[u]; ok {
			kids[p] = append(kids[p], u)
		} else {
			roots = append(roots, u)
		}
	}
	for _, list := range kids {
		slices.SortStableFunc(list, func(a, b mail.UID) int { return cmpBy(before, a, b) })
	}
	// The members of each thread, and its newest message.
	members := map[mail.UID][]mail.UID{}
	newest := map[mail.UID]mail.UID{}
	for _, r := range roots {
		stack := []mail.UID{r}
		for len(stack) > 0 {
			u := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			members[r] = append(members[r], u)
			if n, ok := newest[r]; !ok || before(n, u) {
				newest[r] = u
			}
			stack = append(stack, kids[u]...)
		}
	}
	slices.SortStableFunc(roots, func(a, b mail.UID) int { return cmpBy(before, newest[a], newest[b]) })
	if f.reverse {
		slices.Reverse(roots)
	}

	f.tree = make(map[mail.UID]*treeNode, len(uids))
	f.folds = map[mail.UID]bool{}
	f.order = make([]mail.UID, 0, len(uids))
	for _, r := range roots {
		folded := f.collapsed[r] && len(kids[r]) > 0
		if folded && slices.ContainsFunc(members[r], func(u mail.UID) bool { return f.reveal[u] }) {
			delete(f.collapsed, r) // a message of it must show
			folded = false
		}
		root := &treeNode{size: len(members[r])}
		f.tree[r] = root
		f.order = append(f.order, r)
		if folded {
			for _, u := range members[r][1:] {
				f.folds[u] = true
			}
			root.folded = members[r][1:]
		}
		// The replies, depth first. Each entry: a message and the bars
		// of the levels above it.
		type item struct {
			u     mail.UID
			depth int
			bars  []bool
			last  bool
		}
		var stack []item
		push := func(p mail.UID, depth int, bars []bool) {
			list := kids[p]
			for i := len(list) - 1; i >= 0; i-- {
				stack = append(stack, item{list[i], depth, bars, i == len(list)-1})
			}
		}
		push(r, 1, nil)
		for len(stack) > 0 {
			it := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			f.tree[it.u] = &treeNode{parent: parent[it.u], depth: it.depth, bars: it.bars, last: it.last}
			if !folded {
				f.order = append(f.order, it.u)
			}
			next := append(slices.Clone(it.bars), !it.last)
			push(it.u, it.depth+1, next)
		}
	}
	f.reveal = nil
	f.sorted = true
}

func cmpBy(before func(a, b mail.UID) bool, a, b mail.UID) int {
	switch {
	case before(a, b):
		return -1
	case before(b, a):
		return 1
	}
	return 0
}

// rootOf is the first message of the thread of uid.
func (f *Folder) rootOf(uid mail.UID) mail.UID {
	for n := 0; n <= len(f.tree); n++ {
		t := f.tree[uid]
		if t == nil || t.parent == 0 {
			return uid
		}
		uid = t.parent
	}
	return uid
}

// show puts a message into the view when a collapsed thread hides it,
// and gives its place (-1: the view does not have it).
func (f *Folder) show(uid mail.UID) int {
	if i := f.indexOf(uid); i >= 0 || !f.folds[uid] {
		return i
	}
	cur := f.UIDAt(f.cur)
	f.reveal = map[mail.UID]bool{uid: true}
	f.resort()
	f.cur = max(0, f.indexOf(cur))
	return f.indexOf(uid)
}

// treePrefix is what the subject column shows before the subject: the
// lines of the tree, or for a collapsed thread the count it hides.
func (f *Folder) treePrefix(uid mail.UID, ic Icons) string {
	t := f.tree[uid]
	if t == nil {
		return ""
	}
	if t.depth == 0 {
		if len(t.folded) > 0 {
			return "[+" + itoa(int64(len(t.folded))) + "] "
		}
		return ""
	}
	var b strings.Builder
	skip := max(0, t.depth-treeMaxDepth)
	for i := skip; i < len(t.bars); i++ {
		if t.bars[i] {
			b.WriteString(ic.TreeBar)
		} else {
			b.WriteString(ic.TreeGap)
		}
	}
	if t.last {
		b.WriteString(ic.TreeEnd)
	} else {
		b.WriteString(ic.TreeMid)
	}
	return b.String()
}

// foldedUnseen tells whether a collapsed thread hides unread mail.
func (f *Folder) foldedUnseen(uid mail.UID) bool {
	t := f.tree[uid]
	if t == nil {
		return false
	}
	for _, u := range t.folded {
		if fl := f.Flags(u); fl != nil && !fl.Has(mail.FlagSeen) && !fl.Has(mail.FlagDeleted) {
			return true
		}
	}
	return false
}

// threadKeyName names the H key: what it does to the thread under the
// cursor.
func threadKeyName(f *Folder) string {
	if f != nil && f.threaded() && f.collapsed[f.rootOf(f.UIDAt(f.cur))] {
		return "Expand"
	}
	return "Collapse"
}

// toggleThread is the H key of the index: collapse the thread under the
// cursor, or expand it.
func (a *App) toggleThread(f *Folder) tea.Cmd {
	if f == nil {
		return nil
	}
	if f.sortBy != "thread" {
		a.Error("H collapses a thread: first sort by thread ($, then T)")
		return nil
	}
	if !f.threaded() {
		a.Status("Sorting: loading every header first...")
		return nil
	}
	uid := f.UIDAt(f.cur)
	if uid == 0 {
		return nil
	}
	root := f.rootOf(uid)
	t := f.tree[root]
	switch {
	case f.collapsed[root]:
		delete(f.collapsed, root)
		f.resort()
		f.cur = max(0, f.indexOf(root))
		a.Status("Thread expanded: %s", count(t.size))
	case t == nil || t.size < 2:
		a.Status("This message has no replies here")
	default:
		if f.collapsed == nil {
			f.collapsed = map[mail.UID]bool{}
		}
		f.collapsed[root] = true
		f.resort()
		f.cur = max(0, f.indexOf(root))
		a.Status("Thread collapsed: %s. H expands it; commands work on the first message only", count(t.size))
	}
	return nil
}
