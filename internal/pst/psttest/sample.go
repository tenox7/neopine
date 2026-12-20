package psttest

import (
	"encoding/binary"
	"time"
)

// StoredRTF is an RTF document as a compressed RTF stream of the stored
// kind (no compression).
func StoredRTF(doc string) []byte {
	out := binary.LittleEndian.AppendUint32(nil, uint32(len(doc)+12))
	out = binary.LittleEndian.AppendUint32(out, uint32(len(doc)))
	out = binary.LittleEndian.AppendUint32(out, 0x414C454D)
	out = binary.LittleEndian.AppendUint32(out, 0)
	return append(out, doc...)
}

// Bytes makes n bytes that are not all the same, for attachments.
func Bytes(n int, seed byte) []byte {
	b := make([]byte, n)
	x := uint32(seed) + 1
	for i := range b {
		x = x*1664525 + 1013904223
		b[i] = byte(x >> 24)
	}
	return b
}

// Day is a day of 2024, for message dates.
func Day(month, day int) time.Time {
	return time.Date(2024, time.Month(month), day, 9, 30, 0, 0, time.UTC)
}

// Sample is a file with a bit of everything. All its text is in
// Windows-1252, so the old kind of file can hold it too.
//
//	Inbox           5 messages (1 unread)
//	Inbox/Projects  1 message
//	Sent Items      1 message
//	Calendar        1 appointment
//	Deleted Items   empty
func Sample() *File {
	you := Address{Name: "You", Email: "you@example.net"}
	inner := &Message{Subject: "Inner message", From: Address{Name: "Carol Inner", Email: "carol@example.org"}, To: []Address{you},
		Text: "the inner text\n", Date: Day(1, 3),
		Attach: []*Attachment{{Name: "inner.txt", Type: "text/plain", Data: []byte("inner file\n")}}}
	return &File{Folders: []*Folder{
		{Name: "Inbox", Messages: []*Message{
			{Subject: "Welcome", From: Address{Name: "Ann Example", Email: "ann@example.org"}, To: []Address{you},
				Text: "Hello,\n\nthis is the plain text.\n", HTML: "<html><body><p>Hello, this is <b>HTML</b>.</p></body></html>",
				Date: Day(1, 2), MessageID: "<welcome@example.org>"},
			{Subject: "Report", Prefix: true, Unread: true, Flagged: true,
				From: Address{Name: "Builder, Bob", Email: "/O=EXAMPLE/OU=FIRST/CN=RECIPIENTS/CN=BOB", Type: "EX"},
				To:   []Address{you, {Name: "Dave Copy", Email: "dave@example.org", Kind: 2}},
				Text: "The report is attached.\n",
				HTML: `<html><body><p>The report is attached.</p><img src="cid:pic1@example"></body></html>`,
				Date: Day(2, 10),
				Attach: []*Attachment{
					{Name: "report.pdf", Type: "application/pdf", Data: Bytes(20000, 1)},
					{Name: "pic.png", Type: "image/png", CID: "pic1@example", Hidden: true, Data: Bytes(300, 2)},
				}},
			{Subject: "Café déjà vu", Replied: true,
				From: Address{Name: "Erin Exchange", Email: "/O=EXAMPLE/CN=ERIN", Type: "EX", SMTP: "erin@example.org"},
				To:   []Address{you},
				Headers: "Received: from mx.example.org by mail.example.net; Tue, 5 Mar 2024 10:00:00 +0000\r\n" +
					"From: Erin Exchange <erin@example.org>\r\nTo: You <you@example.net>\r\n" +
					"Subject: =?utf-8?q?Caf=C3=A9_d=C3=A9j=C3=A0_vu?=\r\nDate: Tue, 5 Mar 2024 09:59:00 +0000\r\n" +
					"Message-ID: <cafe@example.org>\r\nMIME-Version: 1.0\r\n" +
					"Content-Type: multipart/mixed;\r\n\tboundary=\"old-boundary\"\r\nX-Kept: yes\r\n\r\n",
				Text: "Text with a stored header.\n", Date: Day(3, 5)},
			{Subject: "Fwd: inner", From: Address{Name: "Ann Example", Email: "ann@example.org"}, To: []Address{you},
				Text: "See the attached message.\n", Date: Day(3, 6),
				Attach: []*Attachment{{Name: "Inner message", Message: inner}}},
			{Subject: "Rich text only", From: Address{Name: "Ann Example", Email: "ann@example.org"}, To: []Address{you},
				RTF: StoredRTF(`{\rtf1\ansi\ansicpg1252 first line\par second line}`), Date: Day(3, 7)},
		}, Folders: []*Folder{
			{Name: "Projects", Messages: []*Message{
				{Subject: "Plan", From: Address{Name: "Ann Example", Email: "ann@example.org"}, To: []Address{you},
					Text: "The plan.\n", Date: Day(4, 1)},
			}},
		}},
		{Name: "Sent Items", Messages: []*Message{
			{Subject: "Re: Welcome", From: you,
				To: []Address{{Name: "Ann Example", Email: "ann@example.org"}, {Name: "Dave Copy", Email: "dave@example.org", Kind: 2},
					{Name: "Hidden Reader", Email: "hidden@example.org", Kind: 3}},
				Text: "Thank you.\n", Date: Day(1, 4), MessageID: "<re-welcome@example.net>"},
		}},
		{Name: "Calendar", Class: "IPF.Appointment", Messages: []*Message{
			{Class: "IPM.Appointment", Subject: "Meeting", From: you, Text: "In room 1.\n", Date: Day(5, 1)},
		}},
		{Name: "Deleted Items"},
	}}
}
