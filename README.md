# NeoPine

A terminal email client that looks and works like Pine and Alpine, written in Go.

![NeoPine in kitty: the index with the folder pane and the preview, and messages with pictures](docs/demo.gif)

## Features

| Feature | |
|---|---|
| Look | Pine screens and keys: main menu, index, viewer, folder list, composer, address book |
| Modes | `modern` (color, emoji, mouse), `alpine` (classic reverse video), `vt` (VT100/VT220, DEC line drawing, 7-bit) |
| Panes | In the index: `=` shows the text of the selected message, `~` puts it below the list or at its right, `\` shows the folders at the left, `[` and `]` open the folder before and the next one. The mouse moves the lines between the panes |
| Colors | Setup, K (Kolor): a text color and a background for each thing on the screen, in the `modern` look |
| Mail | IMAP with IDLE, SMTP, sendmail, Maildir |
| Local mail | as Pine: INBOX is `/var/mail/USER`, folders are the files in `~/mail`, in every format Pine knows: mbox, MMDF, MBX, MIX, MH, MX, Tenex, MTX, and maildir. Locks like Pine and the mail server |
| Safe delete | D moves to Trash, and U undoes it for 60 seconds. Nothing is removed for good without a question. Also "mark" (Pine) or "remove" |
| Offline | IMAP mail is cached on disk: fast start, reading without a network |
| Backup | B in the main menu, or `neopine backup`: all mail of all accounts into files. `.eml` (default), Maildir, mbox, and Pine's other formats. The next run adds only new mail. Nothing is removed from a backup |
| Setup | a wizard or a full form. Give the email address: NeoPine finds the servers (autoconfig, Thunderbird ISP database, MX, SRV) and asks you to confirm the Sent, Drafts and Trash folders |
| Sign in | Gmail and Microsoft 365 in the browser (OAuth2), or password kept in the system keychain |
| Text | UTF-8, emoji, wide characters, HTML to text with bold, italic and underline, links you can click |
| Old terminals | no UTF-8: text goes to the locale's charset (ASCII, Latin-1, KOI8-R, CP437...), keys come back as UTF-8. Telnet from a VT100 works |
| Images | in the message text: real pictures in kitty and Ghostty, pixel for pixel (`[` and `]` zoom, `image_zoom`), coarse ones in other terminals. Web pictures load too (`web_images = "ask"`: only when you press Y). Full size: sixel, kitty, iTerm2, or an external viewer (`images = "external"`, `image_viewer = "open -a Preview"`) |
| Composer | pico keys, Justify, spell check, attachments, postpone, external editor, auto-save |
| Plugins | hooks, display filters, send filters, key commands (any program) |
| Address book | Alpine `.addressbook` format |

## Quick start

1. Try it with no account: `neopine -demo`.
2. Add an account: S, then A in NeoPine. Or copy [docs/config.example.toml](docs/config.example.toml) to `~/.config/neopine/config.toml`.

For Gmail and Microsoft sign-in, build NeoPine with its own OAuth client: see [docs/oauth.md](docs/oauth.md).

## Options

| Flag | |
|---|---|
| `-ui modern\|alpine\|vt` | set the look (default: from the terminal) |
| `-a` | ASCII only, no line drawing |
| `-charset NAME` | terminal charset: `latin1`, `iso-8859-2`, `koi8-r`, `cp437`, `utf-8`... (default: the locale) |
| `-demo` | demo account only |
| `-c FILE` | config file |
| `-noprobe` | do not query the terminal |
| `-debug FILE` | write a protocol log |
| `neopine ADDRESS` | compose to ADDRESS |
| `neopine backup [FOLDER]` | copy all mail into files, for cron. `neopine backup -h` lists its options |

## Build

```
make          # or: go build ./cmd/neopine
make check    # gofmt, vet, tests
make dist     # all platforms, in dist/
```

Local test server (IMAP + SMTP, demo mail): `make devmail`. Add `ARGS=-plain` for an old server without MOVE and UIDPLUS.
Test servers in Docker (many IMAP and SMTP servers): `make mailtest-try` opens NeoPine with an account on each.

## License

TBD
