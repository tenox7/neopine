package discover

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"
)

const exampleXML = `<?xml version="1.0"?>
<clientConfig version="1.1">
  <emailProvider id="example.com">
    <domain>example.com</domain>
    <incomingServer type="pop3">
      <hostname>pop.example.com</hostname><port>995</port><socketType>SSL</socketType>
      <username>%EMAILADDRESS%</username><authentication>password-cleartext</authentication>
    </incomingServer>
    <incomingServer type="imap">
      <hostname>plain.example.com</hostname><port>143</port><socketType>plain</socketType>
      <username>%EMAILLOCALPART%</username><authentication>password-cleartext</authentication>
    </incomingServer>
    <incomingServer type="imap">
      <hostname>imap.example.com</hostname><port>993</port><socketType>SSL</socketType>
      <username>%EMAILLOCALPART%</username><authentication>password-encrypted</authentication>
    </incomingServer>
    <outgoingServer type="smtp">
      <hostname>smtp.example.com</hostname><port>587</port><socketType>STARTTLS</socketType>
      <username>%EMAILADDRESS%</username><authentication>password-cleartext</authentication>
    </outgoingServer>
  </emailProvider>
</clientConfig>`

const ispXML = `<clientConfig version="1.1"><emailProvider id="isp.net">
  <incomingServer type="imap"><hostname>imap.isp.net</hostname><port>993</port><socketType>SSL</socketType>
    <username>%EMAILADDRESS%</username><authentication>OAuth2</authentication><authentication>password-cleartext</authentication></incomingServer>
  <outgoingServer type="smtp"><hostname>smtp.isp.net</hostname><port>465</port><socketType>SSL</socketType>
    <username>%EMAILADDRESS%</username></outgoingServer>
</emailProvider></clientConfig>`

const popOnlyXML = `<clientConfig version="1.1"><emailProvider id="pop.org">
  <incomingServer type="pop3"><hostname>pop.pop.org</hostname><port>995</port><socketType>SSL</socketType></incomingServer>
</emailProvider></clientConfig>`

// fixture is a Finder with every network call faked.
type fixture struct {
	*Finder
	files map[string]string // path on the test server -> body
	mx    map[string][]*net.MX
	srv   map[string][]*net.SRV // "_imaps._tcp.domain"
	open  map[string]bool       // host:port that accept TCP
	hits  []string              // paths asked for
}

func newFixture(t *testing.T) *fixture {
	fx := &fixture{files: map[string]string{}, mx: map[string][]*net.MX{}, srv: map[string][]*net.SRV{}, open: map[string]bool{}}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fx.hits = append(fx.hits, r.URL.Path)
		body, ok := fx.files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(body))
	}))
	t.Cleanup(ts.Close)
	fx.Finder = &Finder{
		HTTP:  ts.Client(),
		ISPDB: ts.URL + "/ispdb/",
		LookupMX: func(_ context.Context, name string) ([]*net.MX, error) {
			if r, ok := fx.mx[name]; ok {
				return r, nil
			}
			return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
		},
		LookupSRV: func(_ context.Context, service, proto, name string) (string, []*net.SRV, error) {
			key := "_" + service + "._" + proto + "." + name
			if r, ok := fx.srv[key]; ok {
				return key, r, nil
			}
			return "", nil, &net.DNSError{Err: "no such host", Name: key, IsNotFound: true}
		},
		Dial: func(_ context.Context, _, addr string) (net.Conn, error) {
			if fx.open[addr] {
				c1, c2 := net.Pipe()
				c2.Close()
				return c1, nil
			}
			return nil, errors.New("connection refused")
		},
		domainURLs: func(domain, email string) []string {
			return []string{ts.URL + "/auto/" + domain, ts.URL + "/wellknown/" + domain}
		},
	}
	return fx
}

func TestKnownDomain(t *testing.T) {
	fx := newFixture(t)
	r, err := fx.Find(context.Background(), "someone@GMail.com")
	if err != nil {
		t.Fatal(err)
	}
	if r.Type != "gmail" || r.IMAP != "imap.gmail.com:993" || r.Auth != "oauth2" || r.Source != "known provider" {
		t.Fatalf("%+v", r)
	}
	if len(fx.hits) != 0 {
		t.Fatalf("known domain went to the network: %v", fx.hits)
	}
}

func TestDomainAutoconfig(t *testing.T) {
	fx := newFixture(t)
	fx.files["/wellknown/example.com"] = exampleXML
	r, err := fx.Find(context.Background(), "ann@example.com")
	if err != nil {
		t.Fatal(err)
	}
	want := Result{Type: "imap", IMAP: "imap.example.com:993", IMAPTLS: "tls", SMTP: "smtp.example.com:587",
		SMTPTLS: "starttls", Username: "ann", Auth: "password", Source: "example.com autoconfig"}
	if *r != want {
		t.Fatalf("got  %+v\nwant %+v", *r, want)
	}
}

func TestISPDB(t *testing.T) {
	fx := newFixture(t)
	fx.files["/ispdb/isp.net"] = ispXML
	r, err := fx.Find(context.Background(), "bob@isp.net")
	if err != nil {
		t.Fatal(err)
	}
	if r.Source != "Thunderbird ISPDB" || r.IMAP != "imap.isp.net:993" || r.SMTP != "smtp.isp.net:465" ||
		r.SMTPTLS != "tls" || r.Auth != "oauth2" || r.Username != "" {
		t.Fatalf("%+v", r)
	}
}

func TestMXGoogle(t *testing.T) {
	fx := newFixture(t)
	fx.mx["corp.example"] = []*net.MX{{Host: "alt1.aspmx.l.google.com.", Pref: 5}, {Host: "aspmx.l.google.com.", Pref: 1}}
	r, err := fx.Find(context.Background(), "x@corp.example")
	if err != nil {
		t.Fatal(err)
	}
	if r.Type != "gmail" || r.Source != "MX → google.com" {
		t.Fatalf("%+v", r)
	}
}

func TestMXISPDB(t *testing.T) {
	fx := newFixture(t)
	fx.mx["shop.example"] = []*net.MX{{Host: "mx1.isp.co.uk.", Pref: 10}}
	fx.files["/ispdb/isp.co.uk"] = strings.ReplaceAll(ispXML, "isp.net", "isp.co.uk")
	r, err := fx.Find(context.Background(), "y@shop.example")
	if err != nil {
		t.Fatal(err)
	}
	if r.IMAP != "imap.isp.co.uk:993" || r.Source != "MX → isp.co.uk" {
		t.Fatalf("%+v", r)
	}
}

func TestSRV(t *testing.T) {
	fx := newFixture(t)
	fx.srv["_imaps._tcp.srv.example"] = []*net.SRV{{Target: ".", Port: 0}}
	fx.srv["_imap._tcp.srv.example"] = []*net.SRV{{Target: "mail.srv.example.", Port: 143}}
	fx.srv["_submissions._tcp.srv.example"] = []*net.SRV{{Target: "out.srv.example.", Port: 465}}
	r, err := fx.Find(context.Background(), "z@srv.example")
	if err != nil {
		t.Fatal(err)
	}
	want := Result{Type: "imap", IMAP: "mail.srv.example:143", IMAPTLS: "starttls", SMTP: "out.srv.example:465",
		SMTPTLS: "tls", Auth: "password", Source: "DNS SRV (RFC 6186)"}
	if *r != want {
		t.Fatalf("got  %+v\nwant %+v", *r, want)
	}
}

func TestGuess(t *testing.T) {
	fx := newFixture(t)
	fx.open["mail.guess.example:993"] = true
	fx.open["imap.guess.example:143"] = true // later in the list: loses
	fx.open["smtp.guess.example:587"] = true
	r, err := fx.Find(context.Background(), "q@guess.example")
	if err != nil {
		t.Fatal(err)
	}
	if r.IMAP != "mail.guess.example:993" || r.IMAPTLS != "tls" || r.SMTP != "smtp.guess.example:587" ||
		r.SMTPTLS != "starttls" || r.Source != "guess" {
		t.Fatalf("%+v", r)
	}
}

func TestNothingFound(t *testing.T) {
	fx := newFixture(t)
	fx.files["/ispdb/pop.org"] = popOnlyXML // POP only: not usable
	var steps []string
	fx.Progress = func(s string) { steps = append(steps, s) }
	_, err := fx.Find(context.Background(), "n@pop.org")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if len(steps) < 4 {
		t.Fatalf("progress steps: %q", steps)
	}
	if _, err := fx.Find(context.Background(), "not-an-address"); err == nil || errors.Is(err, ErrNotFound) {
		t.Fatalf("bad address: %v", err)
	}
}

func TestParseConfig(t *testing.T) {
	if parseConfig([]byte("<html>not xml"), "a@b.c") != nil {
		t.Fatal("garbage parsed")
	}
	if parseConfig([]byte(popOnlyXML), "a@pop.org") != nil {
		t.Fatal("pop3 only gave a result")
	}
	gm := strings.ReplaceAll(ispXML, "imap.isp.net", "imap.gmail.com")
	if r := parseConfig([]byte(gm), "a@b.c"); r == nil || r.Type != "gmail" {
		t.Fatalf("gmail host: %+v", r)
	}
	for in, want := range map[string]string{"SSL": "tls", "starttls": "starttls", "plain": "none", "": "none"} {
		if got := socket(in); got != want {
			t.Errorf("socket(%q) = %q, want %q", in, got, want)
		}
	}
	if got := expand("%EMAILLOCALPART%+mail@%EMAILDOMAIN%", "me@x.org"); got != "me+mail@x.org" {
		t.Errorf("expand: %q", got)
	}
	if got := expand("%EMAILADDRESS%", "me@x.org"); got != "" {
		t.Errorf("expand full address: %q", got)
	}
}

func TestBodyLimit(t *testing.T) {
	fx := newFixture(t)
	fx.files["/ispdb/big.example"] = ispXML + strings.Repeat(" ", maxBody)
	if r := fx.ispdb(context.Background(), "big.example", "a@big.example", "x"); r != nil {
		t.Fatalf("oversize body accepted: %+v", r)
	}
}

// TestGzipBomb: an autoconfig server that sends 256 MB of XML packed into
// a small gzip body. The HTTP client unpacks it; only maxBody is read.
func TestGzipBomb(t *testing.T) {
	var packed bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&packed, gzip.BestCompression)
	zw.Write([]byte(ispXML))
	zeros := make([]byte, 1<<20)
	for range 256 {
		zw.Write(zeros)
	}
	zw.Close()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			t.Error("the client does not unpack gzip: this test checks nothing")
		}
		w.Header().Set("Content-Type", "text/xml")
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(packed.Bytes())
	}))
	defer ts.Close()
	f := &Finder{HTTP: ts.Client()}
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	start := time.Now()
	if r := f.fetchConfig(context.Background(), ts.URL+"/bomb", "a@bomb.example"); r != nil {
		t.Fatalf("bomb accepted: %+v", r)
	}
	runtime.ReadMemStats(&m1)
	if alloc := m1.TotalAlloc - m0.TotalAlloc; alloc > 16<<20 {
		t.Errorf("allocated %d MB for a %d KB body", alloc>>20, packed.Len()>>10)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}
