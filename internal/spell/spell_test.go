package spell

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode"
)

// The test program is its own spell checker: with NEOPINE_SPELL_FAKE set
// it does what a checker does and never runs a test.
func TestMain(m *testing.M) {
	if mode := os.Getenv("NEOPINE_SPELL_FAKE"); mode != "" {
		fake(mode)
		return
	}
	os.Exit(m.Run())
}

// fake lists the words that begin with x, as a checker lists the words
// it does not know.
func fake(mode string) {
	switch mode {
	case "fail":
		fmt.Fprintln(os.Stderr, "Error: No word lists can be found for the language \"xx\".\x1b[31m")
		fmt.Fprintln(os.Stderr, "a second line")
		os.Exit(1)
	case "silent":
		os.Exit(3)
	case "hang":
		time.Sleep(time.Minute)
		return
	case "flood":
		w := bufio.NewWriter(os.Stdout)
		for i := 0; i < 400000; i++ {
			fmt.Fprintf(w, "xword%d\n", i)
		}
		w.Flush()
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(nil, 4<<20)
	n := 0
	for sc.Scan() {
		n += len(sc.Bytes()) + 1
		for _, w := range strings.FieldsFunc(sc.Text(), func(r rune) bool { return !unicode.IsLetter(r) }) {
			if strings.HasPrefix(w, "x") {
				fmt.Println(w)
			}
		}
	}
	if mode == "count" {
		fmt.Printf("xbytes%d\n", n)
	}
}

func fakeChecker(t *testing.T, mode string) *Checker {
	t.Helper()
	t.Setenv("NEOPINE_SPELL_FAKE", mode)
	return &Checker{Path: os.Args[0]}
}

func TestBad(t *testing.T) {
	c := fakeChecker(t, "list")
	got, err := c.Bad(context.Background(), "the xfirst word\nand xsecond, xfirst again\n\nno more\n")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"xfirst", "xsecond"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, err := c.Bad(context.Background(), ""); err != nil || len(got) != 0 {
		t.Fatalf("no text: %q, %v", got, err)
	}
}

// TestBadErrors: a checker that fails gives its own first line, clean; a
// checker that does not answer is stopped.
func TestBadErrors(t *testing.T) {
	_, err := fakeChecker(t, "fail").Bad(context.Background(), "text\n")
	if err == nil || err.Error() != `No word lists can be found for the language "xx". [31m` {
		t.Fatalf("a checker that fails: %q", err)
	}
	if _, err := fakeChecker(t, "silent").Bad(context.Background(), "text\n"); err == nil {
		t.Fatal("a checker that fails with no text gave no error")
	}
	if _, err := (&Checker{Path: filepath.Join(t.TempDir(), "no-such-program")}).Bad(context.Background(), "text\n"); err == nil {
		t.Fatal("a program that is not there gave no error")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = fakeChecker(t, "hang").Bad(ctx, "text\n")
	if err == nil || !strings.Contains(err.Error(), "in time") {
		t.Fatalf("a checker that hangs: %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("the checker that hangs took %v", d)
	}
}

// TestBadLimits: a long text is cut at a line end, and a checker that
// writes without end does not fill the memory.
func TestBadLimits(t *testing.T) {
	line := strings.Repeat("a", 99) + "\n"
	text := strings.Repeat(line, MaxText/len(line)+50)
	got, err := fakeChecker(t, "count").Bad(context.Background(), text)
	if err != nil {
		t.Fatal(err)
	}
	want := fmt.Sprintf("xbytes%d", MaxText/len(line)*len(line))
	if len(got) != 1 || got[0] != want {
		t.Fatalf("the checker read %q, want %q", got, want)
	}
	got, err = fakeChecker(t, "flood").Bad(context.Background(), "text\n")
	if err != nil {
		t.Fatal(err)
	}
	if n := len(got); n == 0 || n >= 400000 {
		t.Fatalf("%d words of a checker that writes 400,000", n)
	}
}

func TestFind(t *testing.T) {
	if runtime.GOOS == "windows" || runtime.GOOS == "plan9" {
		t.Skip("the test makes shell scripts")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir)
	if c, err := Find(""); c != nil || err != nil {
		t.Fatalf("no checker in PATH: %+v, %v", c, err)
	}
	script := func(name string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	hun := script("hunspell")
	c, err := Find("pl_PL")
	if err != nil || c == nil || c.Path != hun || !reflect.DeepEqual(c.Args, []string{"-i", "utf-8", "-d", "pl_PL", "-l"}) {
		t.Fatalf("hunspell: %+v, %v", c, err)
	}
	asp := script("aspell")
	c, err = Find("")
	if err != nil || c == nil || c.Path != asp || !reflect.DeepEqual(c.Args, []string{"--encoding=utf-8", "list"}) {
		t.Fatalf("aspell: %+v, %v", c, err)
	}
	c, _ = Find("en_GB-ise")
	if c == nil || !reflect.DeepEqual(c.Args, []string{"--encoding=utf-8", "--lang=en_GB-ise", "list"}) {
		t.Fatalf("aspell with a dictionary: %+v", c)
	}
	for _, lang := range []string{"--conf=/etc/passwd", "en US", "en;rm", "pl\n", strings.Repeat("a", 33), "ęń"} {
		if c, err := Find(lang); c != nil || err == nil {
			t.Errorf("Find(%q) = %+v, %v", lang, c, err)
		}
	}
}

func TestWords(t *testing.T) {
	long := strings.Repeat("a", MaxWord)
	for _, c := range []struct {
		line string
		want []string
	}{
		{"", nil},
		{"   ", nil},
		{"The quick brwon fox.", []string{"The", "quick", "brwon", "fox"}},
		{"doesn't does'nt 'quoted' rock'n'roll", []string{"doesn't", "does'nt", "quoted", "rock'n'roll"}},
		{"it's' ''", []string{"it's"}},
		{"doesn’t", []string{"doesn’t"}},
		{"xyzzy123abc 42", []string{"xyzzy", "abc"}},
		{"see https://exmaple.com/pth", []string{"see", "https", "exmaple", "com", "pth"}},
		{"café naïve zażółć", []string{"café", "naïve", "zażółć"}},
		{"café x", []string{"café", "x"}},
		{"日本語 text", []string{"日本語", "text"}},
		{"snake_case-and-dash", []string{"snake", "case", "and", "dash"}},
		{long + " " + long + "b end", []string{long, "end"}},
	} {
		line := []rune(c.line)
		var got []string
		for _, sp := range Words(line) {
			got = append(got, string(line[sp.Start:sp.End]))
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%q: %q, want %q", c.line, got, c.want)
		}
	}
}

// FuzzWords: the words of any line are inside the line, in order, not
// empty, not too long, and they begin with a letter.
func FuzzWords(f *testing.F) {
	f.Add("The quick brwon fox doesn't")
	f.Add("a'b''c 'd é́ ’’x’y")
	f.Add("\x00\xff‍\U0001F600 z")
	f.Fuzz(func(t *testing.T, s string) {
		line := []rune(s)
		end := 0
		for _, sp := range Words(line) {
			if sp.Start < end || sp.End <= sp.Start || sp.End > len(line) || sp.End-sp.Start > MaxWord {
				t.Fatalf("%q: word %+v after %d", s, sp, end)
			}
			if !unicode.IsLetter(line[sp.Start]) {
				t.Fatalf("%q: the word %q does not begin with a letter", s, string(line[sp.Start:sp.End]))
			}
			end = sp.End
		}
	})
}

// TestAspell asks the real aspell, when the computer has one with an
// English dictionary. It does not read the word list of the user.
func TestAspell(t *testing.T) {
	path, err := exec.LookPath("aspell")
	if err != nil {
		t.Skip("no aspell")
	}
	c := &Checker{Path: path, Args: []string{"--home-dir=" + t.TempDir(), "--encoding=utf-8", "--lang=en_US", "list"}}
	text := "This sentence has a wrod that is wrong, and a wrod again.\n" +
		"It doesn't mind https://exmaple.example/pth or bob@exmaple.example.\n" +
		"Qzxvtk is not a word.\n"
	got, err := c.Bad(context.Background(), text)
	if err != nil {
		t.Skipf("aspell has no English dictionary: %v", err)
	}
	if want := []string{"wrod", "Qzxvtk"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("aspell found %q, want %q", got, want)
	}
}
