//go:build !router

package fulld

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/obs/log"
	"nmb/internal/routerd"
	"nmb/internal/statefile/kernrand"
	"nmb/internal/sysact"
	"nmb/internal/web/api/boxinfo"
	"nmb/internal/web/api/sysactions"
)

const (
	rebootRequiredPath   = "/run/reboot-required"
	autoRebootCheckEvery = 1 * time.Minute
	autoRebootLastFile   = "auto_reboot_last_ts"
	autoRebootConfFile   = "auto_reboot.json"
	autoRebootDefaultHr  = 4
	autoRebootDefaultUp  = 60 // minutes
	autoRebootDefaultCD  = 24 // hours
	eventAutoReboot      = "auto_reboot_triggered"
)

// autoRebootCfg holds the validated auto-reboot policy from nmb.conf and stored overrides.
type autoRebootCfg struct {
	Enabled       bool `json:"enabled"`
	Hour          int  `json:"hour"`
	MinUptimeMin  int  `json:"min_uptime_min"`
	CooldownHours int  `json:"cooldown_hours"`
}

func defaultAutoRebootCfg() autoRebootCfg {
	return autoRebootCfg{
		Enabled:       false,
		Hour:          autoRebootDefaultHr,
		MinUptimeMin:  autoRebootDefaultUp,
		CooldownHours: autoRebootDefaultCD,
	}
}

func (p Places) autoRebootConfig() autoRebootCfg {
	cfg := defaultAutoRebootCfg()
	if vals, code := speedconf.SectionValues(p.speedconfSource(), "system", []string{
		"auto_reboot", "auto_reboot_hour", "auto_reboot_min_uptime_min", "auto_reboot_cooldown_h",
	}); code == "" {
		if b, ok := parseBoolStr(vals["auto_reboot"]); ok {
			cfg.Enabled = b
		}
		if n, ok := parseIntRange(vals["auto_reboot_hour"], 0, 23); ok {
			cfg.Hour = n
		}
		if n, ok := parseIntRange(vals["auto_reboot_min_uptime_min"], 15, 1440); ok {
			cfg.MinUptimeMin = n
		}
		if n, ok := parseIntRange(vals["auto_reboot_cooldown_h"], 1, 168); ok {
			cfg.CooldownHours = n
		}
	}
	if b, err := (collectorStore{p}).read(autoRebootConfFile, 256); err == nil && len(b) > 0 {
		var saved struct {
			Enabled *bool `json:"enabled"`
			Hour    *int  `json:"hour"`
		}
		if json.Unmarshal(b, &saved) == nil {
			if saved.Enabled != nil {
				cfg.Enabled = *saved.Enabled
			}
			if saved.Hour != nil && *saved.Hour >= 0 && *saved.Hour <= 23 {
				cfg.Hour = *saved.Hour
			}
		}
	}
	return cfg
}

func (p Places) saveAutoRebootConfig(enabled bool, hour int) error {
	if hour < 0 || hour > 23 {
		return errors.New("hour out of range")
	}
	b, err := json.Marshal(struct {
		Enabled bool `json:"enabled"`
		Hour    int  `json:"hour"`
	}{Enabled: enabled, Hour: hour})
	if err != nil {
		return err
	}
	return (collectorStore{p}).write(autoRebootConfFile, b, 256)
}

func parseBoolStr(s string) (bool, bool) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes", "on":
		return true, true
	case "false", "0", "no", "off":
		return false, true
	default:
		return false, false
	}
}

func parseIntRange(s string, lo, hi int) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < lo || n > hi {
		return 0, false
	}
	return n, true
}

func rebootRequiredExists(path string) bool {
	_, err := os.Stat(path) // #nosec G304 -- fixed OS reboot-required flag path or test temp path
	return err == nil
}

type autoRebootDeps struct {
	config         func() autoRebootCfg
	rebootRequired func() bool
	helper         func() bool
	synced         func() bool
	uptimeSec      func() *int64
	idle           func() bool
	now            func() time.Time
	zone           *time.Location
	readLastTS     func() int64
	writeLastTS    func(int64) error
	writeWant      func([]byte) error
	random         func([]byte) error
	audit          func(event string, kv ...string)
}

func (p Places) newAutoRebootDeps(clk clock.Clock, gp routerd.GeneralParts) autoRebootDeps {
	sysDir := filepath.Join(p.StateRoot, folderName, sysactFolder)
	lg := p.logger()
	return autoRebootDeps{
		config:         p.autoRebootConfig,
		rebootRequired: func() bool { return rebootRequiredExists(rebootRequiredPath) },
		helper:         helperAt(sysact.StateDir, "nmb-sysact-apply"),
		synced:         syncedNow,
		uptimeSec:      func() *int64 { return boxinfo.System().Uptime() },
		idle:           func() bool { return autoRebootIdle(gp) },
		now:            clk.Wall,
		zone:           time.Local,
		readLastTS:     func() int64 { return readLastAutoRebootTS(p) },
		writeLastTS:    func(ts int64) error { return writeLastAutoRebootTS(p, ts) },
		writeWant:      func(b []byte) error { return writeWant(sysDir, b) },
		random:         kernrand.Read,
		audit: func(event string, kv ...string) {
			if lg == nil {
				return
			}
			var fs []log.Field
			for i := 0; i+1 < len(kv); i += 2 {
				fs = append(fs, log.Str(kv[i], kv[i+1]))
			}
			if event == eventAutoReboot {
				lg.Info(eventAutoReboot, "scheduled auto-reboot requested", fs...)
			}
		},
	}
}

func autoRebootIdle(gp routerd.GeneralParts) bool {
	if gp.Record == nil {
		return true
	}
	raw, err := gp.Record()
	if err != nil || len(raw) == 0 {
		return true
	}
	var env struct {
		Record struct {
			Details struct {
				SpeedState string `json:"speed_state"`
				Line       string `json:"line"`
			} `json:"details"`
		} `json:"record"`
	}
	if json.Unmarshal(raw, &env) != nil {
		return true
	}
	if s := env.Record.Details.SpeedState; s != "" && s != "idle" {
		return false
	}
	return env.Record.Details.Line != "down"
}

func readLastAutoRebootTS(p Places) int64 {
	b, err := (collectorStore{p}).read(autoRebootLastFile, 64)
	if err != nil || len(b) == 0 {
		return 0
	}
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func writeLastAutoRebootTS(p Places, ts int64) error {
	return (collectorStore{p}).write(autoRebootLastFile, []byte(strconv.FormatInt(ts, 10)), 64)
}

func checkAutoReboot(d autoRebootDeps) bool {
	cfg := d.config()
	if !cfg.Enabled || !d.rebootRequired() || !d.helper() || !d.synced() {
		return false
	}
	now := d.now()
	loc := d.zone
	if loc == nil {
		loc = time.UTC
	}
	if now.In(loc).Hour() != cfg.Hour || !d.idle() {
		return false
	}
	up := d.uptimeSec()
	if up == nil || *up < int64(cfg.MinUptimeMin)*60 {
		return false
	}
	if last := d.readLastTS(); last > 0 && now.Unix()-last < int64(cfg.CooldownHours)*3600 {
		return false
	}
	var rnd [8]byte
	if err := d.random(rnd[:]); err != nil {
		return false
	}
	w := sysact.Want{Action: sysact.ActReboot, ID: hex.EncodeToString(rnd[:]), At: now.Unix()}
	b, _ := json.Marshal(w)
	if _, err := sysact.ParseWant(b); err != nil {
		return false
	}
	if err := d.writeLastTS(now.Unix()); err != nil {
		return false
	}
	if err := d.writeWant(b); err != nil {
		return false
	}
	if d.audit != nil {
		d.audit(eventAutoReboot, "hour", strconv.Itoa(cfg.Hour), "uptime_s", strconv.FormatInt(*up, 10))
	}
	return true
}

func runAutoRebootLoop(ctx context.Context, clk clock.Clock, d autoRebootDeps) {
	t := clk.NewTicker(autoRebootCheckEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C():
			if checkAutoReboot(d) {
				return
			}
		}
	}
}

func (p Places) autoRebootView() sysactions.AutoRebootView {
	c := p.autoRebootConfig()
	return sysactions.AutoRebootView{
		Enabled:       c.Enabled,
		Hour:          c.Hour,
		MinUptimeMin:  c.MinUptimeMin,
		CooldownHours: c.CooldownHours,
		LastTS:        readLastAutoRebootTS(p),
	}
}
