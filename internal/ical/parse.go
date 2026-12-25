// Package ical reads the calendar data of an invitation (iCalendar, RFC
// 5545, sent by mail as RFC 6047 says) and writes the answer to it (a
// REPLY, RFC 5546). It reads only what a mail program shows: the events,
// their times and the people. The data comes from mail: every size is
// limited, and broken data gives an error, never a crash.
package ical

import (
	"bytes"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"
)

// Limits against hostile data. A real invitation is a few KB.
const (
	MaxSize       = 1 << 20 // bytes
	maxLines      = 20000
	maxComponents = 2000
	maxDepth      = 8
	maxProps      = 500 // in one component
	maxParams     = 50  // in one property
)

var errTooBig = errors.New("calendar data too big")

// Prop is a property: NAME;PARAM=VALUE:VALUE. Names are upper case.
type Prop struct {
	Name   string
	Params map[string]string // names upper case; a list stays as written ("a,b")
	Value  string            // as written: Text unescapes it
}

// Text returns the value as text (RFC 5545 3.3.11: \n \, \; \\).
func (p *Prop) Text() string {
	if p == nil {
		return ""
	}
	return unescape(p.Value)
}

// Component is BEGIN:NAME ... END:NAME.
type Component struct {
	Name  string
	Props []*Prop
	Subs  []*Component
}

// Prop returns the first property with the name, or nil.
func (c *Component) Prop(name string) *Prop {
	for _, p := range c.Props {
		if p.Name == name {
			return p
		}
	}
	return nil
}

// All returns every property with the name.
func (c *Component) All(name string) []*Prop {
	var out []*Prop
	for _, p := range c.Props {
		if p.Name == name {
			out = append(out, p)
		}
	}
	return out
}

// Parse reads calendar data: the first VCALENDAR in it.
func Parse(data []byte) (*Component, error) {
	if len(data) > MaxSize {
		return nil, errTooBig
	}
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(data) {
		data = []byte(strings.ToValidUTF8(string(data), string(utf8.RuneError)))
	}
	lines := unfold(string(data))
	if len(lines) > maxLines {
		return nil, errTooBig
	}
	var stack []*Component
	var root *Component
	count := 0
	for _, l := range lines {
		if strings.TrimSpace(l) == "" {
			continue
		}
		p, ok := parseLine(l)
		if !ok {
			continue // a broken line: the rest can still be read
		}
		switch p.Name {
		case "BEGIN":
			if count++; count > maxComponents || len(stack) >= maxDepth {
				return nil, errTooBig
			}
			c := &Component{Name: strings.ToUpper(strings.TrimSpace(p.Value))}
			if len(stack) > 0 {
				top := stack[len(stack)-1]
				top.Subs = append(top.Subs, c)
			} else if c.Name != "VCALENDAR" {
				return nil, errors.New("not calendar data: no VCALENDAR")
			}
			stack = append(stack, c)
		case "END":
			if len(stack) == 0 {
				continue
			}
			name := strings.ToUpper(strings.TrimSpace(p.Value))
			// END closes its BEGIN; a missing END inside is forgiven.
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i].Name == name {
					if i == 0 {
						root = stack[0]
					}
					stack = stack[:i]
					break
				}
			}
			if root != nil {
				return root, nil
			}
		default:
			if len(stack) == 0 {
				continue
			}
			top := stack[len(stack)-1]
			if len(top.Props) >= maxProps {
				return nil, errTooBig
			}
			top.Props = append(top.Props, p)
		}
	}
	if len(stack) > 0 {
		return stack[0], nil // no END:VCALENDAR: what was read
	}
	return nil, errors.New("not calendar data: no VCALENDAR")
}

// unfold joins the lines that go on (RFC 5545 3.1: a line end with a
// space or tab after it).
func unfold(s string) []string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if len(out) > 0 && (strings.HasPrefix(l, " ") || strings.HasPrefix(l, "\t")) {
			out[len(out)-1] += l[1:]
			continue
		}
		out = append(out, l)
	}
	return out
}

// parseLine reads NAME *(;PARAM=VALUE) :VALUE. A parameter value can be
// in quotes, with ; : and , in it.
func parseLine(l string) (*Prop, bool) {
	i := strings.IndexAny(l, ";:")
	if i <= 0 {
		return nil, false
	}
	p := &Prop{Name: strings.ToUpper(strings.TrimSpace(l[:i]))}
	rest := l[i:]
	for strings.HasPrefix(rest, ";") {
		rest = rest[1:]
		eq := strings.IndexByte(rest, '=')
		if eq < 0 {
			return nil, false
		}
		name := strings.ToUpper(strings.TrimSpace(rest[:eq]))
		rest = rest[eq+1:]
		var val strings.Builder
		for len(rest) > 0 && rest[0] != ';' && rest[0] != ':' {
			if rest[0] == '"' {
				end := strings.IndexByte(rest[1:], '"')
				if end < 0 {
					return nil, false
				}
				val.WriteString(rest[1 : end+1])
				rest = rest[end+2:]
				continue
			}
			j := strings.IndexAny(rest, `;:"`)
			if j < 0 {
				j = len(rest)
			}
			val.WriteString(rest[:j])
			rest = rest[j:]
		}
		if p.Params == nil {
			p.Params = map[string]string{}
		}
		if len(p.Params) >= maxParams {
			return nil, false
		}
		p.Params[name] = val.String()
	}
	if !strings.HasPrefix(rest, ":") {
		return nil, false
	}
	p.Value = rest[1:]
	return p, true
}

func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		i++
		switch s[i] {
		case 'n', 'N':
			b.WriteByte('\n')
		default:
			b.WriteByte(s[i]) // \\ \, \; and others: the character
		}
	}
	return b.String()
}

// fold writes one content line, folded at 75 bytes, never inside a
// character (RFC 5545 3.1).
func fold(b *strings.Builder, line string) {
	first := true
	for len(line) > 0 {
		n := 75
		if !first {
			n = 74 // the space that starts the line counts
			b.WriteString(" ")
		}
		if n >= len(line) {
			b.WriteString(line)
			break
		}
		for n > 1 && !utf8.RuneStart(line[n]) {
			n--
		}
		b.WriteString(line[:n])
		b.WriteString("\r\n")
		line = line[n:]
		first = false
	}
	b.WriteString("\r\n")
}

// writeProp writes a property with its parameters, in quotes when the
// value needs them.
func writeProp(b *strings.Builder, p *Prop, order ...string) {
	var s strings.Builder
	s.WriteString(p.Name)
	done := map[string]bool{}
	param := func(k string) {
		v, ok := p.Params[k]
		if !ok || done[k] {
			return
		}
		done[k] = true
		v = strings.Map(func(r rune) rune {
			if r == '"' || r < ' ' || r == 0x7f {
				return -1
			}
			return r
		}, v)
		if strings.ContainsAny(v, ";:,") {
			v = `"` + v + `"`
		}
		s.WriteString(";" + k + "=" + v)
	}
	for _, k := range order {
		param(k)
	}
	var rest []string
	for k := range p.Params {
		if !done[k] {
			rest = append(rest, k)
		}
	}
	slices.Sort(rest)
	for _, k := range rest {
		param(k)
	}
	s.WriteString(":")
	s.WriteString(strings.NewReplacer("\r", "", "\n", "").Replace(p.Value))
	fold(b, s.String())
}
