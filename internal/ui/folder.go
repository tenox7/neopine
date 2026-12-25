package ui

import (
	"sort"
	"strings"

	"github.com/tenox7/neopine/internal/mail"
)

// Folder is the open folder: every UID, the envelopes loaded so far, the
// cursor and the marks. Envelopes load lazily as the index scrolls.
type Folder struct {
	acct    *Account
	name    string
	role    mail.Role
	state   *mail.FolderState
	order   []mail.UID // display order
	envs    map[mail.UID]*mail.Envelope
	flags   map[mail.UID]mail.Flags
	pending map[mail.UID]bool
	marked  map[mail.UID]bool
	cur     int
	gen     int // bumps on reopen; drops stale envelope replies
	sortBy  string
	reverse bool
	sorted  bool // sortBy needs every envelope and they are all here
	// hidden: taken out of the view while their move waits or runs. The
	// server still has them, so a reload must not show them again.
	hidden map[mail.UID]bool
	// filter: the view has only the messages that match (filter.go).
	filter *filter
	// keepNew: the user marked this message unread (^T) and the cursor
	// is still on it. The preview pane does not mark it read again
	// before the cursor has left it. 0 = none.
	keepNew mail.UID
	// The thread sort (thread.go). tree: the place of each message in
	// its thread, nil when the index shows no threads. folds: the
	// replies a collapsed thread hides; collapsed: those threads, by
	// their first message. reveal: messages the next resort must show.
	tree      map[mail.UID]*treeNode
	folds     map[mail.UID]bool
	collapsed map[mail.UID]bool
	reveal    map[mail.UID]bool
}

// NewFolder makes the model of a freshly opened folder.
func NewFolder(ac *Account, name string, st *mail.FolderState, sortOrder string) *Folder {
	f := &Folder{acct: ac, name: name, state: st, envs: map[mail.UID]*mail.Envelope{},
		flags: map[mail.UID]mail.Flags{}, pending: map[mail.UID]bool{}, marked: map[mail.UID]bool{}}
	f.sortBy = strings.TrimPrefix(sortOrder, "reverse-")
	f.reverse = strings.HasPrefix(sortOrder, "reverse-")
	for uid, fl := range st.Flags {
		f.flags[uid] = fl
	}
	f.resort()
	f.cur = f.firstInteresting()
	return f
}

// DisplayName is the folder name for messages.
func (f *Folder) DisplayName() string { return f.name }

// Count is the number of messages.
func (f *Folder) Count() int { return len(f.order) }

// UIDAt returns the UID at a display position.
func (f *Folder) UIDAt(i int) mail.UID {
	if i < 0 || i >= len(f.order) {
		return 0
	}
	return f.order[i]
}

// EnvAt returns the envelope at a display position, nil if not loaded.
func (f *Folder) EnvAt(i int) *mail.Envelope { return f.envs[f.UIDAt(i)] }

// Flags returns the current flags of a message.
func (f *Folder) Flags(uid mail.UID) mail.Flags {
	if fl, ok := f.flags[uid]; ok {
		return fl
	}
	if e := f.envs[uid]; e != nil {
		return e.Flags
	}
	return nil
}

// SetFlag changes a flag locally (the store is told separately).
func (f *Folder) SetFlag(uid mail.UID, flag mail.Flag, on bool) {
	fl := f.Flags(uid).Clone()
	if fl == nil {
		fl = mail.Flags{}
	}
	if on {
		fl[flag] = true
	} else {
		delete(fl, flag)
	}
	f.flags[uid] = fl
	if e := f.envs[uid]; e != nil {
		e.Flags = fl
	}
}

// Need returns the UIDs in [from, to) whose envelopes are missing and marks
// them pending.
func (f *Folder) Need(from, to int) []mail.UID {
	from, to = max(0, from), min(len(f.order), to)
	var out []mail.UID
	for i := from; i < to; i++ {
		uid := f.order[i]
		if f.envs[uid] == nil && !f.pending[uid] {
			f.pending[uid] = true
			out = append(out, uid)
		}
	}
	return out
}

// NeedAll returns every missing UID (for sorting), marking them pending.
func (f *Folder) NeedAll() []mail.UID { return f.Need(0, len(f.order)) }

// AddEnvelopes stores loaded envelopes.
func (f *Folder) AddEnvelopes(envs []*mail.Envelope, asked []mail.UID) {
	for _, uid := range asked {
		delete(f.pending, uid)
	}
	for _, e := range envs {
		if fl, ok := f.flags[e.UID]; ok && fl != nil {
			e.Flags = fl
		} else {
			f.flags[e.UID] = e.Flags
		}
		f.envs[e.UID] = e
	}
	// With a filter, a header that came can put its message in the view.
	if f.filter != nil && len(envs) > 0 || f.needsAll() && !f.sorted && f.haveAll() {
		uid := f.UIDAt(f.cur)
		f.resort()
		f.cur = max(0, f.indexOf(uid))
	}
}

func (f *Folder) needsAll() bool { return f.sortBy != "" && f.sortBy != "arrival" }

// haveAll tells whether the envelope of every shown message is loaded.
func (f *Folder) haveAll() bool {
	for _, u := range f.order {
		if f.envs[u] == nil {
			return false
		}
	}
	return true
}

// Reload merges a fresh folder state (after new mail, expunge or a check)
// and keeps the cursor on the same message. Hidden messages stay hidden.
// It returns how many messages are new.
func (f *Folder) Reload(st *mail.FolderState) int {
	curUID := f.UIDAt(f.cur)
	old := map[mail.UID]bool{}
	for _, u := range f.state.UIDs {
		old[u] = true
	}
	if st.UIDValidity != f.state.UIDValidity {
		// The UIDs name other messages now.
		f.envs = map[mail.UID]*mail.Envelope{}
		f.gen++
		old = map[mail.UID]bool{}
		f.hidden = nil
		f.flags = map[mail.UID]mail.Flags{}
		f.marked = map[mail.UID]bool{}
		f.collapsed = nil
		if f.filter != nil {
			f.filter.hits = nil // the answer of the server named other messages
		}
	}
	added := 0
	keep := map[mail.UID]bool{}
	for _, u := range st.UIDs {
		keep[u] = true
		if !old[u] {
			added++
		}
	}
	for u := range f.hidden {
		if !keep[u] {
			delete(f.hidden, u) // gone on the server
		}
	}
	for u := range f.envs {
		if !keep[u] {
			delete(f.envs, u)
			delete(f.marked, u)
		}
	}
	f.pending = map[mail.UID]bool{}
	for u, fl := range st.Flags {
		f.flags[u] = fl
		if e := f.envs[u]; e != nil {
			e.Flags = fl
		}
	}
	f.state = st
	f.resort()
	if i := f.indexOf(curUID); i >= 0 {
		f.cur = i
	} else {
		f.cur = min(f.cur, max(0, len(f.order)-1))
	}
	if len(f.state.UIDs) == added {
		return 0 // first load after a UIDVALIDITY change is not "new mail"
	}
	return added
}

func (f *Folder) indexOf(uid mail.UID) int {
	for i, u := range f.order {
		if u == uid {
			return i
		}
	}
	return -1
}

// resort recomputes the display order.
func (f *Folder) resort() {
	f.order = make([]mail.UID, 0, len(f.state.UIDs))
	for _, u := range f.state.UIDs {
		if !f.hidden[u] && f.passes(u) {
			f.order = append(f.order, u)
		}
	}
	f.sorted = false
	f.tree, f.folds = nil, nil
	if f.sortBy == "thread" {
		if f.haveAll() {
			f.threadSort(f.order) // it reverses too: the replies stay under their message
		}
		f.reveal = nil
		return
	}
	f.reveal = nil
	if f.needsAll() && f.haveAll() {
		key := func(e *mail.Envelope) string {
			switch f.sortBy {
			case "subject":
				return strings.ToLower(baseSubject(e.Subject))
			case "from":
				return strings.ToLower(e.FromDisplay())
			case "size":
				return padNum(e.Size)
			}
			return e.Date.UTC().Format("20060102150405")
		}
		sort.SliceStable(f.order, func(i, j int) bool {
			a, b := f.envs[f.order[i]], f.envs[f.order[j]]
			if a == nil || b == nil {
				return false
			}
			return key(a) < key(b)
		})
		f.sorted = true
	}
	if f.reverse {
		for i, j := 0, len(f.order)-1; i < j; i, j = i+1, j-1 {
			f.order[i], f.order[j] = f.order[j], f.order[i]
		}
	}
}

// SetSort changes the sort order.
func (f *Folder) SetSort(by string, reverse bool) {
	uid := f.UIDAt(f.cur)
	f.sortBy, f.reverse = by, reverse
	f.resort()
	f.cur = max(0, f.indexOf(uid))
}

func padNum(n int64) string {
	s := strings.Repeat("0", 20) + itoa(n)
	return s[len(s)-20:]
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// baseSubject strips Re:/Fwd: prefixes for sorting.
func baseSubject(s string) string {
	for {
		t := strings.TrimSpace(s)
		low := strings.ToLower(t)
		switch {
		case strings.HasPrefix(low, "re:"):
			s = t[3:]
		case strings.HasPrefix(low, "fwd:"):
			s = t[4:]
		case strings.HasPrefix(low, "fw:"):
			s = t[3:]
		default:
			return t
		}
	}
}

// firstInteresting is where the cursor starts: the first unseen message,
// else the last one (Pine's behaviour).
func (f *Folder) firstInteresting() int {
	if len(f.order) == 0 {
		return 0
	}
	for i, uid := range f.order {
		if fl, ok := f.flags[uid]; ok && !fl.Has(mail.FlagSeen) && !fl.Has(mail.FlagDeleted) {
			return i
		}
	}
	if f.reverse {
		return 0
	}
	return len(f.order) - 1
}

// Counts returns unseen and deleted counts (from what is known). They
// are the counts of the folder: a filter does not change them.
func (f *Folder) Counts() (unseen, deleted int) {
	for _, uid := range f.state.UIDs {
		if f.hidden[uid] {
			continue
		}
		fl := f.Flags(uid)
		if fl == nil {
			continue
		}
		if !fl.Has(mail.FlagSeen) {
			unseen++
		}
		if fl.Has(mail.FlagDeleted) {
			deleted++
		}
	}
	return
}

// Targets returns the marked messages, or the current one.
func (f *Folder) Targets() []mail.UID {
	if len(f.marked) > 0 {
		var out []mail.UID
		for _, uid := range f.order {
			if f.marked[uid] {
				out = append(out, uid)
			}
		}
		return out
	}
	if uid := f.UIDAt(f.cur); uid != 0 {
		return []mail.UID{uid}
	}
	return nil
}

// NextUnseen finds the next unseen message after position i.
func (f *Folder) NextUnseen(i int) int {
	for j := i + 1; j < len(f.order); j++ {
		if fl := f.Flags(f.order[j]); fl != nil && !fl.Has(mail.FlagSeen) && !fl.Has(mail.FlagDeleted) {
			return j
		}
	}
	return -1
}

// Hide takes messages out of the view at once: their move waits or runs.
// The server still has them. The cursor goes to the next message shown.
func (f *Folder) Hide(uids []mail.UID) {
	if len(uids) == 0 {
		return
	}
	if f.hidden == nil {
		f.hidden = map[mail.UID]bool{}
	}
	for _, u := range uids {
		f.hidden[u] = true
		delete(f.marked, u)
	}
	// The cursor: the first message from it on that stays, else the last.
	next := mail.UID(0)
	for i := max(0, f.cur); i < len(f.order); i++ {
		if !f.hidden[f.order[i]] {
			next = f.order[i]
			break
		}
	}
	f.resort()
	f.cur = max(0, len(f.order)-1)
	if i := f.indexOf(next); next != 0 && i >= 0 {
		f.cur = i
	}
}

// Unhide shows hidden messages again (an undo, or their move failed) and
// returns how many. With focus the cursor goes to the first of them.
func (f *Folder) Unhide(uids []mail.UID, focus bool) int {
	cur, n := f.UIDAt(f.cur), 0
	back := map[mail.UID]bool{}
	for _, u := range uids {
		if f.hidden[u] {
			delete(f.hidden, u)
			back[u] = true
			n++
		}
	}
	if n == 0 {
		return 0
	}
	f.reveal = back // a collapsed thread shows what came back
	f.resort()
	f.cur = min(max(0, f.cur), max(0, len(f.order)-1))
	if i := f.indexOf(cur); i >= 0 {
		f.cur = i
	}
	if focus {
		for i, u := range f.order {
			if back[u] {
				f.cur = i
				break
			}
		}
	}
	return n
}

// Gone forgets hidden messages whose move is done. The next reload shows
// them again if the server still has them.
func (f *Folder) Gone(uids []mail.UID) {
	drop := map[mail.UID]bool{}
	for _, u := range uids {
		if f.hidden[u] {
			drop[u] = true
		}
	}
	if len(drop) == 0 {
		return
	}
	cur := f.UIDAt(f.cur)
	st := *f.state
	st.UIDs = nil
	for _, u := range f.state.UIDs {
		if drop[u] {
			delete(f.hidden, u)
			delete(f.envs, u)
			delete(f.flags, u)
			delete(f.pending, u)
			continue
		}
		st.UIDs = append(st.UIDs, u)
	}
	f.state = &st
	f.resort()
	f.cur = min(max(0, f.cur), max(0, len(f.order)-1))
	if i := f.indexOf(cur); i >= 0 {
		f.cur = i
	}
}

// Deleted returns the messages flagged \Deleted, in display order.
func (f *Folder) Deleted() []mail.UID {
	var out []mail.UID
	for _, u := range f.order {
		if f.Flags(u).Has(mail.FlagDeleted) {
			out = append(out, u)
		}
	}
	return out
}

// IsTrash tells whether this is the account's Trash folder.
func (f *Folder) IsTrash() bool {
	return f.acct.TrashFolder() == f.name || f.role == mail.RoleTrash
}
