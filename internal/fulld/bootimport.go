//go:build !router

package fulld

import (
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"nmb/internal/config/schema"
	"nmb/internal/maint"
	"nmb/internal/redact"
	"nmb/internal/routerd"
	"nmb/internal/web/api/config"
)

// nmbd's side of the boot partition's nmb.conf (package MISCGAPS b): nmb-maint-apply leaves the
// checked key lines in maint.BootImportName in nmbd's folder; nmbd sets each through the same
// checks as nmbd --config-set (config.Area.SetOne), writes one audit line with the key names,
// and removes the file, so it is applied once. It looks at start and once a minute (the helper
// runs two minutes after boot).

const (
	bootImportEvery = time.Minute
	bootImportMax   = 64 << 10
	eventBootImport = "config_boot_import"
	eventBootRefuse = "config_boot_import_refused"
)

// setter is the settings area's one-key set.
type setter interface {
	SetOne(name, text string) (config.SetResult, error)
}

// bootImport applies the handed-over file of dir once.
type bootImport struct {
	dir   string
	set   setter
	keys  *schema.Table
	audit func(event string, names []string)
}

// run applies and removes the file; nothing when there is none.
func (b bootImport) run() {
	root, err := os.OpenRoot(b.dir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	f, err := root.OpenFile(maint.BootImportName, os.O_RDONLY, 0)
	if err != nil {
		return
	}
	text, err := io.ReadAll(io.LimitReader(f, bootImportMax+1))
	_ = f.Close()
	_ = root.Remove(maint.BootImportName) // once, whatever its fate
	if err != nil || len(text) > bootImportMax {
		b.audit(eventBootRefuse, []string{"file:" + maint.BootCodeInvalid})
		return
	}
	saved, refused := b.apply(string(text))
	if len(saved) > 0 {
		b.audit(eventBootImport, saved)
	}
	if len(refused) > 0 {
		b.audit(eventBootRefuse, refused)
	}
}

// apply sets each "name = value" line; a secret is refused here too (the helper refused it
// already), never logged.
func (b bootImport) apply(text string) (saved, refused []string) {
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		name, value, ok := strings.Cut(line, " = ")
		k, known := b.keys.Lookup(name)
		switch {
		case !ok || !known:
			refused = append(refused, safeName(name)+":"+maint.BootCodeUnknown)
			continue
		case k.Class == schema.ClassSecret || redact.RefusedName(name):
			refused = append(refused, name+":"+maint.BootCodeSecret)
			continue
		}
		r, err := b.set.SetOne(name, value)
		switch {
		case err != nil:
			refused = append(refused, name+":"+maint.BootCodeUnknown)
		case r.Code != "":
			refused = append(refused, name+":"+r.Code)
		case r.Changed:
			saved = append(saved, name)
		}
	}
	return saved, refused
}

// safeName is a name for the log: a known key's grammar, else "?".
func safeName(s string) string {
	if s == "" || len(s) > 64 || slices.ContainsFunc([]byte(s), func(c byte) bool {
		return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '.')
	}) {
		return "?"
	}
	return s
}

// startBootImport looks for the handed-over file now and once a minute, through the settings
// area a (the same one-save-at-a-time lock as the web page's saves).
func startBootImport(dir string, a setter, gp routerd.GeneralParts) {
	audit := gp.Audit
	if audit == nil {
		audit = func(string, []string) {}
	}
	b := bootImport{dir: dir, set: a, keys: schema.Load(), audit: audit}
	go func() {
		b.run()
		t := gp.Clock.NewTicker(bootImportEvery)
		for range t.C() {
			b.run()
		}
	}()
}
