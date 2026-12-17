// devmail is a throwaway local mail server for developing and trying NeoPine:
// an in-memory IMAP server and an SMTP server that delivers to it, filled
// with the demo mail. Nothing is stored; nothing leaves the machine.
//
//	go run ./tools/devmail
//
// then point an account at it (devmail prints the config).
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
	"github.com/tenox7/neopine/third_party/go-imap"
	"github.com/tenox7/neopine/third_party/go-imap/imapserver"
	"github.com/tenox7/neopine/third_party/go-imap/imapserver/imapmemserver"

	"github.com/tenox7/neopine/internal/backend/demo"
)

func main() {
	imapAddr := flag.String("imap", "127.0.0.1:1143", "IMAP listen address")
	smtpAddr := flag.String("smtp", "127.0.0.1:1025", "SMTP listen address")
	user := flag.String("user", "you@neopine.example", "user name and address")
	pass := flag.String("pass", "neopine", "password")
	plain := flag.Bool("plain", false, "no MOVE and no UIDPLUS, like an old server")
	flag.Parse()

	mem := imapmemserver.New()
	u := imapmemserver.NewUser(*user, *pass)
	mem.AddUser(u)
	if err := seed(u, *user); err != nil {
		log.Fatal(err)
	}

	isrv := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return mem.NewSession(), nil, nil
		},
		Caps:         caps(*plain),
		InsecureAuth: true,
	})
	iln, err := net.Listen("tcp", *imapAddr)
	if err != nil {
		log.Fatal(err)
	}
	go func() { log.Fatal(isrv.Serve(iln)) }()

	ssrv := smtp.NewServer(smtp.BackendFunc(func(*smtp.Conn) (smtp.Session, error) {
		return &session{u: u, user: *user, pass: *pass}, nil
	}))
	ssrv.Domain = "localhost"
	ssrv.AllowInsecureAuth = true
	sln, err := net.Listen("tcp", *smtpAddr)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf(`devmail: IMAP on %s, SMTP on %s (mail sent to anyone is delivered here)

[[account]]
name = "devmail"
type = "imap"
email = %q
imap = %q
imap_tls = "none"
smtp = %q
smtp_tls = "none"
password_cmd = "echo %s"

`, *imapAddr, *smtpAddr, *user, *imapAddr, *smtpAddr, *pass)
	log.Fatal(ssrv.Serve(sln))
}

// caps are the server's capabilities; plain is an old server.
func caps(plain bool) imap.CapSet {
	c := imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapIdle: {}}
	if !plain {
		c[imap.CapMove], c[imap.CapUIDPlus] = struct{}{}, struct{}{}
	}
	return c
}

// seed copies the demo store's folders and messages. imapmemserver does
// not keep SPECIAL-USE marks, so NeoPine finds the folders by their names.
func seed(u *imapmemserver.User, me string) error {
	ctx := context.Background()
	src := demo.New(me)
	folders, err := src.Folders(ctx)
	if err != nil {
		return err
	}
	for _, f := range folders {
		var attrs []imap.MailboxAttr
		switch f.Role {
		case "sent":
			attrs = append(attrs, imap.MailboxAttrSent)
		case "drafts":
			attrs = append(attrs, imap.MailboxAttrDrafts)
		case "trash":
			attrs = append(attrs, imap.MailboxAttrTrash)
		case "junk":
			attrs = append(attrs, imap.MailboxAttrJunk)
		case "archive":
			attrs = append(attrs, imap.MailboxAttrArchive)
		}
		name := f.Name // the demo store and imapmemserver both use "/"
		if err := u.Create(name, &imap.CreateOptions{SpecialUse: attrs}); err != nil && name != "INBOX" {
			return err
		}
		st, err := src.Open(ctx, f.Name)
		if err != nil {
			return err
		}
		for _, uid := range st.UIDs {
			m, err := src.Fetch(ctx, f.Name, uid)
			if err != nil {
				return err
			}
			var flags []imap.Flag
			for _, fl := range m.Envelope.Flags.List() {
				flags = append(flags, imap.Flag(fl))
			}
			opts := &imap.AppendOptions{Flags: flags, Time: m.Envelope.Date}
			if _, err := u.Append(name, lit{strings.NewReader(string(m.Raw))}, opts); err != nil {
				return err
			}
		}
	}
	return nil
}

type lit struct{ *strings.Reader }

func (l lit) Size() int64 { return int64(l.Reader.Len()) }

type session struct {
	u          *imapmemserver.User
	user, pass string
}

func (s *session) AuthMechanisms() []string { return []string{sasl.Plain} }
func (s *session) Auth(string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(_, user, pass string) error {
		if user != s.user || pass != s.pass {
			return fmt.Errorf("bad credentials")
		}
		return nil
	}), nil
}
func (s *session) Mail(string, *smtp.MailOptions) error { return nil }
func (s *session) Rcpt(string, *smtp.RcptOptions) error { return nil }
func (s *session) Data(r io.Reader) error {
	b, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	_, err = s.u.Append("INBOX", lit{strings.NewReader(string(b))}, &imap.AppendOptions{Time: time.Now()})
	log.Printf("delivered %d bytes to INBOX", len(b))
	return err
}
func (s *session) Reset()        {}
func (s *session) Logout() error { return nil }
