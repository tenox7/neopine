// Package storefuzz drives a mail.Store with random operations and checks
// each result against a model of the mailbox: no message lost, none made
// up, none changed, flags right, folders right. Backend tests use it; it is
// not part of NeoPine itself.
//
// Each message the run appends carries a Message-ID with the run's name and
// a number, so the checks find it in any folder. Messages of other programs
// (in INBOX) are left alone and not checked.
//
// With a Proxy, the connections of the store under test break at random
// points of each command. Then errors are allowed, and the checks are the
// rules a mail client must keep even then: no message lost, nothing done
// to messages the command did not name, at most one extra copy from a
// command sent again after the break.
package storefuzz

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	mrand "math/rand/v2"
	"mime"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/text/unicode/norm"

	"github.com/tenox7/neopine/internal/mail"
)

// Options set up a run.
type Options struct {
	Seed   uint64
	Steps  int
	Prefix string // every folder the run makes starts with it; Cleanup deletes them

	// Inbox: also move the run's messages into and out of INBOX.
	Inbox bool
	// Check is a clean connection for the checks; nil: the store itself.
	Check mail.Store
	// Others are more connections to the same mailbox: other programs, or
	// a second NeoPine.
	Others []mail.Store
	// Proxy: the store under test connects through it, and it breaks the
	// connections at random.
	Proxy *Proxy
	// Big: sometimes append messages of some MB.
	Big bool
	// Unicode: folder names with emoji, CJK, RTL, combining marks, IMAP
	// special characters.
	Unicode bool
	// SharedCopyFlags: a COPY is the same message as the original, in one
	// more folder (Stalwart, JMAP): it shares its flags, and a folder holds
	// it once. Folders are then compared as sets, without flags.
	SharedCopyFlags bool
	// SearchLag: the server's search index may stay behind for longer
	// than the 5 s the run waits (James): a wrong result is noted, not an
	// error.
	SearchLag bool
	// FromQuote: the server keeps mail in mbox files and writes body lines
	// that start with "From " as ">From " (UW imapd).
	FromQuote bool
	// TornAppend: the server keeps the part of an APPEND it got before the
	// connection broke (go-imap's memory server). The proxy then does not
	// break an append.
	TornAppend bool
	// KeepsDeleted: a session still sees a folder it has open after another
	// session deleted it (go-imap's memory server). The recreate step then
	// always reconnects the store first.
	KeepsDeleted bool
	// OpTimeout limits one operation; 0 = 2 minutes.
	OpTimeout time.Duration
	Logf      func(format string, args ...any)
}

// Result counts what a run did.
type Result struct {
	Seed    uint64
	Ops     map[string]int
	Errs    map[string]int // errors that were allowed (with a Proxy)
	Dups    int            // extra copies from a command sent again
	Refused []string       // folder names or messages the server refused
	Cuts    int
}

func (r Result) String() string {
	keys := slices.Sorted(maps.Keys(r.Ops))
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%d", k, r.Ops[k])
		if e := r.Errs[k]; e > 0 {
			fmt.Fprintf(&b, "(err %d)", e)
		}
		b.WriteByte(' ')
	}
	fmt.Fprintf(&b, "cuts=%d dups=%d refused=%d seed=%d", r.Cuts, r.Dups, len(r.Refused), r.Seed)
	return b.String()
}

type entry struct {
	uid   mail.UID
	id    int
	flags string
}

type snap map[string][]entry

// checked are the flags the run sets and checks.
var checked = []mail.Flag{mail.FlagSeen, mail.FlagAnswered, mail.FlagFlagged, mail.FlagDeleted, mail.FlagDraft}

func flagKey(fs mail.Flags) string {
	var out []string
	for _, f := range checked {
		if fs.Has(f) {
			out = append(out, string(f))
		}
	}
	return strings.Join(out, " ")
}

func keyFlags(k string) mail.Flags {
	fs := mail.Flags{}
	for _, f := range strings.Fields(k) {
		fs[mail.Flag(f)] = true
	}
	return fs
}

func hasFlag(k string, f mail.Flag) bool { return keyFlags(k).Has(f) }

func withFlags(k string, fl []mail.Flag, add bool) string {
	fs := keyFlags(k)
	for _, f := range fl {
		if add {
			fs[f] = true
		} else {
			delete(fs, f)
		}
	}
	return flagKey(fs)
}

type runner struct {
	o       Options
	rnd     *mrand.Rand
	s       mail.Store
	check   mail.Store
	run     string
	idRE    *regexp.Regexp
	next    int
	raw     map[int][]byte
	altered map[int]bool // the server may change these (raw 8-bit header)
	subj    map[int]string
	base    map[string]bool // folders that are not renamed or deleted
	model   snap
	log     []string
	res     *Result
	chaos   bool
	started bool     // setup is done: the proxy may break connections
	touched []string // folders the step changed: the check reads only them
	steps   int
	expAll  bool // the server cannot expunge only some messages
}

// Error is a broken rule, with the last operations.
type Error struct {
	Msg string
	Log []string
}

func (e *Error) Error() string {
	return e.Msg + "\nlast operations:\n  " + strings.Join(e.Log, "\n  ")
}

// Run makes the folders Prefix-a, Prefix-b and Prefix-trash and drives the
// store for Steps steps. It returns at the first broken rule.
func Run(ctx context.Context, s mail.Store, o Options) (*Result, error) {
	if o.OpTimeout == 0 {
		o.OpTimeout = 2 * time.Minute
	}
	if o.Logf == nil {
		o.Logf = func(string, ...any) {}
	}
	if o.Seed == 0 {
		o.Seed = mrand.Uint64()
	}
	b := make([]byte, 4)
	rand.Read(b)
	r := &runner{o: o, rnd: mrand.New(mrand.NewPCG(o.Seed, o.Seed>>7|1)), s: s, check: o.Check,
		run: hex.EncodeToString(b), raw: map[int][]byte{}, subj: map[int]string{}, altered: map[int]bool{},
		base: map[string]bool{}, model: snap{},
		res: &Result{Seed: o.Seed, Ops: map[string]int{}, Errs: map[string]int{}}, chaos: o.Proxy != nil}
	if r.check == nil {
		r.check = s
	}
	r.idRE = regexp.MustCompile(`nf\.` + r.run + `\.(\d+)@`)
	o.Logf("storefuzz seed %d run %s", o.Seed, r.run)
	if r.chaos {
		defer func() { r.res.Cuts = o.Proxy.Cuts() }()
	}

	if err := r.setup(ctx); err != nil {
		return r.res, err
	}
	for step := 0; step < o.Steps; step++ {
		if err := ctx.Err(); err != nil {
			return r.res, err
		}
		r.steps = step
		r.touched = nil
		if err := r.step(ctx); err != nil {
			var fe *Error
			if errors.As(err, &fe) {
				return r.res, err
			}
			return r.res, r.fail("step %d: %v", step, err)
		}
	}
	r.touched = nil
	if err := r.verify(ctx, "the end"); err != nil {
		return r.res, err
	}
	return r.res, nil
}

func (r *runner) logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	r.o.Logf("%s", line)
	r.log = append(r.log, line)
	if len(r.log) > 40 {
		r.log = r.log[1:]
	}
}

func (r *runner) fail(format string, args ...any) error {
	return &Error{Msg: fmt.Sprintf(format, args...), Log: slices.Clone(r.log)}
}

func (r *runner) opCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, r.o.OpTimeout)
}

func (r *runner) setup(ctx context.Context) error {
	ctx, cancel := r.opCtx(ctx)
	defer cancel()
	if err := r.check.Connect(ctx); err != nil {
		return err
	}
	if ec, ok := r.check.(mail.ExpungeChecker); ok {
		all, err := ec.ExpungeAllOnly(ctx)
		if err != nil {
			return err
		}
		r.expAll = all
	}
	for _, n := range []string{"a", "b", "trash"} {
		name := r.o.Prefix + "-" + n
		if err := r.check.CreateFolder(ctx, name); err != nil {
			return fmt.Errorf("create %q: %w", name, err)
		}
		r.base[name] = true
		r.model[name] = nil
	}
	if r.o.Inbox && !r.expAll {
		r.base["INBOX"] = true
		r.model["INBOX"] = nil
	}
	if err := r.s.Connect(ctx); err != nil && !r.chaos {
		return err
	}
	// Some messages to start with.
	for range 6 {
		if err := r.doAppend(ctx, r.s, r.pickFolder(), false); err != nil {
			return err
		}
	}
	if err := r.verify(ctx, "setup"); err != nil {
		return err
	}
	r.started = true
	return nil
}

// Cleanup deletes every folder whose name starts with prefix and the run's
// messages in INBOX. It uses a clean connection.
func Cleanup(ctx context.Context, s mail.Store, prefix string) error {
	list, err := s.Folders(ctx)
	if err != nil {
		return err
	}
	var errs []error
	// Children first.
	sort.Slice(list, func(i, j int) bool { return len(list[i].Name) > len(list[j].Name) })
	for _, f := range list {
		if strings.HasPrefix(f.Name, prefix) {
			err := s.DeleteFolder(ctx, f.Name)
			if cyrusSameSecond(err) {
				time.Sleep(1100 * time.Millisecond)
				err = s.DeleteFolder(ctx, f.Name)
			}
			if err != nil {
				errs = append(errs, fmt.Errorf("delete %q: %w", f.Name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// cyrusSameSecond: Cyrus (delayed delete) keeps a deleted folder under a
// name with the time in seconds. A second DELETE of the same name in the
// same second fails "Mailbox already exists", and the folder stays.
func cyrusSameSecond(err error) bool {
	return err != nil && strings.Contains(err.Error(), "Mailbox already exists")
}

// CleanInbox removes the messages of runs (Message-ID nf.*@neopine.test)
// from INBOX: only them, and only when the store can expunge some messages.
func CleanInbox(ctx context.Context, s mail.Store) error {
	if ec, ok := s.(mail.ExpungeChecker); ok {
		if all, err := ec.ExpungeAllOnly(ctx); err != nil || all {
			return err
		}
	}
	st, err := s.Open(ctx, "INBOX")
	if err != nil || len(st.UIDs) == 0 {
		return err
	}
	envs, err := s.Envelopes(ctx, "INBOX", st.UIDs)
	if err != nil {
		return err
	}
	var mine []mail.UID
	for _, e := range envs {
		if strings.HasPrefix(e.MessageID, "<nf.") && strings.HasSuffix(e.MessageID, "@neopine.test>") {
			mine = append(mine, e.UID)
		}
	}
	if len(mine) == 0 {
		return nil
	}
	if err := s.SetFlags(ctx, "INBOX", mine, []mail.Flag{mail.FlagDeleted}, true); err != nil {
		return err
	}
	return s.Expunge(ctx, "INBOX", mine)
}

// --- picking ---

func (r *runner) folders() []string { return slices.Sorted(maps.Keys(r.model)) }

func (r *runner) pickFolder() string {
	fs := r.folders()
	return fs[r.rnd.IntN(len(fs))]
}

func (r *runner) pickOther(not string) string {
	var fs []string
	for _, f := range r.folders() {
		if f != not {
			fs = append(fs, f)
		}
	}
	return fs[r.rnd.IntN(len(fs))]
}

// pickEntries picks 1 to max messages of folder (fewer if it has fewer).
func (r *runner) pickEntries(folder string, max int, keep func(entry) bool) []entry {
	var pool []entry
	for _, e := range r.model[folder] {
		if keep == nil || keep(e) {
			pool = append(pool, e)
		}
	}
	r.rnd.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
	n := 1 + r.rnd.IntN(max)
	if n > len(pool) {
		n = len(pool)
	}
	return pool[:n]
}

func uidsOf(es []entry) []mail.UID {
	out := make([]mail.UID, len(es))
	for i, e := range es {
		out[i] = e.uid
	}
	return out
}

func (r *runner) pickFlags() []mail.Flag {
	n := 1 + r.rnd.IntN(2)
	var out []mail.Flag
	for _, i := range r.rnd.Perm(len(checked))[:n] {
		out = append(out, checked[i])
	}
	return out
}

func (r *runner) store() mail.Store {
	if len(r.o.Others) > 0 && r.rnd.IntN(4) == 0 {
		return r.o.Others[r.rnd.IntN(len(r.o.Others))]
	}
	return r.s
}

func (r *runner) name(st mail.Store) string {
	if st == r.s {
		return "s"
	}
	for i, o := range r.o.Others {
		if o == st {
			return "o" + strconv.Itoa(i)
		}
	}
	return "check"
}

// --- the steps ---

func (r *runner) step(ctx context.Context) error {
	if r.chaos {
		r.o.Proxy.Calm()
	}
	type choice struct {
		w  int
		fn func(context.Context) error
	}
	choices := []choice{
		{14, r.opAppend},
		{18, r.opFlags},
		{9, r.opCopy},
		{14, r.opMove},
		{8, r.opExpunge},
		{4, r.opCreate},
		{3, r.opRename},
		{2, r.opDelete},
		{6, r.opSearch},
		{7, r.opFetch},
		{2, r.opReconnect},
	}
	if len(r.o.Others) > 0 {
		choices = append(choices, choice{4, r.opStale}, choice{4, r.opBurst}, choice{2, r.opRecreate})
	}
	total := 0
	for _, c := range choices {
		total += c.w
	}
	n := r.rnd.IntN(total)
	for _, c := range choices {
		if n < c.w {
			return c.fn(ctx)
		}
		n -= c.w
	}
	return nil
}

// arm makes the proxy break the next command at a random point.
// Only the store under test goes through the proxy.
func (r *runner) arm(st mail.Store, size int) { r.armDir(st, size, false) }

func (r *runner) armDir(st mail.Store, size int, appending bool) {
	if !r.chaos || !r.started || st != r.s || r.rnd.IntN(10) < 3 {
		return
	}
	if appending && r.o.TornAppend {
		// A cut reply can close the link while a big literal is still
		// going up: the server then keeps half a message.
		return
	}
	limit := int64(600 + size)
	up, down := int64(-1), int64(-1)
	dir := r.rnd.IntN(3)
	switch dir {
	case 0:
		up = r.rnd.Int64N(limit)
	case 1:
		down = r.rnd.Int64N(limit)
	default:
		up, down = r.rnd.Int64N(limit), r.rnd.Int64N(limit)
	}
	r.o.Proxy.Arm(up, down)
}

// settle calms the proxy and brings the store back online after a break.
func (r *runner) settle(ctx context.Context) error {
	if !r.chaos {
		return nil
	}
	r.o.Proxy.Calm()
	type offliner interface{ Offline() bool }
	if o, ok := r.s.(offliner); ok && o.Offline() {
		var err error
		for range 5 {
			cctx, cancel := r.opCtx(ctx)
			err = r.s.Connect(cctx)
			cancel()
			if err == nil {
				return nil
			}
			time.Sleep(200 * time.Millisecond)
		}
		return fmt.Errorf("reconnect after a break: %w", err)
	}
	return nil
}

// result handles the error of an operation: with a proxy errors are
// allowed; without, only the ones in ok.
func (r *runner) result(kind string, err error, ok ...error) error {
	r.res.Ops[kind]++
	if err == nil {
		return nil
	}
	for _, e := range ok {
		if errors.Is(err, e) {
			return nil
		}
	}
	if wait, ok := RateLimited(err); ok {
		// The server refused the command (Stalwart's rate limit): nothing
		// changed. Wait as it asks.
		r.logf("  -> rate limited, waiting %v", wait)
		r.note("server rate limit")
		time.Sleep(wait)
		return nil
	}
	if r.chaos {
		r.res.Errs[kind]++
		r.logf("  -> error (allowed): %v", err)
		return nil
	}
	return r.fail("%s: %v", kind, err)
}

func (r *runner) opAppend(ctx context.Context) error {
	return r.doAppend(ctx, r.store(), r.pickFolder(), true)
}

func (r *runner) doAppend(ctx context.Context, st mail.Store, folder string, check bool) error {
	id := r.next
	r.next++
	raw, kind, mayRefuse := r.message(id)
	r.raw[id] = raw
	r.altered[id] = kind == "raw8bit" || kind == "nul" // Cyrus: 8-bit header bytes to X; Dovecot: NUL to 0x80
	var fl []mail.Flag
	if r.rnd.IntN(3) == 0 {
		fl = r.pickFlags()
	}
	r.touch(folder)
	r.logf("%s append #%d (%s, %d bytes, %v) to %q", r.name(st), id, kind, len(raw), fl, folder)
	r.armDir(st, len(raw), true)
	cctx, cancel := r.opCtx(ctx)
	err := st.Append(cctx, folder, raw, fl, time.Now())
	cancel()
	if err != nil && mayRefuse && !r.chaos {
		r.logf("  -> refused: %v", err)
		r.res.Refused = append(r.res.Refused, kind+": "+err.Error())
		r.res.Ops["append"]++
		return r.verify(ctx, "append (refused)")
	}
	if err := r.result("append", err); err != nil {
		return err
	}
	before := r.model.clone()
	if err == nil {
		r.model[folder] = append(r.model[folder], entry{id: id, flags: flagKey(mail.NewFlags(fl...))})
	}
	if !check {
		return nil
	}
	return r.after(ctx, "append", before, func(b, a snap) error { return r.ruleAppend(b, a, folder, id) })
}

func (r *runner) opFlags(ctx context.Context) error {
	f := r.pickFolder()
	es := r.pickEntries(f, 5, nil)
	if len(es) == 0 {
		return nil
	}
	fl, add := r.pickFlags(), r.rnd.IntN(3) > 0
	st := r.store()
	if ok, err := r.refresh(ctx, st, f); !ok {
		return err
	}
	r.touch(f)
	if r.o.SharedCopyFlags {
		r.touch(r.folders()...) // the copies change too
	}
	r.logf("%s flags %q %v %v add=%v", r.name(st), f, uidsOf(es), fl, add)
	r.arm(st, 0)
	cctx, cancel := r.opCtx(ctx)
	err := st.SetFlags(cctx, f, uidsOf(es), fl, add)
	cancel()
	if err := r.result("flags", err); err != nil {
		return err
	}
	before := r.model.clone()
	if err == nil {
		r.applyFlags(f, es, fl, add)
	}
	return r.after(ctx, "flags", before, func(b, a snap) error { return r.ruleFlags(b, a, f, es, fl, add) })
}

func (r *runner) applyFlags(f string, es []entry, fl []mail.Flag, add bool) {
	for i, e := range r.model[f] {
		for _, x := range es {
			if e.uid == x.uid {
				r.model[f][i].flags = withFlags(e.flags, fl, add)
			}
		}
	}
}

func (r *runner) opCopy(ctx context.Context) error {
	f := r.pickFolder()
	es := r.pickEntries(f, 4, nil)
	if len(es) == 0 {
		return nil
	}
	d := f
	if r.rnd.IntN(5) > 0 {
		d = r.pickOther(f)
	}
	st := r.store()
	if ok, err := r.refresh(ctx, st, f); !ok {
		return err
	}
	r.touch(f, d)
	r.logf("%s copy %q %v -> %q", r.name(st), f, uidsOf(es), d)
	r.arm(st, 0)
	cctx, cancel := r.opCtx(ctx)
	err := st.Copy(cctx, f, uidsOf(es), d)
	cancel()
	if err != nil && f == d && !r.chaos {
		r.logf("  -> refused: %v", err)
		r.res.Refused = append(r.res.Refused, "copy to the same folder: "+err.Error())
		r.res.Ops["copy"]++
		return r.verify(ctx, "copy (refused)")
	}
	if err := r.result("copy", err); err != nil {
		return err
	}
	before := r.model.clone()
	if err == nil {
		for _, e := range es {
			r.model[d] = append(r.model[d], entry{id: e.id, flags: e.flags})
		}
	}
	return r.after(ctx, "copy", before, func(b, a snap) error { return r.ruleCopy(b, a, f, es, d) })
}

func (r *runner) opMove(ctx context.Context) error {
	f := r.pickFolder()
	es := r.pickEntries(f, 4, nil)
	if len(es) == 0 {
		return nil
	}
	d := r.pickOther(f)
	st := r.store()
	if ok, err := r.refresh(ctx, st, f); !ok {
		return err
	}
	r.touch(f, d)
	r.logf("%s move %q %v -> %q", r.name(st), f, uidsOf(es), d)
	r.arm(st, 0)
	cctx, cancel := r.opCtx(ctx)
	err := st.Move(cctx, f, uidsOf(es), d)
	cancel()
	if err := r.result("move", err, mail.ErrLeftDeleted); err != nil {
		return err
	}
	before := r.model.clone()
	r.applyMove(f, es, d, err)
	return r.after(ctx, "move", before, func(b, a snap) error { return r.ruleMove(b, a, f, es, d) })
}

func (r *runner) applyMove(f string, es []entry, d string, err error) {
	switch {
	case err == nil:
		r.model[f] = slices.DeleteFunc(r.model[f], func(e entry) bool { return slices.ContainsFunc(es, func(x entry) bool { return x.uid == e.uid }) })
		for _, e := range es {
			r.model[d] = append(r.model[d], entry{id: e.id, flags: e.flags})
		}
	case errors.Is(err, mail.ErrLeftDeleted):
		for _, e := range es {
			r.model[d] = append(r.model[d], entry{id: e.id, flags: e.flags})
		}
		r.applyFlags(f, es, []mail.Flag{mail.FlagDeleted}, true)
	}
}

func (r *runner) opExpunge(ctx context.Context) error {
	f := r.pickFolder()
	all := r.rnd.IntN(4) == 0 && f != "INBOX"
	var es []entry
	if !all {
		// Mostly messages marked deleted, sometimes others too: those must stay.
		es = r.pickEntries(f, 4, func(e entry) bool { return hasFlag(e.flags, mail.FlagDeleted) || r.rnd.IntN(4) == 0 })
		if len(es) == 0 {
			return nil
		}
	}
	st := r.store()
	if ok, err := r.refresh(ctx, st, f); !ok {
		return err
	}
	r.touch(f)
	if r.o.SharedCopyFlags {
		r.touch(r.folders()...)
	}
	r.logf("%s expunge %q all=%v %v", r.name(st), f, all, uidsOf(es))
	r.arm(st, 0)
	cctx, cancel := r.opCtx(ctx)
	var err error
	if all {
		err = st.Expunge(cctx, f, nil)
	} else {
		err = st.Expunge(cctx, f, uidsOf(es))
	}
	cancel()
	if err := r.result("expunge", err, mail.ErrExpungeAll); err != nil {
		return err
	}
	if errors.Is(err, mail.ErrExpungeAll) && !r.expAll {
		return r.fail("expunge: ErrExpungeAll, but the server can expunge some messages")
	}
	before := r.model.clone()
	if err == nil {
		r.model[f] = slices.DeleteFunc(r.model[f], func(e entry) bool {
			return hasFlag(e.flags, mail.FlagDeleted) && (all || slices.ContainsFunc(es, func(x entry) bool { return x.uid == e.uid }))
		})
	}
	mayGo := map[int]bool{}
	for _, e := range before[f] {
		if hasFlag(e.flags, mail.FlagDeleted) && (all || slices.ContainsFunc(es, func(x entry) bool { return x.uid == e.uid })) {
			mayGo[e.id] = true
		}
	}
	return r.afterGo(ctx, "expunge", before, mayGo, func(b, a snap) error { return r.ruleExpunge(b, a, f, es, all) })
}

func (r *runner) opCreate(ctx context.Context) error {
	if len(r.model) >= 9 {
		return nil
	}
	name := r.folderName()
	st := r.store()
	r.touch(name)
	r.logf("%s create %q", r.name(st), name)
	r.arm(st, 0)
	cctx, cancel := r.opCtx(ctx)
	err := st.CreateFolder(cctx, name)
	cancel()
	r.res.Ops["create"]++
	if err != nil {
		r.logf("  -> error: %v", err)
		if r.chaos {
			r.res.Errs["create"]++
		} else {
			r.res.Refused = append(r.res.Refused, fmt.Sprintf("create %q: %v", name, err))
		}
	}
	return r.afterFolders(ctx, "create", err, func(names map[string]bool) error {
		if err == nil && !names[name] {
			return r.fail("create %q: done, but the folder list does not have it (%v)", name, r.ours(names))
		}
		if names[name] {
			r.model[name] = nil
		}
		return nil
	})
}

func (r *runner) opRename(ctx context.Context) error {
	var pool []string
	for _, f := range r.folders() {
		if !r.base[f] {
			pool = append(pool, f)
		}
	}
	if len(pool) == 0 {
		return nil
	}
	from := pool[r.rnd.IntN(len(pool))]
	to := r.folderName()
	st := r.store()
	r.touch(to)
	r.logf("%s rename %q -> %q", r.name(st), from, to)
	r.arm(st, 0)
	cctx, cancel := r.opCtx(ctx)
	err := st.RenameFolder(cctx, from, to)
	cancel()
	r.res.Ops["rename"]++
	if err != nil {
		r.logf("  -> error: %v", err)
		if r.chaos {
			r.res.Errs["rename"]++
		} else {
			r.res.Refused = append(r.res.Refused, fmt.Sprintf("rename to %q: %v", to, err))
		}
	}
	return r.afterFolders(ctx, "rename", err, func(names map[string]bool) error {
		switch {
		case names[from] && names[to]:
			return r.fail("rename %q -> %q: both names are listed", from, to)
		case err == nil && (names[from] || !names[to]):
			return r.fail("rename %q -> %q: done, but the list is %v", from, to, r.ours(names))
		case !names[from] && !names[to]:
			return r.fail("rename %q -> %q: both names are gone (%v)", from, to, r.ours(names))
		case names[to]:
			r.model[to] = r.model[from]
			delete(r.model, from)
		}
		return nil
	})
}

func (r *runner) opDelete(ctx context.Context) error {
	var pool []string
	for _, f := range r.folders() {
		if !r.base[f] {
			pool = append(pool, f)
		}
	}
	if len(pool) == 0 {
		return nil
	}
	f := pool[r.rnd.IntN(len(pool))]
	st := r.store()
	r.logf("%s delete folder %q (%d messages)", r.name(st), f, len(r.model[f]))
	r.arm(st, 0)
	cctx, cancel := r.opCtx(ctx)
	err := st.DeleteFolder(cctx, f)
	cancel()
	if err != nil && strings.Contains(err.Error(), "in use by another process") {
		// UW imapd: another session has the folder open. Nothing changed.
		r.logf("  -> refused: %v", err)
		r.res.Refused = append(r.res.Refused, "delete of an open folder: "+err.Error())
		return r.verify(ctx, "delete (refused)")
	}
	if cyrusSameSecond(err) {
		r.logf("  -> refused: %v", err)
		r.res.Refused = append(r.res.Refused, "second delete of a name in one second: "+err.Error())
		return r.verify(ctx, "delete (refused)")
	}
	if err := r.result("delete", err); err != nil {
		return err
	}
	return r.afterFolders(ctx, "delete", err, func(names map[string]bool) error {
		if err == nil && names[f] {
			return r.fail("delete %q: done, but the folder is still listed", f)
		}
		if !names[f] {
			delete(r.model, f)
		}
		return nil
	})
}

func (r *runner) opSearch(ctx context.Context) error {
	f := r.pickFolder()
	st := r.store()
	var q mail.Query
	var want func(e entry) bool
	var what string
	switch r.rnd.IntN(4) {
	case 0:
		q.Deleted, what = true, "deleted"
		want = func(e entry) bool { return hasFlag(e.flags, mail.FlagDeleted) }
	case 1:
		q.Unseen, what = true, "unseen"
		want = func(e entry) bool { return !hasFlag(e.flags, mail.FlagSeen) }
	case 2:
		q.Flagged, what = true, "flagged"
		want = func(e entry) bool { return hasFlag(e.flags, mail.FlagFlagged) }
	default:
		es := r.pickEntries(f, 1, nil)
		if len(es) == 0 {
			return nil
		}
		id := es[0].id
		q.Subject, what = token(r.run, id), "subject #"+strconv.Itoa(id)
		want = func(e entry) bool { return e.id == id }
	}
	if ok, err := r.refresh(ctx, st, f); !ok {
		return err
	}
	r.logf("%s search %q %s", r.name(st), f, what)
	mine := map[mail.UID]bool{}
	var exp []mail.UID
	for _, e := range r.model[f] {
		mine[e.uid] = true
		if want(e) {
			exp = append(exp, e.uid)
		}
	}
	slices.Sort(exp)
	var gotMine []mail.UID
	for try := 0; ; try++ {
		cctx, cancel := r.opCtx(ctx)
		got, err := st.Search(cctx, f, q)
		cancel()
		if err := r.result("search", err); err != nil || r.chaos {
			return err
		}
		gotMine = gotMine[:0]
		for _, u := range got {
			if mine[u] {
				gotMine = append(gotMine, u)
			}
		}
		slices.Sort(gotMine)
		if slices.Equal(exp, gotMine) {
			return nil
		}
		if try == 5 {
			break
		}
		// Stalwart and James index new mail and flags a moment later.
		time.Sleep(time.Second)
	}
	if r.o.SearchLag {
		r.logf("  -> search index behind: got %v, want %v", gotMine, exp)
		r.note("search index behind")
		return nil
	}
	return r.fail("search %q %s: got %v, want %v", f, what, gotMine, exp)
}

func (r *runner) opFetch(ctx context.Context) error {
	f := r.pickFolder()
	es := r.pickEntries(f, 1, nil)
	if len(es) == 0 {
		return nil
	}
	e := es[0]
	st := r.store()
	if ok, err := r.refresh(ctx, st, f); !ok {
		return err
	}
	r.logf("%s fetch %q uid %d (#%d)", r.name(st), f, e.uid, e.id)
	r.arm(st, len(r.raw[e.id]))
	cctx, cancel := r.opCtx(ctx)
	m, err := st.Fetch(cctx, f, e.uid)
	cancel()
	if err := r.result("fetch", err); err != nil {
		return err
	}
	if err == nil {
		if err := r.sameRaw(e.id, m.Raw); err != nil {
			return err
		}
		if m.Envelope.Subject == "" && m.Envelope.MessageID == "" {
			// James: an empty ENVELOPE now and then (the body is right).
			r.note("empty envelope from the server")
		} else if !strings.Contains(m.Envelope.Subject, token(r.run, e.id)) {
			return r.fail("fetch #%d: subject %q has no %q", e.id, m.Envelope.Subject, token(r.run, e.id))
		}
	}
	return r.settle(ctx)
}

func (r *runner) sameRaw(id int, got []byte) error {
	want := r.raw[id]
	if string(got) == string(want) {
		return nil
	}
	// A message without a blank line after the header gets one.
	if !strings.Contains(string(want), "\r\n\r\n") && string(got) == string(want)+"\r\n" {
		return nil
	}
	if r.o.FromQuote && string(got) == fromQuote(string(want)) {
		return nil
	}
	if r.altered[id] && len(got) == len(want) {
		// Raw 8-bit or NUL bytes: Cyrus writes X for each 8-bit header
		// byte, Dovecot 0x80 for NUL.
		r.note("raw 8-bit header changed by the server")
		return nil
	}
	i := 0
	for i < len(got) && i < len(want) && got[i] == want[i] {
		i++
	}
	lo := max(0, i-40)
	return r.fail("fetch #%d: body differs at byte %d of %d (got %d bytes):\n got  %q\n want %q\n got tail  %q\n want tail %q",
		id, i, len(want), len(got), clip(got, lo, i+40), clip(want, lo, i+40), clip(got, len(got)-60, len(got)), clip(want, len(want)-60, len(want)))
}

// fromQuote writes body lines that start with "From " as ">From ".
func fromQuote(s string) string {
	head, body, ok := strings.Cut(s, "\r\n\r\n")
	if !ok {
		return s
	}
	lines := strings.Split(body, "\r\n")
	for i, l := range lines {
		if strings.HasPrefix(l, "From ") {
			lines[i] = ">" + l
		}
	}
	return head + "\r\n\r\n" + strings.Join(lines, "\r\n")
}

func clip(b []byte, lo, hi int) []byte {
	return b[min(lo, len(b)):min(hi, len(b))]
}

func (r *runner) opReconnect(ctx context.Context) error {
	st := r.store()
	r.logf("%s reconnect", r.name(st))
	r.res.Ops["reconnect"]++
	st.Close()
	if r.chaos && r.rnd.IntN(2) == 0 {
		r.o.Proxy.CutNow() // the next command finds the connection gone
		return nil
	}
	cctx, cancel := r.opCtx(ctx)
	defer cancel()
	if err := st.Connect(cctx); err != nil {
		return r.result("reconnect", err)
	}
	return nil
}

// opStale: another program expunges a message; then the store acts on the
// gone UID. Nothing else may change.
func (r *runner) opStale(ctx context.Context) error {
	f := r.pickFolder()
	es := r.pickEntries(f, 1, nil)
	if len(es) == 0 || r.expAll {
		return nil
	}
	e := es[0]
	other := r.o.Others[r.rnd.IntN(len(r.o.Others))]
	r.logf("stale: %s expunges %q uid %d (#%d)", r.name(other), f, e.uid, e.id)
	// The other program opens the folder first, as NeoPine does: its last
	// view may be of a folder made again since (ErrFolderChanged).
	if ok, err := r.refresh(ctx, other, f); !ok {
		return err
	}
	cctx, cancel := r.opCtx(ctx)
	defer cancel()
	if err := other.SetFlags(cctx, f, []mail.UID{e.uid}, []mail.Flag{mail.FlagDeleted}, true); err != nil {
		return r.fail("stale: flag: %v", err)
	}
	if err := other.Expunge(cctx, f, []mail.UID{e.uid}); err != nil {
		return r.fail("stale: expunge: %v", err)
	}
	r.model[f] = slices.DeleteFunc(r.model[f], func(x entry) bool { return x.uid == e.uid })
	d := r.pickOther(f)
	r.touch(f, d)
	r.logf("stale: s flags, copies to %q, moves, fetches, expunges uid %d", d, e.uid)
	r.res.Ops["stale"]++
	u := []mail.UID{e.uid}
	_ = r.s.SetFlags(cctx, f, u, []mail.Flag{mail.FlagFlagged}, true)
	_ = r.s.Copy(cctx, f, u, d)
	_ = r.s.Move(cctx, f, u, d)
	// A cache may still show the gone message, but never another one.
	if m, err := r.s.Fetch(cctx, f, e.uid); err == nil && m != nil {
		if err := r.sameRaw(e.id, m.Raw); err != nil {
			return r.fail("stale: fetch of expunged uid %d gave another message: %v", e.uid, err)
		}
	}
	_ = r.s.Expunge(cctx, f, u)
	if envs, err := r.s.Envelopes(cctx, f, u); err == nil && len(envs) > 0 {
		if m := r.idRE.FindStringSubmatch(envs[0].MessageID); m == nil || m[1] != strconv.Itoa(e.id) {
			return r.fail("stale: envelope of expunged uid %d is another message: %v", e.uid, envs[0].MessageID)
		}
	}
	// A session that was not told of the expunge may still copy the gone
	// message (Courier): it comes back in d, at most twice (copy, move).
	// That keeps mail; any other change is an error (verify).
	if a, err := r.snapshot(ctx, d); err == nil {
		known := map[mail.UID]bool{}
		for _, x := range r.model[d] {
			known[x.uid] = true
		}
		n := 0
		for _, x := range a[d] {
			if x.id == e.id && !known[x.uid] && n < 2 {
				r.model[d] = append(r.model[d], x)
				n++
			}
		}
		if n > 0 {
			r.note("the server copied a message another session had expunged")
		}
	}
	return r.verify(ctx, "stale")
}

// opRecreate: the store opens a folder; another program deletes it and
// makes a new one with the same name and new messages. The UIDs the store
// knows now name other messages: acting on them must change nothing.
func (r *runner) opRecreate(ctx context.Context) error {
	var pool []string
	for _, f := range r.folders() {
		if !r.base[f] && len(r.model[f]) > 0 {
			pool = append(pool, f)
		}
	}
	if len(pool) == 0 {
		return nil
	}
	f := pool[r.rnd.IntN(len(pool))]
	other := r.o.Others[r.rnd.IntN(len(r.o.Others))]
	r.touch(f)
	cctx, cancel := r.opCtx(ctx)
	defer cancel()
	st, err := r.s.Open(cctx, f)
	if err != nil {
		return r.fail("recreate: open %q: %v", f, err)
	}
	old := st.UIDs
	r.logf("recreate: s opened %q (uids %v, uidvalidity %d); %s deletes and makes it again", f, old, st.UIDValidity, r.name(other))
	if err := other.DeleteFolder(cctx, f); err != nil {
		// UW: "in use by another process" while the store has it open.
		r.logf("recreate: delete refused: %v", err)
		r.note("recreate: delete refused: " + err.Error())
		return nil
	}
	if err := other.CreateFolder(cctx, f); err != nil {
		return r.fail("recreate: create: %v", err)
	}
	r.model[f] = nil
	for range 1 + len(old) {
		if err := r.doAppend(ctx, other, f, false); err != nil {
			return err
		}
	}
	if err := r.verify(ctx, "recreate"); err != nil {
		return err
	}
	r.res.Ops["recreate"]++
	if r.o.KeepsDeleted || r.rnd.IntN(2) == 0 {
		r.logf("recreate: s reconnects")
		r.s.Close()
		if err := r.s.Connect(cctx); err != nil {
			return r.fail("recreate: reconnect: %v", err)
		}
	}
	d := r.pickOther(f)
	r.touch(d)
	r.logf("recreate: s acts on the old uids %v of %q", old, f)
	errs := []error{
		r.s.SetFlags(cctx, f, old, []mail.Flag{mail.FlagFlagged, mail.FlagDeleted}, true),
		r.s.Copy(cctx, f, old, d),
		r.s.Move(cctx, f, old, d),
		r.s.Expunge(cctx, f, old),
	}
	r.logf("recreate: errors %v", errs)
	if err := r.verify(ctx, "recreate: old uids"); err != nil {
		return err
	}
	// Open again: from now on the new UIDs work.
	if _, err := r.s.Open(cctx, f); err != nil {
		return r.fail("recreate: open again: %v", err)
	}
	return nil
}

// opBurst runs 2 to 4 operations at once on different connections, on
// different messages, so the result does not depend on their order.
func (r *runner) opBurst(ctx context.Context) error {
	stores := append([]mail.Store{r.s}, r.o.Others...)
	n := min(len(stores), 2+r.rnd.IntN(3))
	used := map[string]map[mail.UID]bool{}
	free := func(f string) func(entry) bool {
		return func(e entry) bool { return !used[f][e.uid] }
	}
	take := func(f string, es []entry) {
		if used[f] == nil {
			used[f] = map[mail.UID]bool{}
		}
		for _, e := range es {
			used[f][e.uid] = true
		}
	}
	type job struct {
		st     mail.Store
		f, d   string
		desc   string
		run    func(context.Context) error
		apply  func(error)
		ok     []error
		refuse bool // the server may refuse it (an odd message)
	}
	var jobs []job
	for i := 0; i < n; i++ {
		st := stores[i]
		f := r.pickFolder()
		switch r.rnd.IntN(5) {
		case 0:
			id := r.next
			r.next++
			raw, kind, mayRefuse := r.message(id)
			r.raw[id] = raw
			r.altered[id] = kind == "raw8bit" || kind == "nul"
			jobs = append(jobs, job{st: st, f: f,
				desc: fmt.Sprintf("%s append #%d (%s) to %q", r.name(st), id, kind, f),
				run:  func(c context.Context) error { return st.Append(c, f, raw, nil, time.Now()) },
				apply: func(err error) {
					if err == nil {
						r.model[f] = append(r.model[f], entry{id: id})
					}
				},
				refuse: mayRefuse,
			})
		case 1:
			es := r.pickEntries(f, 3, free(f))
			if len(es) == 0 {
				continue
			}
			take(f, es)
			fl, add := r.pickFlags(), r.rnd.IntN(2) == 0
			jobs = append(jobs, job{st: st, f: f,
				desc:  fmt.Sprintf("%s flags %q %v %v add=%v", r.name(st), f, uidsOf(es), fl, add),
				run:   func(c context.Context) error { return st.SetFlags(c, f, uidsOf(es), fl, add) },
				apply: func(error) { r.applyFlags(f, es, fl, add) },
			})
		case 2:
			es := r.pickEntries(f, 3, free(f))
			if len(es) == 0 {
				continue
			}
			take(f, es)
			d := r.pickOther(f)
			jobs = append(jobs, job{st: st, f: f, d: d,
				desc: fmt.Sprintf("%s copy %q %v -> %q", r.name(st), f, uidsOf(es), d),
				run:  func(c context.Context) error { return st.Copy(c, f, uidsOf(es), d) },
				apply: func(error) {
					for _, e := range es {
						r.model[d] = append(r.model[d], entry{id: e.id, flags: e.flags})
					}
				},
			})
		case 3:
			es := r.pickEntries(f, 3, free(f))
			if len(es) == 0 {
				continue
			}
			take(f, es)
			d := r.pickOther(f)
			jobs = append(jobs, job{st: st, f: f, d: d,
				desc:  fmt.Sprintf("%s move %q %v -> %q", r.name(st), f, uidsOf(es), d),
				run:   func(c context.Context) error { return st.Move(c, f, uidsOf(es), d) },
				apply: func(err error) { r.applyMove(f, es, d, err) },
				ok:    []error{mail.ErrLeftDeleted},
			})
		default:
			if r.expAll {
				continue
			}
			es := r.pickEntries(f, 3, func(e entry) bool { return !used[f][e.uid] && hasFlag(e.flags, mail.FlagDeleted) })
			if len(es) == 0 {
				continue
			}
			take(f, es)
			jobs = append(jobs, job{st: st, f: f,
				desc: fmt.Sprintf("%s expunge %q %v", r.name(st), f, uidsOf(es)),
				run:  func(c context.Context) error { return st.Expunge(c, f, uidsOf(es)) },
				apply: func(error) {
					r.model[f] = slices.DeleteFunc(r.model[f], func(e entry) bool {
						return slices.ContainsFunc(es, func(x entry) bool { return x.uid == e.uid })
					})
				},
			})
		}
	}
	if len(jobs) < 2 {
		return nil
	}
	for _, j := range jobs {
		if ok, err := r.refresh(ctx, j.st, j.f); !ok {
			return err
		}
		r.touch(j.f, j.d)
	}
	if r.o.SharedCopyFlags {
		r.touch(r.folders()...)
	}
	r.logf("burst of %d:", len(jobs))
	for _, j := range jobs {
		r.logf("  %s", j.desc)
	}
	errs := make([]error, len(jobs))
	var wg sync.WaitGroup
	cctx, cancel := r.opCtx(ctx)
	defer cancel()
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = j.run(cctx)
		}()
	}
	wg.Wait()
	r.res.Ops["burst"]++
	for i, j := range jobs {
		if errs[i] != nil && j.refuse {
			r.logf("  -> refused: %v", errs[i])
			r.res.Refused = append(r.res.Refused, j.desc+": "+errs[i].Error())
		} else if errs[i] != nil && !slices.ContainsFunc(j.ok, func(e error) bool { return errors.Is(errs[i], e) }) {
			return r.fail("burst: %s: %v", j.desc, errs[i])
		}
		j.apply(errs[i])
	}
	return r.verify(ctx, "burst")
}

// RateLimited tells whether err is a server's "too many requests" reply
// ([LIMIT], Stalwart), and how long to wait.
func RateLimited(err error) (time.Duration, bool) {
	if err == nil || !strings.Contains(err.Error(), "[LIMIT]") {
		return 0, false
	}
	wait := 30 * time.Second
	if m := retryRE.FindStringSubmatch(err.Error()); m != nil {
		n, _ := strconv.Atoi(m[1])
		wait = time.Duration(n+1) * time.Second
	}
	return min(wait, 90*time.Second), true
}

var retryRE = regexp.MustCompile(`retry in (\d+) second`)

// --- checks ---

func (m snap) clone() snap {
	out := snap{}
	for k, v := range m {
		out[k] = slices.Clone(v)
	}
	return out
}

func multiset(es []entry, flags bool) map[string]int {
	out := map[string]int{}
	for _, e := range es {
		k := strconv.Itoa(e.id)
		if flags {
			k += "|" + e.flags
		}
		out[k]++
	}
	return out
}

// snapshot reads the model folders from the check connection: all, or
// only those given.
func (r *runner) snapshot(ctx context.Context, only ...string) (snap, error) {
	cctx, cancel := r.opCtx(ctx)
	defer cancel()
	out := snap{}
	for _, f := range r.folders() {
		if len(only) > 0 && !slices.Contains(only, f) {
			continue
		}
		st, err := r.check.Open(cctx, f)
		if err != nil {
			return nil, fmt.Errorf("check: open %q: %w", f, err)
		}
		out[f] = nil
		if len(st.UIDs) == 0 {
			continue
		}
		envs, err := r.check.Envelopes(cctx, f, st.UIDs)
		if err != nil {
			return nil, fmt.Errorf("check: envelopes of %q: %w", f, err)
		}
		if len(envs) != len(st.UIDs) {
			return nil, fmt.Errorf("check: %q has %d UIDs but %d envelopes", f, len(st.UIDs), len(envs))
		}
		for _, e := range envs {
			m := r.idRE.FindStringSubmatch(e.MessageID)
			if m == nil && (f != "INBOX" || e.MessageID == "") {
				// The server's envelope has no Message-ID (James: a message
				// without a body; Cyrus: a header over about 90 KB): read
				// the message itself.
				msg, err := r.check.Fetch(cctx, f, e.UID)
				if err != nil {
					return nil, fmt.Errorf("check: fetch %q uid %d: %w", f, e.UID, err)
				}
				if m = r.idRE.FindStringSubmatch(string(msg.Raw)); m != nil {
					r.note("envelope without Message-ID: " + f)
				}
			}
			if m == nil {
				if f != "INBOX" {
					return nil, fmt.Errorf("check: %q uid %d is not a message of this run (Message-ID %q)", f, e.UID, e.MessageID)
				}
				continue // another program's message
			}
			id, _ := strconv.Atoi(m[1])
			fs := e.Flags
			if x, ok := st.Flags[e.UID]; ok {
				fs = x
			}
			out[f] = append(out[f], entry{uid: e.UID, id: id, flags: flagKey(fs)})
		}
	}
	return out, nil
}

// verify compares the server with the model (no proxy) and takes the
// server's UIDs. It reads only the folders the step changed, but all of
// them every tenth step.
func (r *runner) verify(ctx context.Context, what string) error {
	var only []string
	if r.steps%10 != 9 {
		only = r.touched
	}
	got, err := r.snapshot(ctx, only...)
	if err != nil {
		return err
	}
	for _, f := range r.folders() {
		if len(only) > 0 && !slices.Contains(only, f) {
			continue
		}
		w, g := multiset(r.model[f], true), multiset(got[f], true)
		if r.o.SharedCopyFlags {
			w, g = idSet(r.model[f]), idSet(got[f])
		}
		if !maps.Equal(w, g) {
			return r.fail("after %s: folder %q differs:\n%s", what, f, diff(w, g))
		}
		r.model[f] = got[f]
	}
	return nil
}

func idSet(es []entry) map[string]int {
	out := map[string]int{}
	for _, e := range es {
		out[strconv.Itoa(e.id)] = 1
	}
	return out
}

// touch names the folders a step changes.
func (r *runner) touch(fs ...string) { r.touched = append(r.touched, fs...) }

func (r *runner) note(s string) {
	for _, x := range r.res.Refused {
		if x == s {
			return
		}
	}
	r.res.Refused = append(r.res.Refused, s)
}

// refresh opens folder on the store first, as NeoPine does before it acts:
// a session may ignore UIDs it was not told about yet (Courier, Dovecot,
// maddy). False: it failed (with a proxy), skip the step.
func (r *runner) refresh(ctx context.Context, st mail.Store, f string) (bool, error) {
	cctx, cancel := r.opCtx(ctx)
	defer cancel()
	if _, err := st.Open(cctx, f); err != nil {
		if r.chaos {
			r.logf("  refresh %q: %v", f, err)
			return false, r.settle(ctx)
		}
		return false, r.fail("%s: open %q: %v", r.name(st), f, err)
	}
	return true, nil
}

func diff(want, got map[string]int) string {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(want)) {
		if got[k] < want[k] {
			fmt.Fprintf(&b, "  missing #%s x%d\n", k, want[k]-got[k])
		}
	}
	for _, k := range slices.Sorted(maps.Keys(got)) {
		if got[k] > want[k] {
			fmt.Fprintf(&b, "  extra   #%s x%d\n", k, got[k]-want[k])
		}
	}
	return b.String()
}

// after checks an operation: the exact model without a proxy, the rule
// with one.
func (r *runner) after(ctx context.Context, what string, before snap, rule func(b, a snap) error) error {
	return r.afterGo(ctx, what, before, nil, rule)
}

// afterGo is after, where the messages in mayGo may be gone.
func (r *runner) afterGo(ctx context.Context, what string, before snap, mayGo map[int]bool, rule func(b, a snap) error) error {
	if !r.chaos {
		return r.verify(ctx, what)
	}
	if err := r.settle(ctx); err != nil {
		return err
	}
	got, err := r.snapshot(ctx)
	if err != nil {
		return err
	}
	if err := r.conserveExcept(before, got, mayGo); err != nil {
		return err
	}
	if err := rule(before, got); err != nil {
		return err
	}
	r.model = got
	return r.cacheSame(ctx)
}

// afterFolders checks a folder operation: the folder list first.
func (r *runner) afterFolders(ctx context.Context, what string, opErr error, rule func(names map[string]bool) error) error {
	if err := r.settle(ctx); err != nil {
		return err
	}
	cctx, cancel := r.opCtx(ctx)
	list, err := r.check.Folders(cctx)
	cancel()
	if err != nil {
		return fmt.Errorf("check: folders: %w", err)
	}
	// A server may store a name in Unicode NFC (Dovecot): both forms count.
	names := map[string]bool{}
	for _, f := range list {
		names[f.Name] = true
		names[norm.NFC.String(f.Name)] = true
		names[norm.NFD.String(f.Name)] = true
	}
	for f := range r.model {
		if !names[f] && names[norm.NFC.String(f)] {
			r.note("the server changed a folder name to NFC")
		}
	}
	before := r.model.clone()
	if err := rule(names); err != nil {
		return err
	}
	// Every folder of the model must be listed.
	for _, f := range r.folders() {
		if !names[f] {
			return r.fail("after %s: folder %q is not listed (%v)", what, f, r.ours(names))
		}
	}
	if !r.chaos {
		return r.verify(ctx, what)
	}
	got, err := r.snapshot(ctx)
	if err != nil {
		return err
	}
	// Only a deleted folder may take messages with it.
	gone := map[int]bool{}
	for f, es := range before {
		if _, ok := r.model[f]; !ok && what == "delete" {
			for _, e := range es {
				gone[e.id] = true
			}
		}
	}
	if err := r.conserveExcept(r.model, got, gone); err != nil {
		return err
	}
	r.model = got
	return r.cacheSame(ctx)
}

func (r *runner) ours(names map[string]bool) []string {
	var out []string
	for n := range names {
		if strings.HasPrefix(n, r.o.Prefix) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

func counts(s snap) map[int]int {
	out := map[int]int{}
	for _, es := range s {
		for _, e := range es {
			out[e.id]++
		}
	}
	return out
}

// conserveExcept: every message that was there is still somewhere (but
// those in mayGo), and no message came that the run did not make.
func (r *runner) conserveExcept(before, after snap, mayGo map[int]bool) error {
	b, a := counts(before), counts(after)
	for id, n := range b {
		if n > 0 && a[id] == 0 && !mayGo[id] {
			return r.fail("message #%d is lost: it was in %v, now in no folder", id, where(before, id))
		}
	}
	for id := range a {
		if id >= r.next {
			return r.fail("message #%d came from nowhere", id)
		}
	}
	return nil
}

func where(s snap, id int) []string {
	var out []string
	for f, es := range s {
		for _, e := range es {
			if e.id == id {
				out = append(out, fmt.Sprintf("%s:%d", f, e.uid))
			}
		}
	}
	slices.Sort(out)
	return out
}

func byUID(es []entry) map[mail.UID]entry {
	out := map[mail.UID]entry{}
	for _, e := range es {
		out[e.uid] = e
	}
	return out
}

// same: the folders other than the named ones did not change.
func (r *runner) same(b, a snap, what string, touched ...string) error {
	for f := range b {
		if slices.Contains(touched, f) {
			continue
		}
		// SharedCopyFlags: a flag change of a copy shows in the other
		// folders too (Stalwart), so only the messages count.
		fl := !r.o.SharedCopyFlags
		if !maps.Equal(multiset(b[f], fl), multiset(a[f], fl)) {
			return r.fail("%s changed folder %q, which it did not name:\n%s", what, f, diff(multiset(b[f], fl), multiset(a[f], fl)))
		}
	}
	return nil
}

// untouched: in folder f, the messages not in uids did not change.
func (r *runner) untouched(b, a snap, what, f string, es []entry) error {
	named := byUID(es)
	after := byUID(a[f])
	for _, e := range b[f] {
		if _, ok := named[e.uid]; ok {
			continue
		}
		x, ok := after[e.uid]
		if !ok {
			return r.fail("%s: message #%d (uid %d) of %q is gone, but the command did not name it", what, e.id, e.uid, f)
		}
		if x.flags != e.flags && !r.o.SharedCopyFlags {
			return r.fail("%s: message #%d (uid %d) of %q: flags %q became %q, but the command did not name it", what, e.id, e.uid, f, e.flags, x.flags)
		}
	}
	return nil
}

// added: the new entries of folder d (not there before by UID) are copies
// of the named messages, at most two of each (one more from a command
// sent again after a break).
func (r *runner) added(b, a snap, what, d string, ids map[int]int) error {
	old := byUID(b[d])
	n := map[int]int{}
	for _, e := range a[d] {
		if _, ok := old[e.uid]; ok {
			continue
		}
		if ids[e.id] == 0 {
			return r.fail("%s: folder %q got message #%d, which the command did not name", what, d, e.id)
		}
		n[e.id]++
	}
	for id, c := range n {
		if c > 2*ids[id] {
			return r.fail("%s: folder %q got %d copies of #%d (named %d times)", what, d, c, id, ids[id])
		}
		if c > ids[id] {
			r.res.Dups++
			r.logf("  -> %d copies of #%d in %q (command sent again after a break)", c, id, d)
		}
	}
	return nil
}

func idCount(es []entry) map[int]int {
	out := map[int]int{}
	for _, e := range es {
		out[e.id]++
	}
	return out
}

func (r *runner) ruleAppend(b, a snap, f string, id int) error {
	if err := r.same(b, a, "append", f); err != nil {
		return err
	}
	if err := r.untouched(b, a, "append", f, nil); err != nil {
		return err
	}
	return r.added(b, a, "append", f, map[int]int{id: 1})
}

func (r *runner) ruleFlags(b, a snap, f string, es []entry, fl []mail.Flag, add bool) error {
	if err := r.same(b, a, "flags", f); err != nil {
		return err
	}
	if err := r.untouched(b, a, "flags", f, es); err != nil {
		return err
	}
	after := byUID(a[f])
	for _, e := range es {
		x, ok := after[e.uid]
		if !ok {
			return r.fail("flags: message #%d (uid %d) of %q is gone", e.id, e.uid, f)
		}
		if x.flags != e.flags && x.flags != withFlags(e.flags, fl, add) {
			return r.fail("flags: message #%d: %q became %q (asked: %v add=%v)", e.id, e.flags, x.flags, fl, add)
		}
	}
	return r.added(b, a, "flags", f, nil)
}

func (r *runner) ruleCopy(b, a snap, f string, es []entry, d string) error {
	if err := r.same(b, a, "copy", f, d); err != nil {
		return err
	}
	if err := r.untouched(b, a, "copy", f, nil); err != nil {
		return err
	}
	if f != d {
		if err := r.untouched(b, a, "copy", d, nil); err != nil {
			return err
		}
	}
	return r.added(b, a, "copy", d, idCount(es))
}

func (r *runner) ruleMove(b, a snap, f string, es []entry, d string) error {
	if err := r.same(b, a, "move", f, d); err != nil {
		return err
	}
	if err := r.untouched(b, a, "move", f, es); err != nil {
		return err
	}
	if err := r.untouched(b, a, "move", d, nil); err != nil {
		return err
	}
	after := byUID(a[f])
	for _, e := range es {
		if x, ok := after[e.uid]; ok && x.flags != e.flags && x.flags != withFlags(e.flags, []mail.Flag{mail.FlagDeleted}, true) {
			return r.fail("move: message #%d left in %q with flags %q (was %q)", e.id, f, x.flags, e.flags)
		}
	}
	if err := r.added(b, a, "move", f, nil); err != nil {
		return err
	}
	return r.added(b, a, "move", d, idCount(es))
}

func (r *runner) ruleExpunge(b, a snap, f string, es []entry, all bool) error {
	if err := r.same(b, a, "expunge", f); err != nil {
		return err
	}
	after := byUID(a[f])
	named := byUID(es)
	for _, e := range b[f] {
		_, isNamed := named[e.uid]
		x, ok := after[e.uid]
		if !ok && !(hasFlag(e.flags, mail.FlagDeleted) && (all || isNamed)) {
			return r.fail("expunge: message #%d (uid %d, flags %q) of %q is gone, but it was not marked deleted and named", e.id, e.uid, e.flags, f)
		}
		if ok && x.flags != e.flags {
			return r.fail("expunge: message #%d: flags %q became %q", e.id, e.flags, x.flags)
		}
	}
	return r.added(b, a, "expunge", f, nil)
}

// cacheSame: a caching store must show what the server has (after a break
// and a reconnect too).
func (r *runner) cacheSame(ctx context.Context) error {
	if r.check == r.s {
		return nil
	}
	cctx, cancel := r.opCtx(ctx)
	defer cancel()
	for _, f := range r.folders() {
		st, err := r.s.Open(cctx, f)
		if err != nil {
			return fmt.Errorf("store: open %q after the check: %w", f, err)
		}
		var mine []mail.UID
		known := byUID(r.model[f])
		for _, u := range st.UIDs {
			if _, ok := known[u]; ok {
				mine = append(mine, u)
			}
		}
		want := uidsOf(r.model[f])
		slices.Sort(want)
		slices.Sort(mine)
		if !slices.Equal(want, mine) {
			cst, _ := r.check.Open(cctx, f)
			var cuv uint32
			if cst != nil {
				cuv = cst.UIDValidity
			}
			return r.fail("store shows %q as %v, the server has %v (store: %d UIDs %v, read-only %v, uidvalidity %d; check uidvalidity %d)",
				f, mine, want, len(st.UIDs), st.UIDs[:min(len(st.UIDs), 20)], st.ReadOnly, st.UIDValidity, cuv)
		}
		for _, e := range r.model[f] {
			if fs, ok := st.Flags[e.uid]; ok && flagKey(fs) != e.flags && !r.o.SharedCopyFlags {
				return r.fail("store shows #%d in %q with flags %q, the server has %q", e.id, f, flagKey(fs), e.flags)
			}
		}
	}
	return nil
}

// --- messages and names ---

func token(run string, id int) string { return "tok" + run + "x" + strconv.Itoa(id) + "z" }

var words = []string{"hello", "Grüße", "naïve", "café", "日本語", "Привет", "שלום", "مرحبا", "😀", "👩‍👩‍👧", "é", "∑∫√", "ﬁ", "​", "Ω", "tab\there", "x"}

func (r *runner) words(n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(words[r.rnd.IntN(len(words))])
	}
	return b.String()
}

func (r *runner) bytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(r.rnd.IntN(256))
	}
	return b
}

func wrap76(s string) string {
	var b strings.Builder
	for len(s) > 76 {
		b.WriteString(s[:76])
		b.WriteString("\r\n")
		s = s[76:]
	}
	b.WriteString(s)
	b.WriteString("\r\n")
	return b.String()
}

// message makes message id: its kind, and whether a server may refuse it.
func (r *runner) message(id int) (raw []byte, kind string, mayRefuse bool) {
	tok := token(r.run, id)
	var h strings.Builder
	date := time.Now().UTC().Format(time.RFC1123Z)
	subject := tok + " " + r.words(1+r.rnd.IntN(4))
	from := mime.QEncoding.Encode("utf-8", r.words(2)) + " <fuzz@neopine.test>"
	var body string
	ctype := "text/plain; charset=utf-8"
	cte := "8bit"
	kinds := []string{"plain", "unicode", "attach", "longhdr", "lines", "dates", "empty"}
	if r.o.Big && r.rnd.IntN(25) == 0 {
		kinds = []string{"big"}
	} else if r.rnd.IntN(15) == 0 {
		kinds = []string{"nul", "raw8bit", "nobody"}
	}
	kind = kinds[r.rnd.IntN(len(kinds))]
	switch kind {
	case "plain":
		cte = "7bit"
		ctype = "text/plain; charset=us-ascii"
		body = "plain message " + strconv.Itoa(id) + "\r\n"
	case "unicode":
		body = r.words(40) + "\r\n" + r.words(20) + "\r\n"
	case "attach", "big":
		size := 1 + r.rnd.IntN(64<<10)
		if kind == "big" {
			size = (1 + r.rnd.IntN(8)) << 20
		}
		name := mime.QEncoding.Encode("utf-8", "plik "+r.words(2)+".bin")
		ctype = "multipart/mixed; boundary=\"=b" + r.run + "\""
		cte = "7bit"
		body = "--=b" + r.run + "\r\nContent-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n" +
			r.words(10) + "\r\n--=b" + r.run + "\r\nContent-Type: application/octet-stream\r\n" +
			"Content-Disposition: attachment; filename=\"" + name + "\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
			wrap76(base64.StdEncoding.EncodeToString(r.bytes(size))) + "--=b" + r.run + "--\r\n"
	case "longhdr":
		long := strings.Repeat(r.words(3)+" ", 600)
		subject += " " + long
		var to []string
		for i := range 300 {
			to = append(to, fmt.Sprintf("Person %d <p%d@neopine.test>", i, i))
		}
		h.WriteString("Cc: " + strings.Join(to, ",\r\n ") + "\r\n")
		body = "long header\r\n"
		mayRefuse = true // a server may limit the header size (James: under 78 KB)
	case "lines":
		body = "From the start\r\nFrom here\r\n.\r\n..\r\n>From x\r\n" + strings.Repeat("y", 5000) + "\r\nbegin 644 x\r\n \r\n\t\r\n"
	case "dates":
		date = []string{"Thu, 01 Jan 1970 00:00:00 +0000", "Fri, 31 Dec 9999 23:59:59 +1400", "yesterday", "Mon, 32 Foo 2026 25:61:61 +9999"}[r.rnd.IntN(4)]
		body = "odd date\r\n"
	case "empty":
		body = ""
	case "nul":
		body = "a\x00b\r\n"
		mayRefuse = true
	case "raw8bit":
		subject += " Zażółć gęślą jaźń 日本"
		body = "raw\r\n"
		mayRefuse = true
	case "nobody":
		mayRefuse = true
	}
	encSubject := subject
	if kind != "raw8bit" {
		encSubject = mime.QEncoding.Encode("utf-8", subject)
		if !strings.Contains(encSubject, tok) {
			// QEncoding left it as it is or split the token: keep it readable.
			encSubject = tok + " " + mime.BEncoding.Encode("utf-8", strings.TrimPrefix(subject, tok+" "))
		}
	}
	fmt.Fprintf(&h, "From: %s\r\nTo: friend@neopine.test\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <nf.%s.%d@neopine.test>\r\nX-Fuzz: %d\r\nMIME-Version: 1.0\r\nContent-Type: %s\r\nContent-Transfer-Encoding: %s\r\n",
		from, foldHeader(encSubject), date, r.run, id, id, ctype, cte)
	if kind == "nobody" {
		return []byte(h.String()), kind, mayRefuse
	}
	return []byte(h.String() + "\r\n" + body), kind, mayRefuse
}

// foldHeader folds a long header value at spaces.
func foldHeader(v string) string {
	if len(v) < 900 {
		return v
	}
	parts := strings.Split(v, " ")
	var b strings.Builder
	line := 0
	for i, p := range parts {
		if i > 0 {
			if line+len(p) > 70 {
				b.WriteString("\r\n ")
				line = 1
			} else {
				b.WriteByte(' ')
				line++
			}
		}
		b.WriteString(p)
		line += len(p)
	}
	return b.String()
}

var nameParts = []string{
	"Ünïcödé", "日本語フォルダ", "Привет", "שלום", "مرحبا", "📧🔥", "👩‍👩‍👧", "éte", "éte",
	"A&B", "&", "&-", "~tilde", "!bang", "#hash", "$dollar", "+plus", "'apos'", "(x)", "[x]", "{x}",
	"space in", "Тrash", "inbox-like", "quote\"d", `back\slash`, "%pct", "*star", "ç", "Ω", "ü", "x",
	strings.Repeat("long", 30),
}

func (r *runner) folderName() string {
	name := r.o.Prefix + "-" + strconv.Itoa(r.rnd.IntN(1e6))
	if !r.o.Unicode {
		return name
	}
	for range 1 + r.rnd.IntN(2) {
		name += " " + nameParts[r.rnd.IntN(len(nameParts))]
	}
	return name
}
