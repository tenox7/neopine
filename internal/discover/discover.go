// Package discover finds the IMAP and SMTP settings for an email address,
// in the same order Thunderbird does: known providers, the domain's own
// autoconfig file, the Thunderbird ISP database, the MX records, DNS SRV
// records (RFC 6186), and last a guess of common host names.
package discover

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/publicsuffix"
)

// Result is what was found. For a known provider Type names a config
// preset ("gmail", "outlook", "fastmail", "icloud") and the caller can
// use the preset; for others Type is "imap".
type Result struct {
	Type     string
	IMAP     string // host:port
	IMAPTLS  string // tls | starttls | none
	SMTP     string // host:port, "" when not found
	SMTPTLS  string
	Username string // "" means the email address
	Auth     string // password | oauth2
	Source   string // where the settings came from, for the UI
}

// Finder looks up settings. The zero value works; the fields let tests
// and callers replace the network.
type Finder struct {
	HTTP      *http.Client // nil = a client with a 10 s timeout
	LookupMX  func(ctx context.Context, name string) ([]*net.MX, error)
	LookupSRV func(ctx context.Context, service, proto, name string) (string, []*net.SRV, error)
	Dial      func(ctx context.Context, network, addr string) (net.Conn, error)
	ISPDB     string       // base URL, default DefaultISPDB
	Progress  func(string) // called before each step, may be nil

	// domainURLs gives the autoconfig URLs of a domain; tests replace it.
	domainURLs func(domain, email string) []string
}

// DefaultISPDB is the Thunderbird ISP database.
const DefaultISPDB = "https://autoconfig.thunderbird.net/v1.1/"

// ErrNotFound means no step found an IMAP server.
var ErrNotFound = errors.New("no mail server settings found")

const maxBody = 1 << 20

// Find returns the settings for email.
func (f *Finder) Find(ctx context.Context, email string) (*Result, error) {
	email = strings.TrimSpace(email)
	at := strings.LastIndex(email, "@")
	if at <= 0 || at == len(email)-1 {
		return nil, fmt.Errorf("%q is not an email address", email)
	}
	domain := strings.ToLower(strings.TrimSuffix(email[at+1:], "."))

	if r := known(domain); r != nil {
		return r, nil
	}
	if r := f.autoconfig(ctx, domain, email); r != nil {
		return r, nil
	}
	if r := f.ispdb(ctx, domain, email, "Thunderbird ISPDB"); r != nil {
		return r, nil
	}
	if r := f.mx(ctx, domain, email); r != nil {
		return r, nil
	}
	if r := f.srv(ctx, domain); r != nil {
		return r, nil
	}
	if r := f.guess(ctx, domain); r != nil {
		return r, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("%s: %w", domain, ErrNotFound)
}

func (f *Finder) progress(format string, args ...any) {
	if f.Progress != nil {
		f.Progress(fmt.Sprintf(format, args...))
	}
}

// --- 1. known providers ---

var presets = map[string]Result{
	"gmail":    {Type: "gmail", IMAP: "imap.gmail.com:993", IMAPTLS: "tls", SMTP: "smtp.gmail.com:587", SMTPTLS: "starttls", Auth: "oauth2"},
	"outlook":  {Type: "outlook", IMAP: "outlook.office365.com:993", IMAPTLS: "tls", SMTP: "smtp.office365.com:587", SMTPTLS: "starttls", Auth: "oauth2"},
	"fastmail": {Type: "fastmail", IMAP: "imap.fastmail.com:993", IMAPTLS: "tls", SMTP: "smtp.fastmail.com:465", SMTPTLS: "tls", Auth: "password"},
	"icloud":   {Type: "icloud", IMAP: "imap.mail.me.com:993", IMAPTLS: "tls", SMTP: "smtp.mail.me.com:587", SMTPTLS: "starttls", Auth: "password"},
}

var knownDomains = map[string]string{
	"gmail.com": "gmail", "googlemail.com": "gmail",
	"outlook.com": "outlook", "hotmail.com": "outlook", "live.com": "outlook", "msn.com": "outlook",
	"hotmail.co.uk": "outlook", "hotmail.fr": "outlook", "hotmail.de": "outlook", "hotmail.it": "outlook",
	"hotmail.es": "outlook", "live.co.uk": "outlook", "live.fr": "outlook", "live.de": "outlook",
	"outlook.fr": "outlook", "outlook.de": "outlook", "outlook.co.uk": "outlook",
	"fastmail.com": "fastmail", "fastmail.fm": "fastmail",
	"icloud.com": "icloud", "me.com": "icloud", "mac.com": "icloud",
}

func known(domain string) *Result {
	return preset(knownDomains[domain], "known provider")
}

func preset(kind, source string) *Result {
	p, ok := presets[kind]
	if !ok {
		return nil
	}
	p.Source = source
	return &p
}

// providerOf names the preset for a server host name, or "".
func providerOf(host string) string {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for suffix, kind := range map[string]string{
		"gmail.com": "gmail", "googlemail.com": "gmail", "google.com": "gmail",
		"office365.com": "outlook", "outlook.com": "outlook",
	} {
		if host == suffix || strings.HasSuffix(host, "."+suffix) {
			return kind
		}
	}
	return ""
}

// --- 2, 3. autoconfig files ---

func (f *Finder) urls(domain, email string) []string {
	if f.domainURLs != nil {
		return f.domainURLs(domain, email)
	}
	q := "?emailaddress=" + url.QueryEscape(email)
	return []string{
		"https://autoconfig." + domain + "/mail/config-v1.1.xml" + q,
		"https://" + domain + "/.well-known/autoconfig/mail/config-v1.1.xml",
		"http://autoconfig." + domain + "/mail/config-v1.1.xml" + q,
	}
}

func (f *Finder) autoconfig(ctx context.Context, domain, email string) *Result {
	f.progress("Asking %s for its mail settings", domain)
	for _, u := range f.urls(domain, email) {
		if r := f.fetchConfig(ctx, u, email); r != nil {
			r.Source = domain + " autoconfig"
			return r
		}
	}
	return nil
}

func (f *Finder) ispdb(ctx context.Context, domain, email, source string) *Result {
	base := f.ISPDB
	if base == "" {
		base = DefaultISPDB
	}
	f.progress("Looking up %s in the Thunderbird ISP database", domain)
	r := f.fetchConfig(ctx, base+domain, email)
	if r != nil {
		r.Source = source
	}
	return r
}

func (f *Finder) client() *http.Client {
	if f.HTTP != nil {
		return f.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// fetchConfig gets and parses one autoconfig file. Any failure is nil.
func (f *Finder) fetchConfig(ctx context.Context, u, email string) *Result {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil
	}
	resp, err := f.client().Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		return nil
	}
	return parseConfig(body, email)
}

type clientConfig struct {
	XMLName  xml.Name `xml:"clientConfig"`
	Provider struct {
		Incoming []server `xml:"incomingServer"`
		Outgoing []server `xml:"outgoingServer"`
	} `xml:"emailProvider"`
}

type server struct {
	Type     string   `xml:"type,attr"`
	Hostname string   `xml:"hostname"`
	Port     int      `xml:"port"`
	Socket   string   `xml:"socketType"`
	Username string   `xml:"username"`
	Auth     []string `xml:"authentication"`
}

// parseConfig reads a clientConfig (version 1.1) file.
func parseConfig(body []byte, email string) *Result {
	var c clientConfig
	if err := xml.Unmarshal(body, &c); err != nil {
		return nil
	}
	in := pick(c.Provider.Incoming, "imap")
	if in == nil {
		return nil
	}
	r := &Result{
		Type:     "imap",
		IMAP:     hostPort(in.Hostname, in.Port, 993),
		IMAPTLS:  socket(in.Socket),
		Username: expand(in.Username, email),
		Auth:     auth(in.Auth),
	}
	if out := pick(c.Provider.Outgoing, "smtp"); out != nil {
		r.SMTP = hostPort(out.Hostname, out.Port, 587)
		r.SMTPTLS = socket(out.Socket)
	}
	if kind := providerOf(in.Hostname); kind != "" {
		r.Type = kind
	}
	return r
}

// pick returns the first server of the type with TLS, else the first one.
func pick(list []server, typ string) *server {
	var first *server
	for i := range list {
		s := &list[i]
		if !strings.EqualFold(s.Type, typ) || strings.TrimSpace(s.Hostname) == "" {
			continue
		}
		if first == nil {
			first = s
		}
		if t := socket(s.Socket); t == "tls" || t == "starttls" {
			return s
		}
	}
	return first
}

func hostPort(host string, port, dflt int) string {
	if port <= 0 {
		port = dflt
	}
	return net.JoinHostPort(strings.TrimSpace(host), strconv.Itoa(port))
}

func socket(s string) string {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "SSL", "TLS":
		return "tls"
	case "STARTTLS":
		return "starttls"
	}
	return "none"
}

func auth(methods []string) string {
	for _, m := range methods {
		if strings.EqualFold(strings.TrimSpace(m), "OAuth2") {
			return "oauth2"
		}
	}
	return "password"
}

// expand fills the username template. The email address itself gives "",
// which is the account default.
func expand(tmpl, email string) string {
	at := strings.LastIndex(email, "@")
	u := strings.NewReplacer(
		"%EMAILADDRESS%", email,
		"%EMAILLOCALPART%", email[:at],
		"%EMAILDOMAIN%", email[at+1:],
	).Replace(strings.TrimSpace(tmpl))
	if u == email {
		return ""
	}
	return u
}

// --- 4. MX records ---

func (f *Finder) mx(ctx context.Context, domain, email string) *Result {
	lookup := f.LookupMX
	if lookup == nil {
		lookup = net.DefaultResolver.LookupMX
	}
	f.progress("Looking up the mail exchanger (MX) of %s", domain)
	recs, err := lookup(ctx, domain)
	if err != nil || len(recs) == 0 {
		return nil
	}
	best := recs[0]
	for _, r := range recs[1:] {
		if r.Pref < best.Pref {
			best = r
		}
	}
	host := strings.ToLower(strings.TrimSuffix(best.Host, "."))
	base, err := publicsuffix.EffectiveTLDPlusOne(host)
	if err != nil || base == domain {
		return nil
	}
	switch base {
	case "google.com", "googlemail.com":
		return preset("gmail", "MX → "+base)
	case "outlook.com":
		return preset("outlook", "MX → "+base)
	}
	if r := f.ispdb(ctx, base, email, "MX → "+base); r != nil {
		return r
	}
	f.progress("Asking %s for its mail settings", base)
	for _, u := range f.urls(base, email)[:1] {
		if r := f.fetchConfig(ctx, u, email); r != nil {
			r.Source = "MX → " + base
			return r
		}
	}
	return nil
}

// --- 5. DNS SRV (RFC 6186) ---

func (f *Finder) srv(ctx context.Context, domain string) *Result {
	lookup := f.LookupSRV
	if lookup == nil {
		lookup = net.DefaultResolver.LookupSRV
	}
	f.progress("Looking up DNS SRV records of %s", domain)
	find := func(tries [2]struct{ service, tls string }) (string, string) {
		for _, t := range tries {
			_, addrs, err := lookup(ctx, t.service, "tcp", domain)
			if err != nil {
				continue
			}
			for _, a := range addrs {
				target := strings.TrimSuffix(a.Target, ".")
				if target == "" || a.Port == 0 { // "." means no service
					continue
				}
				return net.JoinHostPort(target, strconv.Itoa(int(a.Port))), t.tls
			}
		}
		return "", ""
	}
	imap, imapTLS := find([2]struct{ service, tls string }{{"imaps", "tls"}, {"imap", "starttls"}})
	if imap == "" {
		return nil
	}
	smtp, smtpTLS := find([2]struct{ service, tls string }{{"submissions", "tls"}, {"submission", "starttls"}})
	r := &Result{Type: "imap", IMAP: imap, IMAPTLS: imapTLS, SMTP: smtp, SMTPTLS: smtpTLS, Auth: "password", Source: "DNS SRV (RFC 6186)"}
	if h, _, _ := net.SplitHostPort(imap); providerOf(h) != "" {
		r.Type = providerOf(h)
	}
	return r
}

// --- 6. guess ---

type candidate struct{ addr, tls string }

func (f *Finder) guess(ctx context.Context, domain string) *Result {
	f.progress("Trying common server names at %s", domain)
	imap := f.firstOpen(ctx, []candidate{
		{"imap." + domain + ":993", "tls"}, {"mail." + domain + ":993", "tls"},
		{"imap." + domain + ":143", "starttls"}, {"mail." + domain + ":143", "starttls"},
	})
	if imap == nil {
		return nil
	}
	smtp := f.firstOpen(ctx, []candidate{
		{"smtp." + domain + ":465", "tls"}, {"smtp." + domain + ":587", "starttls"},
		{"mail." + domain + ":465", "tls"}, {"mail." + domain + ":587", "starttls"},
	})
	r := &Result{Type: "imap", IMAP: imap.addr, IMAPTLS: imap.tls, Auth: "password", Source: "guess"}
	if smtp != nil {
		r.SMTP, r.SMTPTLS = smtp.addr, smtp.tls
	}
	return r
}

// firstOpen connects to all candidates at once and returns the first in
// list order that answers, so a fast plain port does not win over TLS.
func (f *Finder) firstOpen(ctx context.Context, list []candidate) *candidate {
	dial := f.Dial
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	ok := make([]bool, len(list))
	var wg sync.WaitGroup
	for i, c := range list {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			conn, err := dial(cctx, "tcp", c.addr)
			if err == nil {
				conn.Close()
				ok[i] = true
			}
		}()
	}
	wg.Wait()
	for i := range list {
		if ok[i] {
			return &list[i]
		}
	}
	return nil
}
