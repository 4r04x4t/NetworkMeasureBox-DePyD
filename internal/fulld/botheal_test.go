//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"nmb/internal/botstat"
	"nmb/internal/ipc"
	"nmb/internal/maint"
)

func healSeam(st maint.Status, stErr error) (*botHeal, *[]string) {
	var wrote []string
	h := &botHeal{status: func() (maint.Status, error) { return st, stErr },
		write:  func(b []byte) error { wrote = append(wrote, string(b)); return nil },
		random: func(p []byte) error { copy(p, []byte{1, 2, 3, 4, 5, 6, 7, 8}); return nil },
		now:    func() time.Time { return time.Unix(10_000, 0) }}
	return h, &wrote
}

// HEAL slice 3: heal.status sums up the helper's status in the bot's form; units off the list
// and parts not of their form never reach the bot.
func TestBotHealSummary(t *testing.T) {
	st := maint.Status{Checked: 9_000, Services: []maint.Service{{Unit: "nmb-bot.service", Loaded: true, Active: "failed"},
		{Unit: "evil.service", Loaded: true, Active: "failed"}, {Unit: "nmb-wg.service", Loaded: false, Active: "inactive"}},
		Heal: &maint.Heal{Policy: maint.Policy{On: true, Failures: 3, Minutes: 10}, Nmbd: "active", Rollback: "none",
			Settings: []maint.Setting{{File: "box-settings.conf", State: "broken", Good: true}},
			History:  []maint.Event{{At: 9_500, Tier: 2, Action: "settings_restore", Target: "box-settings.conf", By: "bot", Result: "done"}}}}
	h, _ := healSeam(st, nil)
	s := h.summary()
	if s.Helper != "ok" || s.Units != 1 || !slices.Equal(s.Failed, []string{"nmb-bot.service"}) || !s.AutoOn || len(s.Files) != 1 || len(s.Steps) != 1 || !s.Check() {
		t.Fatalf("%+v", s)
	}
	st.Heal.History[0].Target = "../../etc/shadow"
	if s := h.summary(); len(s.Steps) != 0 {
		t.Fatalf("a step not of its form passed: %+v", s.Steps)
	}
	h, _ = healSeam(maint.Status{}, errors.New("missing"))
	if s := h.summary(); s.Helper != "missing" || !s.Check() {
		t.Fatalf("%+v", s)
	}
	h, _ = healSeam(maint.Status{Checked: 1}, nil)
	if s := h.summary(); s.Helper != "stale" {
		t.Fatalf("%+v", s)
	}
}

// heal.request writes exactly the helper's closed form, by "bot"; anything else is refused and
// writes nothing.
func TestBotHealRequest(t *testing.T) {
	h, wrote := healSeam(maint.Status{}, nil)
	call := func(args string) error {
		_, err := h.request(context.Background(), &ipc.Request{Args: json.RawMessage(args)})
		return err
	}
	for _, bad := range []string{`{"action":"restart","target":"nmbd.service"}`, `{"action":"restart","target":"ssh.service"}`,
		`{"action":"settings_restore","target":"../nmb.conf"}`, `{"action":"settings_restore","target":"web-login"}`,
		`{"action":"audit","target":"x"}`, `{"action":"shell"}`, `{"action":"audit","x":1}`, `{"action":"nmbd_rollback"}`} {
		if call(bad) == nil {
			t.Errorf("taken: %s", bad)
		}
	}
	if len(*wrote) != 0 {
		t.Fatalf("a refusal wrote: %v", *wrote)
	}
	for args, want := range map[string]maint.Want{
		`{"action":"audit"}`:                                         {Action: maint.ActAudit},
		`{"action":"restart","target":"nmb-bot.service"}`:            {Action: maint.ActRestart, Unit: "nmb-bot.service"},
		`{"action":"settings_restore","target":"bot-settings.conf"}`: {Action: maint.ActSettingsRestore, File: "bot-settings.conf"},
	} {
		*wrote = nil
		if err := call(args); err != nil || len(*wrote) != 1 {
			t.Fatalf("%s: %v %v", args, err, *wrote)
		}
		w, err := maint.ParseWant([]byte((*wrote)[0]))
		if err != nil || w.By != maint.ByBot || w.Action != want.Action || w.Unit != want.Unit || w.File != want.File || w.ID != "0102030405060708" {
			t.Fatalf("%s: %+v %v", args, w, err)
		}
	}
	if !(botstat.HealAnswer{ID: "0102030405060708"}).Check() {
		t.Fatal("answer form")
	}
}
