package botstat

import "testing"

// HEAL slice 3: the heal summary and request are held to their form.
func TestHealForms(t *testing.T) {
	ok := Heal{Helper: "ok", Units: 6, Failed: []string{"nmb-bot.service"}, Files: []HealFile{{File: "box-settings.conf", State: "broken"}},
		Steps: []HealStep{{At: 1, Tier: 3, Action: "nmbd_rollback", Target: "nmbd", By: "auto", Result: "done"}}}
	if !ok.Check() {
		t.Fatal("good summary refused")
	}
	for _, bad := range []Heal{
		{Helper: "OK"}, {Helper: "ok", Failed: []string{"../x"}}, {Helper: "ok", Files: []HealFile{{File: "a/b", State: "ok"}}},
		{Helper: "ok", Steps: []HealStep{{Tier: 4, Action: "x", By: "a", Result: "b"}}},
		{Helper: "ok", Steps: []HealStep{{Tier: 1, Action: "x", By: "a", Result: "b\n"}}},
	} {
		if bad.Check() {
			t.Errorf("taken: %+v", bad)
		}
	}
	for a, want := range map[HealArgs]bool{{Action: "audit"}: true, {Action: "audit", Target: "x"}: false, {Action: "restart"}: false,
		{Action: "restart", Target: "nmb-bot.service"}: true, {Action: "settings_restore", Target: "../a"}: false, {Action: "rm", Target: "a"}: false} {
		if a.Valid() != want {
			t.Errorf("%+v: want %v", a, want)
		}
	}
	if (HealAnswer{ID: "0123456789ABCDEF"}).Check() || (HealAnswer{ID: "01"}).Check() {
		t.Fatal("answer id")
	}
}
