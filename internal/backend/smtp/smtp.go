// Package smtp holds the mail transports: SMTP submission ("smtp") and a
// local sendmail-compatible command ("sendmail").
package smtp

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"

	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
)

func init() {
	backend.RegisterSender("smtp", NewSMTP)
	backend.RegisterSender("sendmail", NewSendmail)
}

// Sender submits mail over SMTP. Every Send uses a fresh connection.
type Sender struct {
	acct *config.Account
	env  backend.Env
}

// NewSMTP makes the SMTP transport of an account.
func NewSMTP(acct *config.Account, env backend.Env) (mail.Sender, error) {
	if acct.SMTP == "" {
		return nil, fmt.Errorf("account %q: smtp server not set", acct.Name)
	}
	return &Sender{acct: acct, env: env}, nil
}

// Send delivers raw to rcpts with from as the envelope sender.
func (s *Sender) Send(ctx context.Context, from string, rcpts []string, raw []byte) error {
	c, dw, err := s.dial(ctx)
	if err != nil {
		return fmt.Errorf("smtp %s: %w", s.acct.SMTP, err)
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	if ok, _ := c.Extension("AUTH"); ok {
		if dw != nil {
			dw.mute.Store(true)
		}
		err := s.authenticate(c)
		if dw != nil {
			dw.mute.Store(false)
		}
		if err != nil {
			return err
		}
	}
	if err := c.SendMail(from, rcpts, bytes.NewReader(raw)); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("smtp: %w", err)
	}
	return c.Quit()
}

func (s *Sender) authenticate(c *smtp.Client) error {
	a := s.acct
	var sc sasl.Client
	if a.Auth == "oauth2" {
		tok, err := s.env.Credentials.Token(a)
		if err != nil {
			return err
		}
		if c.SupportsAuth("XOAUTH2") || !c.SupportsAuth(sasl.OAuthBearer) {
			sc = auth.NewXOAuth2Client(a.SMTPUser, tok)
		} else {
			host, port, _ := net.SplitHostPort(a.SMTP)
			p := 0
			fmt.Sscan(port, &p)
			sc = sasl.NewOAuthBearerClient(&sasl.OAuthBearerOptions{Username: a.SMTPUser, Token: tok, Host: host, Port: p})
		}
	} else {
		pw, err := s.env.Credentials.Password(a)
		if err != nil {
			return err
		}
		if c.SupportsAuth(sasl.Plain) || !c.SupportsAuth(sasl.Login) {
			sc = sasl.NewPlainClient("", a.SMTPUser, pw)
		} else {
			sc = sasl.NewLoginClient(a.SMTPUser, pw)
		}
	}
	if err := c.Auth(sc); err != nil {
		return fmt.Errorf("account %q: smtp login: %w", a.Name, err)
	}
	return nil
}

// dial connects with the TLS mode of the account: smtp_tls when set, else
// implicit TLS on 465, opportunistic STARTTLS on 25, required STARTTLS on
// any other port.
func (s *Sender) dial(ctx context.Context) (*smtp.Client, *debugWriter, error) {
	a := s.acct
	host, port, err := net.SplitHostPort(a.SMTP)
	if err != nil {
		return nil, nil, err
	}
	mode := a.SMTPTLS
	if mode == "" {
		switch port {
		case "465":
			mode = "tls"
		case "25":
			mode = "opportunistic"
		default:
			mode = "starttls"
		}
	}
	tlsConf := &tls.Config{ServerName: host, InsecureSkipVerify: a.Insecure}
	d := &net.Dialer{Timeout: 30 * time.Second}

	var c *smtp.Client
	switch mode {
	case "tls":
		conn, err := (&tls.Dialer{NetDialer: d, Config: tlsConf}).DialContext(ctx, "tcp", a.SMTP)
		if err != nil {
			return nil, nil, err
		}
		c = smtp.NewClient(conn)
	case "starttls", "opportunistic":
		conn, err := d.DialContext(ctx, "tcp", a.SMTP)
		if err != nil {
			return nil, nil, err
		}
		c, err = smtp.NewClientStartTLS(conn, tlsConf)
		if err != nil {
			if mode == "starttls" || !strings.Contains(err.Error(), "STARTTLS") {
				return nil, nil, err
			}
			// The server has no STARTTLS: go on in the clear.
			if conn, err = d.DialContext(ctx, "tcp", a.SMTP); err != nil {
				return nil, nil, err
			}
			c = smtp.NewClient(conn)
		}
	case "none":
		conn, err := d.DialContext(ctx, "tcp", a.SMTP)
		if err != nil {
			return nil, nil, err
		}
		c = smtp.NewClient(conn)
	default:
		return nil, nil, fmt.Errorf("account %q: smtp_tls %q: want tls, starttls or none", a.Name, mode)
	}

	var dw *debugWriter
	if s.env.Debug != nil {
		dw = &debugWriter{debug: s.env.Debug, prefix: "smtp " + a.Name + ": "}
		c.DebugWriter = dw
	}
	if name, err := os.Hostname(); err == nil && strings.Contains(name, ".") {
		if err := c.Hello(name); err != nil {
			c.Close()
			return nil, nil, err
		}
	}
	return c, dw, nil
}

// debugWriter forwards protocol traces to env.Debug.
type debugWriter struct {
	debug  func(format string, args ...any)
	prefix string
	mute   atomic.Bool
}

func (w *debugWriter) Write(p []byte) (int, error) {
	if w.mute.Load() {
		w.debug("%s<authentication hidden>", w.prefix)
		return len(p), nil
	}
	w.debug("%s%s", w.prefix, bytes.TrimRight(p, "\r\n"))
	return len(p), nil
}

// Sendmail pipes messages to a local sendmail-compatible command
// (sendmail, msmtp, ...).
type Sendmail struct {
	cmd string
}

// NewSendmail makes the sendmail transport of an account.
func NewSendmail(acct *config.Account, _ backend.Env) (mail.Sender, error) {
	if acct.Sendmail == "" {
		return nil, fmt.Errorf("account %q: sendmail command not set", acct.Name)
	}
	return &Sendmail{cmd: acct.Sendmail}, nil
}

// Send runs "<cmd> -- rcpt..." with the message, in local LF line endings,
// on stdin. The recipients are passed as arguments, never through the shell.
func (s *Sendmail) Send(ctx context.Context, _ string, rcpts []string, raw []byte) error {
	args := append([]string{"-c", s.cmd + ` -- "$@"`, "sh"}, rcpts...)
	c := exec.CommandContext(ctx, "sh", args...)
	c.Stdin = bytes.NewReader(bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n")))
	var stderr bytes.Buffer
	c.Stderr = &stderr
	if err := c.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return fmt.Errorf("sendmail: %w: %s", err, msg)
		}
		return fmt.Errorf("sendmail: %w", err)
	}
	return nil
}
