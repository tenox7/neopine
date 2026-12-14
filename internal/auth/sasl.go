package auth

import (
	"github.com/emersion/go-sasl"

	"github.com/tenox7/neopine/internal/osopen"
)

// xoauth2 is the SASL XOAUTH2 mechanism used by Gmail and Microsoft 365.
type xoauth2 struct{ user, token string }

// NewXOAuth2Client returns a SASL client for the XOAUTH2 mechanism.
func NewXOAuth2Client(user, token string) sasl.Client {
	return &xoauth2{user: user, token: token}
}

func (c *xoauth2) Start() (string, []byte, error) {
	return "XOAUTH2", []byte("user=" + c.user + "\x01auth=Bearer " + c.token + "\x01\x01"), nil
}

// Next answers the error challenge (a JSON status) with an empty response,
// as the mechanism requires; the server then fails the command.
func (c *xoauth2) Next([]byte) ([]byte, error) {
	return []byte{}, nil
}

// OpenBrowser opens url in a web browser. cmd, when set, is a shell command
// that gets the URL as its argument; else the system's opener is used.
func OpenBrowser(url, cmd string) error { return osopen.Open(url, cmd) }
