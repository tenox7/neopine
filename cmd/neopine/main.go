// NeoPine: a modern mail client for the terminal that looks
// and works like Pine and Alpine.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"

	"github.com/tenox7/neopine/internal/addrbook"
	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/plugin"
	"github.com/tenox7/neopine/internal/term"
	"github.com/tenox7/neopine/internal/ui"

	// Backends: each registers itself.
	_ "github.com/tenox7/neopine/internal/backend/demo"
	_ "github.com/tenox7/neopine/internal/backend/imap"
	_ "github.com/tenox7/neopine/internal/backend/local"
	_ "github.com/tenox7/neopine/internal/backend/local/maildirfolder"
	_ "github.com/tenox7/neopine/internal/backend/local/mbox"
	_ "github.com/tenox7/neopine/internal/backend/local/mbx"
	_ "github.com/tenox7/neopine/internal/backend/local/mh"
	_ "github.com/tenox7/neopine/internal/backend/local/mix"
	_ "github.com/tenox7/neopine/internal/backend/local/mx"
	_ "github.com/tenox7/neopine/internal/backend/local/tenex"
	_ "github.com/tenox7/neopine/internal/backend/maildir"
	_ "github.com/tenox7/neopine/internal/backend/pst"
	_ "github.com/tenox7/neopine/internal/backend/smtp"
)

func main() {
	cfgPath := flag.String("c", "", "config file (default "+config.DefaultPath()+")")
	mode := flag.String("ui", "", "look: modern, alpine or vt (default from config, else auto)")
	ascii := flag.Bool("a", false, "ASCII only: for a terminal without UTF-8 or line drawing")
	charset := flag.String("charset", "", "terminal charset: utf-8, ascii, latin1, iso-8859-2, koi8-r, cp437... (default from config, else the locale)")
	demo := flag.Bool("demo", false, "use the in-memory demo account only")
	noProbe := flag.Bool("noprobe", false, "do not query the terminal (sixel, VT model)")
	debug := flag.String("debug", "", "write a protocol debug log to this file")
	version := flag.Bool("version", false, "print the version")
	doBackup := flag.Bool("backup", false, "copy all mail into files, as \"neopine backup\" (neopine backup -h tells more)")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "NeoPine %s - mail in the style of Pine\n\nusage: neopine [options] [address|mailto:...]\n       neopine [options] FILE.eml      read a message file (one or more)\n       neopine [options] FILE.pst      read an Outlook data file (.pst, .ost)\n       neopine backup [options] [folder]\n\n", ui.Version)
		flag.PrintDefaults()
	}
	flag.Parse()
	if *version {
		fmt.Println("NeoPine", ui.Version)
		return
	}
	if *doBackup || flag.Arg(0) == "backup" {
		args := flag.Args()
		if flag.Arg(0) == "backup" {
			args = args[1:]
		}
		ctx, stop := backupContext()
		code := runBackup(ctx, args, backupDefaults{cfgPath: *cfgPath, debug: *debug, demo: *demo}, os.Stdout, os.Stderr)
		stop()
		os.Exit(code)
	}
	if *ascii {
		*charset = "ascii"
	}
	files, to := mailFiles(flag.Args())
	if err := run(*cfgPath, *mode, *charset, *ascii, *demo, *noProbe, *debug, strings.Join(to, ", "), files); err != nil {
		fmt.Fprintln(os.Stderr, "neopine:", err)
		os.Exit(1)
	}
}

// mailFiles takes the mail files out of the arguments: the names that
// end in .eml (a message), .pst or .ost (an Outlook data file) and are
// files. The rest are addresses.
func mailFiles(args []string) (files, rest []string) {
	for _, a := range args {
		ext := strings.ToLower(filepath.Ext(a))
		if st, err := os.Stat(a); (ext == ".eml" || ext == ".pst" || ext == ".ost") && err == nil && st.Mode().IsRegular() {
			if abs, err := filepath.Abs(a); err == nil {
				a = abs
			}
			files = append(files, a)
			continue
		}
		rest = append(rest, a)
	}
	return files, rest
}

func run(cfgPath, mode, charset string, ascii, demo, noProbe bool, debugFile, composeTo string, files []string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}

	var dbg *log.Logger
	if f := firstNonEmpty(debugFile, cfg.General.Debug); f != "" {
		lf, err := os.OpenFile(config.Expand(f), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return err
		}
		defer lf.Close()
		dbg = log.New(lf, "", log.LstdFlags|log.Lmicroseconds)
	}

	caps := term.Detect()
	cs, err := pickCharset(firstNonEmpty(charset, cfg.General.Charset))
	if err != nil {
		return err
	}
	mode = resolveMode(firstNonEmpty(mode, cfg.General.UI), caps, cs)
	if mode == "vt" {
		caps.VT = true
		if cs == nil {
			cs = term.ASCII // a VT terminal has no UTF-8
		}
	}
	if !noProbe && (caps.VT || cfg.General.Images == "auto" || cfg.General.Images == "") {
		caps.Probe(400 * time.Millisecond)
	}
	if dbg != nil {
		dbg.Printf("neopine %s: mode=%s charset=%v caps=%+v", ui.Version, mode, cs, caps)
	}

	useDemo := demo || (len(cfg.Accounts) == 0 && len(files) == 0)
	if demo {
		cfg.Accounts = nil
	}

	bookPath := config.Expand(firstNonEmpty(cfg.General.AddressBook, "~/.addressbook"))
	book, err := addrbook.Load(bookPath)
	if err != nil {
		return fmt.Errorf("address book: %w", err)
	}
	plugins, err := plugin.New(cfg)
	if err != nil {
		return err
	}
	if dbg != nil {
		plugins.Log = dbg.Printf
	}

	creds := auth.NewManager(config.Dir())
	creds.Keyring = config.Bool(cfg.General.Keyring, true)
	app := ui.New(ui.Options{
		Config: cfg, Caps: caps, Mode: mode, Charset: cs, Creds: creds,
		Plugins: plugins, Book: book, Debug: dbg, Demo: useDemo, ComposeTo: composeTo, Files: files,
	})

	opts := []tea.ProgramOption{}
	var out io.Writer = os.Stdout
	var vt *term.VTWriter
	if mode == "vt" {
		vt = term.NewVTWriter(os.Stdout)
		vt.Charset = cs
		vt.Boxes = !ascii // -a: no DEC line drawing either
		os.Stdout.WriteString(vt.Init())
		out = vt
		env := os.Environ()
		if !strings.HasPrefix(strings.ToLower(caps.Term), "vt") {
			// The renderer picks its escape sequences from TERM; a VT220
			// subset works on every DEC terminal and emulator.
			env = append(env, "TERM=vt220")
		}
		opts = append(opts, tea.WithColorProfile(colorprofile.Ascii), tea.WithEnvironment(env))
	} else {
		if cs != nil {
			out = term.NewCharsetWriter(os.Stdout, cs)
		}
		if mode == "alpine" && os.Getenv("NO_COLOR") != "" {
			opts = append(opts, tea.WithColorProfile(colorprofile.Ascii))
		}
	}
	if cs.EightBit() && runtime.GOOS != "windows" && term.IsTerminal(os.Stdin) {
		// Keys come in the terminal's charset: turn them into UTF-8.
		opts = append(opts, tea.WithInput(term.NewInput(os.Stdin, cs)))
	}
	opts = append(opts, tea.WithOutput(out))

	p := tea.NewProgram(app, opts...)
	app.SetSend(p.Send)
	if vt != nil {
		app.SetAfterExec(func() { _ = vt.Resume() })
	}
	// A closed terminal (SIGHUP) ends the program as Quit does, so the
	// moves that wait can still be done below.
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	go func() {
		<-hup
		p.Quit()
	}()
	_, err = p.Run()
	signal.Stop(hup)
	if vt != nil {
		os.Stdout.WriteString(vt.Reset() + "\x1b[H\x1b[2J")
	}
	// A backup that still runs stops after the message it writes now.
	for _, msg := range app.StopBackup(10 * time.Second) {
		fmt.Fprintln(os.Stderr, "neopine:", msg)
	}
	// Pictures NeoPine gave to the terminal (kitty) are freed there.
	os.Stdout.WriteString(app.ImageCleanup())
	// The program ended without Q (a signal, a lost terminal) while D or
	// V moves still waited (undo_seconds): try them once. What does not
	// move stays in its folder. After a panic nothing is tried: a
	// message that waited to be sent keeps its copy (C offers it).
	if !errors.Is(err, tea.ErrProgramPanic) {
		// Messages sent with ^X that still waited (undo_send_seconds)
		// go too: the user sent them. One that does not go keeps its
		// copy, which C offers at the next start.
		for _, msg := range app.FinishSends(20 * time.Second) {
			fmt.Fprintln(os.Stderr, "neopine:", msg)
		}
		for _, msg := range app.FinishMoves(5 * time.Second) {
			fmt.Fprintln(os.Stderr, "neopine:", msg)
		}
	}
	// Local mailboxes (mbox) write their last changes while closing.
	for _, msg := range app.WaitClosed(30 * time.Second) {
		fmt.Fprintln(os.Stderr, "neopine:", msg)
	}
	return err
}

// pickCharset finds the terminal's charset: the one named, else the
// locale's. nil is UTF-8. A locale charset NeoPine does not know (such as
// EUC-JP) gives ASCII, which every terminal shows.
func pickCharset(name string) (*term.Charset, error) {
	if name != "" && name != "auto" {
		return term.LookupCharset(name)
	}
	cs, err := term.LookupCharset(term.LocaleCodeset())
	if err != nil {
		return term.ASCII, nil
	}
	return cs, nil
}

// resolveMode turns "auto" into a concrete look.
func resolveMode(m string, caps term.Caps, cs *term.Charset) string {
	switch m {
	case "modern", "alpine", "vt":
		return m
	case "classic", "pine":
		return "alpine"
	}
	switch {
	case caps.VT:
		return "vt"
	case caps.Term == "linux" || cs != nil:
		return "alpine" // the classic look needs no emoji

	}
	return "modern"
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}
