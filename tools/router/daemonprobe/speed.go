package main

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"syscall"

	"nmb/internal/clock"
	"nmb/internal/config/speedconf"
	"nmb/internal/netx"
	"nmb/internal/routerd"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
)

// The speed foundation in the trace (SPD-1 round 2, F8): with --speed DIR the daemon of --status
// gets the speed foundation as nmbd's profile wires it, on DIR instead of /etc/nmb and /mnt:
//
//	DIR/conf/nmb.conf          read once at start (speedconf.Read)
//	DIR/mnt/nmb-data/nmb       the stick (speedstore.Mount: three folders, no link followed,
//	                           fstatfs); before the daemon starts, the probe itself appends rows
//	                           through the store until the stick's ring rotates, and counts usage
//
// and after the status client the results client asks the daemon (speed.results). On the PC the
// stick folder lies on the same device as its parent, and on no vfat: the probe reports the
// stick's folder on another device (otherDevice) and checks no file system type, so that the
// path a mounted stick takes is the one traced. The listening-socket guard reads /proc/self/net.

const (
	// seedRows fill more than one 16 KiB slot of the stick's ring (rows of about 1.1 KiB).
	seedRows    = 30
	seedErrText = 1000
)

// speedFor wires the speed foundation on dir for uid.
func speedFor(dir string, uid uint32) routerd.SpeedDeps {
	rule := statefile.DirRule{UID: uid, GID: statefile.AnyGroup}
	m := speedstore.Mount{Parent: filepath.Join(dir, "mnt"), ParentRule: rule, Point: "nmb-data", PointRule: rule,
		Folder: "nmb", Rule: rule, Ops: newOtherDevice(filepath.Join(dir, "mnt")), FSType: speedstore.FSTypeUnchecked}
	return routerd.SpeedDeps{
		Enabled: true,
		Config: func() speedconf.Settings {
			return speedconf.Read(speedconf.Source{Folder: filepath.Join(dir, "conf"), Owner: uid})
		},
		Stick:     m.Open,
		StickRule: statefile.FileRule{UID: uid, GID: statefile.AnyGroup, Mode: 0o600},
		Listening: func() (int, error) { return netx.ListeningSockets(netx.SystemSources(), uid) },
	}
}

// seed appends rows to the stick and counts usage, as an engine will.
func seed(d routerd.SpeedDeps) error {
	st, err := speedstore.Open(speedstore.Options{Clock: clock.New(nil, nil), Stick: d.Stick, StickRule: d.StickRule})
	if err != nil {
		return err
	}
	defer st.Close()
	text := strings.Repeat("r", seedErrText)
	for i := range seedRows {
		code := "probe"
		row := speedstore.Row{TS: int64(1000 + i), Trigger: "manual", Status: "error", Engine: "iperf3", Error: &text,
			ReasonCode: &code}
		if _, err := st.Append(row); err != nil {
			return err
		}
	}
	if err := st.AddUsage("lo", 1234); err != nil {
		return err
	}
	if st.Facts().ResultsStore != speedstore.PlaceUSB {
		return fmt.Errorf("the rows did not reach the stick: %+v", st.Facts())
	}
	return nil
}

// otherDevice reports everything but the parent folder on another device than the parent: the
// PC has no stick.
type otherDevice struct {
	statefile.Ops
	parentIno uint64
}

func newOtherDevice(parent string) *otherDevice {
	o := &otherDevice{Ops: statefile.SystemOps()}
	// open and fstat, as the Mount itself looks at the folder (no stat by path: the filter refuses it)
	fd, err := syscall.Open(parent, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return o
	}
	defer func() { _ = syscall.Close(fd) }()
	var st syscall.Stat_t
	if syscall.Fstat(fd, &st) == nil {
		o.parentIno = st.Ino
	}
	return o
}

func (o *otherDevice) Fstat(fd int, st *syscall.Stat_t) error {
	err := o.Ops.Fstat(fd, st)
	if err == nil && st.Ino != o.parentIno {
		st.Dev++
	}
	return err
}

// askResults runs the results client and counts the rows it printed.
func askResults(folder routerd.Folder, out io.Writer) (int, int) {
	var b strings.Builder
	code := runResults(routerd.ResultsDeps{Folder: folder, Out: &b, Stderr: io.Discard})
	_, _ = io.WriteString(out, b.String())
	return code, strings.Count(b.String(), "\n")
}
