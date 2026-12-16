package backup

import (
	"crypto/sha256"
	"encoding/hex"
)

// The ID of a message tells whether two messages are the same one. The
// backup knows a message by its ID, not by its number on the server: a
// server can give new numbers (UIDVALIDITY), and a folder can be made
// again.
//
// The ID is a hash of the bytes the backup's format keeps. eml, maildir,
// MH and MX keep every byte. The other formats change line ends, and mbox
// takes some header lines out (local.Normalizer): there, two messages
// that differ only in what the format drops are one message.

// idLen is the length of an ID: 128 bits of a SHA-256, in hex.
const idLen = 32

// exactID is the ID of the bytes raw.
func exactID(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])[:idLen]
}
