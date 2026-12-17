//go:build !router

package chat

import (
	"context"
	"strings"
	"testing"

	"nmb/internal/bot/tg"
	"nmb/internal/botstat"
)

type fakeP3Nmbd struct {
	*fakeNmbd
	calls []string
}

func (f *fakeP3Nmbd) Reboot(context.Context) (botstat.Done, error) {
	f.calls = append(f.calls, "reboot")
	return botstat.Done{Done: true}, nil
}

func (f *fakeP3Nmbd) AdblockAct(_ context.Context, action string) (botstat.Done, error) {
	f.calls = append(f.calls, "adblock:"+action)
	return botstat.Done{Done: true}, nil
}

func (f *fakeP3Nmbd) DyndnsAct(_ context.Context, action string) (botstat.Done, error) {
	f.calls = append(f.calls, "dyndns:"+action)
	return botstat.Done{Done: true}, nil
}

func (f *fakeP3Nmbd) VPNAct(_ context.Context, action string) (botstat.Done, error) {
	f.calls = append(f.calls, "vpn:"+action)
	return botstat.Done{Done: true}, nil
}

func (f *fakeP3Nmbd) BackupExport(context.Context) (botstat.BackupExport, error) {
	f.calls = append(f.calls, "backup:send")
	return botstat.BackupExport{Name: "nmb-backup.json", Data: []byte(`{"format":"nmb-backup/1"}`)}, nil
}

type p3DocSender struct {
	*recorder
	docs []string
}

func (s *p3DocSender) SendDocument(_ context.Context, _ int64, name, _ string, _ []byte) tg.Result {
	s.docs = append(s.docs, name)
	return tg.Result{Outcome: tg.OK}
}

func TestP3MutatingCommands(t *testing.T) {
	b := newBed(t, "en")
	p3 := &fakeP3Nmbd{fakeNmbd: b.n}
	ds := &p3DocSender{recorder: b.rec}
	b.b.cfg.Nmbd = p3
	b.b.cfg.Send = ds
	b.b.cfg.VPN = &fakeVPN{st: VPNStatus{Supported: true, State: "running", Port: 51820}}

	for _, cmd := range []string{"/reboot now", "/adblock on", "/dyndns update", "/vpn start"} {
		b.clk.Advance(commandRefill)
		_ = b.one(cmd)
		kb := b.rec.lastKeys()
		if len(kb) == 0 || len(kb[0]) == 0 {
			t.Fatalf("%s: expected confirmation keyboard", cmd)
		}
		b.clk.Advance(commandRefill)
		_ = b.one(kb[0][0].Data)
	}
	b.clk.Advance(commandRefill)
	_ = b.say("/backup send")

	got := strings.Join(p3.calls, ",")
	want := "reboot,adblock:on,dyndns:update,vpn:start,backup:send"
	if got != want {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	if len(ds.docs) == 0 || ds.docs[0] != "nmb-backup.json" {
		t.Fatalf("expected backup document sent, got %+v", ds.docs)
	}
}
