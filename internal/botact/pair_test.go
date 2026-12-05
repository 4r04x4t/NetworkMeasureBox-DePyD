//go:build !router

package botact

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
)

// BOT-LIVE: pairing takes only the sender of the owner's code (the fake's output is what
// --pair-code printed), and only as pending: nothing is added until the owner confirms. The old
// pairing added any new private sender at once.
func TestPairNeedsCodeAndConfirm(t *testing.T) {
	f := &fakeSys{loaded: true, active: "active", stored: true, chats: []int64{7},
		pairOut: []string{"", "id 7 seen 3 s ago (listed)\nid 50 seen 900 s ago\nid 1234542 seen 4 s ago\n"}}
	a, st, slept := bed(f)
	r, _ := a.Run(want(t, Want{Action: ActPair, Code: "ABCD2345"}))
	if r.Outcome != OutOK || !r.Pending || r.Added != 0 || len(f.setLines) != 0 || *slept != 1 {
		t.Fatalf("%+v %q slept %d", r, f.setLines, *slept)
	}
	if !slices.Equal(f.calls, []string{"stop", "pair", "pair", "start"}) || f.codes[0] != "ABCD2345" {
		t.Fatalf("calls %v codes %v", f.calls, f.codes)
	}
	checkPending(t, st)
	r, _ = a.Run(want(t, Want{Action: ActConfirm, ID: id2}))
	if r.Outcome != OutOK || r.Added != 1 || f.setLines[0] != "chat_ids = 7,1234542\n" || st.pending != nil {
		t.Fatalf("confirm: %+v %q", r, f.setLines)
	}
	if r, _ := a.Run(want(t, Want{Action: ActConfirm, ID: "1111111111111111"})); r.Reason != ReasonNoPending {
		t.Fatalf("confirmed twice: %+v", r)
	}
}

// BOT-LIVE: a pending chat expires with its code (10 minutes); a pair without a valid code is
// not even read.
func TestPairCodeExpires(t *testing.T) {
	f := &fakeSys{loaded: true, stored: true, chats: []int64{7}}
	a, st, _ := bed(f)
	st.pending = &Pending{ID: 42, Seen: now - CodeLife, Until: now - 1}
	if r, _ := a.Run(want(t, Want{Action: ActConfirm})); r.Reason != ReasonNoPending || len(f.setLines) != 0 {
		t.Fatalf("expired: %+v", r)
	}
	for _, code := range []string{"", "abcd2345", "ABCD234O", "ABCD23456"} {
		if _, err := ParseWant(want(t, Want{Action: ActPair, Code: code})); err == nil {
			t.Errorf("code %q taken", code)
		}
	}
}

// BOT-WEB, BOT-LIVE: no code sender within the tries, two senders, four chats, or no token:
// nothing is written.
func TestPairRefusals(t *testing.T) {
	pair := Want{Action: ActPair, Code: "ABCD2345"}
	f := &fakeSys{loaded: true, active: "active", stored: true, chats: []int64{7}, pairOut: []string{"id 7 seen 1 s ago (listed)\nid 8 seen 9999 s ago\n"}}
	a, st, _ := bed(f)
	if r, _ := a.Run(want(t, pair)); r.Reason != ReasonNoMessage || st.pending != nil || f.calls[len(f.calls)-1] != "start" {
		t.Fatalf("no message: %+v %v", r, f.calls)
	}
	f = &fakeSys{loaded: true, stored: true, pairOut: []string{"id 42 seen 2 s ago\nid 43 seen 3 s ago\n"}}
	a, st, _ = bed(f)
	if r, _ := a.Run(want(t, pair)); r.Reason != ReasonNoMessage || st.pending != nil {
		t.Fatalf("two new senders: %+v", r)
	}
	f = &fakeSys{loaded: true, stored: true, chats: []int64{1, 2, 3, 4}}
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, pair)); r.Reason != ReasonChatsFull || len(f.calls) != 0 {
		t.Fatalf("full: %+v", r)
	}
	f = &fakeSys{loaded: true}
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, pair)); r.Reason != ReasonNoToken || len(f.calls) != 0 {
		t.Fatalf("no token: %+v", r)
	}
}

// BOT-LIVE: a chat is removed by its place and last digits as the page showed them; a list that
// changed, or the last chat, is refused.
func TestRemoveChat(t *testing.T) {
	f := &fakeSys{loaded: true, active: "active", stored: true, chats: []int64{7, 1234542}}
	a, _, _ := bed(f)
	if r, _ := a.Run(want(t, Want{Action: ActRemove, Slot: 1, Tail: "4543"})); r.Reason != ReasonNoSuchChat || len(f.setLines) != 0 {
		t.Fatalf("wrong tail: %+v", r)
	}
	r, _ := a.Run(want(t, Want{Action: ActRemove, Slot: 1, Tail: "4542", ID: id2}))
	if r.Outcome != OutOK || f.setLines[0] != "chat_ids = 7\n" || f.calls[len(f.calls)-1] != "restart" {
		t.Fatalf("remove: %+v %q %v", r, f.setLines, f.calls)
	}
	f = &fakeSys{loaded: true, stored: true, chats: []int64{7}}
	a, _, _ = bed(f)
	if r, _ := a.Run(want(t, Want{Action: ActRemove, Slot: 0, Tail: "0007"})); r.Reason != ReasonLastChat || len(f.setLines) != 0 {
		t.Fatalf("last: %+v", r)
	}
	for _, w := range []Want{{Action: ActRemove, Slot: 4, Tail: "0007"}, {Action: ActRemove, Tail: "7"}, {Action: ActConfirm, Tail: "0007"}} {
		if _, err := ParseWant(want(t, w)); err == nil {
			t.Errorf("%+v taken", w)
		}
	}
}

// checkPending: the chat that sent the code is kept until the code's end; the status shows its
// last digits only.
func checkPending(t *testing.T, st *memStore) {
	t.Helper()
	if st.pending == nil || st.pending.ID != 1234542 || st.pending.Until != now+CodeLife {
		t.Fatalf("pending %+v", st.pending)
	}
	if p := st.status.Pending; p == nil || p.Tail != "4542" || st.status.Paired[0] != (Paired{Slot: 0, Tail: "0007"}) {
		t.Fatalf("status %+v", st.status)
	}
	if pub, _ := json.Marshal(st.status); bytes.Contains(pub, []byte("1234542")) {
		t.Fatalf("a whole chat id published: %s", pub)
	}
}
