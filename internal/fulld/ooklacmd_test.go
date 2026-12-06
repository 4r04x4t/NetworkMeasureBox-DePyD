//go:build !router

package fulld

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/ooklasvc"
	"nmb/internal/speed/ookla"
	tclock "nmb/internal/testbed/clock"
)

func ooklaTgz(t *testing.T, prog []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string][]byte{"speedtest": prog, "speedtest.md": []byte("# manual")} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		_, _ = tw.Write(body)
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

type ooklaBed struct {
	d       OoklaDeps
	clk     *tclock.FakeClock
	archive []byte
	fetches int
	status  int
	retry   string
	agent   string
}

func newOoklaBed(t *testing.T) *ooklaBed {
	t.Helper()
	p := bedPlaces(t)
	b := &ooklaBed{clk: tclock.New(time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC), time.UTC), status: 200}
	b.archive = ooklaTgz(t, []byte("\x7fELF fake program"))
	pin := sha256.Sum256(b.archive)
	pl := ooklaPlacesOf(p.StateRoot)
	if err := os.Mkdir(filepath.Join(p.StateRoot, folderName), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(pl.programDir(), 0o755); err != nil { // #nosec G301 -- the root-owned program folder, as the installer makes it
		t.Fatal(err)
	}
	for _, d := range []string{p.StateRoot, pl.root, pl.programDir()} {
		if err := os.Chmod(d, 0o755); err != nil { // #nosec G302 -- as the installer makes it
			t.Fatal(err)
		}
	}
	b.d = OoklaDeps{Places: p, UID: 0, Clock: b.clk, RootID: p.RootUID,
		Read: func() (*debug.BuildInfo, bool) { return nil, false },
		Pin:  func() (string, [32]byte, bool) { return "https://install.example.test/a.tgz", pin, true },
		Fetch: func(_ context.Context, _, ua string, _ int64) (int, string, []byte, error) {
			b.fetches++
			b.agent = ua
			return b.status, b.retry, b.archive, nil
		}}
	return b
}

func (b *ooklaBed) do(action string) (int, string) {
	var out, errb bytes.Buffer
	code := OoklaCommand(context.Background(), b.d, action, &out, &errb)
	return code, out.String() + errb.String()
}

func TestOoklaCommandsRootOnly(t *testing.T) {
	b := newOoklaBed(t)
	b.d.UID = 1000
	for _, a := range []string{OoklaAccept, OoklaInstall, OoklaWithdraw} {
		if code, out := b.do(a); code != 1 || !strings.Contains(out, "root only") {
			t.Errorf("%s: %d %q", a, code, out)
		}
	}
}

func TestOoklaInstallNeedsAcceptance(t *testing.T) {
	b := newOoklaBed(t)
	if code, out := b.do(OoklaInstall); code != 1 || !strings.Contains(out, "terms_required") || b.fetches != 0 {
		t.Fatalf("%d %q fetches %d", code, out, b.fetches)
	}
}

func TestOoklaAcceptInstallWithdraw(t *testing.T) {
	b := newOoklaBed(t)
	if code, out := b.do(OoklaAccept); code != 0 || !strings.Contains(out, "personal, non-commercial") {
		t.Fatalf("accept %d %q", code, out)
	}
	if code, out := b.do(OoklaInstall); code != 0 {
		t.Fatalf("install %d %q", code, out)
	}
	if !strings.HasPrefix(b.agent, "NetworkMeasureBox/") {
		t.Errorf("user agent %q", b.agent)
	}
	st := rtrState{o: StateOpener{Open: b.d.Places.openState, Rule: b.d.Places.fileRule()}}
	in := checkOoklaInstalled(t, b, st)
	if code, _ := b.do(OoklaWithdraw); code != 0 {
		t.Fatal("withdraw")
	}
	if _, _, ok := ooklaRecords(st, nil); ok {
		t.Error("records left after withdraw")
	}
	if _, err := os.Stat(in.Path); !os.IsNotExist(err) {
		t.Error("program left after withdraw")
	}
}

// checkOoklaInstalled: the records match the hashed, read-only program; the attempt is recorded
// and the engine can be made.
func checkOoklaInstalled(t *testing.T, b *ooklaBed, st rtrState) ookla.Install {
	t.Helper()
	a, in, ok := ooklaRecords(st, nil)
	fi, err := os.Stat(in.Path)
	if !ok || err != nil || fi.Mode().Perm() != 0o555 || !a.ValidFor(in) || in.SHA256 != sha256.Sum256([]byte("\x7fELF fake program")) {
		t.Fatalf("records ok %v install %+v err %v", ok, in, err)
	}
	if rec, _ := (pauseStore{st: st}).Load(ookla.Code); rec.Attempts != 1 {
		t.Errorf("attempt not recorded: %+v", rec)
	}
	so := StateOpener{Open: b.d.Places.openState, Rule: b.d.Places.fileRule(), Root: b.d.Places.StateRoot}
	if e, err := ooklaEngine(so, nil, nil).Make(speedconf.Settings{}); err != nil || e == nil || e.Code() != ookla.Code {
		t.Fatalf("engine after install: %v %v", e, err)
	}
	return in
}

func TestOoklaInstallHashMismatch(t *testing.T) {
	b := newOoklaBed(t)
	b.do(OoklaAccept)
	b.archive = ooklaTgz(t, []byte("another program"))
	if code, out := b.do(OoklaInstall); code != 1 || !strings.Contains(out, "hash_mismatch") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestOoklaDownloadRefusalPauses(t *testing.T) {
	b := newOoklaBed(t)
	b.do(OoklaAccept)
	b.status, b.retry = 429, "18000" // 5 h: honoured as given
	if code, out := b.do(OoklaInstall); code != 1 || !strings.Contains(out, "ookla_refused") {
		t.Fatalf("%d %q", code, out)
	}
	b.status, b.retry = 200, ""
	b.clk.Advance(4*time.Hour + 59*time.Minute)
	if code, out := b.do(OoklaInstall); code != 1 || !strings.Contains(out, "paused") || b.fetches != 1 {
		t.Fatalf("in the pause: %d %q fetches %d", code, out, b.fetches)
	}
	b.clk.Advance(2 * time.Minute)
	if code, out := b.do(OoklaInstall); code != 0 {
		t.Fatalf("after the pause: %d %q", code, out)
	}
}

func TestOoklaProgramFolderChecked(t *testing.T) {
	b := newOoklaBed(t)
	b.do(OoklaAccept)
	if err := os.Chmod(ooklaPlacesOf(b.d.Places.StateRoot).programDir(), 0o777); err != nil { // #nosec G302 -- the fault under test
		t.Fatal(err)
	}
	if code, out := b.do(OoklaInstall); code != 1 || !strings.Contains(out, "program_folder_refused") || b.fetches != 0 {
		t.Fatalf("%d %q", code, out)
	}
}

func TestRetryAfterForms(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	for v, want := range map[string]time.Duration{"120": 2 * time.Minute, "": 0, "soon": 0, "-5": 0,
		"Thu, 03 Dec 2026 13:00:00 GMT": time.Hour} {
		if got := retryAfter(v, now); got != want {
			t.Errorf("%q: %v", v, got)
		}
	}
}

// The real filter refuses mkdirat with EPERM even for a folder that exists (the device fault of
// 2026-12-03: "program_folder_missing"): with the folders made by the install steps, install
// calls no mkdir at all; with one missing it refuses by name.
func TestOoklaInstallUnderFilterMkdir(t *testing.T) {
	b := newOoklaBed(t)
	calls := 0
	b.d.Mkdir = func(string, os.FileMode) error { calls++; return syscall.EPERM }
	if code, out := b.do(OoklaAccept); code != 0 {
		t.Fatalf("accept %d %q", code, out)
	}
	if code, out := b.do(OoklaInstall); code != 0 || calls != 0 {
		t.Fatalf("install %d %q, mkdir calls %d", code, out, calls)
	}
	pl := ooklaPlacesOf(b.d.Places.StateRoot)
	if _, err := os.Stat(filepath.Join(pl.programDir(), ooklasvc.InstallFile)); err != nil {
		t.Fatalf("install.json beside the program: %v", err)
	}
	if code, _ := b.do(OoklaWithdraw); code != 0 {
		t.Fatal("withdraw")
	}
	if err := os.Remove(pl.programDir()); err != nil {
		t.Fatal(err)
	}
	_, _ = b.do(OoklaAccept)
	if code, out := b.do(OoklaInstall); code == 0 || !strings.Contains(out, "program_folder_missing") || calls != 1 {
		t.Fatalf("missing folder: %d %q calls %d", code, out, calls)
	}
}

// The real places: nmbd --ookla-install writes where nmb-ookla.service reads, outside nmbd's
// own 0700 state folder: /var/lib/nmb-ookla/<version> and the unit's StateDirectory home.
func TestOoklaPlacesAreTheUnits(t *testing.T) {
	pl := ooklaPlacesOf(systemOn(rootMachineForPlaces()).StateRoot)
	if pl.root != ooklasvc.Base || pl.programDir() != ooklasvc.ProgramDir(ooklasvc.Base) || pl.home() != ooklasvc.HomeDir(ooklasvc.Base) {
		t.Fatalf("places %+v, programDir %s, home %s", pl, pl.programDir(), pl.home())
	}
	if strings.HasPrefix(pl.programDir(), filepath.Join(stateRoot, folderName)+"/") {
		t.Fatal("program inside nmbd's 0700 state folder")
	}
	for _, k := range nmbdOoklaUnit(t) {
		if k.key == "StateDirectory" && filepath.Join(filepath.Dir(ooklasvc.Base), k.value) != pl.home() {
			t.Fatalf("unit home %s, code home %s", k.value, pl.home())
		}
	}
}

func rootMachineForPlaces() machine {
	return machine{getuid: func() int { return 1000 }, getgid: func() int { return 1000 }}
}

func nmbdOoklaUnit(t *testing.T) []unitKey {
	t.Helper()
	return readUnit(t, filepath.Join(packagingDir, "systemd", "nmb-ookla.service"))
}

// SETUPCOL2: a web withdraw and a new accept drop the state's install record; the root-owned
// copy beside the program still makes the records valid (VPS 2026-12-06: ookla_not_installed).
func TestOoklaRecordsUseRootCopyAfterReaccept(t *testing.T) {
	b := newOoklaBed(t)
	if code, _ := b.do(OoklaAccept); code != 0 {
		t.Fatal("accept")
	}
	if code, out := b.do(OoklaInstall); code != 0 {
		t.Fatalf("install %q", out)
	}
	st := rtrState{o: StateOpener{Open: b.d.Places.openState, Rule: b.d.Places.fileRule()}}
	a, in, ok := ooklaRecords(st, nil)
	if !ok {
		t.Fatal("not installed")
	}
	if err := removeOoklaRecords(st); err != nil {
		t.Fatal(err)
	}
	if err := writeOoklaAcceptance(st, a.Archive, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := ooklaRecords(st, nil); ok {
		t.Error("valid without any install record")
	}
	if _, got, ok := ooklaRecords(st, func() (ookla.Install, error) { return in, nil }); !ok || got != in {
		t.Errorf("root copy not used: %v %+v", ok, got)
	}
}
