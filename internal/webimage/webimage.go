// Package webimage gets the pictures of HTML mail from the web.
//
// A mail chooses the address, so the client is careful:
//   - only http and https, no user name in the URL;
//   - never an address of this computer or of the local network (a mail
//     could make NeoPine send a request to a router or a local service);
//     the check is made on the address that is connected to, so a DNS
//     name or a redirect cannot go around it;
//   - a picture is at most MaxBytes, counted after gzip (no bomb);
//   - no cookies, no Referer, and a User-Agent that says only "NeoPine".
//
// The server still learns that the mail was read, and from which IP
// address. That is why the user decides when pictures are loaded.
//
// The client also sends the one request NeoPine makes to an address of
// a mail that is not a picture: the one-click unsubscribe of RFC 8058
// (OneClick). It has the same limits.
package webimage

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"golang.org/x/net/http/httpproxy"
)

// MaxBytes is the largest picture Get returns.
const MaxBytes = 8 << 20

// maxURL is the longest address Get takes.
const maxURL = 4096

var (
	// ErrLocal: the address is on this computer or on the local network.
	ErrLocal = errors.New("the address is not on the public internet")
	// ErrTooLarge: the picture is larger than MaxBytes.
	ErrTooLarge = fmt.Errorf("the picture is larger than %d MB", MaxBytes>>20)
)

// Client gets pictures. Use New.
type Client struct {
	hc   *http.Client
	post *http.Client    // for OneClick: follows no redirect
	tr   *http.Transport // of both
	// AllowLocal lets the client connect to this computer and to the
	// local network. Only for tests.
	AllowLocal bool
	proxies    map[string]bool // host:port of the proxies of the environment
}

// New returns a client. It uses the proxy of the environment (HTTP_PROXY,
// HTTPS_PROXY, NO_PROXY), if there is one.
func New() *Client {
	c := &Client{proxies: map[string]bool{}}
	env := httpproxy.FromEnvironment()
	for _, p := range []string{env.HTTPProxy, env.HTTPSProxy} {
		if u, err := url.Parse(p); err == nil && u.Host != "" {
			c.proxies[hostPort(u)] = true
		} else if u, err := url.Parse("http://" + p); p != "" && err == nil && u.Host != "" {
			c.proxies[hostPort(u)] = true
		}
	}
	guarded := &net.Dialer{Timeout: 10 * time.Second, Control: c.control}
	plain := &net.Dialer{Timeout: 10 * time.Second}
	tr := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if c.proxies[addr] {
				return plain.DialContext(ctx, network, addr) // the user's own proxy may be local
			}
			return guarded.DialContext(ctx, network, addr)
		},
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 15 * time.Second,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       30 * time.Second,
	}
	c.tr = tr
	c.hc = &http.Client{
		Transport: tr,
		Timeout:   30 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			req.Header.Del("Referer")
			return c.check(req.URL)
		},
	}
	c.post = &http.Client{
		Transport: tr,
		Timeout:   30 * time.Second,
		// RFC 8058: the answer to the request is no redirect. NeoPine
		// follows none: the request goes only where the user was told.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c
}

// TrustForTest makes the client take the certificates of pool. Only for
// tests with a local https server.
func (c *Client) TrustForTest(pool *x509.CertPool) {
	c.tr.TLSClientConfig = &tls.Config{RootCAs: pool}
}

func hostPort(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "80"
		if u.Scheme == "https" {
			port = "443"
		}
	}
	return net.JoinHostPort(u.Hostname(), port)
}

// control runs before each connection, with the IP address that was
// found for the name.
func (c *Client) control(_, address string, _ syscall.RawConn) error {
	if c.AllowLocal {
		return nil
	}
	ap, err := netip.ParseAddrPort(address)
	if err != nil {
		return fmt.Errorf("%s: %w", address, ErrLocal)
	}
	if !public(ap.Addr()) {
		return fmt.Errorf("%s: %w", ap.Addr(), ErrLocal)
	}
	return nil
}

// notPublic are address ranges that are not on the public internet and
// that netip's own tests do not name.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"), // shared address space (also VPN meshes)
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("fec0::/10"), // old site-local
}

// nat64 holds an IPv4 address in its last 4 bytes.
var nat64 = netip.MustParsePrefix("64:ff9b::/96")

// public reports whether an address is on the public internet.
func public(a netip.Addr) bool {
	a = a.Unmap()
	if nat64.Contains(a) {
		b := a.As16()
		a = netip.AddrFrom4([4]byte(b[12:]))
	}
	if !a.IsValid() || a.IsLoopback() || a.IsPrivate() || a.IsUnspecified() || a.IsMulticast() ||
		a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// check refuses an address before any connection: the scheme, and names
// and IP addresses that are local by their text. (control checks the
// address a name gives. With a proxy, the proxy looks the name up, so
// this text check is all there is.)
func (c *Client) check(u *url.URL) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("not a web address: %q", u.Scheme)
	}
	if u.User != nil {
		return errors.New("the address has a user name")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return errors.New("the address has no host")
	}
	if c.AllowLocal {
		return nil
	}
	if a, err := netip.ParseAddr(host); err == nil {
		if !public(a) {
			return fmt.Errorf("%s: %w", host, ErrLocal)
		}
		return nil
	}
	for _, s := range []string{"localhost", "local", "internal", "lan", "home.arpa"} {
		if host == s || strings.HasSuffix(host, "."+s) {
			return fmt.Errorf("%s: %w", host, ErrLocal)
		}
	}
	if !strings.Contains(host, ".") {
		return fmt.Errorf("%s: %w", host, ErrLocal) // a name of the local network
	}
	return nil
}

// Get returns the bytes of the picture at a web address. It does not
// decode them: the caller checks the size in the header first
// (term.DecodeImage).
func (c *Client) Get(ctx context.Context, address string) ([]byte, error) {
	if len(address) > maxURL {
		return nil, errors.New("the address is too long")
	}
	u, err := url.Parse(address)
	if err != nil {
		return nil, errors.New("not a web address")
	}
	if err := c.check(u); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errors.New("not a web address")
	}
	req.Header.Set("User-Agent", "NeoPine")
	req.Header.Set("Accept", "image/png,image/jpeg,image/gif,*/*;q=0.1")
	resp, err := c.hc.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address: it can be very long
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("the server answered %d", resp.StatusCode)
	}
	if resp.ContentLength > MaxBytes {
		return nil, ErrTooLarge
	}
	// The body is counted after gzip: a small answer cannot grow large.
	data, err := io.ReadAll(io.LimitReader(resp.Body, MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

// OneClickBody is the body of the one-click unsubscribe request.
const OneClickBody = "List-Unsubscribe=One-Click"

// maxAnswer is how much of the answer to a OneClick request is read.
const maxAnswer = 64 << 10

// OneClick sends the one-click unsubscribe request of RFC 8058 to a web
// address that a mail names in List-Unsubscribe: a POST with the body
// "List-Unsubscribe=One-Click". The address must be https. The request
// has no cookies, no login and no Referer, and no redirect is followed.
// nil: the server answered 2xx.
//
// The caller asks the user first: the request tells the sender that the
// address of the user works, and from which IP address the mail is read.
func (c *Client) OneClick(ctx context.Context, address string) error {
	if len(address) > maxURL {
		return errors.New("the address is too long")
	}
	u, err := url.Parse(address)
	if err != nil {
		return errors.New("not a web address")
	}
	if u.Scheme != "https" {
		return errors.New("not an https address")
	}
	if err := c.check(u); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), strings.NewReader(OneClickBody))
	if err != nil {
		return errors.New("not a web address")
	}
	req.Header.Set("User-Agent", "NeoPine")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.post.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // without the address: it can be very long
		}
		return err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, io.LimitReader(resp.Body, maxAnswer))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("the server answered %d", resp.StatusCode)
	}
	return nil
}
