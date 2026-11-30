package routerd

import (
	"io/fs"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"

	"nmb/internal/speed/sched"
)

// markerInfo is a fake fs.FileInfo of the ntpd marker.
type markerInfo struct {
	mode  fs.FileMode
	uid   uint32
	mtime time.Time
	plain bool // Sys is not a *syscall.Stat_t
}

func (m markerInfo) Name() string       { return "nmb-ntp-synced" }
func (m markerInfo) Size() int64        { return 10 }
func (m markerInfo) Mode() fs.FileMode  { return m.mode }
func (m markerInfo) ModTime() time.Time { return m.mtime }
func (m markerInfo) IsDir() bool        { return m.mode.IsDir() }
func (m markerInfo) Sys() any {
	if m.plain {
		return nil
	}
	return &syscall.Stat_t{Uid: m.uid}
}

var clockTestNow = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func kernelSays(status int32, state int, err error) func(*syscall.Timex) (int, error) {
	return func(tx *syscall.Timex) (int, error) { tx.Status = status; return state, err }
}

// FIX-clock: the kernel or a fresh root-owned ntpd marker says synchronised; nothing else does.
func TestClockSyncSources(t *testing.T) {
	fresh := markerInfo{mode: 0o644, mtime: clockTestNow.Add(-10 * time.Minute)}
	with := func(f func(*markerInfo)) markerInfo { m := fresh; f(&m); return m }
	cases := []struct {
		name       string
		kernel     func(*syscall.Timex) (int, error)
		marker     *markerInfo // nil: no file
		lstatErr   error
		wantSynced bool
		wantKnown  bool
		wantSource string
	}{
		{"kernel synced, no marker", kernelSays(0, 0, nil), nil, fs.ErrNotExist, true, true, SyncSourceKernel},
		{"kernel synced and marker", kernelSays(0, 0, nil), &fresh, nil, true, true, SyncSourceKernel},
		{"STA_UNSYNC, marker fresh", kernelSays(staUnsync, 0, nil), &fresh, nil, true, true, SyncSourceNTPD},
		{"adjtimex refused, marker fresh", kernelSays(0, 0, syscall.EPERM), &fresh, nil, true, true, SyncSourceNTPD},
		{"STA_UNSYNC, no marker", kernelSays(staUnsync, 0, nil), nil, fs.ErrNotExist, false, true, SyncSourceNone},
		{"TIME_ERROR, no marker", kernelSays(0, timeError, nil), nil, fs.ErrNotExist, false, true, SyncSourceNone},
		{"adjtimex refused, no marker", kernelSays(0, 0, syscall.EPERM), nil, fs.ErrNotExist, false, false, SyncSourceNone},
		{"marker unreadable", kernelSays(staUnsync, 0, nil), nil, syscall.EACCES, false, true, SyncSourceNone},
		{"marker exactly 2 h old", kernelSays(staUnsync, 0, nil), ptr(with(func(m *markerInfo) { m.mtime = clockTestNow.Add(-ntpMarkerFresh) })), nil, true, true, SyncSourceNTPD},
		{"marker stale", kernelSays(staUnsync, 0, nil), ptr(with(func(m *markerInfo) { m.mtime = clockTestNow.Add(-ntpMarkerFresh - time.Second) })), nil, false, true, SyncSourceNone},
		{"marker in the future", kernelSays(staUnsync, 0, nil), ptr(with(func(m *markerInfo) { m.mtime = clockTestNow.Add(time.Second) })), nil, false, true, SyncSourceNone},
		{"marker owned by nmb", kernelSays(staUnsync, 0, nil), ptr(with(func(m *markerInfo) { m.uid = 372 })), nil, false, true, SyncSourceNone},
		{"marker group-writable", kernelSays(staUnsync, 0, nil), ptr(with(func(m *markerInfo) { m.mode = 0o664 })), nil, false, true, SyncSourceNone},
		{"marker world-writable", kernelSays(staUnsync, 0, nil), ptr(with(func(m *markerInfo) { m.mode = 0o646 })), nil, false, true, SyncSourceNone},
		{"marker is a symlink", kernelSays(staUnsync, 0, nil), ptr(with(func(m *markerInfo) { m.mode = fs.ModeSymlink | 0o777 })), nil, false, true, SyncSourceNone},
		{"marker is a folder", kernelSays(staUnsync, 0, nil), ptr(with(func(m *markerInfo) { m.mode = fs.ModeDir | 0o755 })), nil, false, true, SyncSourceNone},
		{"marker is a fifo", kernelSays(staUnsync, 0, nil), ptr(with(func(m *markerInfo) { m.mode = fs.ModeNamedPipe | 0o644 })), nil, false, true, SyncSourceNone},
		{"marker without owner", kernelSays(staUnsync, 0, nil), ptr(with(func(m *markerInfo) { m.plain = true })), nil, false, true, SyncSourceNone},
	}
	for _, c := range cases {
		var asked []string
		src := clockSources{adjtimex: c.kernel, now: func() time.Time { return clockTestNow }, marker: "x/marker",
			lstat: func(p string) (fs.FileInfo, error) {
				asked = append(asked, p)
				if c.marker == nil {
					return nil, c.lstatErr
				}
				return *c.marker, nil
			}}
		synced, known, source := src.state()
		if synced != c.wantSynced || known != c.wantKnown || source != c.wantSource {
			t.Errorf("%s: %v %v %q; want %v %v %q", c.name, synced, known, source, c.wantSynced, c.wantKnown, c.wantSource)
		}
		for _, p := range asked {
			if p != "x/marker" {
				t.Errorf("%s: looked at %q", c.name, p)
			}
		}
	}
}

// The production sources look at the path 90-nmbd writes, with lstat (a link is not followed).
func TestClockSyncSystemSources(t *testing.T) {
	s := systemClockSources()
	if s.marker != ntpMarker || s.lstat == nil || s.now == nil || s.adjtimex == nil {
		t.Fatalf("system sources: %+v", s)
	}
	if (clockSources{}).markerFresh() {
		t.Fatal("empty sources say fresh")
	}
}

func ptr(m markerInfo) *markerInfo { return &m }

// FIX-clock: every hold's count is a member name the status record takes (before, the skip of
// data_count_failed made every later publish fail and the record went stale).
func TestSkipMembersAreNames(t *testing.T) {
	for _, h := range sched.Holds() {
		name := skipMember(h)
		if !memberNameRE.MatchString(name) || !strings.HasPrefix(name, "speed_skip_") {
			t.Errorf("hold %q: member %q", h, name)
		}
	}
}

// memberNameRE is internal/status's rule of a details member name, written out here.
var memberNameRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)
