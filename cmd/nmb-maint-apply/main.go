//go:build !router

// Command nmb-maint-apply is the root helper of the box's maintenance (package G6).
// nmb-maint.path starts it when nmbd's request file changes. Without an argument it reads
// nmbd's request as untrusted input (internal/maint), acts only on allow-listed units and kernel
// keys, runs the audit and publishes the status. With --crashes alone (nmb-crashscan.timer) it
// only hands the listed units' new crash traces to nmbd.
package main

import (
	"fmt"
	"nmb/internal/clock"
	"os"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/config/value"
	"nmb/internal/maint"
	"nmb/internal/redact"
	"nmb/internal/web/api/config"
)

func main() {
	crashesOnly := len(os.Args) == 2 && os.Args[1] == argCrashes
	if len(os.Args) != 1 && !crashesOnly {
		fmt.Fprintln(os.Stderr, "nmb-maint-apply: takes no argument, or "+argCrashes+" alone")
		os.Exit(2)
	}
	if os.Geteuid() != 0 {
		fmt.Fprintln(os.Stderr, "nmb-maint-apply: must run as root")
		os.Exit(1)
	}
	sys := maint.Machine{Clock: clock.New(nil, nil)}
	crash := &maint.CrashScanner{Sys: sys, Scrub: crashScrub(), Lock: sys.CrashLock}
	if crashesOnly {
		crash.Run()
		printCrashes(crash)
		return
	}
	store := maint.FileStore{Dir: maint.StateDir}
	heal := &maint.Healer{Sys: sys, Store: store, Valid: settingsCheck(schema.Load())}
	boot := &maint.BootImporter{Sys: sys, Dirs: maint.BootConfDirs(), Names: maint.BootConfNames(), Check: bootCheck(schema.Load())}
	a := &maint.Applier{Sys: sys, Store: store, Heal: heal, Boot: boot, Crash: crash}
	st := a.Run(maint.ReadWant())
	fmt.Printf("nmb-maint-apply: action=%s result=%s %s\n", st.LastAction, st.LastResult, st.Reason)
	if boot.Done != nil {
		fmt.Println(bootAudit(boot.Done))
	}
	mirrorSnapshot()
	printCrashes(crash)
}

// argCrashes runs the crash scan alone.
const argCrashes = "--crashes"

func printCrashes(c *maint.CrashScanner) {
	if len(c.Found) > 0 {
		fmt.Printf("nmb-maint-apply: crash_trace units=%s\n", strings.Join(c.Found, ","))
	}
}

// crashScrub masks a trace by the log profile before it leaves the helper; nil (nothing handed
// over) when no scrubber can be built.
func crashScrub() func([]byte) []byte {
	sc, err := redact.BuildScrubber(redact.ProfileLog, nil)
	if err != nil {
		return nil
	}
	return func(b []byte) []byte { return sc.Scrub(nil, b) }
}

// bootCheck is the boot file's key check: a key of the table that the boot copy may write,
// never a secret (schema class or a name that says it is one), its value passing its row.
func bootCheck(keys *schema.Table) func(name, text string) string {
	return func(name, text string) string {
		k, ok := keys.Lookup(name)
		switch {
		case ok && (k.Class == schema.ClassSecret || redact.RefusedName(name)):
			return maint.BootCodeSecret
		case !ok || !k.MayWrite("bootcopy"):
			return maint.BootCodeUnknown
		case !value.Check(k, text).OK:
			return maint.BootCodeInvalid
		}
		return ""
	}
}

// bootAudit is the journal's line of an import: folder, result, key names and refusal codes.
func bootAudit(r *maint.BootReport) string {
	return fmt.Sprintf("nmb-maint-apply: boot_config dir=%s result=%s keys=%s refused=%s", r.Dir, r.Result,
		strings.Join(r.Keys, ","), strings.Join(r.Refused, ","))
}

// settingsCheck is the strict check of nmbd's settings files: each line a key of the file's own
// list whose value passes the same check the web page uses.
func settingsCheck(keys *schema.Table) func(name string, b []byte) bool {
	type rule struct {
		keys  []string
		check func(*schema.Table, string, string) (string, string)
	}
	rules := map[string]rule{
		"bot-settings.conf": {config.BotKeys(), config.CheckBotValue},
		"box-settings.conf": {config.BoxKeys(), config.CheckBoxValue},
	}
	return func(name string, b []byte) bool {
		r, ok := rules[name]
		return ok && maint.StrictKV(b, r.keys, func(k, v string) bool {
			canon, code := r.check(keys, k, v)
			return code == "" && canon == v
		})
	}
}

// mirrorSnapshot copies nmbd's debug snapshot to the boot partition (GAPS-6 item 5).
func mirrorSnapshot() {
	for _, dir := range maint.BootConfDirs() {
		copied, err := maint.SnapshotMirror{SrcDir: maint.SettingsDir, Dir: dir}.Run()
		switch {
		case err != nil:
			fmt.Printf("nmb-maint-apply: debug snapshot not copied to %s: %v\n", dir, err)
		case copied:
			fmt.Printf("nmb-maint-apply: debug snapshot copied to %s/%s\n", dir, maint.BootSnapshot)
		}
	}
}
