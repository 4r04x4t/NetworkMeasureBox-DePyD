//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"testing"

	"nmb/internal/botstat"
	"nmb/internal/ipc"
	"nmb/internal/netd/automode"
	"nmb/internal/netdsvc"
	"nmb/netd/mode"
)

// The bot's /mode verbs: a value off the list and a bad change id never reach nmb-netd; a
// choice goes as the timed net.set of network.mode; the status carries auto's reason.
func TestBotMode(t *testing.T) {
	var sent []netdsvc.NetRequest
	var audits []string
	b := botMode{
		read: func(context.Context) (netdsvc.Status, error) {
			return netdsvc.Status{Mode: &mode.Status{Active: "standalone"},
				Choice: &netdsvc.ChoiceView{Choice: "auto", Reason: automode.ReasonWaiting, WaitS: 30}}, nil
		},
		call: func(_ context.Context, r netdsvc.NetRequest) (netdsvc.NetReply, error) {
			sent = append(sent, r)
			return netdsvc.NetReply{Applied: true, ConfirmBy: 99}, nil
		},
		newID: func() (string, error) { return "00ff", nil },
		audit: func(e string, _ ...string) { audits = append(audits, e) },
	}
	req := func(v any) *ipc.Request { raw, _ := json.Marshal(v); return &ipc.Request{Args: raw} }
	ctx := context.Background()
	if a, _ := b.choose(ctx, req(botstat.ModeArgs{Mode: "mode_a"})); a.(botstat.ModeDone).Code != codeNotAllowed {
		t.Fatalf("%+v", a)
	}
	if a, _ := b.keep(ctx, req(botstat.KeepArgs{ChangeID: "../x"})); a.(botstat.ModeDone).Code != codeNotAllowed {
		t.Fatalf("%+v", a)
	}
	if len(sent) != 0 {
		t.Fatalf("refused values reached nmb-netd: %+v", sent)
	}
	a, _ := b.choose(ctx, req(botstat.ModeArgs{Mode: "router"}))
	if d := a.(botstat.ModeDone); !d.Done || d.ChangeID != "00ff" || d.ConfirmBy != 99 || len(sent) != 1 ||
		sent[0].Op != netdsvc.OpNetSet || sent[0].Values["mode"] != "router" || len(sent[0].Values) != 1 || len(audits) != 1 {
		t.Fatalf("%+v %+v %v", d, sent, audits)
	}
	checkBotModeStatus(t, b)
}

// checkBotModeStatus: the status carries auto's choice, reason and wait.
func checkBotModeStatus(t *testing.T, b botMode) {
	t.Helper()
	ctx := context.Background()
	st, _ := b.status(ctx, nil)
	if m := st.(botstat.Mode); !m.Known || m.Choice != "auto" || m.Reason != automode.ReasonWaiting || m.WaitS != 30 {
		t.Fatalf("%+v", m)
	}
}
