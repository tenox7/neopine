package ui

import (
	"fmt"
	"image/color"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

func sameColor(a, b color.Color) bool {
	if a == nil || b == nil {
		return a == b
	}
	ar, ag, ab, aa := a.RGBA()
	br, bg, bb, ba := b.RGBA()
	return ar == br && ag == bg && ab == bb && aa == ba && reflect.TypeOf(a) == reflect.TypeOf(b)
}

func TestParseColor(t *testing.T) {
	for in, want := range map[string]string{
		"red": "1", "RED": "1", " Blue ": "4", "black": "0", "white": "7", "gray": "8", "grey": "8", "bright-black": "8",
		"bright-white": "15", "bright-blue": "12", "0": "0", "7": "7", "255": "255", "042": "42",
		"#ff8800": "#ff8800", "#FF8800": "#ff8800", "#f80": "#f80",
	} {
		got, ok := ParseColor(in)
		if !ok || !sameColor(got, lipgloss.Color(want)) {
			t.Errorf("ParseColor(%q) = %v %v, want the color %s", in, got, ok, want)
		}
	}
	for _, in := range []string{"default", "none", "Default"} {
		if got, ok := ParseColor(in); !ok || !sameColor(got, lipgloss.NoColor{}) {
			t.Errorf("ParseColor(%q) = %v %v, want no color", in, got, ok)
		}
	}
	for _, in := range []string{"", " ", "256", "-1", "1000", "0x10", "1.5", "#", "#12", "#1234", "#12345", "#1234567", "#gggggg", "#ff 800",
		"reddish", "bright", "bright-", "bright-gray", "rgb(1,2,3)", "red;rm -rf", "\x1b[31m", "red\nblue", "１２"} {
		if got, ok := ParseColor(in); ok {
			t.Errorf("ParseColor(%q) = %v: not a color", in, got)
		}
	}
}

func FuzzParseColor(f *testing.F) {
	for _, s := range []string{"red", "bright-blue", "default", "#ff8800", "#f80", "12", "255", "256", "", "#", "\x1b[31m", "#ggg", "0000012"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		c, ok := ParseColor(s)
		if ok != (c != nil) {
			t.Fatalf("ParseColor(%q) = %v, %v", s, c, ok)
		}
		if !ok {
			return
		}
		// A color the config takes never brings bytes of its own to the
		// screen: it is one of the fixed forms.
		v := strings.ToLower(strings.TrimSpace(s))
		if strings.ContainsAny(v, "\x1b\x00\n\r;") || len(v) > 20 {
			t.Fatalf("ParseColor(%q) passed", s)
		}
		// Any theme takes it for any item.
		th := NewTheme("modern", config.General{}, config.ThemeOverride{"title_fg": s, "quote3_bg": s, "accent": s})
		_ = th.Title.Render("x") + th.Quote[2].Render("y")
	})
}

// TestColorItems: each thing on the screen takes a text color and a
// background of its own, in the modern look only.
func TestColorItems(t *testing.T) {
	seen := map[string]bool{}
	plain := NewTheme("modern", config.General{}, nil)
	for _, it := range ColorItems {
		if seen[it.Key] || it.Key == "" || it.Label == "" || it.Sample == "" || strings.ContainsAny(it.Key, " -") {
			t.Fatalf("item %+v", it)
		}
		seen[it.Key] = true
		ov := config.ThemeOverride{it.Key + "_fg": "#123456", it.Key + "_bg": "201"}
		th := NewTheme("modern", config.General{}, ov)
		st := it.Style(th)
		if !sameColor(st.GetForeground(), lipgloss.Color("#123456")) {
			t.Errorf("%s: the text color is %v", it.Key, st.GetForeground())
		}
		if it.BG != sameColor(st.GetBackground(), lipgloss.Color("201")) {
			t.Errorf("%s: the background is %v (it has one: %v)", it.Key, st.GetBackground(), it.BG)
		}
		// The other items keep the colors of the look.
		for _, other := range ColorItems {
			// The title's colors are also behind the folder name, and
			// on the divider of the preview.
			if other.Key == it.Key || it.Key == "title" && (other.Key == "title_info" || other.Key == "divider") {
				continue
			}
			if a, b := other.Style(th), other.Style(plain); !sameColor(a.GetForeground(), b.GetForeground()) || !sameColor(a.GetBackground(), b.GetBackground()) {
				t.Errorf("%s changed the colors of %s", it.Key, other.Key)
			}
		}
		// "default" takes the color of the look away.
		th = NewTheme("modern", config.General{}, config.ThemeOverride{it.Key + "_fg": "default", it.Key + "_bg": "default"})
		if st := it.Style(th); !sameColor(st.GetForeground(), lipgloss.NoColor{}) || it.BG && !sameColor(st.GetBackground(), lipgloss.NoColor{}) {
			t.Errorf("%s: default left %v on %v", it.Key, st.GetForeground(), st.GetBackground())
		}
		// The looks without colors stay without.
		for _, mode := range []string{"alpine", "vt"} {
			th := NewTheme(mode, config.General{}, ov)
			if out := it.Style(th).Render("x"); strings.Contains(out, "38;") || strings.Contains(out, "48;") {
				t.Errorf("%s in the %s look has a color: %q", it.Key, mode, out)
			}
		}
	}
	// The title's background is behind the folder name too.
	th := NewTheme("modern", config.General{}, config.ThemeOverride{"title_bg": "#101010"})
	if !sameColor(th.TitleDim.GetBackground(), lipgloss.Color("#101010")) {
		t.Error("the right part of the title bar kept its background")
	}
	// Values that are no colors, and names nobody knows, change nothing.
	th = NewTheme("modern", config.General{}, config.ThemeOverride{"title_fg": "nope", "select_bg": "#12", "what_fg": "red", "": "red", "_fg": "red"})
	if !sameColor(th.Title.GetForeground(), plain.Title.GetForeground()) || !sameColor(th.Selected.GetBackground(), plain.Selected.GetBackground()) {
		t.Error("a value that is no color changed a color")
	}
}

// TestOldColorKeys: the names the [theme] table had before still work.
func TestOldColorKeys(t *testing.T) {
	ov := config.ThemeOverride{"title_fg": "1", "title_bg": "2", "key_fg": "3", "key_bg": "4", "select_fg": "5", "select_bg": "6",
		"status_fg": "7", "status_bg": "8", "accent": "9", "quote": "10", "header": "11", "link": "12"}
	th := NewTheme("modern", config.General{}, ov)
	for name, c := range map[string][2]color.Color{
		"title fg": {th.Title.GetForeground(), lipgloss.Color("1")}, "title bg": {th.Title.GetBackground(), lipgloss.Color("2")},
		"key fg": {th.KeyName.GetForeground(), lipgloss.Color("3")}, "key bg": {th.KeyName.GetBackground(), lipgloss.Color("4")},
		"select fg": {th.Selected.GetForeground(), lipgloss.Color("5")}, "select bg": {th.Selected.GetBackground(), lipgloss.Color("6")},
		"status fg": {th.Status.GetForeground(), lipgloss.Color("7")}, "status bg": {th.Status.GetBackground(), lipgloss.Color("8")},
		"accent": {th.Accent.GetForeground(), lipgloss.Color("9")}, "menu key": {th.MenuKey.GetForeground(), lipgloss.Color("9")},
		"quote 1": {th.Quote[0].GetForeground(), lipgloss.Color("10")}, "quote 4": {th.Quote[3].GetForeground(), lipgloss.Color("10")},
		"header": {th.HeaderName.GetForeground(), lipgloss.Color("11")}, "link": {th.Link.GetForeground(), lipgloss.Color("12")},
	} {
		if !sameColor(c[0], c[1]) {
			t.Errorf("%s: %v, want %v", name, c[0], c[1])
		}
	}
	// The new name wins over the old one.
	th = NewTheme("modern", config.General{}, config.ThemeOverride{"quote": "10", "quote2_fg": "20"})
	if !sameColor(th.Quote[0].GetForeground(), lipgloss.Color("10")) || !sameColor(th.Quote[1].GetForeground(), lipgloss.Color("20")) {
		t.Error("quote2_fg did not win over quote")
	}
	// The first change in Kolor writes the old names as the new ones.
	cfg := &config.Config{Theme: config.ThemeOverride{"quote": "10", "quote2_fg": "20", "accent": "nope", "link": "12"}}
	migrateColors(cfg)
	want := config.ThemeOverride{"quote1_fg": "10", "quote2_fg": "20", "quote3_fg": "10", "quote4_fg": "10", "link_fg": "12"}
	if !reflect.DeepEqual(cfg.Theme, want) {
		t.Errorf("after the change of names: %v", cfg.Theme)
	}
}

// kolorApp opens Setup, Kolor.
func kolorApp(t *testing.T, general string) (*testApp, *KolorScreen) {
	t.Helper()
	ta := newTestApp(t, general)
	ta.key("m")
	ta.key("s")
	ta.key("k")
	s, ok := ta.a.top().(*KolorScreen)
	if !ok {
		t.Fatalf("Setup, K: top screen is %T", ta.a.top())
	}
	return ta, s
}

// itemIndex is the line of a thing in the Kolor list (line 0 is the look).
func itemIndex(t *testing.T, key string) int {
	for i, it := range ColorItems {
		if it.Key == key {
			return i + 1
		}
	}
	t.Fatalf("no item %s", key)
	return -1
}

func TestKolorScreen(t *testing.T) {
	ta, s := kolorApp(t, "ui = \"modern\"")
	a := ta.a
	// The list is longer than the screen: the start and the end of it.
	body := ta.body()
	ta.key("end")
	body += ta.body()
	ta.key("home")
	for _, it := range ColorItems {
		if !strings.Contains(body, it.Label) {
			t.Errorf("the screen lacks %q:\n%s", it.Label, body)
		}
	}
	if a.top().Info(a) != "Look: modern" || a.top().Title() != "SETUP KOLOR" {
		t.Errorf("title bar: %q %q", a.top().Title(), a.top().Info(a))
	}
	// Return on "Selected line": the list of colors. Green text...
	s.sel = itemIndex(t, "select")
	ta.key("enter")
	p, ok := a.top().(*ColorPicker)
	if !ok {
		t.Fatalf("Return: top screen is %T", a.top())
	}
	if p.Info(a) != "Selected line" || !strings.Contains(ta.body(), "Background") || !strings.Contains(ta.body(), "(*)    as the look has it") {
		t.Fatalf("the color list:\n%s", ta.body())
	}
	for i := 0; i < len(p.choices) && p.choices[p.sel[0]].value != "green"; i++ {
		ta.key("down")
	}
	if p.choices[p.sel[0]].value != "green" {
		t.Fatalf("the cursor is on %q", p.choices[p.sel[0]].value)
	}
	ta.key("enter")
	if a.cfg.Theme["select_fg"] != "green" || !sameColor(a.th.Selected.GetForeground(), lipgloss.Color("2")) {
		t.Fatalf("green text: %v, the theme has %v", a.cfg.Theme, a.th.Selected.GetForeground())
	}
	// ... on a background that is typed.
	ta.key("tab")
	ta.key("end")
	ta.key("enter")
	if a.prompt == nil || a.prompt.Label != "Background color: " || !strings.Contains(a.prompt.Note, "#rrggbb") {
		t.Fatalf("other: prompt %+v", a.prompt)
	}
	a.prompt.Input.Set("purple-ish")
	ta.key("enter")
	if !a.statusErr || !strings.Contains(a.status, "is not a color") || a.cfg.Theme["select_bg"] != "" {
		t.Fatalf("a wrong color: %q %v", a.status, a.cfg.Theme)
	}
	ta.key("enter")
	a.prompt.Input.Set(" #FFCC00 ")
	ta.key("enter")
	if a.cfg.Theme["select_bg"] != "#ffcc00" || !sameColor(a.th.Selected.GetBackground(), lipgloss.Color("#ffcc00")) {
		t.Fatalf("typed background: %v", a.cfg.Theme)
	}
	if !strings.Contains(ta.body(), "other: #ffcc00") || !strings.Contains(ta.body(), "(*)    green") {
		t.Errorf("the list does not show the choice:\n%s", ta.body())
	}
	// It is in the config file.
	saved, err := config.Load("")
	if err != nil || saved.Theme["select_fg"] != "green" || saved.Theme["select_bg"] != "#ffcc00" {
		t.Fatalf("config file: %v %v", saved.Theme, err)
	}
	// Back in the list, the line says what was set.
	ta.key("e")
	if !strings.Contains(ta.body(), "green on #ffcc00") {
		t.Errorf("the list:\n%s", ta.body())
	}
	// A number of the 16 is shown by its name; a mouse click selects.
	a.setColor("link_fg", "4")
	s.sel = itemIndex(t, "link")
	ta.key("c")
	p = a.top().(*ColorPicker)
	if p.choices[p.sel[0]].value != "blue" {
		t.Errorf("link_fg = 4 is shown as %q", p.choices[p.sel[0]].value)
	}
	a.View()
	for row, i := range p.rows {
		if p.choices[i].value == "red" {
			ta.run(p.Mouse(a, MouseEvent{X: p.colX + 3, Y: row, Kind: MouseClick}))
		}
	}
	if a.cfg.Theme["link_bg"] != "red" {
		t.Errorf("click on red in the right list: %v", a.cfg.Theme)
	}
	// D in the color list: the colors of the look.
	ta.key("d")
	if a.cfg.Theme["link_fg"] != "" || a.cfg.Theme["link_bg"] != "" || !sameColor(a.th.Link.GetForeground(), NewTheme("modern", config.General{}, nil).Link.GetForeground()) {
		t.Fatalf("D: %v", a.cfg.Theme)
	}
	ta.key("<")
	// D in the list of things.
	s.sel = itemIndex(t, "select")
	ta.key("d")
	if len(a.cfg.Theme) != 0 {
		t.Fatalf("D in the list: %v", a.cfg.Theme)
	}
	// R asks, and N keeps the colors.
	a.setColor("title_fg", "red")
	a.setColor("quote1_fg", "12")
	ta.key("r")
	if a.prompt == nil || !strings.Contains(a.prompt.Label, "Set all colors back") {
		t.Fatalf("R: prompt %+v", a.prompt)
	}
	ta.key("n")
	if len(a.cfg.Theme) != 2 {
		t.Fatalf("R, N: %v", a.cfg.Theme)
	}
	ta.key("r")
	ta.key("y")
	if len(a.cfg.Theme) != 0 || !sameColor(a.th.Title.GetForeground(), NewTheme("modern", config.General{}, nil).Title.GetForeground()) {
		t.Fatalf("R, Y: %v", a.cfg.Theme)
	}
	if saved, _ := config.Load(""); len(saved.Theme) != 0 {
		t.Fatalf("config file after R: %v", saved.Theme)
	}
	ta.key("r")
	if a.prompt != nil || !strings.Contains(a.status, "All colors are the colors of the look") {
		t.Errorf("R with nothing set: %q", a.status)
	}
	ta.key("e")
	if _, ok := a.top().(*SetupScreen); !ok {
		t.Errorf("E: %T", a.top())
	}
}

// TestKolorLook: the first line is the look (Return or L changes it); a
// look without colors says so.
func TestKolorLook(t *testing.T) {
	ta, s := kolorApp(t, "ui = \"modern\"")
	a := ta.a
	if s.sel != 0 || !strings.Contains(ta.body(), "> Look") || !strings.Contains(ta.body(), "modern, emoji") || !strings.Contains(ta.body(), "modern, alpine, vt: Return or L changes it") {
		t.Fatalf("the first line is not the look:\n%s", ta.body())
	}
	ta.key("enter")
	if a.prompt == nil || a.prompt.Label != "Look:" {
		t.Fatalf("Return on the look: prompt %+v", a.prompt)
	}
	ta.key("ctrl+c")
	if a.prompt != nil || a.th.Name != "modern" {
		t.Fatalf("^C in the look question: %s", a.th.Name)
	}
	ta.key("l")
	if a.prompt == nil || a.prompt.Label != "Look:" {
		t.Fatalf("L: prompt %+v", a.prompt)
	}
	ta.key("a")
	if a.th.Name != "alpine" || a.cfg.General.UI != "alpine" || a.top().Info(a) != "Look: alpine" {
		t.Fatalf("look: %s", a.th.Name)
	}
	if !strings.Contains(ta.body(), "The alpine look has no colors. L changes the look") {
		t.Errorf("screen:\n%s", ta.body())
	}
	if !strings.Contains(ta.body(), "alpine, no emoji") {
		t.Errorf("the look line:\n%s", ta.body())
	}
	ta.key("down")
	ta.key("enter")
	if _, ok := a.top().(*ColorPicker); ok || !a.statusErr || !strings.Contains(a.status, "has no colors") {
		t.Fatalf("Return in the alpine look: %T %q", a.top(), a.status)
	}
	// Colors that are set stay in the config, for the modern look.
	a.setColor("title_fg", "red")
	if out := a.th.Title.Render("x"); strings.Contains(out, "31m") {
		t.Errorf("the alpine look shows a color: %q", out)
	}
	ta.key("l")
	ta.key("m")
	if a.th.Name != "modern" || !sameColor(a.th.Title.GetForeground(), lipgloss.Color("1")) {
		t.Fatalf("back in the modern look: %s %v", a.th.Name, a.th.Title.GetForeground())
	}
	// D on the look line: the look comes from the terminal again.
	s.sel = 0
	ta.key("d")
	if a.cfg.General.UI != "auto" || !strings.Contains(a.status, "Look: auto") {
		t.Fatalf("D on the look: %q %q", a.cfg.General.UI, a.status)
	}
	if saved, _ := config.Load(""); saved.General.UI != "auto" {
		t.Errorf("config file: ui = %q", saved.General.UI)
	}
}

// TestKolorOneList: a thing with no background of its own has one list.
func TestKolorOneList(t *testing.T) {
	ta, s := kolorApp(t, "ui = \"modern\"")
	a := ta.a
	s.sel = itemIndex(t, "title_info")
	ta.key("enter")
	p := a.top().(*ColorPicker)
	if strings.Contains(ta.body(), "Background") {
		t.Errorf("two lists:\n%s", ta.body())
	}
	ta.key("tab")
	if p.col != 0 {
		t.Error("Tab went to a list that is not there")
	}
	ta.key("down")
	ta.key("enter")
	if a.cfg.Theme["title_info_fg"] != "default" || len(a.cfg.Theme) != 1 {
		t.Errorf("theme: %v", a.cfg.Theme)
	}
}

// TestKolorView: both screens at every size, with every key.
func TestKolorView(t *testing.T) {
	ta, s := kolorApp(t, "ui = \"modern\"")
	a := ta.a
	check := func(what string) {
		t.Helper()
		v := a.View()
		lines := strings.Split(v.Content, "\n")
		if len(lines) > a.h {
			t.Fatalf("%s: %d lines on a screen of %d", what, len(lines), a.h)
		}
		for _, l := range lines {
			if w := ansi.StringWidth(l); w > a.w {
				t.Fatalf("%s: a line of %d columns on a screen of %d: %q", what, w, a.w, ansi.Strip(l))
			}
		}
	}
	for _, size := range [][2]int{{100, 36}, {80, 24}, {60, 12}, {40, 10}, {20, 8}, {200, 50}, {30, 5}} {
		ta.msg(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		for _, k := range []string{"home", "down", "n", "j", "space", "end", "-", "up", "p", "k", "home"} {
			ta.key(k)
			check(fmt.Sprintf("list %v %s", size, k))
		}
		if s.sel != 0 {
			t.Fatalf("%v: the cursor is at %d", size, s.sel)
		}
		ta.key("end")
		check(fmt.Sprintf("list %v end", size)) // the list scrolls when it is drawn
		if s.sel != len(ColorItems) || s.top+s.h <= s.sel {
			t.Fatalf("%v: End: cursor %d, top %d, rows %d", size, s.sel, s.top, s.h)
		}
		ta.key("enter")
		p := a.top().(*ColorPicker)
		for _, k := range []string{"down", "end", "tab", "end", "up", "home", "right", "left", "n", "p"} {
			ta.key(k)
			check(fmt.Sprintf("colors %v %s", size, k))
		}
		ta.run(p.Mouse(a, MouseEvent{Kind: MouseWheelDown}))
		ta.run(p.Mouse(a, MouseEvent{Kind: MouseWheelUp}))
		ta.key("e")
		ta.run(s.Mouse(a, MouseEvent{Kind: MouseWheelUp}))
		ta.run(s.Mouse(a, MouseEvent{Kind: MouseWheelDown}))
	}
	// A click selects a line, a second click opens it.
	ta.msg(tea.WindowSizeMsg{Width: 100, Height: 36})
	ta.key("home")
	a.View()
	for row, i := range s.rows {
		if i == itemIndex(t, "link") {
			ta.run(s.Mouse(a, MouseEvent{Y: row, Kind: MouseClick}))
			if s.sel != i {
				t.Fatalf("click: cursor at %d", s.sel)
			}
			ta.run(s.Mouse(a, MouseEvent{Y: row, Kind: MouseClick}))
		}
	}
	if p, ok := a.top().(*ColorPicker); !ok || p.item.Key != "link" {
		t.Fatalf("two clicks on Links: %T", a.top())
	}
	if !strings.Contains(a.top().Help(), "HELP FOR SETUP KOLOR") || !strings.Contains(helpSetup, "Kolor") {
		t.Error("no help")
	}
}

// TestKolorOnScreen: a color that is set shows where the thing is.
func TestKolorOnScreen(t *testing.T) {
	ta := newTestApp(t, "ui = \"modern\"")
	a := ta.a
	a.setColor("title_bg", "#aa5500")
	a.setColor("title_fg", "#00ff00")
	title := strings.Split(a.View().Content, "\n")[0]
	if !strings.Contains(title, "48;2;170;85;0") || !strings.Contains(title, "38;2;0;255;0") {
		t.Errorf("the title bar: %q", title)
	}
	a.setColor("select_bg", "#010203")
	if out := a.View().Content; !strings.Contains(out, "48;2;1;2;3") {
		t.Error("the selected line of the index does not have the color")
	}
}

// TestDividerColors: the line between the index and the preview looks as
// the title bar, follows the title's colors, and takes colors of its own.
func TestDividerColors(t *testing.T) {
	same := func(a, b lipgloss.Style) bool {
		return sameColor(a.GetForeground(), b.GetForeground()) && sameColor(a.GetBackground(), b.GetBackground()) && a.GetBold() == b.GetBold() && a.GetReverse() == b.GetReverse()
	}
	for _, mode := range []string{"modern", "alpine", "vt"} {
		th := NewTheme(mode, config.General{}, nil)
		if !same(th.Divider, th.Title) {
			t.Errorf("%s: the divider is not as the title bar", mode)
		}
	}
	th := NewTheme("modern", config.General{}, config.ThemeOverride{"title_fg": "red", "title_bg": "#101010"})
	if !same(th.Divider, th.Title) || !sameColor(th.Divider.GetBackground(), lipgloss.Color("#101010")) {
		t.Error("the divider did not follow the colors of the title bar")
	}
	th = NewTheme("modern", config.General{}, config.ThemeOverride{"title_bg": "#101010", "divider_bg": "green", "divider_fg": "0"})
	if !sameColor(th.Divider.GetBackground(), lipgloss.Color("2")) || !sameColor(th.Divider.GetForeground(), lipgloss.Color("0")) ||
		!sameColor(th.Title.GetBackground(), lipgloss.Color("#101010")) {
		t.Errorf("the divider's own colors: %v on %v", th.Divider.GetForeground(), th.Divider.GetBackground())
	}
	// On the screen: a bar over the whole width, in these colors.
	ta := newTestAppWith(t, "ui = \"modern\"\npreview = true", "type = \"demo\"\nemail = \"you@neopine.example\"\n", 5*time.Second)
	a := ta.a
	s := a.top().(*IndexScreen)
	a.setColor("divider_bg", "#0a0b0c")
	a.View()
	lines := s.View(a, a.w, a.h-4)
	bar := lines[s.lay.py-1]
	if !strings.Contains(bar, "48;2;10;11;12") || ansi.StringWidth(bar) != a.w {
		t.Errorf("the divider on the screen: %q (%d columns of %d)", bar, ansi.StringWidth(bar), a.w)
	}
	if strings.Contains(ansi.Strip(bar), "──") {
		t.Errorf("the divider is a thin line: %q", ansi.Strip(bar))
	}
	// Kolor lists it.
	if i := itemIndex(t, "divider"); ColorItems[i-1].Label != "Preview: bar above text" {
		t.Errorf("label: %q", ColorItems[i-1].Label)
	}
}

// TestLookColors: every color the modern look has can be chosen in the
// picker by a name, so a thing can get the color that another thing has
// (the status line is orange, and the list of the 16 colors of the
// terminal has no orange).
func TestLookColors(t *testing.T) {
	names := map[string]bool{}
	byHex := map[string]string{}
	for _, c := range lookColors {
		if names[c.name] || byHex[c.hex] != "" || c.where == "" || strings.ContainsAny(c.name, " _") || c.name != strings.ToLower(c.name) {
			t.Fatalf("look color %+v", c)
		}
		names[c.name], byHex[c.hex] = true, c.name
		got, ok := ParseColor(c.name)
		if !ok || !sameColor(got, lipgloss.Color(c.hex)) {
			t.Errorf("ParseColor(%q) = %v, %v", c.name, got, ok)
		}
		if _, ok := ParseColor(strings.ToUpper(c.name)); !ok {
			t.Errorf("ParseColor does not take %q in capital letters", c.name)
		}
	}
	for _, n := range colorNames {
		if names[n] {
			t.Errorf("%q is a color of the terminal and of the look", n)
		}
	}
	// Each color of each thing of the modern look has a name.
	th := NewTheme("modern", config.General{}, nil)
	named := func(c color.Color) bool {
		if c == nil {
			return true
		}
		if _, none := c.(lipgloss.NoColor); none {
			return true
		}
		for _, lc := range lookColors {
			if sameColor(c, lipgloss.Color(lc.hex)) {
				return true
			}
		}
		return false
	}
	for _, it := range ColorItems {
		st := it.Style(th)
		if !named(st.GetForeground()) {
			t.Errorf("%s: the text color %v of the look has no name", it.Key, st.GetForeground())
		}
		if !named(st.GetBackground()) {
			t.Errorf("%s: the background %v of the look has no name", it.Key, st.GetBackground())
		}
	}
	// The picker lists all of them, with a color to show, and the color
	// goes into the config by its name.
	choices := colorChoices()
	listed := map[string]bool{}
	for _, c := range choices {
		listed[c.value] = true
	}
	for _, c := range lookColors {
		if !listed[c.name] {
			t.Errorf("the picker has no line for %q", c.name)
		}
	}
	for _, n := range colorNames {
		if !listed[n] {
			t.Errorf("the picker has no line for %q", n)
		}
	}
}

// TestPickLookColor: the selected line gets the orange of the status
// line, by its name; a config that has the number of that color shows
// the same line of the picker.
func TestPickLookColor(t *testing.T) {
	ta := newTestApp(t, "")
	a := ta.a
	var item ColorItem
	for _, it := range ColorItems {
		if it.Key == "select" {
			item = it
		}
	}
	p := newColorPicker(a, item)
	a.Push(p)
	orange := -1
	for i, c := range p.choices {
		if c.value == "orange" {
			orange = i
		}
	}
	if orange < 0 {
		t.Fatal("no orange in the picker")
	}
	ta.key("tab") // the background
	for p.sel[1] < orange {
		ta.key("down")
	}
	ta.key("enter")
	if got := a.cfg.Theme["select_bg"]; got != "orange" {
		t.Fatalf("select_bg = %q", got)
	}
	want, _ := ParseColor("orange")
	if !sameColor(a.th.Selected.GetBackground(), want) || !sameColor(a.th.Status.GetBackground(), want) {
		t.Fatalf("the selected line has the background %v, the status line %v", a.th.Selected.GetBackground(), a.th.Status.GetBackground())
	}
	view := ansi.Strip(strings.Join(p.View(a, 100, 40), "\n"))
	if !strings.Contains(view, "orange: status, flagged") || !strings.Contains(view, "(*)") {
		t.Fatalf("the picker:\n%s", view)
	}
	a.cfg.Theme["select_bg"] = "#E0AF68"
	if got := p.current(a, 1); got != orange {
		t.Fatalf("the number of the color is line %d of the picker, want %d", got, orange)
	}
}

// TestFlaggedLine: the flagged color is for the line of a flagged
// message, as Kolor shows it: the name and the subject, not only the
// star. New and flagged mail keeps what the new style adds.
func TestFlaggedLine(t *testing.T) {
	ta := newTestApp(t, "ui = \"modern\"")
	a := ta.a
	a.setColor("flagged_fg", "#0a0b0c")
	f := a.folder
	uid := ta.subjectAt("COBOL code review")
	f.SetFlag(uid, mail.FlagFlagged, true)
	f.SetFlag(uid, mail.FlagSeen, true)
	i := f.indexOf(uid)
	e := f.envs[uid]
	color := "38;2;10;11;12"
	// in: the text is drawn in the flagged color.
	in := func(where, line, text string) {
		t.Helper()
		at := strings.Index(line, text)
		if at < 0 {
			t.Fatalf("%s: no %q in %q", where, text, line)
		}
		start := strings.LastIndex(line[:at], "\x1b[")
		if start < 0 || !strings.Contains(line[start:at], color) {
			t.Errorf("%s: %q is not in the flagged color: %q", where, text, line)
		}
	}
	line := indexLine(a, f, i, 100, nil)
	in("index", line, e.Subject)
	in("index", line, e.From[0].Name)
	two := strings.Join(indexLines2(a, f, i, 60, nil), "\n")
	in("two-line index", two, e.Subject)
	in("two-line index", two, e.From[0].Name)
	hit := searchHit{acct: ta.ac, folder: f.name, env: e}
	s := &SearchScreen{}
	in("search", s.line(a, hit, false, 100, 10, 20, false), e.Subject)

	// Deleted wins over flagged; new and flagged is bold.
	th := NewTheme("modern", config.General{}, config.ThemeOverride{"flagged_fg": "red"})
	th.Flagged = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	st := lineStyle(th, mail.Flags{mail.FlagFlagged: true, mail.FlagSeen: true})
	if !sameColor(st.GetForeground(), lipgloss.Color("1")) || st.GetBold() {
		t.Errorf("flagged: %v, bold %v", st.GetForeground(), st.GetBold())
	}
	st = lineStyle(th, mail.Flags{mail.FlagFlagged: true})
	if !sameColor(st.GetForeground(), lipgloss.Color("1")) || !st.GetBold() {
		t.Errorf("new and flagged: %v, bold %v", st.GetForeground(), st.GetBold())
	}
	st = lineStyle(th, mail.Flags{mail.FlagFlagged: true, mail.FlagSeen: true, mail.FlagDeleted: true})
	if !sameColor(st.GetForeground(), th.Deleted.GetForeground()) {
		t.Errorf("deleted and flagged: %v", st.GetForeground())
	}
}
