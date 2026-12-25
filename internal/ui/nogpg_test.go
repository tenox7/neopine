package ui

import (
	"errors"

	"github.com/tenox7/neopine/internal/pgp"
)

// No App of a test finds the gpg of the computer: its keyring is the
// user's. pgp_test.go gives the App a keyring of its own.
func init() {
	findGPG = func(string) (*pgp.GPG, error) { return nil, errors.New("no gpg in tests") }
}
