package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/msg"
)

// nameCol gives the width of the name column of the list on the screen.
func nameCol(a *App, s *IndexScreen) int {
	_, _, namew, _ := indexCols(a, a.folder, s.lay.lw)
	return namew
}

// TestNameColumn: the column of the sender's name in the index. Names
// are short: the column is at most 20 columns when the user chose no
// size, and the subject gets the rest. name_width, and the ( and ) keys,
// give it another size.
func TestNameColumn(t *testing.T) {
	ta, s := panesApp(t, "")
	a := ta.a
	f := a.folder

	// The size NeoPine chooses: 30 percent of the line, at most 20.
	// The index has no message numbers (the default), so the name
	// starts after the marks and the date.
	const at = 13
	for _, c := range []struct{ w, name, subj int }{
		{200, 20, 158}, {100, 20, 58}, {80, 20, 38}, {60, 14, 24}, {40, 8, 10}, {30, 8, 0},
	} {
		numw, namex, namew, subjw := indexCols(a, f, c.w)
		if numw != 0 || namex != at || namew != c.name || subjw != c.subj {
			t.Errorf("%d columns: number %d, name at %d, %d wide, subject %d; want 0, %d, %d, %d", c.w, numw, namex, namew, subjw, at, c.name, c.subj)
		}
	}
	// With message_numbers the number and a space come before the date.
	on := true
	a.cfg.General.MessageNumbers = &on
	for _, c := range []struct{ w, name, subj int }{
		{200, 20, 155}, {100, 20, 55}, {80, 19, 36}, {60, 13, 22}, {40, 8, 7}, {30, 8, 0},
	} {
		numw, namex, namew, subjw := indexCols(a, f, c.w)
		if numw != 2 || namex != at+3 || namew != c.name || subjw != c.subj {
			t.Errorf("numbers, %d columns: number %d, name at %d, %d wide, subject %d; want 2, %d, %d, %d", c.w, numw, namex, namew, subjw, at+3, c.name, c.subj)
		}
	}
	a.cfg.General.MessageNumbers = nil
	// The size the user chose, in the limits of the line.
	for _, c := range []struct{ set, w, name int }{
		{30, 100, 30}, {12, 100, 12}, {1, 100, nameColMin}, {500, 100, 100 - at - nameGrab - subjColMin},
		{30, 50, 50 - at - nameGrab - subjColMin}, {30, 30, nameColMin},
	} {
		a.cfg.General.NameWidth = c.set
		if _, _, namew, subjw := indexCols(a, f, c.w); namew != c.name || subjw != max(0, c.w-at-namew-nameGrab) {
			t.Errorf("name_width = %d, %d columns: name %d, subject %d; want %d", c.set, c.w, namew, subjw, c.name)
		}
	}
	a.cfg.General.NameWidth = 0

	// No line of the list is wider than the list, and a subject that
	// is cut shows that it is cut.
	for _, w := range []int{100, 80, 62, 40} {
		ta.msg(tea.WindowSizeMsg{Width: w, Height: 30})
		cutSubj := false
		for i, line := range s.View(a, a.w, a.h-4) {
			line = ansi.Strip(line)
			if n := msg.Width(line); n > w {
				t.Errorf("%d columns: line %d is %d wide: %q", w, i, n, line)
			}
			cutSubj = cutSubj || strings.HasSuffix(line, a.th.Icons.More)
		}
		if w <= 62 && !cutSubj {
			t.Errorf("%d columns: no subject shows that it is cut", w)
		}
	}
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 30})

	// The line of a message: the name has its columns, then the size.
	row := func() string {
		for _, line := range s.View(a, a.w, a.h-4) {
			if line = ansi.Strip(line); strings.Contains(line, "Laurence") {
				return line
			}
		}
		t.Fatal("no line of Laurence Lundblade")
		return ""
	}
	if got := row(); !strings.Contains(got, " Laurence Lundblade     (") {
		t.Fatalf("the name in 20 columns: %q", got)
	}

	// ) makes the column wider, ( narrower. The size is saved.
	ta.key(")")
	if n := nameCol(a, s); n != 22 || a.cfg.General.NameWidth != 22 || savedGeneral(t).NameWidth != 22 || !strings.Contains(a.status, "22 columns") {
		t.Fatalf("after ): %d columns, name_width %d, saved %d, status %q", n, a.cfg.General.NameWidth, savedGeneral(t).NameWidth, a.status)
	}
	ta.key("(")
	ta.key("(")
	ta.key("(")
	if n := nameCol(a, s); n != 16 || savedGeneral(t).NameWidth != 16 {
		t.Fatalf("after ( ( (: %d columns, saved %d", n, savedGeneral(t).NameWidth)
	}
	if got := row(); !strings.Contains(got, " Laurence Lundbla   (") {
		t.Fatalf("the name in 16 columns: %q", got)
	}
	// The limits.
	for range 20 {
		ta.key("(")
	}
	if n := nameCol(a, s); n != nameColMin || savedGeneral(t).NameWidth != nameColMin || !strings.Contains(a.status, "cannot be narrower") {
		t.Fatalf("after many (: %d columns, saved %d, status %q", n, savedGeneral(t).NameWidth, a.status)
	}
	for range 60 {
		ta.key(")")
	}
	most := 100 - at - nameGrab - subjColMin
	if n := nameCol(a, s); n != most || savedGeneral(t).NameWidth != most || !strings.Contains(a.status, "cannot be wider") {
		t.Fatalf("after many ): %d columns (want %d), saved %d, status %q", n, most, savedGeneral(t).NameWidth, a.status)
	}
	if f != a.folder || a.top() != Screen(s) {
		t.Fatal("the keys changed the folder or the screen")
	}

	// The preview at the right: the name has a line of its own, and
	// the keys change nothing.
	ta.key("~")
	if s.lay.per != 2 {
		t.Fatalf("the preview is not at the right: %+v", s.lay)
	}
	ta.key("(")
	if a.cfg.General.NameWidth != most || !strings.Contains(a.status, "line of its own") {
		t.Fatalf("( with the preview at the right: name_width %d, status %q", a.cfg.General.NameWidth, a.status)
	}
}

// TestNameColumnSetup: Setup, Config has name-width.
func TestNameColumnSetup(t *testing.T) {
	ta, _ := panesApp(t, "name_width = 14\n")
	c := ta.a.cfg
	var o *option
	for i := range options {
		if options[i].name == "name-width" {
			o = &options[i]
		}
	}
	if o == nil {
		t.Fatal("Setup has no name-width")
	}
	if got := o.get(c); got != "14" {
		t.Fatalf("name-width shows %q", got)
	}
	for v, want := range map[string]int{"25": 25, " 9 ": 9, "0": 0, "": 0} {
		c.General.NameWidth = 77
		if err := o.set(c, v); err != nil || c.General.NameWidth != want {
			t.Errorf("name-width = %q: %d, %v; want %d", v, c.General.NameWidth, err, want)
		}
	}
	for _, v := range []string{"-1", "201", "wide", "1.5"} {
		c.General.NameWidth = 77
		if err := o.set(c, v); err == nil || c.General.NameWidth != 77 {
			t.Errorf("name-width = %q was taken: %d, %v", v, c.General.NameWidth, err)
		}
	}
}

// TestNameColumnMouse: the mouse takes the edge of the name column at
// the size of a message, between the name and the subject, and moves it.
// The new size goes into the config when the button goes up.
func TestNameColumnMouse(t *testing.T) {
	ta, s := panesApp(t, "folder_pane = true\n")
	a := ta.a
	l := s.lay
	if l.fw != 20 || l.per != 1 {
		t.Fatalf("the panes at the start: %+v", l)
	}
	_, namex, namew, _ := indexCols(a, a.folder, l.lw)
	if namew != 19 { // 30 percent of the 66 columns after the date
		t.Fatalf("the name column at the start: %d", namew)
	}
	edge := l.lx + namex + namew // the space after the name
	rest := l.lw - namex

	// The name itself, and the subject: a click selects the message
	// and takes nothing.
	for _, x := range []int{edge - 1, edge + nameGrab} {
		ta.mouseDown(x, 2)
		if a.drag != nil || a.folder.cur != 2 {
			t.Fatalf("a click at column %d: drag %v, message %d", x, a.drag, a.folder.cur)
		}
		ta.mouseUp(x, 2)
		ta.key("home")
	}

	// The size of the 4th message: the click selects it, and the edge
	// follows the mouse.
	ta.mouseDown(edge+3, 3)
	if a.drag == nil || a.folder.cur != 3 {
		t.Fatalf("a click on the size: drag %v, message %d", a.drag, a.folder.cur)
	}
	ta.mouseTo(edge+3-6, 7)
	if n := nameCol(a, s); n != namew-6 {
		t.Fatalf("6 columns to the left: the name has %d columns, want %d", n, namew-6)
	}
	if g := savedGeneral(t); g.NameWidth != 0 {
		t.Fatalf("name_width = %d was saved before the button went up", g.NameWidth)
	}
	ta.mouseTo(0, 7) // not narrower than this
	if n := nameCol(a, s); n != nameColMin {
		t.Fatalf("the mouse at the left end: %d columns", n)
	}
	ta.mouseTo(a.w+5, 40) // the subject keeps its columns
	if n := nameCol(a, s); n != rest-nameGrab-subjColMin {
		t.Fatalf("the mouse at the right end: %d columns, want %d", n, rest-nameGrab-subjColMin)
	}
	ta.mouseTo(edge+3+4, 3)
	ta.mouseUp(edge+3+4, 3)
	if n := nameCol(a, s); a.drag != nil || n != namew+4 || !strings.Contains(a.status, "saved") {
		t.Fatalf("after the button went up: drag %v, %d columns, status %q", a.drag, n, a.status)
	}
	if g := savedGeneral(t); g.NameWidth != namew+4 {
		t.Fatalf("the config file has name_width = %d, want %d", g.NameWidth, namew+4)
	}
	if a.folder.cur != 3 || s.lay.fw != 20 {
		t.Fatalf("the move changed the selected message (%d) or the panes (%+v)", a.folder.cur, s.lay)
	}
	// The mouse moves without the button: nothing follows it.
	ta.mouseTo(edge, 3)
	ta.mouseUp(edge, 3)
	if n := nameCol(a, s); n != namew+4 {
		t.Fatalf("the edge went to %d columns with no button down", n)
	}

	// A click that does not move changes no size and saves nothing.
	edge += 4
	a.status = ""
	ta.mouseDown(edge, 5)
	ta.mouseUp(edge, 5)
	if n := nameCol(a, s); n != namew+4 || a.folder.cur != 5 || strings.Contains(a.status, "saved") {
		t.Fatalf("a click on the edge: %d columns, message %d, status %q", n, a.folder.cur, a.status)
	}

	// Below the last message there is no edge.
	if y := a.folder.Count(); y < s.height {
		ta.mouseDown(edge+2, y)
		if a.drag != nil {
			t.Fatal("the mouse took the edge below the last message")
		}
		ta.mouseUp(edge+2, y)
	}

	// Two quick clicks on the size open the message, as on any other
	// place of its line.
	ta.mouseDown(edge+2, 1)
	ta.mouseUp(edge+2, 1)
	ta.mouseDown(edge+2, 1)
	if _, ok := a.top().(*ViewerScreen); !ok {
		t.Fatalf("two quick clicks on the size: the screen is %T", a.top())
	}
	if a.drag != nil {
		t.Fatal("the edge still follows the mouse in the message")
	}
	if g := savedGeneral(t); g.NameWidth != namew+4 {
		t.Fatalf("the clicks changed name_width to %d", g.NameWidth)
	}
}

// TestNameColumnMouseSide: with the preview at the right the name has a
// line of its own: the mouse takes no edge in the list.
func TestNameColumnMouseSide(t *testing.T) {
	ta, s := panesApp(t, "preview = true\npreview_side = \"right\"\n")
	a := ta.a
	if s.lay.per != 2 {
		t.Fatalf("the preview is not at the right: %+v", s.lay)
	}
	for x := 0; x < s.lay.lw; x++ {
		ta.mouseDown(x, 4)
		if a.drag != nil {
			t.Fatalf("the mouse took something at column %d of the list", x)
		}
		ta.mouseUp(x, 4)
		if _, ok := a.top().(*IndexScreen); !ok {
			t.Fatalf("column %d: the screen is %T", x, a.top())
		}
		// No two clicks are a double click.
		a.clicks = clickTracker{}
	}
	if a.cfg.General.NameWidth != 0 {
		t.Fatalf("name_width = %d", a.cfg.General.NameWidth)
	}
}
