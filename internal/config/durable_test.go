package config

import (
	"strings"
	"sync"
	"testing"

	"nmb/internal/statefile"
)

// orderOps records the order of the calls that make a save durable: which descriptor was
// written, synced, renamed into place. Every descriptor is named by what it was opened as.
type orderOps struct {
	statefile.Ops
	mu    sync.Mutex
	names map[int]string
	dirs  map[int]string // the folder a descriptor was opened in
	log   []string
}

func newOrderOps() *orderOps {
	return &orderOps{Ops: statefile.SystemOps(), names: map[int]string{}, dirs: map[int]string{}}
}

func (o *orderOps) add(entry string) {
	o.mu.Lock()
	o.log = append(o.log, entry)
	o.mu.Unlock()
}

func (o *orderOps) name(fd int) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.names[fd]
}

func (o *orderOps) Open(path string, flags int) (int, error) {
	fd, err := o.Ops.Open(path, flags)
	if err == nil {
		o.mu.Lock()
		o.names[fd] = "dir:" + path
		o.mu.Unlock()
	}
	return fd, err
}

func (o *orderOps) Openat(dirfd int, name string, flags int, mode uint32) (int, error) {
	o.add("open " + name)
	fd, err := o.Ops.Openat(dirfd, name, flags, mode)
	if err == nil {
		o.mu.Lock()
		o.names[fd], o.dirs[fd] = name, o.names[dirfd]
		o.mu.Unlock()
	}
	return fd, err
}

func (o *orderOps) dir(fd int) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.dirs[fd]
}

func (o *orderOps) Write(fd int, p []byte) (int, error) {
	o.add("write " + o.name(fd))
	return o.Ops.Write(fd, p)
}

func (o *orderOps) Fsync(fd int) error {
	o.add("fsync " + o.name(fd))
	return o.Ops.Fsync(fd)
}

func (o *orderOps) Renameat(dirfd int, from, to string) error {
	o.add("rename " + from + " " + to + " in " + o.name(dirfd))
	return o.Ops.Renameat(dirfd, from, to)
}

func (o *orderOps) entries() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.log...)
}

// index returns the first entry at or after from that starts with prefix and contains part.
func index(log []string, from int, prefix, part string) int {
	for i := from; i < len(log); i++ {
		if strings.HasPrefix(log[i], prefix) && strings.Contains(log[i], part) {
			return i
		}
	}
	return -1
}

// TestSaveDurableOrder: a save writes and fsyncs its own temporary file before the rename over
// nmb.conf, and fsyncs the CONFIG folder after the rename and before Update returns; the
// previous version is durable (file and folder synced) before nmb.conf is replaced. This holds
// even when the wiring's folder rule does not say "persistent" (REQ-RM-1176; F-04a 3.10).
func TestSaveDurableOrder(t *testing.T) {
	b := newBed(t)
	b.write("[web]\nport = 8080\n")
	ops := newOrderOps()
	opts := b.options()
	opts.Ops = ops
	opts.ConfigRule.Persistent, opts.VersionsRule.Persistent = false, false
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	if _, err := s.Writer("api").Update(t.Context(), []Change{{Key: "web.port", Op: OpSet, Value: "8081"}}); err != nil {
		t.Fatal(err)
	}
	log := ops.entries()
	main := index(log, 0, "rename ", " "+FileName+" in dir:"+b.confDir)
	if main < 0 {
		t.Fatalf("no rename over %s:\n%s", FileName, strings.Join(log, "\n"))
	}
	tmp := strings.Fields(log[main])[1]
	write := index(log, 0, "write "+tmp, "")
	sync := index(log, write, "fsync "+tmp, "")
	if write < 0 || sync < 0 || sync > main {
		t.Fatalf("the temporary file is not synced before the rename:\n%s", strings.Join(log, "\n"))
	}
	if index(log, main, "fsync dir:"+b.confDir, "") < 0 {
		t.Fatalf("the CONFIG folder is not synced after the rename:\n%s", strings.Join(log, "\n"))
	}
	ver := index(log, 0, "rename ", "in dir:"+b.verDir)
	if ver < 0 || ver > main {
		t.Fatalf("the version is not in place before the rename over %s:\n%s", FileName, strings.Join(log, "\n"))
	}
	verTmp := strings.Fields(log[ver])[1]
	if vs := index(log, 0, "fsync "+verTmp, ""); vs < 0 || vs > ver {
		t.Fatalf("the version file is not synced before its rename:\n%s", strings.Join(log, "\n"))
	}
	if vd := index(log, ver, "fsync dir:"+b.verDir, ""); vd < 0 || vd > main {
		t.Fatalf("the versions folder is not synced before nmb.conf is replaced:\n%s", strings.Join(log, "\n"))
	}
	if got := b.read(); !strings.Contains(got, "port = 8081") {
		t.Fatalf("file %q", got)
	}
}

// opened counts the opens of name.
func (o *orderOps) opened(name string) int {
	n := 0
	for _, e := range o.entries() {
		if e == "open "+name {
			n++
		}
	}
	return n
}
