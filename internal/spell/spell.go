// Package spell finds the misspelled words of a text with a spell
// checker program: aspell, or hunspell. NeoPine has no word lists of its
// own.
//
// The program is asked for a list ("aspell list", "hunspell -l"): it
// reads the text and writes each word it does not know on a line. That
// is all the composer needs to mark the words, and it is much faster
// than the pipe protocol of ispell, which also makes suggestions.
package spell

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxText is how many bytes of text one call gives to the checker.
	// What is after that is not checked.
	MaxText = 1 << 20
	// MaxWord is the longest word, in characters. A longer run of
	// letters is not a word (a key, a hash, a line of a drawing).
	MaxWord = 64

	maxOutput = 2 * MaxText // the checker writes no more than it reads
	maxError  = 200         // characters of an error text of the checker
)

// Checker is a spell checker program and the arguments that make it
// list the misspelled words of its input.
type Checker struct {
	Path string
	Args []string
}

// programs are the checkers NeoPine knows, the best first.
var programs = []struct {
	name string
	args func(lang string) []string
}{
	{"aspell", func(lang string) []string {
		args := []string{"--encoding=utf-8"}
		if lang != "" {
			args = append(args, "--lang="+lang)
		}
		return append(args, "list")
	}},
	{"hunspell", func(lang string) []string {
		args := []string{"-i", "utf-8"}
		if lang != "" {
			args = append(args, "-d", lang)
		}
		return append(args, "-l")
	}},
}

// Find looks for a spell checker in PATH. lang is the dictionary, as
// "en_US" or "pl"; "" = the checker chooses (from the locale). nil with
// no error: this computer has no checker.
func Find(lang string) (*Checker, error) {
	if !validLang(lang) {
		return nil, fmt.Errorf("%q is not the name of a dictionary (as en_US)", lang)
	}
	for _, p := range programs {
		if path, err := exec.LookPath(p.name); err == nil {
			return &Checker{Path: path, Args: p.args(lang)}, nil
		}
	}
	return nil, nil
}

// validLang: the name goes into the arguments of a program, so it has
// only the characters such names have, and is no option.
func validLang(lang string) bool {
	if len(lang) > 32 || strings.HasPrefix(lang, "-") {
		return false
	}
	for _, r := range lang {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.', r == '@':
		default:
			return false
		}
	}
	return true
}

// Bad gives the words of the text that the checker does not know, each
// once, in the order it found them.
func (c *Checker) Bad(ctx context.Context, text string) ([]string, error) {
	if len(text) > MaxText {
		text = text[:MaxText]
		if i := strings.LastIndexByte(text, '\n'); i >= 0 {
			text = text[:i+1] // no word cut in two
		}
	}
	cmd := exec.CommandContext(ctx, c.Path, c.Args...)
	cmd.Stdin = strings.NewReader(text)
	out, errText := &capped{max: maxOutput}, &capped{max: 4096}
	cmd.Stdout, cmd.Stderr = out, errText
	cmd.WaitDelay = 2 * time.Second
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return nil, errors.New("the spell checker did not answer in time")
		}
		if line := firstLine(errText.buf.String()); line != "" {
			return nil, errors.New(line)
		}
		return nil, err
	}
	var words []string
	seen := map[string]bool{}
	for _, w := range strings.Split(out.buf.String(), "\n") {
		w = strings.TrimSpace(w)
		if w == "" || seen[w] || !utf8.ValidString(w) || utf8.RuneCountInString(w) > MaxWord {
			continue
		}
		seen[w] = true
		words = append(words, w)
	}
	return words, nil
}

// capped keeps the first max bytes written to it and takes the rest
// without an error, so the program can end.
type capped struct {
	buf bytes.Buffer
	max int
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room > 0 {
		c.buf.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// firstLine gives the first line of an error text of the checker, safe
// to show: no control characters, not long.
func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "Error:"))
	var b strings.Builder
	n := 0
	for _, r := range s {
		if n == maxError {
			break
		}
		if r == utf8.RuneError || unicode.IsControl(r) || !unicode.IsPrint(r) {
			r = ' '
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

// Span is a word of a line: its characters are line[Start:End].
type Span struct{ Start, End int }

// Words gives the words of a line: runs of letters, also with an
// apostrophe between two letters ("doesn't"). Digits and all other
// characters end a word, as they do for the checkers.
func Words(line []rune) []Span {
	var out []Span
	for i := 0; i < len(line); {
		if !unicode.IsLetter(line[i]) {
			i++
			continue
		}
		j := i + 1
		for j < len(line) {
			r := line[j]
			if unicode.IsLetter(r) || unicode.IsMark(r) {
				j++
				continue
			}
			if (r == '\'' || r == '’') && j+1 < len(line) && unicode.IsLetter(line[j+1]) {
				j++
				continue
			}
			break
		}
		if j-i <= MaxWord {
			out = append(out, Span{i, j})
		}
		i = j
	}
	return out
}
