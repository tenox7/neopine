package term

import (
	"bytes"
	"testing"
)

func TestVTWriter(t *testing.T) {
	var out bytes.Buffer
	v := NewVTWriter(&out)
	in := "\x1b]0;title\x07\x1b[?1049h\x1b[?25l\x1b[1;38;2;1;2;3m┌─┐\x1b[22mé漢\x1b[7mok\x1b[27m\x1b[3b\x1b]8;;http://x\x1b\\link\x1b]8;;\x1b\\"
	v.Write([]byte(in))
	want := "\x1b[?25l\x1b[0;1m\x0elqk\x1b[0m\x0fe??\x1b[0;7mok\x1b[0mlink"
	if got := out.String(); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestToASCII(t *testing.T) {
	for in, want := range map[string]string{
		"Zażółć gęślą jaźń": "Zazolc gesla jazn",
		"“quote” — dash…":   `"quote" - dash.`,
		"emoji 🚀!":          "emoji ??!",
		"│box│":             "│box│",
	} {
		if got := ToASCII(in, true); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
	if got := ToASCII("┌─┐", false); got != "+-+" {
		t.Errorf("boxes off: %q", got)
	}
}
