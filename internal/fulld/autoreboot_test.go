//go:build !router

package fulld

import (
	"path/filepath"
	"testing"
	"time"

	"nmb/internal/sysact"
)

func newTestAutoRebootDeps(now *time.Time, up *int64, idle *bool, lastTS *int64, wrote *[]byte) autoRebootDeps {
	return autoRebootDeps{
		config: func() autoRebootCfg {
			return autoRebootCfg{Enabled: true, Hour: 4, MinUptimeMin: 60, CooldownHours: 24}
		},
		rebootRequired: func() bool { return true },
		helper:         func() bool { return true },
		synced:         func() bool { return true },
		uptimeSec:      func() *int64 { return up },
		idle:           func() bool { return *idle },
		now:            func() time.Time { return *now },
		zone:           time.UTC,
		readLastTS:     func() int64 { return *lastTS },
		writeLastTS:    func(ts int64) error { *lastTS = ts; return nil },
		writeWant:      func(b []byte) error { *wrote = append([]byte(nil), b...); return nil },
		random:         func(b []byte) error { copy(b, []byte{1, 2, 3, 4, 5, 6, 7, 8}); return nil },
	}
}

func TestAutoRebootGuardsAndTrigger(t *testing.T) {
	p := boxPlaces(t)
	p.RunRoot = t.TempDir()
	now := time.Date(2026, 12, 16, 4, 15, 0, 0, time.UTC)
	var wrote []byte
	var lastTS int64
	up := int64(7200)
	idle := true
	deps := newTestAutoRebootDeps(&now, &up, &idle, &lastTS, &wrote)

	// Wrong hour -> no reboot.
	now = time.Date(2026, 12, 16, 3, 59, 0, 0, time.UTC)
	if checkAutoReboot(deps) {
		t.Fatal("expected skip outside maintenance hour")
	}

	// Busy -> no reboot.
	now = time.Date(2026, 12, 16, 4, 15, 0, 0, time.UTC)
	idle = false
	if checkAutoReboot(deps) {
		t.Fatal("expected skip when not idle")
	}
	idle = true

	// Low uptime -> no reboot.
	up = 600
	if checkAutoReboot(deps) {
		t.Fatal("expected skip when uptime below min")
	}
	up = 7200

	// All conditions satisfied -> triggers reboot and records cooldown.
	if !checkAutoReboot(deps) || len(wrote) == 0 || lastTS != now.Unix() {
		t.Fatalf("expected trigger: wrote=%q lastTS=%d", wrote, lastTS)
	}
	w, err := sysact.ParseWant(wrote)
	if err != nil || w.Action != sysact.ActReboot {
		t.Fatalf("invalid want: %+v err=%v", w, err)
	}

	// Cooldown prevents repeat reboot.
	wrote = nil
	if checkAutoReboot(deps) || wrote != nil {
		t.Fatal("expected cooldown to block repeat auto-reboot")
	}
	_ = filepath.Join(p.StateRoot, folderName)
}

func TestAutoRebootConfigSave(t *testing.T) {
	p := boxPlaces(t)
	p.RunRoot = t.TempDir()
	if err := p.saveAutoRebootConfig(true, 3); err != nil {
		t.Fatal(err)
	}
	cfg := p.autoRebootConfig()
	if !cfg.Enabled || cfg.Hour != 3 {
		t.Fatalf("unexpected saved config: %+v", cfg)
	}
}
