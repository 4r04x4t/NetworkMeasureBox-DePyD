package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	nmbclock "nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/statefile"
	"nmb/internal/testbed/host"
)

// pointOps reports a point after each step of a save that changes the disk, named by the step
// and the folder ("conf" or "ver"), so the parent can kill the child right after it.
type pointOps struct {
	*orderOps
	conf, ver string
}

func (p pointOps) folder(fd int) string {
	d := p.name(fd)
	if !strings.HasPrefix(d, "dir:") {
		d = p.dir(fd)
	}
	if d == "dir:"+p.conf {
		return "conf"
	}
	return "ver"
}

func (p pointOps) Write(fd int, b []byte) (int, error) {
	n, err := p.orderOps.Write(fd, b)
	host.Point("after:write:" + p.folder(fd))
	return n, err
}

func (p pointOps) Fsync(fd int) error {
	err := p.orderOps.Fsync(fd)
	kind := "fsync"
	if strings.HasPrefix(p.name(fd), "dir:") {
		kind = "fsyncdir"
	}
	host.Point("after:" + kind + ":" + p.folder(fd))
	return err
}

func (p pointOps) Renameat(dirfd int, from, to string) error {
	err := p.orderOps.Renameat(dirfd, from, to)
	host.Point("after:rename:" + p.folder(dirfd))
	return err
}

// killSteps are the steps of a save that changes the disk, in their order (F-04a 3.10).
var killSteps = []string{
	"after:write:ver", "after:fsync:ver", "after:rename:ver", "after:fsyncdir:ver",
	"after:write:conf", "after:fsync:conf", "after:rename:conf", "after:fsyncdir:conf",
}

const (
	killOld = "[web]\nport = 8080\n\n[iperf]\nduration = 17\n"
	killKey = "web.port"
	killNew = "8081"
)

// killSaver is the child: one save of killKey through its own Store on the shared folders.
func killSaver(tb testing.TB) {
	conf, ver := procDirs(filepath.Dir(filepath.Dir(os.TempDir())))
	rule := statefile.DirRule{UID: me(), GID: statefile.AnyGroup}
	s, err := Open(Options{ConfigDir: conf, ConfigRule: rule, VersionsDir: ver, VersionsRule: rule, UID: me(),
		GID: statefile.AnyGroup, Clock: nmbclock.New(nil, nil), Table: schema.Load(), Origin: OriginNative,
		Ops: pointOps{orderOps: newOrderOps(), conf: conf, ver: ver}})
	if err != nil {
		tb.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	if _, err := s.Writer("api").Update(context.Background(), []Change{{Key: killKey, Op: OpSet, Value: killNew}}); err != nil {
		tb.Fatal(err)
	}
}

// TestSaveKilledAtEveryStep: a child killed with SIGKILL right after each step of a save leaves
// nmb.conf with the old map or the new map, never a mix, a cut file or no file; a reopened store
// reads it without issues and can save again (REQ-TS-0143; F-04a 3.10).
func TestSaveKilledAtEveryStep(t *testing.T) {
	for _, step := range killSteps {
		t.Run(strings.ReplaceAll(step, ":", "-"), func(t *testing.T) { killAtStep(t, step) })
	}
}

// killAtStep runs one save killed at step and checks what it left.
func killAtStep(t *testing.T, step string) {
	shared := t.TempDir()
	conf, ver := procDirs(shared)
	for _, d := range []string{conf, ver} {
		if err := os.Mkdir(d, 0o750); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(conf, FileName), []byte(killOld), 0o600); err != nil {
		t.Fatal(err)
	}
	res := host.ReExec(t, "killed-saver", killSaver, host.WithTmp(shared), host.KillAt(step))
	if host.InChild() {
		return
	}
	if !res.Killed || res.Point != step {
		t.Fatalf("child not killed at %s: %+v\n%s%s", step, res, res.Stdout, res.Stderr)
	}
	b := newBed(t)
	b.confDir, b.verDir = conf, ver
	s := b.open()
	if state, _ := s.Snapshot().State(); len(s.Snapshot().Issues()) != 0 || state != StateOK {
		t.Fatalf("after a kill at %s: state %s, issues %+v", step, state, s.Snapshot().Issues())
	}
	port, dur := get(t, s, killKey), get(t, s, "iperf.duration")
	if (port != "8080" && port != killNew) || dur != "17" {
		t.Fatalf("after a kill at %s: port %s, duration %s", step, port, dur)
	}
	if _, err := s.Writer("api").Update(t.Context(), []Change{{Key: killKey, Op: OpSet, Value: "8082"}}); err != nil {
		t.Fatalf("no save after a kill at %s: %v", step, err)
	}
}
