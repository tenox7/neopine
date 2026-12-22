// Command check tests the mailtest servers: for each one it logs in over
// IMAP, lists the capabilities and folders, sends a message over SMTP and
// waits until it arrives.
//
//	go run ./tools/mailtest/check                 # all servers (tools/mailtest/*/server.toml)
//	go run ./tools/mailtest/check cyrus dovecot   # some of them, by folder name
//	go run ./tools/mailtest/check -config DIR     # also write DIR/config.toml: one NeoPine account each
//	go run ./tools/mailtest/check -live           # also run NeoPine's IMAP store test (TestLive)
//	go run ./tools/mailtest/check -seed           # also put demo mail in user's mailbox, if its INBOX is empty
//
// It is for the test servers only: it trusts any certificate.
package main

import (
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
	"github.com/tenox7/neopine/third_party/go-imap"
	"github.com/tenox7/neopine/third_party/go-imap/imapclient"
)

// Server is one server.toml.
type Server struct {
	Dir     string `toml:"-"`
	Name    string `toml:"name"`
	IMAP    string `toml:"imap"`     // host:port, TLS
	IMAPTLS string `toml:"imap_tls"` // tls (default) | starttls | none
	SMTP    string `toml:"smtp"`     // host:port of submission
	SMTPTLS string `toml:"smtp_tls"` // tls | starttls | none
	User    string `toml:"user"`     // IMAP and SMTP login of the sender
	Email   string `toml:"email"`    // the sender's address (default: user)
	To      string `toml:"to"`       // address of the receiver
	ToUser  string `toml:"to_user"`  // IMAP login of the receiver
	Pass    string `toml:"pass"`     // default neopine
	Note    string `toml:"note"`
	NoWatch bool   `toml:"no_watch"` // the server sends no new-mail notice to a watch (UW)
}

var watch = []string{"IMAP4rev2", "MOVE", "UIDPLUS", "SPECIAL-USE", "IDLE", "CONDSTORE", "QRESYNC", "LITERAL+", "UTF8=ACCEPT", "STATUS=SIZE"}

func main() {
	cfgDir := flag.String("config", "", "write a NeoPine config.toml with one account per server to this folder")
	wait := flag.Duration("wait", 30*time.Second, "how long to wait for the message to arrive")
	live := flag.Bool("live", false, "also run NeoPine's IMAP store test (TestLive) as to_user")
	seed := flag.Bool("seed", false, "also put demo mail in user's mailbox when its INBOX is empty")
	flag.Parse()
	log.SetFlags(0)

	root := "tools/mailtest"
	if _, err := os.Stat(root); err != nil {
		root = "."
	}
	files, _ := filepath.Glob(filepath.Join(root, "*", "server.toml"))
	var servers []*Server
	for _, f := range files {
		s := &Server{Dir: filepath.Base(filepath.Dir(f)), Pass: "neopine", IMAPTLS: "tls", SMTPTLS: "tls"}
		if _, err := toml.DecodeFile(f, s); err != nil {
			log.Fatalf("%s: %v", f, err)
		}
		if s.Email == "" {
			s.Email = s.User
		}
		if flag.NArg() > 0 && !slices.Contains(flag.Args(), s.Dir) {
			continue
		}
		servers = append(servers, s)
	}
	if len(servers) == 0 {
		log.Fatal("no servers found (tools/mailtest/*/server.toml)")
	}
	if *cfgDir != "" {
		if err := writeConfig(*cfgDir, servers); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("wrote %s\n", filepath.Join(*cfgDir, "config.toml"))
	}

	failed := 0
	for _, s := range servers {
		fmt.Printf("== %s (%s)\n", s.Name, s.Dir)
		ok := check(s, *wait)
		if *live && !liveTest(s) {
			ok = false
		}
		if *seed && !seedEmpty(s) {
			ok = false
		}
		if !ok {
			failed++
		}
	}
	if failed > 0 {
		fmt.Printf("%d of %d servers failed\n", failed, len(servers))
		os.Exit(1)
	}
	fmt.Printf("all %d servers work\n", len(servers))
}

func check(s *Server, wait time.Duration) bool {
	ok := true
	fail := func(format string, a ...any) {
		fmt.Printf("   FAIL "+format+"\n", a...)
		ok = false
	}

	c, err := dialIMAP(s)
	if err != nil {
		fail("imap %s: %v", s.IMAP, err)
		return false
	}
	if err := c.Login(s.User, s.Pass).Wait(); err != nil {
		fail("imap login %s: %v", s.User, err)
		c.Close()
		return false
	}
	caps := c.Caps()
	var have, lack []string
	for _, w := range watch {
		if caps.Has(imap.Cap(w)) {
			have = append(have, w)
		} else {
			lack = append(lack, w)
		}
	}
	fmt.Printf("   imap   login ok. has: %s\n", strings.Join(have, " "))
	if len(lack) > 0 {
		fmt.Printf("          lacks: %s\n", strings.Join(lack, " "))
	}
	var opts *imap.ListOptions
	if caps.Has(imap.CapSpecialUse) {
		opts = &imap.ListOptions{ReturnSpecialUse: true}
	}
	list, err := c.List("", "*", opts).Collect()
	if err != nil {
		fail("list: %v", err)
	}
	var names []string
	for _, m := range list {
		n := m.Mailbox
		for _, a := range m.Attrs {
			switch a {
			case imap.MailboxAttrSent, imap.MailboxAttrDrafts, imap.MailboxAttrTrash, imap.MailboxAttrJunk, imap.MailboxAttrArchive:
				n += "(" + strings.TrimPrefix(string(a), `\`) + ")"
			}
		}
		names = append(names, n)
	}
	delim := ""
	if len(list) > 0 && list[0].Delim != 0 {
		delim = string(list[0].Delim)
	}
	fmt.Printf("   folders (delimiter %q): %s\n", delim, strings.Join(names, " "))
	c.Logout().Wait()
	c.Close()

	b := make([]byte, 4)
	_, _ = rand.Read(b)
	token := "neopine-check-" + hex.EncodeToString(b)
	start := time.Now()
	if err := send(s, token); err != nil {
		fail("smtp %s: %v", s.SMTP, err)
		return false
	}
	fmt.Printf("   smtp   sent %s -> %s\n", s.Email, s.To)

	for time.Since(start) < wait {
		found, err := arrived(s, token)
		if err != nil {
			fail("imap %s: %v", s.ToUser, err)
			return false
		}
		if found {
			fmt.Printf("   arrived in %s's INBOX after %.1fs\n", s.ToUser, time.Since(start).Seconds())
			return ok
		}
		time.Sleep(time.Second)
	}
	fail("the message did not arrive in %s's INBOX in %v", s.ToUser, wait)
	return false
}

// seedEmpty runs tools/mailtest/seed for user when the INBOX is empty.
func seedEmpty(s *Server) bool {
	c, err := dialIMAP(s)
	if err != nil {
		fmt.Printf("   FAIL seed: %v\n", err)
		return false
	}
	defer c.Close()
	if err := c.Login(s.User, s.Pass).Wait(); err != nil {
		fmt.Printf("   FAIL seed: login: %v\n", err)
		return false
	}
	st, err := c.Status("INBOX", &imap.StatusOptions{NumMessages: true}).Wait()
	c.Logout().Wait()
	if err != nil || st.NumMessages == nil {
		fmt.Printf("   FAIL seed: status INBOX: %v\n", err)
		return false
	}
	if *st.NumMessages > 0 {
		fmt.Printf("   seed   INBOX has %d messages: not seeded again\n", *st.NumMessages)
		return true
	}
	out, err := exec.Command("go", "run", "./tools/mailtest/seed", "-imap", s.IMAP, "-user", s.User, "-pass", s.Pass).CombinedOutput()
	if err != nil {
		fmt.Printf("   FAIL seed: %s\n", strings.TrimSpace(string(out)))
		return false
	}
	fmt.Printf("   seed   %s\n", strings.TrimSpace(string(out)))
	return true
}

// liveTest runs TestLive (internal/backend/imap), TestLiveDelete
// (internal/ui: delete, expunge and quit in the real App), TestLiveUndo
// (internal/ui: moves that wait, undo) and TestLiveBackup (internal/backup:
// backup, also through a connection that breaks) against the
// server, as to_user. The test needs Sent, Drafts and Trash: they are made first.
func liveTest(s *Server) bool {
	c, err := dialIMAP(s)
	if err != nil {
		fmt.Printf("   FAIL live: %v\n", err)
		return false
	}
	if err := c.Login(s.ToUser, s.Pass).Wait(); err == nil {
		for _, f := range []string{"Sent", "Drafts", "Trash"} {
			_ = c.Create(f, nil).Wait() // an existing folder answers NO
		}
		c.Logout().Wait()
	}
	c.Close()
	env := append(os.Environ(), "NEOPINE_TEST_IMAP="+s.IMAP, "NEOPINE_TEST_IMAP_TLS="+s.IMAPTLS,
		"NEOPINE_TEST_USER="+s.ToUser, "NEOPINE_TEST_PASS="+s.Pass)
	if s.NoWatch {
		env = append(env, "NEOPINE_TEST_NO_WATCH=1")
	}
	ok := true
	for _, t := range []struct{ name, pkg string }{{"TestLive", "./internal/backend/imap/"}, {"TestLiveDelete", "./internal/ui/"}, {"TestLiveUndo", "./internal/ui/"}, {"TestLiveBackup", "./internal/backup/"}} {
		cmd := exec.Command("go", "test", "-count=1", "-run", "^"+t.name+"$", "-v", t.pkg)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			fmt.Printf("   FAIL live: %s failed:\n", t.name)
			for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				if strings.Contains(l, "--- FAIL") || strings.Contains(l, "_test.go:") || strings.Contains(l, "panic") {
					fmt.Printf("        %s\n", l)
				}
			}
			ok = false
			continue
		}
		fmt.Printf("   live   %s passed\n", t.name)
	}
	return ok
}

func dialIMAP(s *Server) (*imapclient.Client, error) {
	opts := &imapclient.Options{TLSConfig: &tls.Config{InsecureSkipVerify: true}}
	switch s.IMAPTLS {
	case "starttls":
		return imapclient.DialStartTLS(s.IMAP, opts)
	case "none":
		return imapclient.DialInsecure(s.IMAP, opts)
	}
	return imapclient.DialTLS(s.IMAP, opts)
}

func send(s *Server, token string) error {
	tc := &tls.Config{InsecureSkipVerify: true}
	var c *smtp.Client
	var err error
	switch s.SMTPTLS {
	case "starttls":
		c, err = smtp.DialStartTLS(s.SMTP, tc)
	case "none":
		c, err = smtp.Dial(s.SMTP)
	default:
		c, err = smtp.DialTLS(s.SMTP, tc)
	}
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.Hello("check.neopine.example"); err != nil {
		return err
	}
	if ok, _ := c.Extension("AUTH"); ok {
		if err := c.Auth(sasl.NewPlainClient("", s.User, s.Pass)); err != nil {
			return fmt.Errorf("auth %s: %w", s.User, err)
		}
	}
	body := fmt.Sprintf("From: <%s>\r\nTo: <%s>\r\nSubject: %s\r\nDate: %s\r\nMessage-ID: <%s@check.neopine.example>\r\n\r\nNeoPine mailtest check.\r\n",
		s.Email, s.To, token, time.Now().Format(time.RFC1123Z), token)
	return c.SendMail(s.Email, []string{s.To}, strings.NewReader(body))
}

func arrived(s *Server, token string) (bool, error) {
	c, err := dialIMAP(s)
	if err != nil {
		return false, err
	}
	defer c.Close()
	if err := c.Login(s.ToUser, s.Pass).Wait(); err != nil {
		return false, fmt.Errorf("login: %w", err)
	}
	defer func() { c.Logout().Wait() }()
	if _, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		return false, fmt.Errorf("select INBOX: %w", err)
	}
	res, err := c.Search(&imap.SearchCriteria{Header: []imap.SearchCriteriaHeaderField{{Key: "Subject", Value: token}}}, nil).Wait()
	if err != nil {
		return false, fmt.Errorf("search: %w", err)
	}
	return len(res.AllSeqNums()) > 0, nil
}

// writeConfig writes a NeoPine config with one account per server: no
// keychain, the password from password_cmd, self-signed certificates trusted.
func writeConfig(dir string, servers []*Server) error {
	var b strings.Builder
	b.WriteString("# NeoPine accounts for the mailtest servers (go run ./tools/mailtest/check -config).\n")
	b.WriteString("[general]\nkeyring = false\n")
	for _, s := range servers {
		fmt.Fprintf(&b, "\n# %s: %s\n[[account]]\nname = %q\ntype = \"imap\"\nemail = %q\nusername = %q\n", s.Name, s.Note, s.Dir, s.Email, s.User)
		fmt.Fprintf(&b, "imap = %q\nimap_tls = %q\nsmtp = %q\nsmtp_tls = %q\n", s.IMAP, s.IMAPTLS, s.SMTP, s.SMTPTLS)
		fmt.Fprintf(&b, "password_cmd = %q\ninsecure_skip_verify = true\n", "echo "+s.Pass)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "config.toml"), []byte(b.String()), 0o600)
}
