package ui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/backup"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/msg"
)

// backupJob is the backup that runs now, or the last one of this session.
// It belongs to the App, not to the screen: the user may leave the BACKUP
// screen while it runs.
type backupJob struct {
	running bool
	verify  bool
	cancel  context.CancelFunc
	done    chan struct{} // closed when the run ended
	last    backup.Event  // the newest numbers
	lines   []string      // what happened, the newest last
	result  string        // the last line of the run
}

// backupLines is how many lines of a run the screen keeps.
const backupLines = 200

type backupEventMsg struct {
	job *backupJob
	ev  backup.Event
}

type backupDoneMsg struct {
	job   *backupJob
	res   *backup.Result
	check *backup.Check
	err   error
}

func (j *backupJob) log(line string) {
	j.lines = append(j.lines, line)
	if len(j.lines) > backupLines {
		j.lines = j.lines[len(j.lines)-backupLines:]
	}
}

// startBackup starts a backup of every account (full: read all mail
// again), or a check of the backup (verify). It runs with stores of its
// own, so the folders on the screen are not touched.
func (a *App) startBackup(full, verify bool) tea.Cmd {
	if a.backup != nil && a.backup.running {
		a.Error("A backup runs already")
		return nil
	}
	// Copies: Setup can change an account while the backup reads it.
	cfgs := make([]*config.Account, 0, len(a.accounts))
	for _, ac := range a.accounts {
		if !ac.inConfig() {
			continue // message files of the command line: not mail of an account
		}
		c := *ac.Cfg
		cfgs = append(cfgs, &c)
	}
	ctx, cancel := context.WithCancel(context.Background())
	job := &backupJob{running: true, verify: verify, cancel: cancel, done: make(chan struct{})}
	a.backup = job
	o := backup.Options{Dir: backup.Dir(a.cfg), Format: a.cfg.General.BackupFormat, Full: full,
		Sources: backup.Sources(cfgs, backend.Env{Credentials: a.creds, Debug: a.debugf})}
	send := a.send
	var last time.Time
	o.Progress = func(e backup.Event) {
		// The numbers come for every message and for every folder that
		// is counted: the screen gets 10 a second, and the last of a
		// folder and of the run.
		end := !e.Counting && (e.Todo > 0 && e.Done == e.Todo || e.Total.Done >= e.Total.Todo)
		if send == nil || e.Text == "" && !end && time.Since(last) < 100*time.Millisecond {
			return
		}
		last = time.Now()
		send(backupEventMsg{job: job, ev: e})
	}
	if verify {
		a.Status("Checking the backup...")
	} else {
		a.Status("Backup started")
	}
	return func() tea.Msg {
		defer close(job.done)
		defer cancel()
		if verify {
			c, err := backup.Verify(ctx, o)
			return backupDoneMsg{job: job, check: c, err: err}
		}
		res, err := backup.Run(ctx, o)
		return backupDoneMsg{job: job, res: res, err: err}
	}
}

func (a *App) backupEvent(m backupEventMsg) {
	if m.job != a.backup {
		return
	}
	m.job.last = m.ev
	switch {
	case m.ev.Text == "":
	case m.ev.Account == "":
		m.job.log(m.ev.Text)
	default:
		m.job.log(m.ev.Account + ": " + m.ev.Text)
	}
}

func (a *App) backupDone(m backupDoneMsg) {
	j := m.job
	j.running = false
	bad := m.err != nil
	switch {
	case m.check != nil:
		for _, p := range m.check.Problems {
			j.log(p)
		}
		j.result, bad = m.check.Line(), bad || !m.check.OK()
	case m.res != nil:
		if a.send == nil {
			// No events came (tests): the problems are in the result.
			for _, p := range m.res.Problems {
				j.log(p)
			}
		}
		j.result, bad = m.res.Line(m.err), bad || len(m.res.Problems) > 0
	default:
		j.result = "Backup failed: " + m.err.Error()
	}
	if j != a.backup {
		return
	}
	if bad {
		a.Error("%s", j.result)
	} else {
		a.Status("%s", j.result)
	}
	if s, ok := a.top().(*BackupScreen); ok {
		s.refresh(a)
	}
}

// StopBackup stops a backup that runs and waits, at most d, for it to
// end. The backup is whole up to the last message it wrote; the next run
// goes on from there.
func (a *App) StopBackup(d time.Duration) []string {
	j := a.backup
	if j == nil || j.cancel == nil {
		return nil
	}
	j.cancel()
	select {
	case <-j.done:
		return nil
	case <-time.After(d):
	}
	if !j.running {
		return nil
	}
	return []string{"the backup was stopped; the next backup goes on"}
}

// BackupScreen is BACKUP of the main menu: copies all mail into files.
type BackupScreen struct {
	baseScreen
	info backup.Info // what the folder holds
	top  int         // first line of the log shown, from the end
}

func newBackupScreen(a *App) *BackupScreen {
	s := &BackupScreen{}
	s.refresh(a)
	return s
}

func (s *BackupScreen) refresh(a *App) { s.info = backup.Stat(backup.Dir(a.cfg)) }

func (s *BackupScreen) Title() string { return "BACKUP" }

func (s *BackupScreen) Info(a *App) string {
	if j := a.backup; j != nil && j.running {
		if j.verify {
			return "Checking..."
		}
		return "Running..."
	}
	return ""
}

func (s *BackupScreen) Keys(a *App) []Key {
	if j := a.backup; j != nil && j.running {
		return []Key{K("?", "Help"), K("<", "MainMenu"), K("^C", "Stop")}
	}
	return []Key{K("?", "Help"), K("<", "MainMenu"), K("B", "Backup"), K("A", "ReadAll"),
		K("V", "Verify"), K("D", "Folder"), K("F", "Format")}
}

// format is the format a backup in the folder has, or a new one gets.
func (s *BackupScreen) format(a *App) string {
	if s.info.Exists {
		return s.info.Format
	}
	if f := strings.ToLower(strings.TrimSpace(a.cfg.General.BackupFormat)); f != "" {
		return f
	}
	return backup.FormatEML
}

func (s *BackupScreen) HandleKey(a *App, k string, _ tea.KeyPressMsg) (tea.Cmd, bool) {
	running := a.backup != nil && a.backup.running
	switch k {
	case "ctrl+c":
		if !running {
			return nil, false // quit, as on every screen
		}
		a.backup.cancel()
		a.Status("Stopping the backup...")
	case "e":
		a.Pop()
	case "b", "enter":
		if running {
			a.Error("A backup runs already")
			return nil, true
		}
		return a.startBackup(false, false), true
	case "a":
		if running {
			a.Error("A backup runs already")
			return nil, true
		}
		return a.startBackup(true, false), true
	case "v":
		if running {
			a.Error("A backup runs already")
			return nil, true
		}
		if !s.info.Exists {
			a.Error("No backup in %s yet", backup.Dir(a.cfg))
			return nil, true
		}
		return a.startBackup(false, true), true
	case "d":
		if running {
			a.Error("A backup runs: stop it first (^C)")
			return nil, true
		}
		a.Input("Backup folder: ", backup.Dir(a.cfg), func(a *App, v string) tea.Cmd {
			a.cfg.General.BackupDir = strings.TrimSpace(v)
			s.saved(a)
			return nil
		})
	case "f":
		if running {
			a.Error("A backup runs: stop it first (^C)")
			return nil, true
		}
		p := a.Input("Format of a new backup: ", s.format(a), func(a *App, v string) tea.Cmd {
			v = strings.ToLower(strings.TrimSpace(v))
			if v != "" && !slices.Contains(backup.Formats(), v) {
				a.Error("No format %q. Formats: %s", v, strings.Join(backup.Formats(), ", "))
				return nil
			}
			a.cfg.General.BackupFormat = v
			s.saved(a)
			if s.info.Exists && v != "" && v != s.info.Format {
				a.Status("The backup in this folder keeps its format (%s). Another folder (D) gets %s", s.info.Format, v)
			}
			return nil
		})
		p.Note = "Formats: " + strings.Join(backup.Formats(), ", ")
	case "up", "k", "ctrl+p", "-":
		s.top++
	case "down", "j", "ctrl+n", "space":
		s.top = max(0, s.top-1)
	default:
		return nil, false
	}
	return nil, true
}

// saved writes the config after the folder or the format changed.
func (s *BackupScreen) saved(a *App) {
	if err := a.cfg.Save(); err != nil {
		a.Error("Cannot save the config: %v", err)
	}
	s.refresh(a)
}

func (s *BackupScreen) Mouse(a *App, ev MouseEvent) tea.Cmd {
	switch ev.Kind {
	case MouseWheelUp:
		s.top++
	case MouseWheelDown:
		s.top = max(0, s.top-1)
	}
	return nil
}

func (s *BackupScreen) View(a *App, w, h int) []string {
	th := a.th
	indent := 2
	width := max(10, w-2*indent)
	var lines []string
	put := func(text string) {
		for _, l := range wrapPrompt(th.T(text), width) {
			lines = append(lines, strings.Repeat(" ", indent)+l)
		}
	}
	field := func(name, value string) {
		for i, l := range wrapPrompt(th.T(value), max(10, width-11)) {
			label := fmt.Sprintf("%-9s: ", name)
			if i > 0 {
				label = strings.Repeat(" ", 11)
			}
			lines = append(lines, strings.Repeat(" ", indent)+th.MenuKey.Render(label)+l)
		}
	}
	lines = append(lines, "")
	format := s.format(a)
	field("Folder", backup.Dir(a.cfg))
	field("Format", format+" - "+backup.FormatInfo(format))
	names := make([]string, 0, len(a.accounts))
	for _, ac := range a.accounts {
		if ac.inConfig() {
			names = append(names, ac.Name())
		}
	}
	field("Accounts", fmt.Sprintf("%d (%s)", len(names), strings.Join(names, ", ")))
	switch {
	case s.info.Last != nil:
		field("Last run", s.info.Last.Line())
	case s.info.Exists:
		field("Last run", "not known")
	default:
		field("Last run", "never: no backup in this folder yet")
	}
	lines = append(lines, "")
	j := a.backup
	if j == nil {
		put("B copies all mail of all accounts into files in the folder. The next backup adds only the new mail. Nothing is removed from a backup: mail you delete later stays in it. Nothing is changed on the server.")
		lines = append(lines, "")
		put("The same from the command line (cron): neopine backup")
	} else {
		head := len(lines)
		var log []string
		if j.running && !j.verify {
			log = append(log, s.progress(a, j.last, width)...)
		}
		if j.running && j.last.Todo > 0 {
			log = append(log, fmt.Sprintf("%s: %s: %d of %d", j.last.Account, j.last.Folder, j.last.Done, j.last.Todo))
		}
		if j.running && !j.verify {
			st := j.last.Stats
			log = append(log, fmt.Sprintf("%d new messages (%s), %d errors so far", st.New, backup.Size(st.Bytes), st.Errors))
		}
		if !j.running && j.result != "" {
			for _, l := range wrapPrompt(th.T(j.result), width) {
				log = append(log, l)
			}
		}
		room := max(1, h-head-len(log)-1)
		s.top = max(0, min(s.top, len(j.lines)-room))
		end := len(j.lines) - s.top
		for _, l := range j.lines[max(0, end-room):end] {
			lines = append(lines, strings.Repeat(" ", indent)+th.Dim.Render(msg.Truncate(th.T(l), width, th.Icons.More)))
		}
		for _, l := range log {
			lines = append(lines, strings.Repeat(" ", indent)+l)
		}
	}
	if len(lines) > h {
		lines = lines[:h]
	}
	return lines
}

// progress shows how far the run is: while it counts, the folders and
// messages so far; then a bar, the speed and the time left.
func (s *BackupScreen) progress(a *App, e backup.Event, width int) []string {
	th := a.th
	t := e.Total
	switch {
	case e.Counting:
		line := t.Counting()
		if e.Account != "" {
			line += "  (" + e.Account + ")"
		}
		return []string{msg.Truncate(th.T(line), width, th.Icons.More)}
	case t.Todo > 0:
		pct := fmt.Sprintf(" %d%%", t.Percent())
		bar := t.Bar(max(4, min(50, width-len(pct))), th.Icons.BarFull, th.Icons.BarEmpty)
		return []string{bar + pct, msg.Truncate(th.T(t.Line()), width, th.Icons.More)}
	}
	return nil
}

func (s *BackupScreen) Help() string { return helpBackup }
