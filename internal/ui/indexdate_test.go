package ui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/msg"
)

// Old mail shows year and month in the date column, not a month and a
// 2-digit year that reads as a day ("Dec 24").
func TestIndexDate(t *testing.T) {
	now := time.Now()
	for _, look := range []string{"modern", "alpine", "none"} {
		a := &App{cfg: &config.Config{}, th: NewTheme(look, config.General{}, config.ThemeOverride{})}
		for _, c := range []struct {
			name string
			t    time.Time
			want string
		}{
			{"none", time.Time{}, ""},
			{"2 years", now.AddDate(-2, 0, 0), now.AddDate(-2, 0, 0).Format("2006/01")},
			{"13 months", now.AddDate(-1, -1, 0), now.AddDate(-1, -1, 0).Format("2006/01")},
			{"10 years", now.AddDate(-10, 0, 3), now.AddDate(-10, 0, 3).Format("2006/01")},
			{"1 hour from now", now.Add(time.Hour), ""},
		} {
			got := indexDate(a, c.t)
			if c.want != "" && got != c.want {
				t.Errorf("%s, %s: %q, want %q", look, c.name, got, c.want)
			}
			if len(got) > 7 {
				t.Errorf("%s, %s: %q is wider than the column", look, c.name, got)
			}
		}
		// Mail of the last months keeps month and day.
		for _, days := range []int{2, 40, 200} {
			d := now.AddDate(0, 0, -days)
			if got, want := indexDate(a, d), d.Format("Jan _2"); got != want {
				t.Errorf("%s, %d days: %q, want %q", look, days, got, want)
			}
		}
	}
	// date_format still wins.
	a := &App{cfg: &config.Config{General: config.General{DateFormat: "02.01.06"}}, th: NewTheme("none", config.General{}, config.ThemeOverride{})}
	old := now.AddDate(-3, 0, 0)
	if got := indexDate(a, old); got != old.Format("02.01.06") {
		t.Errorf("date_format: %q", got)
	}
}

// The index shows no message numbers unless message_numbers is on: the
// date comes right after the marks.
func TestMessageNumbers(t *testing.T) {
	for _, on := range []bool{false, true} {
		general := ""
		if on {
			general = "message_numbers = true\n"
		}
		ta := newTestApp(t, general)
		a := ta.a
		s, ok := a.top().(*IndexScreen)
		if !ok {
			t.Fatalf("top is %T", a.top())
		}
		lines := s.View(a, a.w, a.h-4)
		f := a.folder
		if f.Count() < 10 || len(lines) < 10 {
			t.Fatalf("%d messages, %d lines", f.Count(), len(lines))
		}
		for i := range 10 {
			line := []rune(ansi.Strip(lines[i]))
			rest := string(line[4:]) // after the 4 marks
			date := msg.Pad(indexDate(a, f.EnvAt(s.top+i).Date), 7)
			want := " " + date + " "
			if on {
				want = fmt.Sprintf(" %2d %s ", s.top+i+1, date)
			}
			if !strings.HasPrefix(rest, want) {
				t.Errorf("message_numbers = %v, line %d: %q, want %q after the marks", on, i, string(line), want)
			}
			if n := msg.Width(string(line)); n > a.w {
				t.Errorf("message_numbers = %v, line %d is %d wide", on, i, n)
			}
		}
		// Setup has the option.
		found := false
		for _, o := range options {
			found = found || (o.name == "message-numbers" && o.get(a.cfg) == fmt.Sprint(on))
		}
		if !found {
			t.Errorf("message_numbers = %v: Setup does not show it", on)
		}
	}
}
