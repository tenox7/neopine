package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	xterm "golang.org/x/term"

	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/backup"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/msg"
	"github.com/tenox7/neopine/internal/term"
)

// multiFlag is a flag that can be given more than once.
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ", ") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

// backupDefaults are the options given before the word "backup".
type backupDefaults struct {
	cfgPath, debug string
	demo           bool
}

const backupUsage = `usage: neopine backup [options] [folder]

Copies all mail of all accounts into files in the folder (default: backup_dir
of the config, else %s).
The next run adds only new mail. Nothing is ever removed from a backup, and
nothing is changed on the server.

`

// runBackup is "neopine backup". It returns the exit status: 0 = all mail
// is in the backup, 1 = something is missing, 2 = wrong usage.
func runBackup(ctx context.Context, args []string, d backupDefaults, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("neopine backup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	cfgPath := fs.String("c", d.cfgPath, "config file (default "+config.DefaultPath()+")")
	demo := fs.Bool("demo", d.demo, "back up the demo account")
	debug := fs.String("debug", d.debug, "write a protocol debug log to this file")
	format := fs.String("format", "", "format of a new backup: "+strings.Join(backup.Formats(), ", ")+" (default: backup_format of the config, else eml)")
	var accounts, folders, exclude multiFlag
	fs.Var(&accounts, "account", "only this account (give the option again for more)")
	fs.Var(&folders, "folder", "only this folder (give the option again for more)")
	fs.Var(&exclude, "exclude", "not this folder (give the option again for more)")
	full := fs.Bool("full", false, "read every message again and add what the backup lacks")
	verify := fs.Bool("verify", false, "check the backup: read every copy and compare it (no network)")
	quiet := fs.Bool("q", false, "print only errors and the result")
	formats := fs.Bool("formats", false, "list the formats")
	fs.Usage = func() {
		fmt.Fprintf(stderr, backupUsage, backup.DefaultDir())
		fs.PrintDefaults()
	}
	// Options may come before and after the folder.
	var rest []string
	for {
		if err := fs.Parse(args); err != nil {
			if errors.Is(err, flag.ErrHelp) {
				return 0
			}
			return 2
		}
		if fs.NArg() == 0 {
			break
		}
		rest = append(rest, fs.Arg(0))
		args = fs.Args()[1:]
	}
	if *formats {
		for _, f := range backup.Formats() {
			fmt.Fprintf(stdout, "%-8s %s\n", f, backup.FormatInfo(f))
		}
		return 0
	}
	if len(rest) > 1 {
		fmt.Fprintf(stderr, "neopine backup: one folder, not %d: %s\n", len(rest), strings.Join(rest, " "))
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintln(stderr, "neopine backup:", err)
		return 1
	}
	cfg, err := config.Load(*cfgPath)
	if err != nil {
		return fail(err)
	}
	dir := backup.Dir(cfg)
	if len(rest) == 1 {
		dir = rest[0]
	}
	o := backup.Options{Dir: dir, Folders: folders, Exclude: exclude, Full: *full,
		Format: firstNonEmpty(*format, cfg.General.BackupFormat)}

	if *verify {
		c, err := backup.Verify(ctx, o)
		if err != nil {
			return fail(err)
		}
		for _, p := range c.Problems {
			fmt.Fprintln(stderr, p)
		}
		fmt.Fprintln(stdout, c.Line())
		if !c.OK() {
			return 1
		}
		return 0
	}

	accts := cfg.Accounts
	if *demo {
		acct := &config.Account{Name: "Demo", Type: "demo", Email: "you@neopine.example"}
		acct.ApplyPreset()
		accts = []*config.Account{acct}
	}
	if len(accounts) > 0 {
		var only []*config.Account
		for _, name := range accounts {
			found := false
			for _, a := range accts {
				if a.Name == name {
					only, found = append(only, a), true
				}
			}
			if !found {
				return fail(fmt.Errorf("no account %q in the config", name))
			}
		}
		accts = only
	}
	if len(accts) == 0 {
		return fail(errors.New("no accounts in the config: nothing to back up (-demo backs up the demo account)"))
	}

	env := backend.Env{}
	if f := firstNonEmpty(*debug, cfg.General.Debug); f != "" {
		lf, err := os.OpenFile(config.Expand(f), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			return fail(err)
		}
		defer lf.Close()
		env.Debug = log.New(lf, "", log.LstdFlags|log.Lmicroseconds).Printf
	}
	creds := auth.NewManager(config.Dir())
	creds.Keyring = config.Bool(cfg.General.Keyring, true)
	env.Credentials = creds
	askPasswords(accts, creds, stderr)
	o.Sources = backup.Sources(accts, env)

	p := &backupPrinter{out: stdout, err: stderr, quiet: *quiet}
	if f, ok := stdout.(*os.File); ok && !*quiet {
		p.tty = term.IsTerminal(f)
		p.cols = func() int {
			w, _, _ := xterm.GetSize(int(f.Fd()))
			return w
		}
	}
	o.Progress = p.event
	if !*quiet {
		fmt.Fprintf(stdout, "Backup to %s\n", dir)
	}
	res, err := backup.Run(ctx, o)
	p.clear()
	if res == nil {
		return fail(err)
	}
	fmt.Fprintln(stdout, res.Line(err))
	if err != nil || len(res.Problems) > 0 {
		return 1
	}
	return 0
}

// askPasswords asks on the terminal for the passwords NeoPine does not
// have. Without a terminal (cron) the account fails with a clear error.
func askPasswords(accts []*config.Account, creds *auth.Manager, stderr io.Writer) {
	if !term.IsTerminal(os.Stdin) {
		return
	}
	for _, a := range accts {
		switch a.Type {
		case "demo", "local", "maildir", "pst":
			continue
		}
		if a.OAuthProvider != "" {
			continue
		}
		if _, err := creds.Password(a); !errors.Is(err, auth.ErrNeedPassword) {
			continue
		}
		fmt.Fprintf(stderr, "Password for %s: ", a.Name)
		pw, err := xterm.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(stderr)
		if err == nil && len(pw) > 0 {
			creds.SetPassword(a, string(pw))
		}
	}
}

// backupPrinter writes the steps of a backup: a line for each folder with
// new mail, and on a terminal one line that shows how far the run is: a
// bar, the speed and the time left.
type backupPrinter struct {
	out, err io.Writer
	quiet    bool
	tty      bool
	cols     func() int // columns of the terminal; nil = 80
	shown    bool       // the progress line is on the screen
	last     time.Time
}

// line is the progress line of an event; "" when there is none.
func (p *backupPrinter) line(e backup.Event) string {
	cols := 80
	if p.cols != nil {
		if c := p.cols(); c > 0 {
			cols = c
		}
	}
	t := e.Total
	var s string
	switch {
	case e.Counting:
		s = t.Counting()
	case t.Todo > 0:
		// The bar gets a quarter of the line; a narrow terminal has none.
		if n := min(30, cols/4); cols >= 60 {
			s = "[" + t.Bar(n, "#", ".") + "] "
		}
		s += fmt.Sprintf("%d%%  %s", t.Percent(), t.Short())
	default:
		return ""
	}
	switch {
	case e.Folder != "":
		s += "  " + e.Account + ": " + e.Folder
	case e.Account != "":
		s += "  " + e.Account
	}
	// One column less than the terminal: a full line would wrap, and
	// the next one could not replace it.
	return msg.Truncate(msg.SanitizeLine(s), cols-1, "...")
}

func (p *backupPrinter) clear() {
	if p.shown {
		fmt.Fprint(p.out, "\r\x1b[K")
		p.shown = false
	}
}

func (p *backupPrinter) event(e backup.Event) {
	switch {
	case e.Text != "" && e.Err:
		p.clear()
		fmt.Fprintln(p.err, e.Text)
	case e.Text != "" && !p.quiet:
		p.clear()
		if e.Account != "" {
			fmt.Fprintf(p.out, "%s: %s\n", e.Account, e.Text)
		} else {
			fmt.Fprintln(p.out, e.Text)
		}
	case e.Text != "" || !p.tty:
	case time.Since(p.last) > 100*time.Millisecond || !e.Counting && e.Total.Done >= e.Total.Todo:
		// 10 lines a second, and the line of the end.
		line := p.line(e)
		if line == "" {
			return
		}
		p.last = time.Now()
		fmt.Fprint(p.out, "\r\x1b[K"+line)
		p.shown = true
	}
}

// backupContext ends when the user stops the program (Ctrl+C, SIGTERM).
func backupContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
}
