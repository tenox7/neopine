// Package demo is an in-memory mail store filled with sample messages, so
// NeoPine can be tried (and tested) without a mail account. Mail sent from a
// demo account to its own address is delivered to its INBOX.
package demo

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tenox7/neopine/internal/backend"
	"github.com/tenox7/neopine/internal/config"
	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

func init() {
	backend.RegisterStore("demo", func(acct *config.Account, _ backend.Env) (mail.Store, error) {
		return storeFor(acct), nil
	})
	backend.RegisterSender("demo", func(acct *config.Account, _ backend.Env) (mail.Sender, error) {
		return &sender{store: storeFor(acct), email: acct.Email}, nil
	})
}

var (
	storesMu sync.Mutex
	stores   = map[string]*Store{}
)

func storeFor(acct *config.Account) *Store {
	storesMu.Lock()
	defer storesMu.Unlock()
	if s := stores[acct.Name]; s != nil {
		return s
	}
	s := New(acct.Email)
	stores[acct.Name] = s
	return s
}

type message struct {
	env *mail.Envelope
	raw []byte
}

type folder struct {
	name    string
	role    mail.Role
	nextUID mail.UID
	msgs    []*message
}

// Store is the in-memory store.
type Store struct {
	mu      sync.Mutex
	folders map[string]*folder
	changed chan struct{}
}

// New makes a demo store with sample mail addressed to me.
func New(me string) *Store {
	if me == "" {
		me = "you@neopine.example"
	}
	s := &Store{folders: map[string]*folder{}, changed: make(chan struct{}, 1)}
	for _, f := range []struct {
		name string
		role mail.Role
	}{
		{"INBOX", mail.RoleInbox}, {"Sent", mail.RoleSent}, {"Drafts", mail.RoleDrafts},
		{"Trash", mail.RoleTrash}, {"Archive", mail.RoleArchive}, {"Junk", mail.RoleJunk},
		{"Lists", mail.RoleNone}, {"Lists/golang-nuts", mail.RoleNone}, {"Lists/alpine-info", mail.RoleNone},
	} {
		s.folders[f.name] = &folder{name: f.name, role: f.role, nextUID: 1}
	}
	seed(s, me)
	return s
}

func (s *Store) add(name string, raw []byte, flags mail.Flags, date time.Time) {
	f := s.folders[name]
	env, err := msg.ParseRaw(raw)
	if err != nil {
		return
	}
	env.UID = f.nextUID
	f.nextUID++
	if flags == nil {
		flags = mail.Flags{}
	}
	env.Flags = flags
	if !date.IsZero() && env.Date.IsZero() {
		env.Date = date
	}
	if p, err := msg.Parse(raw, msg.Options{}); err == nil {
		env.Attachment = len(p.Attachments) > 0
	}
	f.msgs = append(f.msgs, &message{env: env, raw: raw})
}

func (s *Store) get(name string) (*folder, error) {
	f := s.folders[name]
	if f == nil {
		return nil, mail.ErrNoFolder
	}
	return f, nil
}

func (s *Store) Connect(context.Context) error { return nil }
func (s *Store) Close() error                  { return nil }

func (s *Store) Folders(context.Context) ([]mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []mail.Folder
	for _, f := range s.folders {
		out = append(out, s.info(f))
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Name == "INBOX") != (out[j].Name == "INBOX") {
			return out[i].Name == "INBOX"
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (s *Store) info(f *folder) mail.Folder {
	unseen := 0
	for _, m := range f.msgs {
		if !m.env.Flags.Has(mail.FlagSeen) {
			unseen++
		}
	}
	return mail.Folder{Name: f.name, Delim: "/", Role: f.role, RoleSure: f.role != mail.RoleNone,
		Messages: len(f.msgs), Unseen: unseen, UIDNext: uint32(f.nextUID)}
}

func (s *Store) Status(_ context.Context, name string) (mail.Folder, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.get(name)
	if err != nil {
		return mail.Folder{}, err
	}
	return s.info(f), nil
}

func (s *Store) Open(_ context.Context, name string) (*mail.FolderState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.get(name)
	if err != nil {
		return nil, err
	}
	st := &mail.FolderState{Name: name, UIDValidity: 1, Flags: map[mail.UID]mail.Flags{}}
	for _, m := range f.msgs {
		st.UIDs = append(st.UIDs, m.env.UID)
		st.Flags[m.env.UID] = m.env.Flags.Clone()
	}
	return st, nil
}

func (s *Store) find(f *folder, uid mail.UID) *message {
	for _, m := range f.msgs {
		if m.env.UID == uid {
			return m
		}
	}
	return nil
}

func (s *Store) Envelopes(_ context.Context, name string, uids []mail.UID) ([]*mail.Envelope, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.get(name)
	if err != nil {
		return nil, err
	}
	var out []*mail.Envelope
	for _, uid := range uids {
		if m := s.find(f, uid); m != nil {
			e := *m.env
			e.Flags = m.env.Flags.Clone()
			out = append(out, &e)
		}
	}
	return out, nil
}

func (s *Store) Fetch(ctx context.Context, name string, uid mail.UID) (*mail.Message, error) {
	envs, err := s.Envelopes(ctx, name, []mail.UID{uid})
	if err != nil {
		return nil, err
	}
	if len(envs) == 0 {
		return nil, mail.ErrNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.find(s.folders[name], uid)
	return &mail.Message{Envelope: envs[0], Raw: m.raw}, nil
}

func (s *Store) SetFlags(_ context.Context, name string, uids []mail.UID, flags []mail.Flag, add bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.get(name)
	if err != nil {
		return err
	}
	for _, uid := range uids {
		if m := s.find(f, uid); m != nil {
			for _, fl := range flags {
				if add {
					m.env.Flags[fl] = true
				} else {
					delete(m.env.Flags, fl)
				}
			}
		}
	}
	return nil
}

func (s *Store) Copy(_ context.Context, name string, uids []mail.UID, dest string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.get(name)
	if err != nil {
		return err
	}
	if _, err := s.get(dest); err != nil {
		return err
	}
	for _, uid := range uids {
		if m := s.find(f, uid); m != nil {
			fl := m.env.Flags.Clone()
			delete(fl, mail.FlagDeleted)
			s.add(dest, m.raw, fl, m.env.Date)
		}
	}
	return nil
}

func (s *Store) Move(ctx context.Context, name string, uids []mail.UID, dest string) error {
	if err := s.Copy(ctx, name, uids, dest); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.folders[name]
	f.msgs = slices.DeleteFunc(f.msgs, func(m *message) bool { return slices.Contains(uids, m.env.UID) })
	return nil
}

func (s *Store) Expunge(_ context.Context, name string, uids []mail.UID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.get(name)
	if err != nil {
		return err
	}
	f.msgs = slices.DeleteFunc(f.msgs, func(m *message) bool {
		return m.env.Flags.Has(mail.FlagDeleted) && (uids == nil || slices.Contains(uids, m.env.UID))
	})
	return nil
}

func (s *Store) Append(_ context.Context, name string, raw []byte, flags []mail.Flag, date time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.get(name); err != nil {
		return err
	}
	s.add(name, raw, mail.NewFlags(flags...), date)
	s.notify()
	return nil
}

func (s *Store) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

func (s *Store) Search(_ context.Context, name string, q mail.Query) ([]mail.UID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.get(name)
	if err != nil {
		return nil, err
	}
	has := func(hay, needle string) bool {
		return needle == "" || strings.Contains(strings.ToLower(hay), strings.ToLower(needle))
	}
	var out []mail.UID
	for _, m := range f.msgs {
		e := m.env
		from := mail.FormatDisplay(e.From)
		to := mail.FormatDisplay(append(append([]mail.Address{}, e.To...), e.Cc...))
		ok := has(from, q.From) && has(to, q.To) && has(e.Subject, q.Subject) &&
			has(string(m.raw), q.Body) && has(string(m.raw), q.Text) &&
			(!q.Unseen || !e.Flags.Has(mail.FlagSeen)) && (!q.Flagged || e.Flags.Has(mail.FlagFlagged)) &&
			(!q.Deleted || e.Flags.Has(mail.FlagDeleted)) &&
			(q.Since.IsZero() || !e.Date.Before(q.Since)) && (q.Before.IsZero() || e.Date.Before(q.Before))
		if ok {
			out = append(out, e.UID)
		}
	}
	return out, nil
}

func (s *Store) CreateFolder(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.folders[name] == nil {
		s.folders[name] = &folder{name: name, nextUID: 1}
	}
	return nil
}

func (s *Store) DeleteFolder(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name == "INBOX" {
		return mail.ErrNotSupported
	}
	delete(s.folders, name)
	return nil
}

func (s *Store) RenameFolder(_ context.Context, from, to string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := s.get(from)
	if err != nil {
		return err
	}
	delete(s.folders, from)
	f.name = to
	s.folders[to] = f
	return nil
}

// Watch implements mail.Watcher: it wakes up when mail is delivered.
func (s *Store) Watch(ctx context.Context, _ string, changed func()) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.changed:
			changed()
		}
	}
}

type sender struct {
	store *Store
	email string
}

// Send delivers to the demo INBOX when one recipient is the demo user.
func (d *sender) Send(ctx context.Context, from string, rcpts []string, raw []byte) error {
	for _, r := range rcpts {
		if strings.EqualFold(r, d.email) || strings.HasSuffix(strings.ToLower(r), "@neopine.example") {
			return d.store.Append(ctx, "INBOX", raw, nil, time.Now())
		}
	}
	return nil
}

// SampleImage is a PNG used by the sample mail, to try inline images.
func SampleImage() []byte {
	const w, h = 240, 160
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			fx, fy := float64(x)/w, float64(y)/h
			// A sunset over the sea: sky gradient, sun, waves.
			r := uint8(255 * (0.9 - 0.4*fy))
			g := uint8(255 * (0.45 + 0.3*fy*fy))
			b := uint8(255 * (0.35 + 0.5*fy))
			dx, dy := fx-0.5, fy-0.55
			if dx*dx*2.25+dy*dy < 0.03 {
				r, g, b = 255, 214, 90
			}
			if fy > 0.6 {
				wave := math.Sin(fx*40+fy*90) * 0.5
				r = uint8(30 + 40*wave + 60*(1-fy))
				g = uint8(70 + 30*wave)
				b = uint8(140 + 40*wave)
			}
			img.Set(x, y, color.RGBA{r, g, b, 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}
