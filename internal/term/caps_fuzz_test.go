package term

import (
	"strings"
	"testing"
)

// TestDetectTerm: TERM=vtnt or vtx crashed Detect (slice out of range);
// vte-256color (GNOME) was taken for a DEC VT, vt52 for a VT520.
func TestDetectTerm(t *testing.T) {
	for _, tc := range []struct {
		term  string
		vt    bool
		level int
	}{
		{"vtnt", false, 0}, {"vtx", false, 0}, {"vt", false, 0}, {"vte-256color", false, 0}, {"vte", false, 0},
		{"vt100", true, 1}, {"vt102", true, 1}, {"vt220", true, 2}, {"VT320", true, 3}, {"vt420", true, 4},
		{"vt520", true, 5}, {"vt525", true, 5}, {"vt220-8bit", true, 2}, {"vt100-am", true, 1},
		{"vt52", true, 0}, {"vt-utf8", false, 0}, {"dec-vt100", true, 0}, {"ansi", true, 0},
		{"xterm-256color", false, 0}, {"", false, 0},
	} {
		c := detect(func(k string) string {
			if k == "TERM" {
				return tc.term
			}
			return ""
		})
		if c.VT != tc.vt || c.VTLevel != tc.level {
			t.Errorf("TERM=%q: VT %v level %d, want %v %d", tc.term, c.VT, c.VTLevel, tc.vt, tc.level)
		}
	}
}

// FuzzDetect: any environment gives sane caps and no panic.
func FuzzDetect(f *testing.F) {
	for _, s := range []string{"vt100", "vtnt", "vt", "vte-256color", "xterm-kitty", "VT52", "vt9999", "wy50", "dec", ""} {
		f.Add(s, "iTerm.app", "en_US.UTF-8")
		f.Add(s, "", "pl_PL.ISO8859-2@euro")
	}
	f.Fuzz(func(t *testing.T, term, prog, lang string) {
		env := map[string]string{"TERM": term, "TERM_PROGRAM": prog, "LANG": lang}
		c := detect(func(k string) string { return env[k] })
		if c.VTLevel < 0 || c.VTLevel > 5 || (c.VTLevel > 0 && !c.VT) {
			t.Fatalf("TERM=%q: VT %v level %d", term, c.VT, c.VTLevel)
		}
		if c.Term != term || c.Program != prog {
			t.Fatalf("Term %q Program %q", c.Term, c.Program)
		}
	})
}

// FuzzParseReply: any answer to the probe gives a sane result.
func FuzzParseReply(f *testing.F) {
	for _, s := range []string{
		"\x1b[?62;4c", "\x1b[?1;2c", "\x1b[?6c", "\x1b[?65;1;4;6;9;15;22c", "\x1b[?c", "\x1b[?", "[?4",
		"\x1b_Gi=31;OK\x1b\\\x1b[?64;4c", "\x1b_Gi=31;ENOENT\x1b\\\x1b[?62c", "x\x1b[?1;2c\x1b[?63;4c",
		"\x1b[?62;;4;c", "\x1b[?99999999999999999999;4c", "\x1b[>1;2c",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, reply string) {
		var c Caps
		c.parseReply(reply)
		if c.VTLevel < 0 || c.VTLevel > 5 {
			t.Fatalf("%q: level %d", reply, c.VTLevel)
		}
		if strings.Contains(reply, "\x1b[?") && c.DA1 == "" {
			t.Fatalf("%q: DA1 %q", reply, c.DA1)
		}
		var d Caps
		d.parseDA1(reply)
		if d.DA1 != reply || d.VTLevel < 0 || d.VTLevel > 5 {
			t.Fatalf("parseDA1(%q) = %+v", reply, d)
		}
	})
}
