// Package ui is NeoPine's terminal user interface: Pine's screens, keys and
// layout (title bar, body, status line, two-line key menu), drawn with
// Bubble Tea and Lip Gloss, with mouse support and themes.
package ui

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/addrbook"
	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/osopen"
	"github.com/tenox7/neopine/internal/pgp"
	"github.com/tenox7/neopine/internal/plugin"
	"github.com/tenox7/neopine/internal/term"
	"github.com/tenox7/neopine/internal/webimage"
)

// findGPG finds the gpg program. Tests replace it: no test uses the
// user's keyring (pgp_test.go gives a keyring of its own).
var findGPG = pgp.FindGPG

// Version is NeoPine's version, shown in the title bar.
var Version = "0.1"

// Options are what main hands the UI.
type Options struct {
	Config  *config.Config
	Caps    term.Caps
	Mode    string        // modern | alpine | vt
	Charset *term.Charset // the terminal's charset; nil = UTF-8
	Creds   *auth.Manager
	Plugins *plugin.Manager
	Book    *addrbook.Book
	Debug   *log.Logger
	Demo    bool // the demo account was added because none is configured
	// Compose starts in the composer with these recipients (mailto).
	ComposeTo string
	// Files are mail files from the command line: Outlook data files
	// (.pst, .ost), each one an account, and message files (.eml), all
	// in one account. The accounts are for this run: the config does
	// not get them.
	Files []string
}

// App is the Bubble Tea model.
type App struct {
	afterExec func()         // after an editor or command ran on the terminal
	closing   sync.WaitGroup // stores closing at quit
	closeErrs sync.Map       // account name -> error from Close
	cfg       *config.Config
	caps      term.Caps
	charset   *term.Charset
	th        *Theme
	creds     *auth.Manager
	plugins   *plugin.Manager
	book      *addrbook.Book
	debug     *log.Logger
	accounts  []*Account
	cur       *Account // the account of the open folder
	folder    *Folder  // the open folder

	stack  []Screen
	w, h   int
	prompt *Prompt
	// pendingPW holds a password typed in the wizard until addAccount
	// gives it to creds (the account name is chosen after it).
	pendingPW map[*config.Account]string

	status    string
	statusErr bool
	statusSeq int
	bell      bool

	keyPage    int
	mouse      bool
	clicks     clickTracker
	imageProto string
	send       func(tea.Msg)
	quitting   bool
	startup    []tea.Cmd

	// sessionDeleted: messages the user marked deleted in this session
	// (quit removes only these). quitQueue: the steps of quitting.
	sessionDeleted map[*Account]map[string]map[mail.UID]bool
	quitQueue      []func(a *App) tea.Cmd
	// Moves (D to Trash, S to a folder) that wait or run: moves.go.
	moves     []*move              // hidden from the view, the server is not told yet
	moving    int                  // move commands that run now
	moveSeq   int                  // bumps when the wait starts again: older timers do nothing
	movesIdle func(a *App) tea.Cmd // runs when no move runs any more (quit)
	lastMove  *move                // the last move the server did, for U after it
	// Messages sent with ^X that wait (undo send) or are being sent:
	// outbox.go.
	outbox    []*outgoing
	sendsIdle func(a *App) tea.Cmd // runs when no message is being sent (quit)
	sendClock bool                 // the seconds of the waiting line tick
	reloadSeq int                  // counts folder opens
	reloadMin int                  // reloads older than this may show moved mail: dropped
	opening   *opening             // the folder the user asked for last, while it opens
	openSeq   int                  // reloadSeq of that open: the answer to an older one is dropped

	drag dragger // the screen whose line between two panes follows the mouse

	// The backup that runs, or the last one of this session: backup.go.
	backup *backupJob

	// The Z key of the folder list, while it runs (sizes.go).
	sizing  *sizeRun
	sizeSeq int

	// The search of all folders (search.go): the one that runs, the text
	// of the last one, and the message to show when its folder opens.
	search     *searchRun
	searchSeq  int
	searchText string
	hitWanted  *searchHit

	// Pictures in the message text: images.go.
	webimg  *webimage.Client       // gets web pictures; nil = no web access (tests)
	unsubs  map[msgKey]*unsubState // the unsubscribe requests of this session (unsub.go)
	answers map[string]string      // the answers to invitations of this session, by UID (calendar.go)
	// gpg: PGP (pgp.go); nil = off or not installed. runTerm lends the
	// terminal to a function (execFunc; tests run it at once).
	gpg     *pgp.GPG
	runTerm func(run func(w io.Writer) error, done func(error) tea.Msg) tea.Cmd
	// open starts another program for a web link or a file (osopen.Open).
	// Tests give their own: no test starts a browser or a viewer.
	open         func(target, command string) error
	imgSem       chan struct{} // at most 4 pictures load at a time
	imgShown     *imageSet     // the message whose pictures are on the terminal
	imgLoads     *imageSet     // the message whose pictures load
	imgID        int           // the last picture ID given to the terminal
	imgStatus    int           // statusSeq of the "Loading pictures" status
	imgSets      []*imageSet   // messages with picture data, the one used last at the end
	imgZoom      int           // size of the pictures in percent (image_zoom; the [ and ] keys)
	cellW, cellH int           // tests: the cell size in pixels
	blockHint    bool          // the status that says why the pictures are coarse was shown
	// execs counts the times another program had the terminal, or the
	// screen was cleared: the terminal can have lost the pictures then
	// (kitty keeps them per screen). execsSeen: the count dropImages saw.
	execs       atomic.Int32
	execsSeen   int32
	inlineKitty bool // pictures in the text are kitty placeholders

	purgeSync bool // tests: purge works before its command returns
	noTimers  bool // tests: no status or check ticks, so the helper can wait for slow commands

	// The spell checker of the composer (spell.go). spellFind looks for
	// it; nil = no spell check (tests).
	spellFind   func(lang string) (spellFunc, error)
	spellFn     spellFunc
	spellLang   string // the dictionary spellFn was looked for with
	spellLooked bool
	spellOff    bool   // it failed: no more tries with this dictionary
	spellWhy    string // the error of the failure
	spellTold   bool   // the status line showed it once
}

// New builds the app.
func New(o Options) *App {
	a := &App{
		cfg: o.Config, caps: o.Caps, creds: o.Creds, plugins: o.Plugins, book: o.Book,
		debug: o.Debug, w: 80, h: 24,
	}
	a.charset = o.Charset
	a.th = a.newTheme(o.Mode)
	a.mouse = config.Bool(o.Config.General.Mouse, !a.th.VT)
	a.imageProto = o.Caps.BestImage(o.Config.General.Images)
	a.inlineKitty = o.Caps.InlineKitty(o.Config.General.Images)
	a.imgZoom = o.Config.General.ImageZoom
	a.open = osopen.Open
	a.webimg = webimage.New()
	a.spellFind = findSpell
	a.runTerm = a.execFunc
	if o.Config.General.PGP != "off" {
		a.gpg, _ = findGPG(config.Expand(o.Config.General.GPGProgram)) // nil: not installed
	}
	if os.Getenv("NEOPINE_TEST_LOCAL_IMAGES") != "" {
		a.webimg.AllowLocal = true // tests by hand with a picture server on this computer
	}
	// First, so NeoPine starts in the file the user named.
	var messages []string
	for _, path := range o.Files {
		if isMessageFile(path) {
			messages = append(messages, path)
		}
	}
	if len(messages) > 0 {
		a.accounts = append(a.accounts, a.fileAccount(messages))
	}
	for _, path := range o.Files {
		if isMessageFile(path) {
			continue
		}
		c := &config.Account{Type: "pst", Path: path}
		c.ApplyPreset()
		a.accounts = append(a.accounts, a.newAccount(c))
	}
	for _, c := range o.Config.Accounts {
		a.accounts = append(a.accounts, a.newAccount(c))
	}
	if o.Demo {
		// Not in the config: it goes away when a real account is added.
		demo := &config.Account{Name: "Demo", Type: "demo", Email: "you@neopine.example"}
		demo.ApplyPreset()
		a.accounts = append(a.accounts, a.newAccount(demo))
	}
	days := o.Config.General.KeepRemovedDays
	a.startup = append(a.startup, func() tea.Msg { pruneRemoved(days); return nil })
	a.stack = []Screen{newMainMenu()}
	switch o.Config.General.InitialScreen {
	case "folders":
		a.stack = append(a.stack, newFolderList(false))
	}
	if o.Demo {
		a.startup = append(a.startup, func() tea.Msg {
			return statusMsg{text: "No accounts configured: this is the demo account. S then A adds a real one."}
		})
	}
	if n := len(interrupted()); n > 0 {
		a.startup = append(a.startup, func() tea.Msg {
			return statusMsg{text: fmt.Sprintf("%s waiting. C continues it", plural2(n, "An interrupted message is", "%d interrupted messages are"))}
		})
	}
	if o.ComposeTo != "" {
		a.startup = append(a.startup, func() tea.Msg { return composeToMsg{to: o.ComposeTo} })
	}
	return a
}

type composeToMsg struct{ to string }

// SetSend gives the app the program's Send, for background goroutines.
func (a *App) SetSend(f func(tea.Msg)) { a.send = f }

// SetAfterExec sets what runs after an editor or command used the
// terminal (the VT filter sets the terminal up again).
func (a *App) SetAfterExec(f func()) { a.afterExec = f }

// execTerm runs cmd on the real terminal. Bubble Tea would give it its own
// input and output, which are filters (VT mode, 8-bit charsets) and not a
// terminal: the editor would see pipes.
func (a *App) execTerm(cmd *exec.Cmd, done func(error) tea.Msg) tea.Cmd {
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	after := a.afterExec
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		if after != nil {
			after()
		}
		a.execs.Add(1)
		return done(err)
	})
}

// Init starts connecting every account.
func (a *App) Init() tea.Cmd {
	cmds := append([]tea.Cmd{}, a.startup...)
	for _, ac := range a.accounts {
		if ac.Err != nil {
			err := ac.Err
			cmds = append(cmds, func() tea.Msg { return statusMsg{text: err.Error(), err: true} })
			continue
		}
		cmds = append(cmds, a.connectCmd(ac))
	}
	if len(a.accounts) > 0 && a.accounts[0].Store != nil {
		a.Status("Connecting to %s...", a.accounts[0].Name())
	}
	cmds = append(cmds, a.checkTick())
	a.plugins.Fire(plugin.EventStartup, nil)
	return tea.Batch(cmds...)
}

func (a *App) debugf(format string, args ...any) {
	if a.debug != nil {
		a.debug.Printf(format, args...)
	}
}

// Theme returns the active theme.
func (a *App) Theme() *Theme { return a.th }

// --- screen stack ---

func (a *App) top() Screen { return a.stack[len(a.stack)-1] }

// Push shows a screen on top of the current one.
func (a *App) Push(s Screen) {
	a.stack = append(a.stack, s)
	a.keyPage = 0
}

// Pop returns to the previous screen.
func (a *App) Pop() {
	if len(a.stack) > 1 {
		a.stack = a.stack[:len(a.stack)-1]
	}
	a.keyPage = 0
}

// Replace swaps the top screen.
func (a *App) Replace(s Screen) {
	a.stack[len(a.stack)-1] = s
	a.keyPage = 0
}

// Home goes back to the main menu.
func (a *App) Home() {
	a.stack = a.stack[:1]
	a.keyPage = 0
}

// popTo pops screens until one of type T is on top; it reports success.
func popToIndex(a *App) bool {
	for i := len(a.stack) - 1; i >= 0; i-- {
		if _, ok := a.stack[i].(*IndexScreen); ok {
			a.stack = a.stack[:i+1]
			a.keyPage = 0
			return true
		}
	}
	return false
}

// showIndex shows the index of the open folder.
func (a *App) showIndex() {
	if popToIndex(a) {
		return
	}
	a.Home()
	a.Push(newIndex())
}

// --- status line ---

// Status shows a message on the status line for a few seconds.
func (a *App) Status(format string, args ...any) {
	a.status = fmt.Sprintf(format, args...)
	a.statusErr = false
	a.statusSeq++
}

// Error shows an error on the status line.
func (a *App) Error(format string, args ...any) {
	a.Status(format, args...)
	a.statusErr = true
	a.bell = true
	a.debugf("error: "+format, args...)
}

func (a *App) clearStatusLater() tea.Cmd {
	if a.noTimers {
		return nil
	}
	seq := a.statusSeq
	d := 5 * time.Second
	if a.statusErr {
		d = 10 * time.Second
	}
	return tea.Tick(d, func(time.Time) tea.Msg { return clearStatusMsg{seq: seq} })
}

// --- update ---

// Update is the Bubble Tea update function.
func (a *App) Update(m tea.Msg) (tea.Model, tea.Cmd) {
	seq := a.statusSeq
	cmd := a.update(m)
	cmds := []tea.Cmd{cmd}
	if a.quitting {
		return a, tea.Batch(cmds...)
	}
	cmds = append(cmds, a.dropImages()) // before Fetch, which sends pictures
	cmds = append(cmds, a.top().Fetch(a))
	if a.statusSeq != seq && a.status != "" {
		cmds = append(cmds, a.clearStatusLater())
	}
	if a.bell {
		a.bell = false
		cmds = append(cmds, tea.Raw("\a"))
	}
	return a, tea.Batch(cmds...)
}

func (a *App) update(m tea.Msg) tea.Cmd {
	var first tea.Cmd
	switch m := m.(type) {
	case imageMsg:
		m.set.done(m) // kept also when no screen shows the message now
		a.trimImages()
		if m.set.count(imgLoading, false) == 0 {
			if a.imgStatus == a.statusSeq {
				a.status = "" // "Loading pictures...": done
			}
			a.hintBlocks(m.set)
		}
	case imagesSentMsg:
		first = a.imagesSent(m)
	case backupEventMsg:
		a.backupEvent(m)
		return nil
	case backupDoneMsg:
		a.backupDone(m)
		return nil
	case unsubDoneMsg:
		a.unsubDone(m)
		return nil
	case inviteDoneMsg:
		a.inviteDone(m)
		return nil
	case pgpDoneMsg:
		return a.pgpDone(m)
	case cryptoDoneMsg:
		return a.cryptoDone(m)
	}
	switch m := m.(type) {
	case tea.WindowSizeMsg:
		a.w, a.h = max(20, m.Width), max(8, m.Height)
		return nil
	case tea.KeyPressMsg:
		return a.handleKey(m)
	case tea.MouseClickMsg:
		return a.handleMouse(m.Mouse(), false)
	case tea.MouseWheelMsg:
		return a.handleMouse(m.Mouse(), true)
	case tea.MouseMotionMsg:
		a.dragMouse(m.Mouse(), false)
		return nil
	case tea.MouseReleaseMsg:
		a.dragMouse(m.Mouse(), true)
		return nil
	case tea.PasteMsg:
		if p := a.prompt; p != nil {
			if p.OnPaste != nil {
				if cmd, ok := p.OnPaste(a, m.Content); ok {
					return cmd
				}
			}
			if p.Input != nil {
				before := p.Input.Value()
				p.Input.Insert(m.Content)
				p.changed(a, before)
			}
			// A paste while a question is up is for the question,
			// never for the screen under it.
			return nil
		}
		return a.pasted(m)
	case statusMsg:
		if m.err {
			a.Error("%s", m.text)
		} else {
			a.Status("%s", m.text)
		}
		return nil
	case clearStatusMsg:
		if m.seq == a.statusSeq {
			a.status = ""
		}
		return nil
	case composeToMsg:
		return a.Compose(&msg.Draft{To: parseAddrs(m.to)}, nil)
	case withMsgMsg:
		return a.handleWithMsg(m)
	case msgsMsg:
		var cmds []tea.Cmd
		for _, one := range m {
			cmds = append(cmds, a.update(one))
		}
		return tea.Batch(cmds...)
	case movesDoneMsg:
		return a.handleMovesDone(m)
	case moveTickMsg:
		return a.handleMoveTick(m)
	case sentMsg:
		return a.handleSent(m)
	case sendTickMsg:
		return a.handleSendTick(m)
	case sendClockMsg:
		return a.handleSendClock()
	case purgeDoneMsg:
		return a.handlePurgeDone(m)
	case trashListedMsg:
		return a.handleTrashListed(m)
	case folderListedMsg:
		return a.handleFolderListed(m)
	case folderSizeMsg:
		return a.handleFolderSize(m)
	case searchHitsMsg:
		return a.handleSearchHits(m)
	case hitCheckMsg:
		return a.handleHitCheck(m)
	case discoveredMsg:
		return a.handleDiscovered(m)
	case accountClosedMsg:
		return a.handleAccountClosed(m)
	case searchDoneMsg:
		a.handleSearch(m)
		return nil
	case showTextMsg:
		a.Push(newTextScreen(m.title, m.text))
		return nil
	case execDoneMsg:
		if m.err != nil {
			a.Error("%v", m.err)
		} else if m.text != "" {
			a.Status("%s", m.text)
		}
		return nil
	}
	cmd, ok := a.handleAccountMsg(m)
	// Every screen sees background results; the top one may react.
	cmds := []tea.Cmd{first}
	if ok {
		cmds = append(cmds, cmd)
	}
	for _, s := range a.stack {
		cmds = append(cmds, s.Update(a, m))
	}
	return tea.Batch(cmds...)
}

type execDoneMsg struct {
	text string
	err  error
}

func normKey(m tea.KeyPressMsg) string {
	k := m.String()
	if len(k) == 1 && k[0] >= 'A' && k[0] <= 'Z' {
		k = strings.ToLower(k)
	}
	return k
}

func (a *App) handleKey(m tea.KeyPressMsg) tea.Cmd {
	k := normKey(m)
	if a.prompt != nil {
		return a.prompt.handleKey(a, k, m)
	}
	if k == "ctrl+l" {
		a.execs.Add(1) // the pictures are sent to the terminal again too
		return tea.ClearScreen
	}
	if _, raw := a.top().(*ComposeScreen); !raw && k == "o" && len(a.top().Keys(a)) > 12 {
		a.keyPage++
		return nil
	}
	if k == "u" && a.undoSendScreen() {
		// A message waits to be sent: U takes it back, unless a move
		// is newer (outbox.go).
		if cmd, ok := a.undoSend(); ok {
			return cmd
		}
	}
	if cmd, ok := a.top().HandleKey(a, k, m); ok {
		return cmd
	}
	return a.globalKey(k)
}

// globalKey handles the commands that work on most screens.
func (a *App) globalKey(k string) tea.Cmd {
	switch k {
	case "q", "ctrl+c":
		return a.quit()
	case "?", "ctrl+g", "f1":
		a.Push(newHelp(a.top().Title(), a.top().Help()))
	case "m", "f2":
		a.Home()
	case "l", "f3":
		a.Push(newFolderList(false))
	case "i", "f4":
		if a.folder == nil {
			a.Error("No folder is open yet")
			return nil
		}
		a.showIndex()
	case "c":
		return a.composeNew(&msg.Draft{})
	case "a":
		a.Push(newAddrBook(nil))
	case "s":
		a.Push(newSetup())
	case "<", ",", "esc":
		if len(a.stack) > 1 {
			a.Pop()
		}
	case "":
	default:
		if cmd, ok := a.runUserCommand(k); ok {
			return cmd
		}
		if len(k) == 1 || strings.HasPrefix(k, "ctrl+") {
			a.Error("Command %q not defined for this screen. Use ? for help", k)
		}
	}
	return nil
}

// WaitClosed waits, at most d, for the stores to close after quit, and
// returns what went wrong. Local mailboxes write their last changes then.
func (a *App) WaitClosed(d time.Duration) []string {
	done := make(chan struct{})
	go func() {
		a.closing.Wait()
		close(done)
	}()
	var out []string
	select {
	case <-done:
	case <-time.After(d):
		out = append(out, "NeoPine stopped waiting for the mailboxes to close")
	}
	a.closeErrs.Range(func(k, v any) bool {
		out = append(out, fmt.Sprintf("%s: %v", k, v))
		return true
	})
	return out
}

func (a *App) quit() tea.Cmd {
	doQuit := func(a *App) tea.Cmd {
		a.quitting = true
		if a.backup != nil && a.backup.running {
			// main waits for it to end (StopBackup). The backup is
			// whole up to here; the next one goes on.
			a.backup.cancel()
		}
		a.stopSizes()
		a.stopSearch()
		for _, ac := range a.accounts {
			if ac.watches != nil {
				ac.stopWatches()
			}
			if ac.Store != nil {
				// Local mailboxes write their last changes here:
				// main waits for it (WaitClosed).
				st, name, local := ac.Store, ac.Name(), ac.Cfg.Type == "local"
				a.closing.Add(1)
				go func() {
					defer a.closing.Done()
					if err := st.Close(); err != nil && local {
						a.closeErrs.Store(name, err)
					}
				}()
			}
		}
		a.plugins.FireSync(plugin.EventQuit, nil, 3*time.Second)
		// The terminal frees the pictures while it still shows this
		// screen: kitty keeps them per screen.
		if seq := a.ImageCleanup(); seq != "" {
			return tea.Sequence(tea.Raw(seq), tea.Quit)
		}
		return tea.Quit
	}
	// The last step: a D or V made while the steps ran still goes to the
	// server before the stores close.
	var last func(a *App) tea.Cmd
	last = func(a *App) tea.Cmd {
		if len(a.outbox) > 0 {
			return a.flushSends(last)
		}
		if cmd := a.movesCmd(true, true); cmd != nil || a.moving > 0 {
			a.movesIdle = last
			return cmd
		}
		return doQuit(a)
	}
	steps := func(a *App) tea.Cmd { return a.quitSteps(last) }
	if config.Bool(a.cfg.General.ConfirmQuit, true) {
		a.Ask("Really quit NeoPine?", "y", steps)
		return nil
	}
	return steps(a)
}

// --- mouse ---

func (a *App) handleMouse(mm tea.Mouse, wheel bool) tea.Cmd {
	if !a.mouse {
		return nil
	}
	x, y := mm.X, mm.Y
	if wheel {
		kind := MouseWheelDown
		if mm.Button == tea.MouseWheelUp {
			kind = MouseWheelUp
		}
		if y >= 1 && y < a.h-3 {
			return a.top().Mouse(a, MouseEvent{X: x, Y: y - 1, Kind: kind})
		}
		return nil
	}
	if mm.Button != tea.MouseLeft && mm.Button != tea.MouseRight {
		return nil
	}
	if d := a.drag; d != nil {
		// A button went down while a line still follows the mouse: the
		// terminal did not tell that the button went up. That drag is over.
		a.drag = nil
		d.DragEnd(a)
	}
	kind := a.clicks.click(x, y)
	if mm.Button == tea.MouseRight {
		kind = MouseRightClick
	}
	switch {
	case y >= a.h-2: // key menu
		if k, ok := a.keyAt(x, y-(a.h-2)); ok {
			if k.Label == "O" && k.Name == "OTHER CMDS" {
				a.keyPage++
				return nil
			}
			key := k.bind()
			if a.prompt != nil {
				return a.prompt.handleKey(a, key, tea.KeyPressMsg{})
			}
			if cmd, handled := a.top().HandleKey(a, key, tea.KeyPressMsg{}); handled {
				return cmd
			}
			return a.globalKey(key)
		}
	case y == a.h-3:
		if a.prompt != nil && a.prompt.Input == nil && kind == MouseClick {
			return nil
		}
	case y == 0:
		if kind == MouseDouble && len(a.stack) > 1 {
			a.Pop()
		}
	default:
		if a.prompt != nil {
			return nil
		}
		if d, ok := a.top().(dragger); ok && mm.Button == tea.MouseLeft && d.DragStart(a, x, y-1, kind == MouseDouble) {
			a.drag = d // the mouse has a line between two panes
			return nil
		}
		return a.top().Mouse(a, MouseEvent{X: x, Y: y - 1, Kind: kind})
	}
	return nil
}

// dragger is a screen with lines that the mouse can move: the lines
// between the panes of the index.
type dragger interface {
	// DragStart: the left button went down at x, y of the body. It
	// tells if a line is there. double: the second of two quick clicks.
	DragStart(a *App, x, y int, double bool) bool
	Drag(a *App, x, y int) // the mouse moved with the button down
	DragEnd(a *App)        // the button went up
}

// dragMouse gives the moves of the mouse, and the end of them, to the
// screen whose line the mouse took.
func (a *App) dragMouse(mm tea.Mouse, end bool) {
	d := a.drag
	if d == nil {
		return
	}
	if !a.mouse || a.prompt != nil || a.top() != d.(Screen) {
		a.drag = nil // another screen, or a question, came on top
		d.DragEnd(a)
		return
	}
	d.Drag(a, mm.X, mm.Y-1)
	if end {
		a.drag = nil
		d.DragEnd(a)
	}
}

// --- view ---

// menuKeys returns the key menu entries shown now, laid out for one page.
func (a *App) menuKeys() []Key {
	var keys []Key
	if a.prompt != nil {
		keys = a.prompt.keys()
	} else {
		keys = a.top().Keys(a)
	}
	if len(keys) <= 12 {
		return keys
	}
	// Pages of 11 keys plus "O OTHER CMDS" in the second slot.
	per := 11
	pages := (len(keys) + per - 1) / per
	p := a.keyPage % pages
	page := keys[p*per : min(len(keys), (p+1)*per)]
	out := make([]Key, 0, 12)
	out = append(out, page[0], K("O", "OTHER CMDS"))
	out = append(out, page[1:]...)
	return out
}

// keyAt finds the key menu entry under a click (row 0 or 1 of the menu).
func (a *App) keyAt(x, row int) (Key, bool) {
	keys := a.menuKeys()
	colw := a.w / 6
	if colw == 0 {
		return Key{}, false
	}
	c := x / colw
	i := c*2 + row
	if c < 6 && i < len(keys) && keys[i].Label != "" {
		return keys[i], true
	}
	return Key{}, false
}

func (a *App) renderKeyMenu() [2]string {
	keys := a.menuKeys()
	colw := a.w / 6
	var rows [2]strings.Builder
	for i := 0; i < 12; i++ {
		row, c := i%2, i/2
		cellw := colw
		if c == 5 {
			cellw = a.w - colw*5
		}
		if i >= len(keys) || keys[i].Label == "" {
			rows[row].WriteString(strings.Repeat(" ", cellw))
			continue
		}
		k := keys[i]
		label := a.th.T(k.Label)
		name := a.th.T(k.Name)
		lw := msg.Width(label)
		if lw+1 > cellw {
			// A narrow terminal: the key alone, cut to the cell.
			label = msg.Truncate(label, cellw, "")
			rows[row].WriteString(a.th.KeyName.Render(label) + strings.Repeat(" ", max(0, cellw-msg.Width(label))))
			continue
		}
		name = msg.Truncate(name, max(0, cellw-lw-2), "")
		cell := a.th.KeyName.Render(label) + " " + a.th.KeyLabel.Render(name)
		pad := cellw - lw - 1 - msg.Width(name)
		if pad > 0 {
			cell += strings.Repeat(" ", pad)
		}
		rows[row].WriteString(cell)
	}
	return [2]string{rows[0].String(), rows[1].String()}
}

func (a *App) titleBar() string {
	s := a.top()
	name := "NEOPINE " + Version
	if a.th.Emoji {
		name = "🌲 NEOPINE " + Version
	}
	left := "  " + name + "   " + s.Title()
	if a.cur != nil && a.cur.Offline {
		left += "   OFFLINE"
	}
	right := a.th.T(s.Info(a)) + " "
	space := a.w - msg.Width(left) - msg.Width(right)
	if space < 1 {
		right = msg.Truncate(right, max(0, a.w-msg.Width(left)-1), "")
		space = a.w - msg.Width(left) - msg.Width(right)
	}
	line := left + strings.Repeat(" ", max(0, space)) + right
	return a.th.Title.Render(msg.Pad(line, a.w))
}

// statusLine draws the line above the key menu: the prompt or the status
// text. above holds the first lines of a prompt too wide for one line.
func (a *App) statusLine() (above []string, line string, cur int) {
	if a.prompt != nil {
		return a.prompt.render(a.th, a.w)
	}
	status := a.status
	if status == "" {
		// Messages and moves that wait: the line stays until they are
		// done or undone.
		status = a.sendsHint()
	}
	if status == "" {
		status = a.movesHint()
	}
	if status == "" {
		return nil, "", -1
	}
	text := "[" + a.th.T(status) + "]"
	st := a.th.Status
	if a.statusErr && a.status != "" {
		st = a.th.Error
	}
	if msg.Width(text) <= a.w {
		pad := max(0, (a.w-msg.Width(text))/2)
		return nil, strings.Repeat(" ", pad) + st.Render(text), -1
	}
	// Too long for one line: it wraps, the first lines above.
	parts := msg.WrapLine(text, a.w)
	for i, l := range parts {
		parts[i] = st.Render(msg.Pad(msg.Truncate(l, a.w, ""), a.w))
	}
	return parts[:len(parts)-1], parts[len(parts)-1], -1
}

// View is the Bubble Tea view function.
func (a *App) View() tea.View {
	if a.quitting {
		v := tea.NewView("")
		return v
	}
	bodyH := max(1, a.h-4)
	lines := make([]string, 0, a.h)
	lines = append(lines, a.titleBar())
	body := a.top().View(a, a.w, bodyH)
	for i := 0; i < bodyH; i++ {
		l := ""
		if i < len(body) {
			l = body[i]
		}
		if ansi.StringWidth(l) > a.w {
			l = ansi.Truncate(l, a.w, "")
		}
		lines = append(lines, l)
	}
	above, status, curX := a.statusLine()
	if p := a.prompt; p != nil && p.Note != "" {
		var note []string
		for _, l := range msg.Wrap(a.th.T(p.Note), max(10, a.w-2)) {
			note = append(note, a.th.Prompt.Render(msg.Pad(" "+l, a.w)))
		}
		above = append(note, above...)
	}
	if len(above) > bodyH {
		above = above[len(above)-bodyH:]
	}
	copy(lines[len(lines)-len(above):], above)
	lines = append(lines, status)
	km := a.renderKeyMenu()
	lines = append(lines, km[0], km[1])

	v := tea.NewView(strings.Join(lines, "\n"))
	v.AltScreen = true
	if a.mouse {
		v.MouseMode = tea.MouseModeCellMotion
	}
	if !a.th.VT {
		v.WindowTitle = "NeoPine"
		if a.folder != nil {
			v.WindowTitle = "NeoPine - " + a.folder.name
		}
	}
	switch {
	case a.prompt != nil && curX >= 0:
		v.Cursor = tea.NewCursor(min(curX, a.w-1), a.h-3)
	default:
		// A cursor below the body area (a tiny terminal) stays hidden.
		if x, y, ok := a.top().Cursor(a); ok && y >= 0 && y < bodyH {
			v.Cursor = tea.NewCursor(min(max(0, x), a.w-1), y+1)
		}
	}
	return v
}

// --- helpers used by several screens ---

func parseAddrs(s string) []mail.Address {
	list, _ := mail.ParseList(s)
	return list
}

// Account returns the account to use for new mail.
func (a *App) Account() *Account {
	if a.cur != nil {
		return a.cur
	}
	if len(a.accounts) > 0 {
		return a.accounts[0]
	}
	return nil
}

// myAddresses lists every address of every account (for reply-all).
func (a *App) myAddresses() []string {
	var out []string
	for _, ac := range a.accounts {
		if ac.Cfg.Email != "" {
			out = append(out, ac.Cfg.Email)
		}
	}
	return out
}

// tmpFile writes data to a temporary file.
func tmpFile(pattern string, data []byte) (string, error) {
	f, err := os.CreateTemp("", pattern)
	if err != nil {
		return "", err
	}
	defer f.Close()
	if _, err := f.Write(data); err != nil {
		return "", err
	}
	return f.Name(), nil
}
