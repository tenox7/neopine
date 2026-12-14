// Package plugin runs external programs that extend NeoPine without changing
// it, the Unix way: event hooks (new mail, sent, startup, quit), display
// filters (like Alpine's display-filters: decrypt, colorize, translate),
// send filters (sign, encrypt) and key-bound commands that get the message
// on stdin (urlview, spam reporting, archiving scripts).
//
// Programs get context in NEOPINE_* environment variables. Compiled-in
// extensions use the registries in internal/backend (stores, transports),
// internal/auth (OAuth providers), internal/term (image protocols) and
// internal/ui (screen actions).
package plugin

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/tenox7/neopine/internal/config"
)

// Events fired by NeoPine.
const (
	EventStartup = "startup"
	EventQuit    = "quit"
	EventNewMail = "new_mail"
	EventSent    = "sent"
)

// Manager runs the configured external programs.
type Manager struct {
	cfg     *config.Config
	filters []filter
	Log     func(format string, args ...any)
}

type filter struct {
	re      *regexp.Regexp
	substr  string
	command string
}

// New prepares the configured filters.
func New(cfg *config.Config) (*Manager, error) {
	m := &Manager{cfg: cfg, Log: func(string, ...any) {}}
	for _, f := range cfg.Filters {
		ff := filter{command: f.Command}
		if len(f.Match) > 2 && strings.HasPrefix(f.Match, "/") && strings.HasSuffix(f.Match, "/") {
			re, err := regexp.Compile(f.Match[1 : len(f.Match)-1])
			if err != nil {
				return nil, fmt.Errorf("display_filter %q: %w", f.Match, err)
			}
			ff.re = re
		} else {
			ff.substr = f.Match
		}
		m.filters = append(m.filters, ff)
	}
	return m, nil
}

// Env turns a map into NEOPINE_* environment variables.
func Env(vars map[string]string) []string {
	env := os.Environ()
	for k, v := range vars {
		env = append(env, "NEOPINE_"+strings.ToUpper(k)+"="+v)
	}
	return env
}

// Fire runs the hooks for an event in the background.
func (m *Manager) Fire(event string, vars map[string]string) {
	for _, h := range m.cfg.Hooks {
		if h.Event != event {
			continue
		}
		cmd := exec.Command("sh", "-c", h.Command)
		cmd.Env = Env(vars)
		cmd.Env = append(cmd.Env, "NEOPINE_EVENT="+event)
		go func() {
			if out, err := cmd.CombinedOutput(); err != nil {
				m.Log("hook %s: %v: %s", event, err, bytes.TrimSpace(out))
			}
		}()
	}
}

// FireSync runs the hooks for an event and waits (used on quit).
func (m *Manager) FireSync(event string, vars map[string]string, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	for _, h := range m.cfg.Hooks {
		if h.Event == event {
			cmd := exec.CommandContext(ctx, "sh", "-c", h.Command)
			cmd.Env = append(Env(vars), "NEOPINE_EVENT="+event)
			_ = cmd.Run()
		}
	}
}

// DisplayFilter runs every matching display filter over text.
func (m *Manager) DisplayFilter(text string) (string, error) {
	for _, f := range m.filters {
		if (f.re != nil && f.re.MatchString(text)) || (f.re == nil && f.substr != "" && strings.Contains(text, f.substr)) {
			out, err := Run(f.command, text, nil)
			if err != nil {
				return text, fmt.Errorf("display filter %q: %w", f.command, err)
			}
			text = out
		}
	}
	return text, nil
}

// SendFilters lists the configured send filters.
func (m *Manager) SendFilters() []config.SendFilter { return m.cfg.SendFilters }

// Commands returns the key-bound commands for a context (index, view).
func (m *Manager) Commands(context string) []config.Command {
	var out []config.Command
	for _, c := range m.cfg.Commands {
		if c.Context == "" || c.Context == "any" || strings.Contains(c.Context, context) {
			out = append(out, c)
		}
	}
	return out
}

// Run runs a shell command with input on stdin and returns its stdout.
func Run(command, input string, vars map[string]string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "sh", "-c", command)
	cmd.Stdin = strings.NewReader(input)
	cmd.Env = Env(vars)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(errb.String()); msg != "" {
			return "", fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return out.String(), nil
}
