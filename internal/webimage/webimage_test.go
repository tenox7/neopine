package webimage

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func local() *Client {
	c := New()
	c.AllowLocal = true
	return c
}

func TestGet(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/first":
			http.SetCookie(w, &http.Cookie{Name: "track", Value: "me"})
			http.Redirect(w, r, "/second?id=1", http.StatusFound)
		case "/second":
			got = r.Header.Clone()
			w.Header().Set("Content-Type", "image/png")
			w.Write([]byte("picture bytes"))
		case "/missing":
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := local()
	data, err := c.Get(context.Background(), srv.URL+"/first")
	if err != nil || string(data) != "picture bytes" {
		t.Fatalf("Get: %q, %v", data, err)
	}
	if ua := got.Get("User-Agent"); ua != "NeoPine" {
		t.Errorf("User-Agent %q", ua)
	}
	for _, h := range []string{"Referer", "Cookie", "Authorization"} {
		if v := got.Get(h); v != "" {
			t.Errorf("the request has %s: %q", h, v)
		}
	}
	if _, err := c.Get(context.Background(), srv.URL+"/missing"); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("a missing picture: %v", err)
	}
	// A second picture from the server gets no cookie of the first.
	if _, err := c.Get(context.Background(), srv.URL+"/second"); err != nil || got.Get("Cookie") != "" {
		t.Errorf("second Get: %v, Cookie %q", err, got.Get("Cookie"))
	}
}

func TestTooLarge(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		chunk := bytes.Repeat([]byte("x"), 1<<20)
		if r.URL.Path == "/length" {
			w.Header().Set("Content-Length", "20971520")
		}
		for i := 0; i < 20; i++ {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	defer srv.Close()
	for _, p := range []string{"/length", "/chunked"} {
		if _, err := local().Get(context.Background(), srv.URL+p); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v, want ErrTooLarge", p, err)
		}
	}
}

// A small gzip answer that unpacks to 1 GB is cut at MaxBytes.
func TestGzipBomb(t *testing.T) {
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	zeros := make([]byte, 1<<20)
	for i := 0; i < 128; i++ { // 128 MB: 16 times the limit
		zw.Write(zeros)
	}
	zw.Close()
	if zipped.Len() >= MaxBytes/2 {
		t.Fatalf("the bomb is %d bytes", zipped.Len())
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		w.Write(zipped.Bytes())
	}))
	defer srv.Close()
	start := time.Now()
	data, err := local().Get(context.Background(), srv.URL)
	if !errors.Is(err, ErrTooLarge) || data != nil {
		t.Fatalf("gzip bomb: %d bytes, %v; want ErrTooLarge", len(data), err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %v", d)
	}
}

func TestRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/loop":
			http.Redirect(w, r, "/loop", http.StatusFound)
		case "/file":
			http.Redirect(w, r, "file:///etc/passwd", http.StatusFound)
		case "/user":
			http.Redirect(w, r, "http://user:pass@"+r.Host+"/x", http.StatusFound)
		}
	}))
	defer srv.Close()
	for _, p := range []string{"/loop", "/file", "/user"} {
		if _, err := local().Get(context.Background(), srv.URL+p); err == nil {
			t.Errorf("%s: no error", p)
		}
	}
}

// Without AllowLocal the client does not connect to this computer or to
// the local network: not by address, not by name, not after a redirect.
func TestRefusesLocal(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer srv.Close()
	port := srv.URL[strings.LastIndex(srv.URL, ":"):]
	c := New()
	for _, u := range []string{
		srv.URL + "/x",
		"http://localhost" + port + "/x",
		"http://LOCALHOST." + port + "/x",
		"http://[::1]" + port + "/x",
		"http://[::ffff:127.0.0.1]" + port + "/x",
		"http://0.0.0.0" + port + "/x",
		"http://router/x",
		"http://printer.local/x",
		"http://10.0.0.1/x",
		"http://192.168.1.1/reboot",
		"http://169.254.169.254/latest/meta-data/",
		"http://100.100.100.100/x",
		"http://[fe80::1]/x",
		"http://[fd00::1]/x",
		"http://[64:ff9b::7f00:1]/x",
	} {
		if _, err := c.Get(context.Background(), u); !errors.Is(err, ErrLocal) {
			t.Errorf("%s: %v, want ErrLocal", u, err)
		}
	}
	for _, u := range []string{"ftp://example.org/x", "file:///etc/passwd", "https://user:pw@example.org/x", "data:image/png;base64,AAAA",
		"http:///x", "javascript:alert(1)", "http://example.org/" + strings.Repeat("a", maxURL)} {
		if _, err := c.Get(context.Background(), u); err == nil || errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v, want an error", u[:min(len(u), 60)], err)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("the local server got %d requests", n)
	}
}

// A name that gives a local address is refused when the connection is
// made, whatever the name is: the check is on the address.
func TestRefusesLocalByDial(t *testing.T) {
	c := New()
	for _, addr := range []string{"127.0.0.1:80", "10.1.2.3:443", "[::1]:80", "192.168.0.1:80", "169.254.1.1:80", "not-an-address"} {
		if err := c.control("tcp", addr, nil); !errors.Is(err, ErrLocal) {
			t.Errorf("control(%s): %v, want ErrLocal", addr, err)
		}
	}
	for _, addr := range []string{"93.184.216.34:443", "[2606:2800:220:1:248:1893:25c8:1946]:443"} {
		if err := c.control("tcp", addr, nil); err != nil {
			t.Errorf("control(%s): %v", addr, err)
		}
	}
}

func TestPublic(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "93.184.216.34": true, "2606:4700::1111": true, "::ffff:8.8.8.8": true, "64:ff9b::808:808": true,
		"127.0.0.1": false, "127.255.255.254": false, "10.0.0.1": false, "172.16.0.1": false, "172.31.255.255": false,
		"192.168.1.1": false, "169.254.169.254": false, "100.64.0.1": false, "0.0.0.0": false, "0.1.2.3": false,
		"224.0.0.1": false, "255.255.255.255": false, "240.0.0.1": false, "198.18.0.1": false, "192.0.0.1": false,
		"::1": false, "::": false, "fe80::1": false, "fc00::1": false, "fd12:3456::1": false, "ff02::1": false,
		"fec0::1": false, "::ffff:10.0.0.1": false, "::ffff:127.0.0.1": false, "64:ff9b::a00:1": false,
	} {
		if got := public(netip.MustParseAddr(addr)); got != want {
			t.Errorf("public(%s) = %v, want %v", addr, got, want)
		}
	}
}
