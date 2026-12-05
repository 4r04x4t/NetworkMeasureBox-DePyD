//go:build !router

package fulld

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"syscall"
	"time"

	"nmb/internal/clock"
	"nmb/internal/ooklasvc"
	"nmb/internal/speed/ookla"
)

// nmbd --ookla-accept, --ookla-withdraw and --ookla-install (package M-10; owner, 2026-12-03;
// brief M-10 4.1, 4.2, D-05..D-07): root only, through the RTR consent pattern. Accept prints
// NMB's summary of Ookla's terms and records the owner's three confirmations for the pinned
// version and archive. Install needs that acceptance, honours Ookla's refusal pause, records
// the attempt, downloads the pinned archive over verified TLS with a size bound, checks its
// SHA-256, takes the program from it with the bounded reader and writes it root-owned and
// read-only into STATE/nmb-ookla/<version>/ (made here when missing; nmbd's filter has no mkdir, so the install steps make it first). Withdraw deletes the records, the program and
// the home's files; the pause record stays.

// The actions.
const (
	OoklaAccept   = "accept"
	OoklaWithdraw = "withdraw"
	OoklaInstall  = "install"
)

// ooklaFetchBound bounds the download.
const ooklaFetchBound = 120 * time.Second

// Fetch is one GET: status, the Retry-After header as given, a body of at most max+1 bytes.
type Fetch func(ctx context.Context, url, userAgent string, max int64) (status int, retryAfter string, body []byte, err error)

// OoklaDeps are the outside parts of the commands.
type OoklaDeps struct {
	Places Places
	UID    int
	Clock  clock.Clock
	Read   func() (*debug.BuildInfo, bool)
	Fetch  Fetch // nil: verified HTTPS with the system roots
	Pin    func() (url string, sum [32]byte, ok bool)
	Owner  func(fi os.FileInfo) (uid uint32, ok bool) // nil: the stat's uid
	RootID uint32                                     // the owner the program folder must have (0)
	// Mkdir makes a missing program folder; nil: os.Mkdir. Under nmbd's filter mkdirat is
	// refused with EPERM even for a folder that exists, so it is called only for a missing one.
	Mkdir func(path string, mode os.FileMode) error
}

// OoklaCommandSystem runs one action on the real machine as the calling user.
func OoklaCommandSystem(action string, stdout, stderr io.Writer) int {
	d := OoklaDeps{Places: System(), UID: realMachine().getuid(), Clock: clock.New(nil, nil), Read: debug.ReadBuildInfo}
	return OoklaCommand(context.Background(), d, action, stdout, stderr)
}

// OoklaCommand runs --ookla-accept, --ookla-withdraw or --ookla-install; one line on success.
func OoklaCommand(ctx context.Context, d OoklaDeps, action string, stdout, stderr io.Writer) int {
	refuse := func(reason string) int {
		_, _ = fmt.Fprintf(stderr, "ookla: refused: %s\n", reason)
		return 1
	}
	switch {
	case d.UID != rootUID:
		return refuse("root only")
	case !d.Places.Known:
		return refuse(d.Places.Reason)
	}
	if d.Pin == nil {
		d.Pin = ookla.Pin
	}
	url, pin, ok := d.Pin()
	if !ok {
		return refuse("no_program_for_this_machine")
	}
	st := rtrState{o: StateOpener{Open: d.Places.openState, Rule: d.Places.fileRule(), Root: d.Places.StateRoot}}
	pl := ooklaPlacesOf(d.Places.StateRoot)
	var reason string
	switch action {
	case OoklaAccept:
		reason = ooklaAccept(d, st, pin, stdout)
	case OoklaWithdraw:
		reason = ooklaWithdraw(st, pl, stdout)
	case OoklaInstall:
		reason = ooklaInstall(ctx, d, st, pl, url, pin, stdout)
	default:
		reason = "unknown_action"
	}
	if reason != "" {
		return refuse(reason)
	}
	return 0
}

func ooklaAccept(d OoklaDeps, st rtrState, pin [32]byte, stdout io.Writer) string {
	if err := writeOoklaAcceptance(st, pin, d.Clock.Wall()); err != nil {
		return "state_write_failed"
	}
	_, _ = fmt.Fprintf(stdout, "%s\nookla: accepted for version %s (personal use, licence, privacy)\n", ookla.Summary, ookla.PinnedVersion)
	return ""
}

// writeOoklaAcceptance records the owner's three confirmations for the pinned version and
// archive at the time given: the one record of --ookla-accept and of the web page (TERMS).
func writeOoklaAcceptance(st rtrState, pin [32]byte, at time.Time) error {
	a := ookla.Acceptance{PersonalUse: true, Licence: true, Privacy: true, At: at.UTC(),
		Version: ookla.PinnedVersion, Archive: pin, SummaryVersion: ookla.SummaryVersion}
	return st.Write(ookla.FileAcceptance, ookla.MarshalAcceptance(a))
}

// removeOoklaRecords deletes the acceptance and the install record (the engine stops at once).
func removeOoklaRecords(st rtrState) error {
	for _, n := range []string{ookla.FileAcceptance, ookla.FileInstall} {
		if err := st.Remove(n); err != nil {
			return err
		}
	}
	return nil
}

func ooklaWithdraw(st rtrState, pl ooklaPlaces, stdout io.Writer) string {
	if err := removeOoklaRecords(st); err != nil {
		return "state_write_failed"
	}
	for _, p := range []string{filepath.Join(pl.programDir(), ooklasvc.InstallFile), filepath.Join(pl.programDir(), "speedtest"), filepath.Join(pl.programDir(), "speedtest.md")} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "program_remove_failed"
		}
	}
	if err := clearFolder(pl.home()); err != nil {
		return "home_remove_failed"
	}
	_, _ = fmt.Fprintln(stdout, "ookla: withdrawn; program and home removed, past results kept")
	return ""
}

// clearFolder removes what is inside dir (not dir itself); a missing dir is empty.
func clearFolder(dir string) error {
	es, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range es {
		if e.Name() == "tmp" && e.IsDir() {
			if err := clearFolder(filepath.Join(dir, e.Name())); err != nil {
				return err
			}
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func ooklaInstall(ctx context.Context, d OoklaDeps, st rtrState, pl ooklaPlaces, url string, pin [32]byte, stdout io.Writer) string {
	ab, ok := st.Read(ookla.FileAcceptance)
	a, err := ookla.ParseAcceptance(ab)
	if !ok || err != nil || !a.ValidFor(ookla.Install{Version: ookla.PinnedVersion, Archive: pin}) {
		return "terms_required"
	}
	if r := d.programFolders(pl); r != "" {
		return r
	}
	if r := d.ownerCheck(pl); r != "" {
		return r
	}
	ps := pauseStore{st: st}
	rec, _ := ps.Load(ookla.Code)
	if rec.PausedAt(d.Clock) {
		return "paused until " + time.UnixMilli(rec.PauseUntilMs).UTC().Format(time.RFC3339)
	}
	_ = ps.Save(ookla.Code, rec.Attempt(d.Clock)) // the attempt before the request
	body, reason := d.download(ctx, ps, url)
	if reason != "" {
		return reason
	}
	if sha256.Sum256(body) != pin {
		return "hash_mismatch"
	}
	prog, err := ookla.Extract(bytes.NewReader(body))
	if err != nil {
		return "archive_refused"
	}
	path := filepath.Join(pl.programDir(), "speedtest")
	if err := writeReadOnly(path, prog.Binary, 0o555); err != nil {
		return "program_write_failed"
	}
	if prog.Manual != nil {
		_ = writeReadOnly(filepath.Join(pl.programDir(), "speedtest.md"), prog.Manual, 0o444)
	}
	in := ookla.Install{Path: path, Version: ookla.PinnedVersion, Archive: pin, SHA256: sha256.Sum256(prog.Binary)}
	if err := writeReadOnly(filepath.Join(pl.programDir(), ooklasvc.InstallFile), ookla.MarshalInstall(in), 0o444); err != nil {
		return "program_write_failed"
	}
	if err := st.Write(ookla.FileInstall, ookla.MarshalInstall(in)); err != nil {
		return "state_write_failed"
	}
	_, _ = fmt.Fprintf(stdout, "ookla: installed version %s at %s\n", in.Version, path)
	return ""
}

// download fetches the archive; a 429 or 403 is Ookla's refusal and starts or doubles the pause.
func (d OoklaDeps) download(ctx context.Context, ps pauseStore, url string) ([]byte, string) {
	fetch := d.Fetch
	if fetch == nil {
		fetch = httpsFetch
	}
	ctx, cancel := d.Clock.WithTimeout(ctx, ooklaFetchBound)
	defer cancel()
	status, ra, body, err := fetch(ctx, url, "NetworkMeasureBox/"+Identity(d.Read), ookla.ArchiveMax)
	switch {
	case err != nil:
		return nil, "download_failed"
	case status == http.StatusTooManyRequests || status == http.StatusForbidden:
		rec, _ := ps.Load(ookla.Code)
		_ = ps.Save(ookla.Code, rec.Refused(d.Clock, retryAfter(ra, d.Clock.Wall())))
		return nil, "ookla_refused"
	case status != http.StatusOK:
		return nil, "download_status_" + strconv.Itoa(status)
	case int64(len(body)) > ookla.ArchiveMax:
		return nil, "archive_too_large"
	}
	return body, ""
}

// retryAfter reads Retry-After as given (seconds or an HTTP date), no upper cut; 0 = none or
// unparseable (the doubling pause).
func retryAfter(v string, now time.Time) time.Duration {
	if v == "" {
		return 0
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 && n < 1<<31 {
		return time.Duration(n) * time.Second
	}
	if t, err := http.ParseTime(v); err == nil && t.After(now) {
		return t.Sub(now)
	}
	return 0
}

// httpsFetch is one GET over verified TLS (system roots, TLS 1.2+), https only, redirects to
// https only, no proxy, the own identity and no browser header (D-11).
func httpsFetch(ctx context.Context, url, ua string, max int64) (int, string, []byte, error) {
	tr := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, Proxy: nil,
		ResponseHeaderTimeout: 30 * time.Second}
	c := &http.Client{Transport: tr, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) > 3 {
			return errors.New("redirect refused")
		}
		return nil
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, "", nil, err
	}
	req.Header.Set("User-Agent", ua)
	resp, err := c.Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	return resp.StatusCode, resp.Header.Get("Retry-After"), body, err
}

// ownerCheck: the program folder and every folder up to the state root exist, are owned by
// root and are not writable by group or others (the installer makes them; KF-0079).
// programFolders makes /var/lib/nmb-ookla and its <version> folder (root, 0755) where they are
// missing; folders that exist are left as they are (the install steps make them first: nmbd's
// filter has no mkdirat, and the kernel's EEXIST is never reached under it).
func (d OoklaDeps) programFolders(pl ooklaPlaces) string {
	mkdir := d.Mkdir
	if mkdir == nil {
		mkdir = os.Mkdir
	}
	for _, dir := range []string{pl.root, pl.programDir()} {
		if _, err := os.Lstat(dir); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return "program_folder_refused"
		}
		if err := mkdir(dir, 0o755); err != nil { // #nosec G301 -- the program folder is world-readable by design
			return "program_folder_missing"
		}
	}
	return ""
}

func (d OoklaDeps) ownerCheck(pl ooklaPlaces) string {
	owner := d.Owner
	if owner == nil {
		owner = statOwner
	}
	for p := pl.programDir(); ; p = filepath.Dir(p) {
		fi, err := os.Lstat(p)
		if err != nil || !fi.IsDir() || fi.Mode().Perm()&0o022 != 0 {
			return "program_folder_refused"
		}
		if uid, ok := owner(fi); !ok || uid != d.RootID {
			return "program_folder_refused"
		}
		if p == pl.root || p == filepath.Dir(p) {
			return ""
		}
	}
}

func statOwner(fi os.FileInfo) (uint32, bool) {
	s, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, false
	}
	return s.Uid, true
}

// writeReadOnly writes data to path atomically: a new temporary file in the same folder, the
// mode set, synced, renamed over path; no link followed.
func writeReadOnly(path string, data []byte, mode os.FileMode) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".ookla-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer func() { _ = os.Remove(tmp) }()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
