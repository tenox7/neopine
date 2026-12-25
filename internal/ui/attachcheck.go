package ui

import (
	"strings"
	"unicode"

	"github.com/tenox7/neopine/internal/config"
)

// The attachment reminder: the text of a message says "attached" (or a
// word like it), but the message has no file. ^X asks first, and its
// default is n. Only the lines the user wrote count: not quoted text,
// not the signature, not a forwarded message (spellSkip).

// defaultAttachWords: a word of the text that begins with one of these.
// A phrase matches as words in a row.
var defaultAttachWords = []string{
	"attach", "enclosed", "enclosure", // attached, attachment, attaching
	"anhang", "angehängt", "anbei", // German
	"pièce jointe", "pièces jointes", "ci-joint", // French
	"adjunt", "anexo", "anexad", // Spanish, Portuguese
	"allegat",  // Italian
	"bijlage",  // Dutch
	"załącz",   // Polish: załącznik, w załączeniu
	"přílo",    // Czech: příloha, přiložen
	"вложени",  // Russian: вложение
	"прикрепл", // Russian: прикреплённый
}

// attachWords returns the words of the reminder, lower case.
func attachWords(c *config.Config) []string {
	list := c.General.AttachWords
	if len(list) == 0 {
		list = defaultAttachWords
	}
	var out []string
	for _, w := range list {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// attachWord returns the first word of the text that names an
// attachment, as the text has it; "" when there is none.
func attachWord(lines [][]rune, words []string) string {
	skip := spellSkip(lines)
	for i, l := range lines {
		if skip[i] {
			continue
		}
		if w := attachWordIn(l, words); w != "" {
			return w
		}
	}
	return ""
}

// attachWordIn looks in one line. A match begins a word of the line.
func attachWordIn(line []rune, words []string) string {
	lower := []rune(strings.ToLower(string(line)))
	if len(lower) != len(line) {
		lower = line // a letter whose lower case has another length: no case folding
	}
	for i := range lower {
		if i > 0 && isWordRune(lower[i-1]) {
			continue // not the start of a word
		}
		for _, w := range words {
			wr := []rune(w)
			if i+len(wr) > len(lower) || string(lower[i:i+len(wr)]) != w {
				continue
			}
			end := i + len(wr)
			for end < len(line) && isWordRune(line[end]) {
				end++
			}
			return string(line[i:end])
		}
	}
	return ""
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Mn, r)
}
