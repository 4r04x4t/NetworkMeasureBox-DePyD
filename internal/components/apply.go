//go:build !router

package components

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Applier handles one request of nmbd's: install, remove, enable, disable or refresh.
type Applier struct {
	M   Machine
	Now func() time.Time
}

const (
	lastName    = "last_id"
	stateName   = "state.json"
	auditName   = "audit.log"
	pendingName = "pending" // "<boot id> <component>" lines: layered packages before the restart
)

// Run handles the request bytes; nil, unreadable or already handled bytes do nothing (false).
// Every handled request gets an audit line and a published report.
func (a *Applier) Run(b []byte) (Report, bool) {
	if !validCatalog() || b == nil {
		return Report{}, false
	}
	w, err := ParseWant(b)
	if err != nil {
		return Report{}, false
	}
	sd := a.M.p(StateDir)
	if last, _ := readBounded(sd+"/"+lastName, 64); strings.TrimSpace(string(last)) == w.RID {
		return Report{}, false
	}
	if writeAtomic(sd+"/"+lastName, []byte(w.RID), 0o600) != nil {
		return Report{}, false // fail closed: without the record a re-trigger could repeat it
	}
	now := a.Now()
	r := Report{RID: w.RID, Action: w.Action, ID: w.ID, Outcome: OutOK}
	if d := now.Unix() - w.At; d > MaxAgeS || d < -MaxAgeS {
		r.Outcome, r.Reason = OutStale, "too_old"
	} else if w.Action != ActRefresh {
		a.do(w, &r, now)
	}
	r.Done, r.Family = a.Now().Unix(), a.M.Family()
	r.Items = a.States()
	line := fmt.Sprintf("%s id=%s action=%s component=%s outcome=%s reason=%s backup=%s",
		now.UTC().Format(time.RFC3339), r.RID, r.Action, dash(r.ID), r.Outcome, dash(r.Reason), dash(r.Backup))
	_ = appendLine(sd+"/"+auditName, line)
	if out, err := json.Marshal(r); err == nil {
		_ = writeAtomic(sd+"/"+stateName, out, 0o644)
	}
	return r, true
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// refusal is an action that was refused with a reason word; any other error is a failure.
type refusal string

func (r refusal) Error() string { return string(r) }

func (a *Applier) do(w Want, r *Report, now time.Time) {
	c, _ := Lookup(w.ID) // ParseWant checked it
	var err error
	switch w.Action {
	case ActInstall:
		err = a.install(c, r, now)
	case ActRemove:
		err = a.remove(c, r, now)
	case ActEnable, ActDisable:
		err = a.toggle(c, w.Action)
	}
	var ref refusal
	switch {
	case errors.As(err, &ref):
		r.Outcome, r.Reason = OutRefused, string(ref)
	case errors.Is(err, ErrUnsafe):
		r.Outcome, r.Reason = OutRefused, "unsafe_target"
	case err != nil:
		r.Outcome, r.Reason = OutFailed, "action_failed"
	}
}

// targets is every file the component puts on the system.
func (a *Applier) targets(c Component) []string {
	var t []string
	for _, b := range c.Binaries {
		t = append(t, a.M.BinDir()+"/"+b)
	}
	for _, u := range c.Units {
		t = append(t, UnitDir+"/"+u)
	}
	for _, s := range c.Sysusers {
		t = append(t, SysusersDir+"/"+s)
	}
	return t
}

func (a *Applier) backup(c Component, r *Report, now time.Time, action string) error {
	name := fmt.Sprintf("%s-%s-%s", now.UTC().Format("20060102T150405Z"), c.ID, action)
	bk, err := a.M.Backup(name, a.targets(c))
	if errors.Is(err, ErrUnsafe) {
		return err
	}
	if err != nil {
		return refusal("backup_failed")
	}
	r.Backup = bk
	return nil
}

// install: checks first (program, package manager, kit files, targets), then the backup, then
// the packages, the files, the users and systemd's reload.
func (a *Applier) install(c Component, r *Report, now time.Time) error {
	fam, kit := a.M.Family(), a.M.Kit()
	pkgs := c.Packages(fam)
	needPkgs := c.Program != "" && !a.M.HasProgram(c.Program)
	switch {
	case needPkgs && len(c.Apt)+len(c.Dnf) == 0:
		return refusal("needs_program")
	case needPkgs && len(pkgs) == 0:
		return refusal("no_package_manager")
	}
	src := a.sources(c, kit)
	for i, s := range src {
		if _, err := readBounded(a.M.p(s), fileMax); err != nil {
			return refusal("kit_missing")
		}
		if err := a.M.checkTarget(a.targets(c)[i]); err != nil {
			return err
		}
	}
	if err := a.backup(c, r, now, ActInstall); err != nil {
		return err
	}
	if needPkgs {
		restart, err := a.M.InstallPackages(fam, pkgs)
		if err != nil {
			return err
		}
		if restart {
			_ = appendLine(a.M.p(StateDir+"/"+pendingName), a.M.BootID()+" "+c.ID)
		}
	}
	return a.placeAll(c, src)
}

func (a *Applier) sources(c Component, kit string) []string {
	var s []string
	for _, b := range c.Binaries {
		s = append(s, kit+"/bin/"+b)
	}
	for _, u := range c.Units {
		s = append(s, kit+"/units/"+u)
	}
	for _, x := range c.Sysusers {
		s = append(s, kit+"/sysusers/"+x)
	}
	return s
}

func (a *Applier) placeAll(c Component, src []string) error {
	bin, t := a.M.BinDir(), a.targets(c)
	nb, nu := len(c.Binaries), len(c.Units)
	for i := range src {
		mode, rewrite := 0o644, ""
		switch {
		case i < nb:
			mode = 0o755
		case i < nb+nu:
			rewrite = bin
		}
		if err := a.M.Place(src[i], t[i], fsMode(mode), rewrite); err != nil {
			return err
		}
	}
	for _, s := range c.Sysusers {
		if err := a.M.SysusersApply(s); err != nil {
			return err
		}
	}
	if len(c.Units) == 0 {
		return nil
	}
	return a.M.Systemctl("daemon-reload")
}

// remove: backup, the units stopped and disabled, the files removed, systemd's reload. Distro
// packages and system users stay (other programs may use them; files may still be owned).
func (a *Applier) remove(c Component, r *Report, now time.Time) error {
	if a.state(c) == StNotInstalled {
		return refusal("not_installed")
	}
	if err := a.backup(c, r, now, ActRemove); err != nil {
		return err
	}
	if len(c.Units) > 0 {
		_ = a.M.Systemctl("disable", c.Units...) // a unit already gone is not a failure
	}
	for _, t := range a.targets(c) {
		if err := a.M.Remove(t); err != nil {
			return err
		}
	}
	if len(c.Units) == 0 {
		return nil
	}
	return a.M.Systemctl("daemon-reload")
}

// needsSecret names the file a part's unit needs before it can start (ConditionPathExists): the
// bot runs only once its token is set on System > Telegram bot. Without it an enable is refused
// with needs_secret, not reported as a failure (Debian 13 VPS, 2026-12-06).
var needsSecret = map[string]string{"bot": "/etc/nmb/bot-secret"}

func (a *Applier) toggle(c Component, verb string) error {
	if len(c.Units) == 0 {
		return refusal("no_service")
	}
	if a.state(c) == StNotInstalled {
		return refusal("not_installed")
	}
	if sec := needsSecret[c.ID]; verb == ActEnable && sec != "" && !a.M.exists(sec) {
		return refusal("needs_secret")
	}
	return a.M.Systemctl(verb, c.Units...)
}

// States reads every component's state.
func (a *Applier) States() []Item {
	var out []Item
	for _, c := range Catalog() {
		it := Item{ID: c.ID, State: a.state(c)}
		for _, u := range c.Units {
			it.Enabled = it.Enabled || it.State != StNotInstalled && a.M.Enabled(u)
		}
		if c.Program != "" {
			has := a.M.HasProgram(c.Program)
			it.Program = &has
		}
		out = append(out, it)
	}
	return out
}

func (a *Applier) state(c Component) string {
	if a.pending(c.ID) {
		return StNeedsRestart
	}
	if c.Program != "" && !a.M.HasProgram(c.Program) {
		return StNotInstalled
	}
	for _, b := range c.Binaries {
		if !a.M.exists(a.M.BinDir() + "/" + b) {
			return StNotInstalled
		}
	}
	for _, u := range c.Units {
		if !a.M.Loaded(u) {
			return StNotInstalled
		}
	}
	for _, u := range c.Units {
		if a.M.Active(u) {
			return StRunning
		}
	}
	return StInstalled
}

func (a *Applier) pending(id string) bool {
	b, _ := readBounded(a.M.p(StateDir+"/"+pendingName), 64<<10)
	boot := a.M.BootID()
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) == 2 && f[0] == boot && boot != "" && f[1] == id {
			return true
		}
	}
	return false
}
