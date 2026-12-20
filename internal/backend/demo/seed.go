package demo

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

func addr(name, email string) mail.Address { return mail.Address{Name: name, Email: email} }

// seed fills the store with sample mail.
func seed(s *Store, me string) {
	now := time.Now().Truncate(time.Minute)
	you := addr("You", me)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	day := 24 * time.Hour

	put := func(folder string, d *msg.Draft, flags ...mail.Flag) {
		raw, err := d.Build()
		if err != nil {
			panic(err)
		}
		s.add(folder, raw, mail.NewFlags(flags...), d.Date)
	}

	put("INBOX", &msg.Draft{
		From: addr("Neopine Team", "team@neopine.example"), To: []mail.Address{you},
		Subject: "Welcome to NeoPine 🌲", Date: ago(30 * day),
		Body: welcomeText,
	}, mail.FlagSeen, mail.FlagFlagged)

	thread := []struct {
		from mail.Address
		body string
	}{
		{addr("Mark Crispin", "mrc@panda.example"), "Has anyone tried running the new client on a real VT220?\nThe line drawing should come out as DEC Special Graphics.\n\n-- \nMark"},
		{addr("Laurence Lundblade", "lgl@pine.example"), "> Has anyone tried running the new client on a real VT220?\n\nYes - at 19200 baud it redraws only the cells that change.\nScrolling the index is quick enough.\n"},
		{addr("Eduardo Chappa", "chappa@alpine.example"), "> > Has anyone tried running the new client on a real VT220?\n>\n> Yes - at 19200 baud it redraws only the cells that change.\n\nWhat about the VT100? It has no ECH or ICH.\n"},
	}
	var refs []string
	subj := "Running on real terminals"
	for i, t := range thread {
		d := &msg.Draft{From: t.from, To: []mail.Address{addr("alpine-info", "alpine-info@lists.example")}, Cc: []mail.Address{you},
			Subject: subj, Date: ago(time.Duration(9-i) * day), Body: t.body, References: append([]string{}, refs...)}
		if len(refs) > 0 {
			d.InReplyTo = refs[len(refs)-1]
			d.Subject = "Re: " + subj
		}
		raw, _ := d.Build()
		s.add("INBOX", raw, mail.NewFlags(mail.FlagSeen), d.Date)
		refs = append(refs, d.MessageID)
		dd := *d
		dd.MessageID = ""
		raw2, _ := dd.Build()
		s.add("Lists/alpine-info", raw2, mail.NewFlags(mail.FlagSeen), d.Date)
	}

	s.add("INBOX", []byte(coastRaw(ago(5*day), me)), mail.NewFlags(mail.FlagAnswered, mail.FlagSeen), ago(5*day))

	s.add("INBOX", []byte(newsletterRaw(ago(3*day), me)), nil, time.Time{})
	s.add("INBOX", []byte(latin2Raw(ago(2*day), me)), nil, time.Time{})

	put("INBOX", &msg.Draft{
		From: addr("Grace Hopper", "grace@navy.example"), To: []mail.Address{you},
		Subject: "Re: COBOL code review — action items", Date: ago(26 * time.Hour),
		Body: "Three things before Friday:\n\n  1. Rename the paragraphs, nobody can read PARA-0042.\n  2. The nanosecond wire is on my desk, come and get one.\n  3. It is easier to ask forgiveness than it is to get permission.\n\nGrace\n",
	})

	put("INBOX", &msg.Draft{
		From: addr("日本語 テスト", "nihongo@unicode.example"), To: []mail.Address{you},
		Subject: "UTF-8 ✓ 漢字 · Ελληνικά · emoji 🚀🎉", Date: ago(20 * time.Hour),
		Body: "Wide characters, combining marks and emoji:\n\n  漢字かなカナ  — wide (2 cells each)\n  Ελληνικά, Русский, Polski: zażółć gęślą jaźń\n  é (combining acute)\n  Flags: 🇵🇱 🇯🇵   Family: 👨‍👩‍👧\n\nOn a VT terminal NeoPine shows these as ASCII approximations.\n",
	})

	put("INBOX", &msg.Draft{
		From: addr("Build Bot", "ci@builds.example"), To: []mail.Address{you},
		Subject: "[NeoPine] build #1042 passed", Date: ago(3 * time.Hour),
		Body: "All 214 tests passed on linux/amd64, darwin/arm64, windows/amd64.\n\nhttps://ci.example/neopine/builds/1042\n",
	})

	put("INBOX", &msg.Draft{
		From: addr("Ken Thompson", "ken@bell-labs.example"), To: []mail.Address{you},
		Subject: "lunch?", Date: ago(25 * time.Minute),
		Body: "noon. the usual place.\n",
	})

	// A long message, to try paging.
	var long strings.Builder
	long.WriteString("A long message to try the pager: Space and - page, arrows scroll,\nthe mouse wheel scrolls too.\n\n")
	for i := 1; i <= 120; i++ {
		fmt.Fprintf(&long, "%3d. The quick brown fox jumps over the lazy dog. Pack my box with five dozen liquor jugs.\n", i)
	}
	put("INBOX", &msg.Draft{
		From: addr("Lorem Ipsum", "lorem@ipsum.example"), To: []mail.Address{you},
		Subject: "A very long message", Date: ago(4 * day), Body: long.String(),
	}, mail.FlagSeen)

	for i := 1; i <= 25; i++ {
		put("Lists/golang-nuts", &msg.Draft{
			From:    addr(fmt.Sprintf("Gopher %d", i), fmt.Sprintf("gopher%d@go.example", i)),
			To:      []mail.Address{addr("golang-nuts", "golang-nuts@go.example")},
			Subject: fmt.Sprintf("[go-nuts] question %d about generics and iterators", i),
			Date:    ago(time.Duration(40-i) * day), Body: "Is this the right way to range over a func?\n\n\tfor x := range seq {\n\t\tfmt.Println(x)\n\t}\n",
		}, mail.FlagSeen)
	}

	put("Sent", &msg.Draft{
		From: you, To: []mail.Address{addr("Ada Lovelace", "ada@engine.example")},
		Subject: "Re: Photo from the coast", Date: ago(4 * day),
		Body: "Beautiful! Thank you.\n\n> Here is the photo I promised.\n",
	}, mail.FlagSeen)

	put("Junk", &msg.Draft{
		From: addr("Prince", "prince@scam.example"), To: []mail.Address{you},
		Subject: "URGENT business proposal $$$", Date: ago(6 * day),
		Body: "Dear friend, I have 10,000,000 USD for you.\n",
	})
}

const welcomeText = `Welcome to NeoPine.

NeoPine looks and works like Pine and Alpine, with the things a modern
terminal can do:

  * UTF-8 everywhere, emoji, colors and themes
  * the mouse: click a message, a key in the menu, scroll with the wheel
  * pictures in the text of a message, see "Photo from the coast" and
    "Terminal Times" (real ones in kitty and Ghostty)
  * IMAP, SMTP, Gmail and Microsoft 365 with sign-in through the browser
  * a VT mode for real DEC terminals: ASCII and DEC line drawing, 7-bit

The keys are the Pine keys. The bottom two lines always show them; O shows
the other commands, ? gives help.

  I  message index      L  folder list      C  compose
  A  address book       S  setup            Q  quit

This account is a demo: it lives in memory. Mail you send to yourself
(or to anyone@neopine.example) comes back to this INBOX.

Add a real account with S(etup) A(ccounts), or edit
~/.config/neopine/config.toml.

--
The NeoPine team
`

// b64 is data in base64, in lines of 76 characters.
func b64(data []byte) string {
	text := base64.StdEncoding.EncodeToString(data)
	var b strings.Builder
	for len(text) > 76 {
		b.WriteString(text[:76] + "\n")
		text = text[76:]
	}
	b.WriteString(text)
	return b.String()
}

// coastRaw is a mail with a photo: the text shows it (an HTML body that
// names it by its Content-ID), and it is in the attachment list too.
func coastRaw(date time.Time, me string) string {
	return fmt.Sprintf(`From: Ada Lovelace <ada@engine.example>
To: You <%s>
Subject: =?UTF-8?Q?Photo_from_the_coast_=F0=9F=8C=85?=
Date: %s
Message-ID: <coast@engine.example>
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary="MIX"

--MIX
Content-Type: text/html; charset=utf-8

<html><body>
<p>Hi,</p>
<p>Here is the photo I promised: the sun going down behind the bay, with
the lighthouse at the right.</p>
<p><img src="cid:sunset@engine.example" alt="Sunset over the sea"></p>
<p>A terminal with kitty graphics shows it here, in the text. Press V for
the attachment list, then Return on the picture: that shows it in full
size, also with sixel or iTerm graphics.</p>
<p>Ada</p>
</body></html>
--MIX
Content-Type: image/png; name="sunset.png"
Content-Disposition: attachment; filename="sunset.png"
Content-ID: <sunset@engine.example>
Content-Transfer-Encoding: base64

%s
--MIX
Content-Type: text/plain; charset=utf-8; name="notes.txt"
Content-Disposition: attachment; filename="notes.txt"

Tide tables
-----------
High: 06:12, 18:40
Low:  00:05, 12:27
--MIX--
`, me, date.Format(time.RFC1123Z), b64(sunsetImage()))
}

func newsletterRaw(date time.Time, me string) string {
	return fmt.Sprintf(`From: "Terminal Times" <news@terminal-times.example>
To: %s
Subject: =?UTF-8?Q?Terminal_Times_=E2=80=94_issue_42?=
Date: %s
Message-ID: <issue42@terminal-times.example>
List-Id: Terminal Times <news.terminal-times.example>
List-Unsubscribe: <mailto:leave@terminal-times.example?subject=unsubscribe>
MIME-Version: 1.0
Content-Type: multipart/related; boundary="REL"

--REL
Content-Type: text/html; charset=utf-8
Content-Transfer-Encoding: quoted-printable

<html><head><style>p{color:red}</style></head><body>
<img src=3D"cid:masthead@terminal-times.example" alt=3D"Terminal Times">
<h1>The VT100 turns 48</h1>
<p>This message has <b>only</b> an HTML body. NeoPine renders it as text, like a
text browser: <i>headings</i>, lists, quotes, tables and pictures.</p>
<p><img src=3D"cid:vt100@terminal-times.example" alt=3D"A VT100 terminal"></p>
<p>The <a href=3D"https://vt100.net/">VT100</a> came in 1978. Its escape
codes are the ones your terminal still speaks today.</p>
<h2>In this issue</h2>
<ul>
<li>Forty-eight years of <u>ESC [</u></li>
<li>Sixel graphics are back: <a href=3D"https://en.wikipedia.org/wiki/Sixel">read more</a></li>
<li>Why mutt users secretly miss pine</li>
</ul>
<blockquote>The best terminal is the one in front of you.</blockquote>
<table><tr><td>Model</td><td>Year</td></tr><tr><td>VT100</td><td>1978</td></tr><tr><td>VT220</td><td>1983</td></tr><tr><td>VT420</td><td>1990</td></tr></table>
<p>Unsubscribe: <a href=3D"https://terminal-times.example/u">here</a></p>
</body></html>
--REL
Content-Type: image/png
Content-ID: <masthead@terminal-times.example>
Content-Disposition: inline
Content-Transfer-Encoding: base64

%s
--REL
Content-Type: image/png
Content-ID: <vt100@terminal-times.example>
Content-Disposition: inline
Content-Transfer-Encoding: base64

%s
--REL--
`, me, date.Format(time.RFC1123Z), b64(mastheadImage()), b64(terminalImage()))
}

func latin2Raw(date time.Time, me string) string {
	// ISO-8859-2 text, quoted-printable, to exercise charset decoding.
	return fmt.Sprintf(`From: =?ISO-8859-2?Q?Zbigniew_Ma=B3ecki?= <zbyszek@poczta.example>
To: %s
Subject: =?ISO-8859-2?Q?Za=BF=F3=B3=E6_g=EA=B6l=B1_ja=BC=F1?=
Date: %s
Message-ID: <latin2@poczta.example>
MIME-Version: 1.0
Content-Type: text/plain; charset=ISO-8859-2
Content-Transfer-Encoding: quoted-printable

Cze=B6=E6!

Ta wiadomo=B6=E6 jest w ISO-8859-2. NeoPine zamienia j=B1 na UTF-8.
(This message is in ISO-8859-2; NeoPine converts it to UTF-8.)

Pozdrawiam,
Zbyszek
`, me, date.Format(time.RFC1123Z))
}
