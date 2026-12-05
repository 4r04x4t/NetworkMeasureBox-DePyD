//go:build !router

package fulld

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"

	"nmb/internal/routerd"
)

// madeUpPasswd is a user file with made-up users; nmbd has uid 990 and gid 991 (distinct, so a
// swapped pair shows), and a second, later line of the same name that must not count.
const madeUpPasswd = "root:x:0:0:root:/root:/bin/sh\n" +
	"daemon:x:1:1:daemon:/usr/sbin:/usr/sbin/nologin\n" +
	"nmbdx:x:777:778::/:/usr/sbin/nologin\n" +
	"nmbd:x:990:991:NetworkMeasureBox measuring daemon:/:/usr/sbin/nologin\n" +
	"nmbd:x:4000:4001::/:/usr/sbin/nologin\n"

// fakeMachine is a machine for systemOn: who runs, the user file, and the folders by path.
type fakeMachine struct {
	uid, gid  int
	passwd    string
	passwdErr error
	folders   map[string]folderFacts
	errs      map[string]error
	asked     []string
}

func (f *fakeMachine) machine() machine {
	return machine{
		getuid: func() int { return f.uid },
		getgid: func() int { return f.gid },
		passwd: func() ([]byte, error) { f.asked = append(f.asked, "passwd"); return []byte(f.passwd), f.passwdErr },
		folder: func(path string) (folderFacts, error) {
			f.asked = append(f.asked, path)
			if err := f.errs[path]; err != nil {
				return folderFacts{}, err
			}
			if facts, ok := f.folders[path]; ok {
				return facts, nil
			}
			return folderFacts{}, os.ErrNotExist
		},
	}
}

// statePath and runPath are the product's two folders, as systemOn asks for them.
const (
	statePath = stateRoot + "/" + folderName
	runPath   = runRoot + "/" + folderName
)

// goodRoot is root's view of a box where the service has run: the user nmbd, its state folder
// with mode 0700 and its run folder. The folders' group (5555) is not the user's, so a client
// that took the folder's group instead of the user's shows.
func goodRoot() *fakeMachine {
	return &fakeMachine{uid: 0, gid: 0, passwd: madeUpPasswd, folders: map[string]folderFacts{
		statePath: {uid: 990, gid: 5555, perm: 0o700}, runPath: {uid: 990, gid: 5555, perm: 0o750}}, errs: map[string]error{}}
}

// Brief 2.3: the daemon (any process that is not root) takes its own uid and gid, on the
// product's paths, and asks no folder for it; it reads the user file only for the bot's user
// (S-11g), which madeUpPasswd does not have.
func TestSystemTakesTheProcessUser(t *testing.T) {
	f := &fakeMachine{uid: 1234, gid: 5678, passwd: madeUpPasswd}
	want := madeUpSystem()
	want.UID, want.GID = 1234, 5678
	if p := systemOn(f.machine()); p != want || strings.Join(f.asked, " ") != "passwd" {
		t.Fatalf("systemOn = %+v (asked %v), want %+v and only the user file asked", p, f.asked, want)
	}
	uid, gid := os.Getuid(), os.Getgid()
	if p := System(); uid != rootUID && (p.UID != uint32(uid) || p.GID != uint32(gid) || !p.Known || p.RunRoot != runRoot) { // #nosec G115 -- never negative
		t.Fatalf("System() = %+v for uid %d gid %d", p, uid, gid)
	}
}

// S-11g: the daemon's peer table gives the user nmb-bot the component bot, and nobody else;
// a bot user that is root or the daemon's own user, or a user file that cannot be read, gives
// no bot row.
func TestBotPeer(t *testing.T) {
	bot := madeUpPasswd + "nmb-botx:x:66:66::/:/x\nnmb-bot:x:1500:1500::/:/usr/sbin/nologin\n"
	p := systemOn((&fakeMachine{uid: 1234, gid: 5678, passwd: bot}).machine())
	want := routerd.PeerTable{0: routerd.RootComponent, 1234: routerd.Component, 1500: routerd.BotComponent}
	if got := p.Peers(); !reflect.DeepEqual(got, want) {
		t.Fatalf("peers %v, want %v", got, want)
	}
	for name, f := range map[string]*fakeMachine{
		"bot is root":  {uid: 1234, gid: 1, passwd: "nmb-bot:x:0:0::/:/x\n"},    // #nosec G101 -- test data, no real credential
		"bot is nmbd":  {uid: 1234, gid: 1, passwd: "nmb-bot:x:1234:1::/:/x\n"}, // #nosec G101 -- test data, no real credential
		"no user file": {uid: 1234, gid: 1, passwdErr: os.ErrNotExist},
		"bad number":   {uid: 1234, gid: 1, passwd: "nmb-bot:x:-5:1::/:/x\n"}, // #nosec G101 -- test data, no real credential
	} {
		if got := systemOn(f.machine()).Peers(); len(got) != 2 || got[1234] != routerd.Component {
			t.Errorf("%s: peers %v", name, got)
		}
	}
}

// Verifier findings F3 and F9: root's client takes the uid and the gid of the user named nmbd in
// the user file (the first line of that name; uid and gid are distinct here), and only when the
// state folder is that user's with mode 0700 and the run folder, if there is one, is that
// user's too. The folder's group is not asked.
func TestRootTakesTheUserNamedNmbd(t *testing.T) {
	f := goodRoot()
	want := madeUpSystem()
	want.UID, want.GID = 990, 991
	if p := systemOn(f.machine()); p != want {
		t.Fatalf("systemOn = %+v, want %+v", p, want)
	}
	if got := strings.Join(f.asked, " "); got != "passwd "+statePath+" "+runPath {
		t.Fatalf("asked %q", got)
	}
	// the service is stopped: systemd removed the run folder; the user is still known
	f = goodRoot()
	delete(f.folders, runPath)
	if p := systemOn(f.machine()); p != want {
		t.Fatalf("without a run folder: %+v, want %+v", p, want)
	}
}

// F9: every way the three do not agree leaves the user unknown, with its reason, uid and gid 0,
// only root as a peer, a run folder rule the unit's folder never meets and no state folder
// opened: a folder left to another user (the verifier's namespace case: owner uid 2) makes
// nobody the reader of the password hash.
func TestRootRefusesWhatDoesNotAgree(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*fakeMachine)
		reason string
	}{
		"no user file":                  {func(f *fakeMachine) { f.passwdErr = os.ErrNotExist }, ReasonNoUser},
		"no user nmbd":                  {func(f *fakeMachine) { f.passwd = strings.ReplaceAll(madeUpPasswd, "\nnmbd:", "\nother:") }, ReasonNoUser},
		"nmbd is root":                  {func(f *fakeMachine) { f.passwd = "nmbd:x:0:0::/:/bin/sh\n" }, ReasonNoUser},
		"uid no number":                 {func(f *fakeMachine) { f.passwd = "nmbd:x:99o:991::/:/x\n" }, ReasonNoUser},
		"no state folder":               {func(f *fakeMachine) { delete(f.folders, statePath) }, ReasonStateMissing},
		"state folder a link or a file": {func(f *fakeMachine) { f.errs[statePath] = syscall.ELOOP }, ReasonStateRefused},
		"state folder of uid 2":         {func(f *fakeMachine) { f.folders[statePath] = folderFacts{uid: 2, gid: 2, perm: 0o700} }, ReasonStateOwner},
		"state folder of root":          {func(f *fakeMachine) { f.folders[statePath] = folderFacts{uid: 0, gid: 0, perm: 0o700} }, ReasonStateOwner},
		"state folder owned by the gid": {func(f *fakeMachine) { f.folders[statePath] = folderFacts{uid: 991, gid: 990, perm: 0o700} }, ReasonStateOwner},
		"state folder 0750":             {func(f *fakeMachine) { f.folders[statePath] = folderFacts{uid: 990, gid: 991, perm: 0o750} }, ReasonStateMode},
		"state folder 0777":             {func(f *fakeMachine) { f.folders[statePath] = folderFacts{uid: 990, gid: 991, perm: 0o777} }, ReasonStateMode},
		"state folder setgid 0700":      {func(f *fakeMachine) { f.folders[statePath] = folderFacts{uid: 990, gid: 991, perm: 0o2700} }, ReasonStateMode},
		"run folder of uid 2":           {func(f *fakeMachine) { f.folders[runPath] = folderFacts{uid: 2, gid: 2, perm: 0o750} }, ReasonRunOwner},
		"run folder a link":             {func(f *fakeMachine) { f.errs[runPath] = syscall.ENOTDIR }, ReasonRunOwner},
	} {
		f := goodRoot()
		c.change(f)
		p := systemOn(f.machine())
		want := madeUpSystem()
		want.UID, want.GID, want.Known, want.Reason = 0, 0, false, c.reason
		if p != want {
			t.Errorf("%s: %+v, want %+v", name, p, want)
			continue
		}
		if _, err := p.openState(); err == nil || len(p.Peers()) != 1 || p.Folder().Rule.Mode != stateMode {
			t.Errorf("%s: something is still open: openState %v, peers %v, folder %+v", name, err, p.Peers(), p.Folder().Rule)
		}
	}
}

// The user file's reader: the first line of the name counts, fields beyond the fourth are not
// needed, and a line whose numbers are no 32-bit numbers gives nobody.
func TestLookupUser(t *testing.T) {
	for _, c := range []struct {
		passwd   string
		uid, gid uint32
		ok       bool
	}{
		{madeUpPasswd, 990, 991, true},
		{"nmbd:x:1:2", 1, 2, true},
		{"nmbd:x:1:2\n", 1, 2, true},
		{"# nmbd:x:5:6:\nnmbd:x:7:8:", 7, 8, true},
		{"", 0, 0, false},
		{"nmbd:x:1", 0, 0, false},
		{" nmbd:x:1:2:", 0, 0, false},
		{"NMBD:x:1:2:", 0, 0, false},
		{"nmbd:x:-1:2:", 0, 0, false},
		{"nmbd:x:1:4294967296:", 0, 0, false},
		{"nmbd:x:+1:2:", 0, 0, false},
		{"nmbd:x:1:2x:\nnmbd:x:3:4:", 0, 0, false},
		{"xnmbd:x:1:2:\nnmbdx:x:3:4:", 0, 0, false},
	} {
		if uid, gid, ok := lookupUser([]byte(c.passwd), daemonUser); uid != c.uid || gid != c.gid || ok != c.ok {
			t.Errorf("lookupUser(%q) = %d, %d, %v; want %d, %d, %v", c.passwd, uid, gid, ok, c.uid, c.gid, c.ok)
		}
	}
}

// The user file's reader never panics and never gives a user for a file without a line that
// starts with its name.
func FuzzLookupUser(f *testing.F) {
	f.Add([]byte(madeUpPasswd))
	f.Add([]byte("nmbd:x:1:2"))
	f.Add([]byte("nmbd:::\x00:\n:::::"))
	f.Fuzz(func(t *testing.T, passwd []byte) {
		uid, gid, ok := lookupUser(passwd, daemonUser)
		if !ok && (uid != 0 || gid != 0) {
			t.Fatalf("no user, but ids %d %d", uid, gid)
		}
		if ok && !strings.Contains("\n"+string(passwd), "\nnmbd:") {
			t.Fatalf("a user from %q", passwd)
		}
	})
}

// The user file's real reader: the file is read whole or not at all (a file over the limit is
// an error).
func TestRealReaders(t *testing.T) {
	dir := bedPlaces(t).StateRoot
	file := filepath.Join(dir, "users")
	do(t, os.WriteFile(file, []byte(madeUpPasswd), 0o600))
	if data, err := readBounded(file, int64(len(madeUpPasswd))); err != nil || string(data) != madeUpPasswd {
		t.Fatalf("readBounded at the limit: %q, %v", data, err)
	}
	if data, err := readBounded(file, int64(len(madeUpPasswd))-1); err == nil {
		t.Fatalf("readBounded over the limit gave %d bytes", len(data))
	}
	if _, err := readBounded(filepath.Join(dir, "none"), passwdMax); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("readBounded of a missing file: %v", err)
	}
}

// The folder's reader: owner, group and every permission bit, no link followed, a file is no
// folder, a missing one is os.ErrNotExist; and the real machine is the process's.
func TestRealFolderReader(t *testing.T) {
	dir := bedPlaces(t).StateRoot
	file := filepath.Join(dir, "users")
	do(t, os.WriteFile(file, []byte(madeUpPasswd), 0o600))
	folder := filepath.Join(dir, "folder")
	do(t, os.Mkdir(folder, 0o700))
	do(t, syscall.Chmod(folder, 0o2750)) // a mode with a setgid bit, to see every bit read
	facts, err := lookAtFolder(folder)
	want := folderFacts{uid: uint32(os.Getuid()), gid: facts.gid, perm: 0o2750} // #nosec G115 -- never negative on Linux
	if err != nil || facts != want {
		t.Fatalf("lookAtFolder = %+v, %v; want %+v", facts, err, want)
	}
	do(t, os.Symlink(folder, filepath.Join(dir, "link")))
	if _, err := lookAtFolder(filepath.Join(dir, "link")); err == nil || errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lookAtFolder followed a link or called it missing: %v", err)
	}
	if _, err := lookAtFolder(file); err == nil {
		t.Fatal("lookAtFolder took a file for a folder")
	}
	if _, err := lookAtFolder(filepath.Join(dir, "none")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lookAtFolder of a missing folder: %v", err)
	}
	m := realMachine()
	if m.getuid() != os.Getuid() || m.getgid() != os.Getgid() || m.passwd == nil || m.folder == nil {
		t.Fatal("realMachine is not the process's")
	}
	if passwdPath != strings.Join([]string{"", "etc", "passwd"}, "/") || daemonUser != "nmbd" {
		t.Fatalf("user file %s, user %s", passwdPath, daemonUser)
	}
}
