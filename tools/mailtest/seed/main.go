// Command seed fills a test IMAP mailbox with NeoPine's demo mail: HTML,
// attachments, UTF-8 and Latin-2 text, threads, flags and sub-folders.
//
//	go run ./tools/mailtest/seed                       # Dovecot (make mailtest)
//	go run ./tools/mailtest/seed -imap 127.0.0.1:3993  # GreenMail
//	go run ./tools/mailtest/seed -empty                # the folders only
//
// Folders that are missing are made. Run it again to add the mail again.
// It is for the test servers only: it trusts any certificate.
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"strings"

	"github.com/tenox7/neopine/third_party/go-imap"
	"github.com/tenox7/neopine/third_party/go-imap/imapclient"

	"github.com/tenox7/neopine/internal/backend/demo"
	"github.com/tenox7/neopine/internal/mail"
)

func main() {
	addr := flag.String("imap", "127.0.0.1:31993", "IMAP server, TLS")
	user := flag.String("user", "you@neopine.example", "login, also the address the mail is to")
	pass := flag.String("pass", "neopine", "password")
	empty := flag.Bool("empty", false, "make the folders only, no mail")
	flag.Parse()
	log.SetFlags(0)

	c, err := imapclient.DialTLS(*addr, &imapclient.Options{TLSConfig: &tls.Config{InsecureSkipVerify: true}})
	if err != nil {
		log.Fatal(err)
	}
	defer c.Close()
	if err := c.Login(*user, *pass).Wait(); err != nil {
		log.Fatal(err)
	}
	delim := "/"
	if list, err := c.List("", "", nil).Collect(); err == nil && len(list) > 0 && list[0].Delim != 0 {
		delim = string(list[0].Delim)
	}
	// Some servers (Courier) keep every folder under a prefix, "INBOX.".
	prefix := ""
	if caps := c.Caps(); caps.Has(imap.CapNamespace) || caps.Has(imap.CapIMAP4rev2) {
		if ns, err := c.Namespace().Wait(); err == nil && len(ns.Personal) > 0 {
			prefix = ns.Personal[0].Prefix
		}
	}

	ctx := context.Background()
	src := demo.New(*user)
	folders, err := src.Folders(ctx)
	if err != nil {
		log.Fatal(err)
	}
	total := 0
	for _, f := range folders {
		name := strings.ReplaceAll(f.Name, "/", delim)
		st, err := src.Open(ctx, f.Name)
		if err != nil {
			log.Fatal(err)
		}
		// A parent with no mail is not made here: the server makes it with
		// its sub-folders (RFC 3501). UW's mbox folders hold either mail or
		// folders, and some servers make a "Lists/" folder from "Lists/".
		parentOnly := len(st.UIDs) == 0 && hasChildren(folders, f.Name)
		if !strings.EqualFold(name, "INBOX") {
			name = prefix + name
			if !parentOnly {
				// An existing folder answers NO: that is fine.
				_ = c.Create(name, nil).Wait()
			}
		}
		if *empty || parentOnly {
			continue
		}
		envs, err := src.Envelopes(ctx, f.Name, st.UIDs)
		if err != nil {
			log.Fatal(err)
		}
		for _, env := range envs {
			m, err := src.Fetch(ctx, f.Name, env.UID)
			if err != nil {
				log.Fatal(err)
			}
			var flags []imap.Flag
			for fl, on := range env.Flags {
				if on {
					flags = append(flags, imap.Flag(fl))
				}
			}
			raw := crlf(m.Raw)
			cmd := c.Append(name, int64(len(raw)), &imap.AppendOptions{Flags: flags, Time: env.Date})
			if _, err := cmd.Write(raw); err != nil {
				log.Fatal(err)
			}
			if err := cmd.Close(); err != nil {
				log.Fatal(err)
			}
			if _, err := cmd.Wait(); err != nil {
				log.Fatalf("%s: %v", name, err)
			}
			total++
		}
	}
	fmt.Printf("%d messages in %d folders for %s on %s\n", total, len(folders), *user, *addr)
}

// crlf ends every line with CRLF, as IMAP needs (Cyrus refuses bare LF).
func crlf(b []byte) []byte {
	b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
	return bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n"))
}

// hasChildren tells if a demo folder has sub-folders.
func hasChildren(folders []mail.Folder, name string) bool {
	for _, f := range folders {
		if strings.HasPrefix(f.Name, name+"/") {
			return true
		}
	}
	return false
}
