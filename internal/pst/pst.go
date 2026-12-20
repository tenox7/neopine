package pst

import (
	"strings"
	"time"
	"unicode/utf8"

	"github.com/tenox7/neopine/internal/codepage"
	"github.com/tenox7/neopine/internal/rtf"
)

// Limits against hostile files.
const (
	maxFolders     = 100000
	maxFolderDeep  = 64
	maxEmbedDeep   = 8 // messages inside messages
	maxAttachments = 5000
	maxRecipients  = 20000
)

// Node numbers with a fixed meaning.
const (
	nidStore      = 0x21
	nidRootFolder = 0x122

	nidHierarchy   = 0x0D // with the number of a folder: the table of its folders
	nidContents    = 0x0E // the table of its messages
	nidRecipients  = 0x692
	nidAttachments = 0x671
)

// Properties.
const (
	pImportance       = 0x0017
	pMessageClass     = 0x001A
	pSubject          = 0x0037
	pClientSubmitTime = 0x0039
	pSentReprName     = 0x0042
	pSentReprType     = 0x0064
	pSentReprEmail    = 0x0065
	pHeaders          = 0x007D
	pSenderName       = 0x0C1A
	pSenderType       = 0x0C1E
	pSenderEmail      = 0x0C1F
	pRecipientType    = 0x0C15
	pDisplayCc        = 0x0E03
	pDisplayTo        = 0x0E04
	pDeliveryTime     = 0x0E06
	pMessageFlags     = 0x0E07
	pMessageSize      = 0x0E08
	pBody             = 0x1000
	pRTFCompressed    = 0x1009
	pHTML             = 0x1013
	pMessageID        = 0x1035
	pReferences       = 0x1039
	pInReplyTo        = 0x1042
	pLastVerb         = 0x1081
	pFlagStatus       = 0x1090
	pDisplayName      = 0x3001
	pAddressType      = 0x3002
	pEmailAddress     = 0x3003
	pCreationTime     = 0x3007
	pModifiedTime     = 0x3008
	pIPMSubtree       = 0x35E0
	pContentCount     = 0x3602
	pUnreadCount      = 0x3603
	pContainerClass   = 0x3613
	pAttachData       = 0x3701
	pAttachFilename   = 0x3704
	pAttachMethod     = 0x3705
	pAttachLongName   = 0x3707
	pAttachMimeTag    = 0x370E
	pAttachContentID  = 0x3712
	pSMTPAddress      = 0x39FE
	pInternetCodepage = 0x3FDE
	pMessageCodepage  = 0x3FFD
	pSenderSMTP       = 0x5D01
	pSentReprSMTP     = 0x5D02
	pAttachHidden     = 0x7FFE
)

// Bits of Message.Flags and Summary.Flags (PidTagMessageFlags).
const (
	FlagRead      = 0x01
	FlagUnsent    = 0x08 // a draft
	FlagHasAttach = 0x10
)

// Folder is one folder of the file.
type Folder struct {
	ID     uint32
	Parent uint32 // 0 for a folder at the top
	Name   string
	Class  string // what it holds: IPF.Note (mail), IPF.Contact, IPF.Appointment, ...
	Count  int    // messages
	Unread int
}

// Summary is one line of the list of a folder.
type Summary struct {
	ID      uint32
	Class   string // IPM.Note is mail
	Subject string
	From    string // a name, not an address
	To      string // names
	Date    time.Time
	Size    int64
	Flags   uint32
	Flagged bool
	Replied bool
	Forward bool
}

// Address is a sender or a recipient.
type Address struct {
	Name, Email string
}

// Recipient kinds.
const (
	To  = 1
	Cc  = 2
	Bcc = 3
)

// Recipient is one recipient of a message.
type Recipient struct {
	Address
	Kind int
}

// Message is one item of a folder with all that is in it.
type Message struct {
	Class      string
	Subject    string
	Headers    string // the header as it came from the internet, "" for mail that did not
	From       Address
	Sender     Address // who sent it for From, when that is another
	Recipients []Recipient
	DisplayTo  string // the names of the recipients, as Outlook shows them
	DisplayCc  string
	Date       time.Time // sent
	Received   time.Time
	MessageID  string
	InReplyTo  string
	References string
	Text       string // the body as plain text
	HTML       string // the body as HTML, UTF-8
	Flags      uint32
	Flagged    bool
	Replied    bool
	Forward    bool
	Important  int // 0 low, 1 normal, 2 high

	Attachments []Attachment
	// Problems says what could not be read: a damaged attachment, ...
	Problems []string
}

// Attachment is one attachment of a message.
type Attachment struct {
	Name      string // as the sender wrote it: not safe as a file name
	Type      string // MIME type, "" when the file names none
	ContentID string
	Data      []byte
	Hidden    bool     // a picture of the HTML body
	Message   *Message // the attachment is a message
}

func isMail(nid uint32) bool { return nid&0x1F == 0x04 }

// Folders lists the folders of the file below its top, parents before
// their children.
func (f *File) Folders() ([]Folder, error) {
	top := uint32(nidRootFolder)
	if n, ok, err := f.node(nidStore); err != nil {
		return nil, err
	} else if ok {
		if h, err := f.open(n); err == nil {
			if p, err := h.props(); err == nil {
				// The entry ID of the top folder: its node is the last 4 bytes.
				if id := p.bin(pIPMSubtree); len(id) == 24 {
					top = le.Uint32(id[20:])
				}
			}
		}
	}
	var out []Folder
	seen := map[uint32]bool{top: true}
	if err := f.walkFolders(top, 0, 0, seen, &out); err != nil && len(out) == 0 {
		if top == nidRootFolder {
			return nil, err
		}
		// The file may name a top that is not there: take the root.
		top = nidRootFolder
		seen[top] = true
		if err := f.walkFolders(top, 0, 0, seen, &out); err != nil && len(out) == 0 {
			return nil, err
		}
	}
	if top == nidRootFolder {
		out = mailTree(out)
	}
	return out, nil
}

// mailTree cuts a list of all folders of a file to the folders of the
// mail. An .ost file does not name the top of its mail: it is the folder
// IPM_SUBTREE (the one with the most folders, when the file has more).
// When there is none, all folders stay.
func mailTree(all []Folder) []Folder {
	parent := make(map[uint32]uint32, len(all))
	for _, fo := range all {
		parent[fo.ID] = fo.Parent
	}
	under := func(id, top uint32) bool {
		for i := 0; i <= maxFolderDeep && id != 0; i++ {
			if id = parent[id]; id == top {
				return true
			}
		}
		return false
	}
	best, most := uint32(0), 0
	for _, fo := range all {
		if fo.Name != "IPM_SUBTREE" {
			continue
		}
		n := 0
		for _, o := range all {
			if under(o.ID, fo.ID) {
				n++
			}
		}
		if n > most {
			best, most = fo.ID, n
		}
	}
	if best == 0 {
		return all
	}
	var out []Folder
	for _, fo := range all {
		if !under(fo.ID, best) {
			continue
		}
		if fo.Parent == best {
			fo.Parent = 0
		}
		out = append(out, fo)
	}
	return out
}

func (f *File) tableOf(nid uint32) (*table, error) {
	n, ok, err := f.node(nid)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, damaged("node %#x is not in the file", nid)
	}
	h, err := f.open(n)
	if err != nil {
		return nil, err
	}
	return h.table()
}

func (f *File) walkFolders(nid, parent uint32, deep int, seen map[uint32]bool, out *[]Folder) error {
	t, err := f.tableOf(nid&^0x1F | nidHierarchy)
	if err != nil {
		return err
	}
	for _, row := range t.rows {
		id := t.id(row)
		if seen[id] || len(*out) >= maxFolders || id&0x1F != 0x02 {
			continue
		}
		seen[id] = true
		fo := Folder{ID: id, Parent: parent, Name: t.str(row, pDisplayName)}
		if n, ok := t.num(row, pContentCount); ok {
			fo.Count = int(n)
		}
		if n, ok := t.num(row, pUnreadCount); ok {
			fo.Unread = int(n)
		}
		fo.Class = t.str(row, pContainerClass)
		if fo.Class == "" {
			fo.Class = f.folderClass(id)
		}
		*out = append(*out, fo)
		if deep < maxFolderDeep {
			f.walkFolders(id, id, deep+1, seen, out) // a folder that cannot be read has no folders
		}
	}
	return nil
}

func (f *File) folderClass(nid uint32) string {
	n, ok, err := f.node(nid)
	if err != nil || !ok {
		return ""
	}
	h, err := f.open(n)
	if err != nil {
		return ""
	}
	p, err := h.props()
	if err != nil {
		return ""
	}
	return p.str(pContainerClass)
}

// Messages lists the items of a folder, in the order of the file.
func (f *File) Messages(folder uint32) ([]Summary, error) {
	t, err := f.tableOf(folder&^0x1F | nidContents)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(t.rows))
	seen := make(map[uint32]bool, len(t.rows))
	for _, row := range t.rows {
		id := t.id(row)
		if seen[id] || !isMail(id) {
			continue
		}
		seen[id] = true
		s := Summary{ID: id, Class: t.str(row, pMessageClass), Subject: subject(t.str(row, pSubject)),
			From: t.str(row, pSentReprName), To: t.str(row, pDisplayTo)}
		s.Date = t.time(row, pDeliveryTime)
		if s.Date.IsZero() {
			s.Date = t.time(row, pClientSubmitTime)
		}
		if s.Date.IsZero() {
			s.Date = t.time(row, pModifiedTime)
		}
		if n, ok := t.num(row, pMessageSize); ok {
			s.Size = n
		}
		if n, ok := t.num(row, pMessageFlags); ok {
			s.Flags = uint32(n)
		}
		if n, ok := t.num(row, pFlagStatus); ok {
			s.Flagged = n == 2
		}
		if n, ok := t.num(row, pLastVerb); ok {
			s.Replied, s.Forward = n == 102 || n == 103, n == 104
		}
		out = append(out, s)
	}
	return out, nil
}

// subject takes Outlook's mark off a subject: U+0001 and one character
// that tell how long the "RE: " in front is.
func subject(s string) string {
	if strings.HasPrefix(s, "\x01") {
		_, n := utf8.DecodeRuneInString(s[1:])
		return s[1+n:]
	}
	return s
}

// From reads the sender of one item. The list of a folder has only a
// name for it, and in some files not that.
func (f *File) From(id uint32) Address {
	n, ok, err := f.node(id)
	if err != nil || !ok {
		return Address{}
	}
	h, err := f.open(n)
	if err != nil {
		return Address{}
	}
	p, err := h.props()
	if err != nil {
		return Address{}
	}
	return sender(p)
}

// sender is who an item is from, and who sent it for them when that is
// another.
func sender(p *props) (from Address) {
	from, _ = senders(p)
	return from
}

func senders(p *props) (from, by Address) {
	from = address(p.str(pSentReprName), p.str(pSentReprType), p.str(pSentReprEmail), p.str(pSentReprSMTP))
	by = address(p.str(pSenderName), p.str(pSenderType), p.str(pSenderEmail), p.str(pSenderSMTP))
	// The two are often the same person, and only one of them has the
	// internet address.
	if from == (Address{}) || (from.Email == "" && by.Email != "" && from.Name == by.Name) {
		from, by = by, Address{}
	}
	if by == from || (by.Name == from.Name && by.Email == "") {
		by = Address{}
	}
	return from, by
}

// Message reads one item with its attachments.
func (f *File) Message(id uint32) (*Message, error) {
	n, ok, err := f.node(id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, damaged("message %#x is not in the file", id)
	}
	return f.message(n, 0)
}

func (f *File) message(n node, deep int) (*Message, error) {
	h, err := f.open(n)
	if err != nil {
		return nil, err
	}
	p, err := h.props()
	if err != nil {
		return nil, err
	}
	m := &Message{
		Class:      p.str(pMessageClass),
		Subject:    subject(p.str(pSubject)),
		Headers:    p.str(pHeaders),
		DisplayTo:  p.str(pDisplayTo),
		DisplayCc:  p.str(pDisplayCc),
		Date:       p.time(pClientSubmitTime),
		Received:   p.time(pDeliveryTime),
		MessageID:  p.str(pMessageID),
		InReplyTo:  p.str(pInReplyTo),
		References: p.str(pReferences),
		Important:  1,
	}
	m.From, m.Sender = senders(p)
	if m.Date.IsZero() {
		m.Date = p.time(pCreationTime)
	}
	if v, ok := p.num(pMessageFlags); ok {
		m.Flags = uint32(v)
	}
	if v, ok := p.num(pFlagStatus); ok {
		m.Flagged = v == 2
	}
	if v, ok := p.num(pLastVerb); ok {
		m.Replied, m.Forward = v == 102 || v == 103, v == 104
	}
	if v, ok := p.num(pImportance); ok {
		m.Important = int(v)
	}
	f.bodies(p, m)
	f.recipients(h, m)
	f.attachments(h, m, deep)
	return m, nil
}

// address makes an address of the properties of a sender or recipient.
// Mail inside one Exchange system has no internet address in the
// address field (the type is EX): the SMTP field has it then, if any.
func address(name, typ, email, smtp string) Address {
	a := Address{Name: strings.TrimSpace(name)}
	switch {
	case strings.Contains(smtp, "@"):
		a.Email = smtp
	case (typ == "" || strings.EqualFold(typ, "SMTP")) && strings.Contains(email, "@"):
		a.Email = email
	}
	a.Email = strings.TrimSpace(a.Email)
	if a.Name == a.Email || strings.Trim(a.Name, "'") == a.Email {
		a.Name = ""
	}
	return a
}

// bodies reads the text of a message: plain, HTML, and RTF when the
// file has only that.
func (f *File) bodies(p *props, m *Message) {
	m.Text = strings.ReplaceAll(p.str(pBody), "\r\n", "\n")
	if b, typ, ok := p.raw(pHTML); ok {
		switch typ {
		case ptUnicode:
			m.HTML = text(b, typ, 0)
		case ptBinary, ptString8:
			cp, _ := p.num(pInternetCodepage)
			switch {
			case codepage.Known(int(cp)):
				m.HTML = codepage.Decode(int(cp), b)
			case utf8.Valid(b):
				m.HTML = string(b)
			default:
				m.HTML = codepage.Decode(p.h.cp, b)
			}
		}
	}
	if m.HTML != "" && m.Text != "" {
		return
	}
	if doc, _ := rtf.Decompress(p.bin(pRTFCompressed)); len(doc) > 0 {
		if h, ok := rtf.HTML(doc); ok && m.HTML == "" {
			m.HTML = h
		} else if !ok && m.Text == "" && m.HTML == "" {
			m.Text = rtf.Text(doc)
		}
	}
}

func (f *File) subTable(h *heap, nid uint32) *table {
	n, ok := h.sub[nid]
	if !ok {
		return nil
	}
	sh, err := f.open(n)
	if err != nil {
		return nil
	}
	sh.cp = h.cp
	t, err := sh.table()
	if err != nil {
		return nil
	}
	return t
}

func (f *File) recipients(h *heap, m *Message) {
	t := f.subTable(h, nidRecipients)
	if t == nil {
		return
	}
	for _, row := range t.rows {
		if len(m.Recipients) >= maxRecipients {
			m.Problems = append(m.Problems, "more recipients than NeoPine reads")
			return
		}
		kind, _ := t.num(row, pRecipientType)
		r := Recipient{Kind: int(kind & 0xF), Address: address(t.str(row, pDisplayName), t.str(row, pAddressType), t.str(row, pEmailAddress), t.str(row, pSMTPAddress))}
		if r.Kind < To || r.Kind > Bcc {
			r.Kind = To
		}
		if r.Address != (Address{}) {
			m.Recipients = append(m.Recipients, r)
		}
	}
}

func (f *File) attachments(h *heap, m *Message, deep int) {
	t := f.subTable(h, nidAttachments)
	if t == nil {
		return
	}
	for _, row := range t.rows {
		if len(m.Attachments) >= maxAttachments {
			m.Problems = append(m.Problems, "more attachments than NeoPine reads")
			return
		}
		n, ok := h.sub[t.id(row)]
		if !ok {
			m.Problems = append(m.Problems, "an attachment is not in the file")
			continue
		}
		a, err := f.attachment(n, h.cp, deep)
		if err != nil {
			m.Problems = append(m.Problems, "an attachment cannot be read: "+err.Error())
			continue
		}
		m.Attachments = append(m.Attachments, *a)
	}
}

func (f *File) attachment(n node, cp, deep int) (*Attachment, error) {
	h, err := f.open(n)
	if err != nil {
		return nil, err
	}
	h.cp = cp
	p, err := h.props()
	if err != nil {
		return nil, err
	}
	a := &Attachment{Type: p.str(pAttachMimeTag), ContentID: p.str(pAttachContentID)}
	for _, id := range []uint16{pAttachLongName, pDisplayName, pAttachFilename} {
		if a.Name = p.str(id); a.Name != "" {
			break
		}
	}
	if v, ok := p.num(pAttachHidden); ok {
		a.Hidden = v != 0
	}
	ref, ok := p.m[pAttachData]
	if !ok {
		return a, nil
	}
	if ref.typ != ptObject {
		b, _, ok := p.raw(pAttachData)
		if !ok {
			return nil, damaged("its data is not there")
		}
		a.Data = b
		return a, nil
	}
	// An object: a place in the heap names the subnode that holds it. A
	// message is a property list; other objects (OLE) are plain data.
	where, err := h.item(le.Uint32(ref.val[:]))
	if err != nil || len(where) < 4 {
		return nil, damaged("its object is not there")
	}
	sn, ok := h.sub[le.Uint32(where)]
	if !ok {
		return nil, damaged("its object is not there")
	}
	if method, _ := p.num(pAttachMethod); method == 5 && deep < maxEmbedDeep {
		if em, err := f.message(sn, deep+1); err == nil {
			a.Message = em
			if a.Name == "" {
				a.Name = em.Subject
			}
			return a, nil
		}
	}
	if a.Data, err = f.bytesOf(sn.data); err != nil {
		return nil, err
	}
	return a, nil
}
