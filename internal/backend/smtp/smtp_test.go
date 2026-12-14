package smtp

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"

	"github.com/tenox7/neopine/internal/auth"
	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
)

type creds struct{ pw string }

func (c creds) Password(*config.Account) (string, error) {
	if c.pw == "" {
		return "", auth.ErrNeedPassword
	}
	return c.pw, nil
}
func (creds) Token(*config.Account) (string, error) { return "tok", nil }

// received is what the test server got.
type received struct {
	user, from string
	rcpts      []string
	data       string
}

type session struct {
	got  *received
	done chan struct{}
}

func (s *session) AuthMechanisms() []string { return []string{sasl.Plain} }
func (s *session) Auth(string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(_, user, pass string) error {
		if user != "bob" || pass != "secret" {
			return errors.New("bad credentials")
		}
		s.got.user = user
		return nil
	}), nil
}
func (s *session) Mail(from string, _ *smtp.MailOptions) error { s.got.from = from; return nil }
func (s *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	s.got.rcpts = append(s.got.rcpts, to)
	return nil
}
func (s *session) Data(r io.Reader) error {
	b, err := io.ReadAll(r)
	s.got.data = string(b)
	close(s.done)
	return err
}
func (s *session) Reset()        {}
func (s *session) Logout() error { return nil }

func TestSMTP(t *testing.T) {
	got := &received{}
	done := make(chan struct{})
	srv := smtp.NewServer(smtp.BackendFunc(func(*smtp.Conn) (smtp.Session, error) {
		return &session{got: got, done: done}, nil
	}))
	srv.Domain = "localhost"
	srv.AllowInsecureAuth = true
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	defer srv.Close()

	acct := &config.Account{Name: "t", SMTP: ln.Addr().String(), SMTPTLS: "none", SMTPUser: "bob"}
	snd, err := backend.NewSender(acct, backend.Env{Credentials: creds{pw: "secret"}})
	if err != nil {
		t.Fatal(err)
	}
	raw := "From: bob@example.com\r\nTo: a@example.com\r\nSubject: hi\r\n\r\nhello\r\n"
	err = snd.Send(context.Background(), "bob@example.com", []string{"a@example.com", "b@example.com"}, []byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	<-done
	if got.user != "bob" || got.from != "bob@example.com" || len(got.rcpts) != 2 || !strings.Contains(got.data, "hello") {
		t.Fatalf("server got %+v", got)
	}

	// No password known: the caller must be told to ask for one.
	snd, _ = backend.NewSender(acct, backend.Env{Credentials: creds{}})
	err = snd.Send(context.Background(), "bob@example.com", []string{"a@example.com"}, []byte(raw))
	if !errors.Is(err, auth.ErrNeedPassword) {
		t.Fatalf("got %v, want ErrNeedPassword", err)
	}
}

func TestSendmail(t *testing.T) {
	dir := t.TempDir()
	args, body := filepath.Join(dir, "args"), filepath.Join(dir, "body")
	acct := &config.Account{
		Name:     "t",
		Sendmail: `f() { printf '%s\n' "$@" > '` + args + `'; cat > '` + body + `'; }; f`,
	}
	snd, err := backend.NewSender(acct, backend.Env{})
	if err != nil {
		t.Fatal(err)
	}
	rcpt := "o'brien@example.com" // must not break the shell
	if err := snd.Send(context.Background(), "me@example.com", []string{rcpt}, []byte("Subject: x\r\n\r\nbody\r\n")); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(args)
	b, _ := os.ReadFile(body)
	if string(a) != "--\n"+rcpt+"\n" {
		t.Fatalf("args %q", a)
	}
	if string(b) != "Subject: x\n\nbody\n" {
		t.Fatalf("body %q", b)
	}
}
