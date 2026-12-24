package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/tenox7/neopine/internal/msg"
)

// Prompt is a question on the status line, Pine style: either a choice of
// keys ("Expunge 3 messages? (y/n)") or a line of input ("Move to folder:").
type Prompt struct {
	Label   string
	Note    string    // shown above the prompt line, wrapped: an explanation before the question
	Input   *LineEdit // nil for a choice prompt
	Choices []Key     // for a choice prompt: the keys and their names
	Default string    // choice made by Enter
	Extra   []Key     // more keys shown in the key menu (handled by OnKey)
	// OnKey handles keys that are not editing keys (Tab completion, ^T).
	OnKey func(a *App, k string) (tea.Cmd, bool)
	// OnChange runs when the text of the input changed (a key, a paste).
	OnChange func(a *App, v string)
	// OnPaste gets a paste first; true: the prompt does nothing more
	// with it (a dropped file).
	OnPaste func(a *App, text string) (tea.Cmd, bool)
	// Done gets the answer: the input text or the choice's key; ok=false
	// when cancelled.
	Done func(a *App, value string, ok bool) tea.Cmd
}

// Ask shows a yes/no question. yes runs on Y.
func (a *App) Ask(question string, dflt string, yes func(a *App) tea.Cmd) {
	a.prompt = &Prompt{
		Label:   question,
		Choices: []Key{K("Y", "Yes"), K("N", "No")},
		Default: dflt,
		Done: func(a *App, v string, ok bool) tea.Cmd {
			if ok && v == "y" {
				return yes(a)
			}
			a.Status("Cancelled")
			return nil
		},
	}
}

// Input asks for a line of text.
func (a *App) Input(label, initial string, done func(a *App, v string) tea.Cmd) *Prompt {
	p := &Prompt{
		Label: label,
		Input: NewLineEdit(initial),
		Done: func(a *App, v string, ok bool) tea.Cmd {
			if !ok {
				a.Status("Cancelled")
				return nil
			}
			return done(a, v)
		},
	}
	a.prompt = p
	return p
}

// Choose asks for one of several keys.
func (a *App) Choose(question string, choices []Key, done func(a *App, k string) tea.Cmd) {
	a.prompt = &Prompt{
		Label:   question,
		Choices: choices,
		Done: func(a *App, v string, ok bool) tea.Cmd {
			if !ok {
				a.Status("Cancelled")
				return nil
			}
			return done(a, v)
		},
	}
}

// changed calls OnChange when the input has another text than before.
func (p *Prompt) changed(a *App, before string) {
	if p.OnChange == nil || p.Input == nil {
		return
	}
	if v := p.Input.Value(); v != before {
		p.OnChange(a, v)
	}
}

// keys is the key menu while the prompt is up.
func (p *Prompt) keys() []Key {
	var ks []Key
	if p.Input == nil {
		ks = append(ks, p.Choices...)
	} else {
		ks = append(ks, K("Ret", "Accept"))
	}
	ks = append(ks, p.Extra...)
	ks = append(ks, K("^C", "Cancel"))
	return ks
}

func (p *Prompt) handleKey(a *App, k string, m tea.KeyPressMsg) tea.Cmd {
	finish := func(v string, ok bool) tea.Cmd {
		a.prompt = nil
		return p.Done(a, v, ok)
	}
	switch k {
	case "ctrl+c", "ctrl+g", "esc":
		return finish("", false)
	}
	if p.OnKey != nil {
		if cmd, ok := p.OnKey(a, k); ok {
			return cmd
		}
	}
	if p.Input != nil {
		if k == "enter" {
			return finish(p.Input.Value(), true)
		}
		before := p.Input.Value()
		p.Input.HandleKey(m)
		p.changed(a, before)
		return nil
	}
	if k == "enter" && p.Default != "" {
		return finish(p.Default, true)
	}
	for _, c := range p.Choices {
		if c.bind() == k {
			return finish(k, true)
		}
	}
	return nil
}

// promptField is the least room a field needs after its label to stay on
// the label's line. The field scrolls, so it needs no more.
const promptField = 16

// render draws the prompt line and returns the cursor column (-1: none).
// A question wider than the screen wraps: above holds its first lines,
// which View draws over the body, just above the prompt line.
func (p *Prompt) render(th *Theme, w int) (above []string, line string, cur int) {
	label := th.T(p.Label)
	if p.Input == nil {
		var opts []string
		for _, c := range p.Choices {
			opts = append(opts, strings.ToLower(c.Label))
		}
		q := label
		if len(opts) > 0 && len(opts) <= 4 && !strings.Contains(label, "(") {
			q += " (" + strings.Join(opts, "/") + ")"
		}
		if p.Default != "" {
			q += " [" + p.Default + "]"
		}
		q += " "
		parts := wrapPrompt(q, w)
		last := parts[len(parts)-1]
		for _, l := range parts[:len(parts)-1] {
			above = append(above, th.Prompt.Render(msg.Pad(l, w)))
		}
		return above, th.Prompt.Render(last), msg.Width(last)
	}
	parts := wrapPrompt(label, w)
	label = parts[len(parts)-1]
	parts = parts[:len(parts)-1]
	if w-msg.Width(label)-1 < min(promptField, w/2) {
		// No room for the field after it: all of the label goes above.
		parts, label = append(parts, label), ""
	}
	for _, l := range parts {
		above = append(above, th.Prompt.Render(msg.Pad(l, w)))
	}
	lw := msg.Width(label)
	field, c := p.Input.Render(th, w-lw-1)
	line = label + field
	if pad := w - msg.Width(line); pad > 0 {
		line += strings.Repeat(" ", pad)
	}
	return above, th.Prompt.Render(line), lw + c
}

// wrapPrompt cuts a question into lines that fit the screen, one column
// kept free for the cursor. The last line keeps its trailing space.
func wrapPrompt(s string, w int) []string {
	if msg.Width(s) < w {
		return []string{s}
	}
	parts := msg.WrapLine(s, max(1, w-1))
	for i, l := range parts {
		parts[i] = msg.Truncate(l, max(1, w-1), "")
	}
	return parts
}
