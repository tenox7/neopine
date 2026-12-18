package msg

import (
	"net/url"
	"regexp"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// HTML mail draws its main link as a button ("Sign in", "View order"): a
// link with a background and room around its text, or a link alone in a
// table cell that has the background. NeoPine shows such a link as a
// button too (the Button style). The test is only about the look: a link
// that fails it is a plain link, and works the same.

// isButton reports whether the mail draws the link a as a button.
func isButton(a *html.Node) bool {
	text := strings.Join(strings.Fields(textOf(a)), " ")
	if text == "" || len(text) > 60 {
		return false // a picture, or a paragraph
	}
	if strings.EqualFold(attr(a, "role"), "button") {
		return true
	}
	for _, c := range strings.Fields(strings.ToLower(attr(a, "class"))) {
		if strings.Contains(c, "button") || strings.Contains(c, "btn") {
			return true
		}
	}
	st := attr(a, "style")
	block := false
	switch cssProp(st, "display") {
	case "block", "inline-block":
		block = true
	}
	room := block || cssSet(st, "padding") || cssSet(st, "padding-top") || cssSet(st, "padding-left")
	if room && (cssColor(st, "background", false) || cssColor(st, "background-color", false) || cssBorder(st)) {
		return true
	}
	// The background is on the cell: a "bulletproof" button. The link
	// must be all the text there, and look like no plain link.
	if !room && cssProp(st, "text-decoration") != "none" {
		return false
	}
	for p, depth := a.Parent, 0; p != nil && p.Type == html.ElementNode && depth < 4; p, depth = p.Parent, depth+1 {
		switch p.DataAtom {
		case atom.Tr, atom.Table, atom.Tbody, atom.Body, atom.Html:
			return false
		}
		if strings.Join(strings.Fields(textOf(p)), " ") != text {
			return false
		}
		ps := attr(p, "style")
		if bg := strings.ToLower(strings.TrimSpace(attr(p, "bgcolor"))); (bg != "" && !paleColor(bg)) ||
			cssColor(ps, "background", true) || cssColor(ps, "background-color", true) {
			return true
		}
		if p.DataAtom == atom.Td || p.DataAtom == atom.Th {
			return false
		}
	}
	return false
}

// cssProp returns the value of a property in a style attribute, in lower
// case and without "!important"; "" when it is not set. The last one wins.
func cssProp(style, name string) string {
	val := ""
	for _, decl := range strings.Split(style, ";") {
		k, v, ok := strings.Cut(decl, ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), name) {
			continue
		}
		v = strings.ToLower(strings.TrimSpace(v))
		val = strings.TrimSpace(strings.TrimSuffix(v, "!important"))
	}
	return val
}

// cssSet reports a size that is set and is not zero.
func cssSet(style, name string) bool {
	v := cssProp(style, name)
	return v != "" && strings.Trim(v, "0 px%em.") != ""
}

// cssColor reports a background that shows. With solid, white and near
// white do not count: most cells of a page have one.
func cssColor(style, name string, solid bool) bool {
	v := cssProp(style, name)
	if v == "" {
		return false
	}
	for _, no := range []string{"transparent", "none", "inherit", "initial", "unset"} {
		if strings.HasPrefix(v, no) {
			return false
		}
	}
	return !solid || !paleColor(v)
}

// paleColor reports white and near white, as a page background has.
func paleColor(v string) bool {
	v = strings.ReplaceAll(strings.ToLower(strings.TrimSpace(v)), " ", "")
	switch v {
	case "white", "#fff", "#ffffff", "#fefefe", "#fdfdfd", "#fcfcfc", "#fafafa", "#f9f9f9", "#f8f8f8",
		"rgb(255,255,255)", "rgba(255,255,255,1)":
		return true
	}
	return false
}

// cssBorder reports a border that shows.
func cssBorder(style string) bool {
	v := cssProp(style, "border")
	if v == "" || strings.HasPrefix(v, "0") || strings.Contains(v, "none") || strings.Contains(v, "transparent") {
		return false
	}
	return true
}

// bareSiteRE is text that names a web site without "http" or "www".
var bareSiteRE = regexp.MustCompile(`(?i)^[a-z0-9-]+(\.[a-z0-9-]+)*\.(com|org|net|edu|gov|mil|int|info|biz|io|co|us|uk|de|fr|ca|au|jp|cn|ru|br|in|it|es|nl|ch|se|pl|at|be|dk|no|fi|ie|nz|app|dev|ai|me)(/\S*)?$`)

// otherSite checks a link whose text is itself a web address. When the
// link opens another site than the text names, it returns the host the
// link opens; else "". The text of a link is all the screen shows, so a
// mail must not show one site and open another without a note (phishing).
// A host under the same domain is the same site (www.x.com, mail.x.com).
func otherSite(text, href string) string {
	text = strings.TrimSpace(text)
	if text == "" || strings.ContainsAny(text, " \t\n") {
		return ""
	}
	shown := ""
	switch loc := linkRE.FindStringIndex(text); {
	case loc != nil && loc[0] == 0 && loc[1] >= len(strings.TrimRight(text, ".,;:!?)]}")):
		shown = linkURL(text)
	case bareSiteRE.MatchString(text):
		shown = "http://" + text
	default:
		return ""
	}
	su, err := url.Parse(shown)
	if err != nil || su.Hostname() == "" || (su.Scheme != "http" && su.Scheme != "https") {
		return ""
	}
	hu, err := url.Parse(href)
	if err != nil || hu.Hostname() == "" || (hu.Scheme != "http" && hu.Scheme != "https") {
		return ""
	}
	if siteOf(su.Hostname()) == siteOf(hu.Hostname()) {
		return ""
	}
	return cleanLine(strings.ToLower(hu.Hostname()))
}

// siteOf returns the domain a host belongs to: its last two names, or
// three when the second-last is a short public one (co.uk, com.au).
func siteOf(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	parts := strings.Split(host, ".")
	n := 2
	if len(parts) >= 3 && len(parts[len(parts)-1]) == 2 {
		switch parts[len(parts)-2] {
		case "co", "com", "org", "net", "ac", "gov", "edu", "or", "ne", "go":
			n = 3
		}
	}
	if len(parts) <= n {
		return host
	}
	return strings.Join(parts[len(parts)-n:], ".")
}
