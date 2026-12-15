# go-imap, patched for NeoPine

This is go-imap v2.0.0-beta.9 (github.com/emersion/go-imap, MIT license, see
LICENSE), without its tests. go.mod in the NeoPine root uses it with a
replace line.

The patch (search for "NeoPine patch"):

- imapclient/client.go: mailbox names are sent as UTF-8 only when the session
  is in UTF-8 mode (ENABLE IMAP4rev2 or UTF8=ACCEPT). The original also did
  it when the server only offers IMAP4rev2. A server in IMAP4rev1 mode then
  gets UTF-8 names where it expects modified UTF-7: Cyrus 3.10 and Stalwart
  refuse every non-ASCII folder name ("Entwürfe" cannot be opened), Dovecot
  2.4 drops letters ("A & ü" becomes "A & ").
- imapclient/search.go: the same for CHARSET UTF-8 in SEARCH. Without it,
  Cyrus and mox find nothing for non-ASCII words.

NeoPine never sends ENABLE, so names are always modified UTF-7.
Upstream (2026-12-11, after v2.0.0-beta.10) still has the bug. Drop this
copy when upstream fixes it.

## COPYUID with 0 (UW imapd)

UW imapd answers a COPY of UIDs that are all gone with `OK [COPYUID v 0 0]`.
"0" is not a valid UID set: the decoder failed, Copy returned an error after a
COPY that worked, and the read loop ended the connection. `readRespCodeCopyUID`
(imapclient/copy.go) now reads the sets as text and drops a set that does not
parse, as for a server without UIDPLUS. New helper: `imapwire.ParseUIDSet`.

## Data race on a broken FETCH literal

When the connection broke inside a FETCH literal, `fetchLiteralReader` closed
its channel (the read loop goes on), and `FetchMessageData.Collect` then
discarded the same literal again: two goroutines read one `bufio.Reader`
(found by `go test -race` with the fuzz proxy). `fetchLiteralReader` now keeps
the error that ended the literal and returns it without reading again.
