package ui

import (
	"context"
	"strings"
	"testing"

	"github.com/tenox7/neopine/internal/mail"
	"github.com/tenox7/neopine/internal/msg"
)

// TestPostponedReplyFlags: a reply that goes through Drafts still flags
// the original \Answered when it is sent, keeps Bcc, and never sends the
// local headers. A stale UID flags nothing.
func TestPostponedReplyFlags(t *testing.T) {
	ta := newTestApp(t, "")
	ctx := context.Background()
	f := ta.a.folder
	uid, other := f.UIDAt(0), f.UIDAt(1)
	m, err := ta.ac.Store.Fetch(ctx, "INBOX", uid)
	if err != nil {
		t.Fatal(err)
	}
	orig, err := msg.Parse(m.Raw, msg.Options{})
	if err != nil {
		t.Fatal(err)
	}

	// Postpone: what goes to Drafts.
	ta.run(ta.a.Compose(msg.Reply(orig, msg.ReplyOptions{From: ta.ac.Address(ta.a.cfg.General)}), newReplyInfo(f, uid, orig, false)))
	s := ta.a.top().(*ComposeScreen)
	d, _ := s.build(ta.a)
	d.Bcc = []mail.Address{{Email: "boss@example.com"}}
	s.localHeaders(d)
	raw, err := d.Build()
	if err != nil {
		t.Fatal(err)
	}
	ta.a.Pop()
	draft, err := msg.Parse(raw, msg.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := draftFrom(draft); len(got.Bcc) != 1 || len(got.Headers) != 0 {
		t.Fatalf("resumed draft: Bcc %v, headers %v (local headers must not be sent)", got.Bcc, got.Headers)
	}

	r := ta.a.replyFrom(draft)
	if r == nil || r.acct != ta.ac || r.folder != "INBOX" || r.uid != uid || !r.resumed || r.forward || !sameMsgID(r.msgID, orig.MessageID) {
		t.Fatalf("replyFrom: %+v", r)
	}

	send := func(r *replyInfo) {
		ta.run(ta.a.Compose(draftFrom(draft), r))
		s := ta.a.top().(*ComposeScreen)
		ta.msg(sentMsg{screen: s, acct: ta.ac, n: 1})
	}
	answered := func(u mail.UID) bool {
		envs, err := ta.ac.Store.Envelopes(ctx, "INBOX", []mail.UID{u})
		if err != nil || len(envs) != 1 {
			t.Fatal(err)
		}
		return envs[0].Flags.Has(mail.FlagAnswered)
	}

	// The UID now holds another message: nothing is flagged.
	stale := *r
	stale.uid = other
	send(&stale)
	if answered(other) {
		t.Fatal("a stale UID flagged another message")
	}

	send(r)
	if !answered(uid) {
		t.Fatal("the original is not flagged \\Answered")
	}
	if !strings.Contains(string(raw), replyHeader) {
		t.Fatal("no reply header in the postponed copy")
	}
}
