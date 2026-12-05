//go:build !router

package fulld

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"nmb/internal/tailscale"
)

// Who the daemon's user is (brief P-10a 2.3; verifier findings F3 and F9 of the round on 6ba80a7).
//
// The daemon itself takes its own uid and gid: the unit gives them (User=nmbd), and the run
// folder must be owned by that uid. A client started by root (nmbd --status, --results,
// --web-password) cannot take its own, and it must not take whoever owns /var/lib/nmbd: a
// folder a package or an administrator left to another user would make that user the reader of
// the web page's password hash and a peer of the control socket. Root's client therefore asks
// three things, and all three must agree:
//
//   - the user named nmbd in /etc/passwd (the file sysusers.d writes; read whole, at most
//     passwdMax bytes, without cgo and without a name service) gives the uid and the gid;
//   - the state folder /var/lib/nmbd is a folder (no link followed), owned by that uid, with
//     mode 0700 exactly;
//   - the run folder /run/nmbd, when there is one (systemd removes it when the service stops),
//     is owned by that uid.
//
// Otherwise the user is not known: no folder is opened (Places.Folder, openState), only root
// is a peer, and Places.Reason says why with a code.

const (
	daemonUser = "nmbd"
	// botUser is the Telegram bot's user (packaging/sysusers.d/nmb-bot.conf; package S-11g).
	botUser    = "nmb-bot"
	passwdPath = "/etc/passwd"
	// passwdMax bounds the read of the user file; a larger file is refused, never read in part.
	passwdMax = 1 << 20
	// passwdFields is the least number of fields of a line: name, password, uid, gid.
	passwdFields = 4
)

// The reasons why root's client does not know the daemon's user (codes, never a path).
const (
	ReasonNoUser       = "no_user_nmbd"
	ReasonStateMissing = "state_folder_missing"
	ReasonStateRefused = "state_folder_not_a_folder"
	ReasonStateOwner   = "state_folder_not_of_nmbd"
	ReasonStateMode    = "state_folder_mode"
	ReasonRunOwner     = "run_folder_not_of_nmbd"
)

// folderFacts are what fstat says of a folder: owner, group and permission bits.
type folderFacts struct{ uid, gid, perm uint32 }

// machine is what System asks the process and the file system; the tests hand in their own.
type machine struct {
	getuid, getgid func() int
	// passwd is the content of the user file, or an error (missing, too large).
	passwd func() ([]byte, error)
	// folder looks at a folder without following a link; os.ErrNotExist when there is none.
	folder func(path string) (folderFacts, error)
	// addonsRoot is the shipped add-on folder (package ADDONS-FIX); nil: none.
	addonsRoot func() string
}

// realMachine is the process and the file system as they are.
func realMachine() machine {
	return machine{getuid: os.Getuid, getgid: os.Getgid, passwd: func() ([]byte, error) { return readBounded(passwdPath, passwdMax) }, folder: lookAtFolder, addonsRoot: shippedRoot}
}

// System is the product's places (see the file comment for whose they are). It is called
// behind sandbox.Require only (cmd/nmbd).
func System() Places { return systemOn(realMachine()) }

// systemOn is System on the given machine.
func systemOn(m machine) Places {
	p := Places{RunRoot: runRoot, StateRoot: stateRoot, ConfFolder: confFolder, WebLogin: webLogin, RootUID: rootUID,
		TailscaleSocket: tailscale.Socket, Links: true, ServiceSockets: true}
	if m.addonsRoot != nil {
		p.AddonsRoot = m.addonsRoot()
	}
	if uid := m.getuid(); uid != rootUID {
		p.UID, p.GID, p.Known = uint32(uid), uint32(m.getgid()), true // #nosec G115 -- a uid and a gid are never negative on Linux
		p.BotUID, p.BotKnown = botID(m, p.UID)
		return p
	}
	uid, gid, reason := daemonIDs(m)
	if reason != "" {
		p.Reason = reason
		return p
	}
	p.UID, p.GID, p.Known = uid, gid, true
	return p
}

// botID is the bot's uid when the user file has the bot's user, and it is neither root nor the
// daemon's own user (package S-11g). Without it no uid hosts the bot.
func botID(m machine, daemon uint32) (uint32, bool) {
	if m.passwd == nil {
		return 0, false
	}
	raw, err := m.passwd()
	if err != nil {
		return 0, false
	}
	uid, _, ok := lookupUser(raw, botUser)
	if !ok || uid == rootUID || uid == daemon {
		return 0, false
	}
	return uid, true
}

// daemonIDs is root's answer to "who is the daemon's user": the uid and gid, or the reason why
// they are not known.
func daemonIDs(m machine) (uid, gid uint32, reason string) {
	raw, err := m.passwd()
	if err != nil {
		return 0, 0, ReasonNoUser
	}
	uid, gid, ok := lookupUser(raw, daemonUser)
	if !ok || uid == rootUID {
		return 0, 0, ReasonNoUser
	}
	state, err := m.folder(filepath.Join(stateRoot, folderName))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return 0, 0, ReasonStateMissing
	case err != nil:
		return 0, 0, ReasonStateRefused
	case state.uid != uid:
		return 0, 0, ReasonStateOwner
	case state.perm != stateMode:
		return 0, 0, ReasonStateMode
	}
	run, err := m.folder(filepath.Join(runRoot, folderName))
	if err != nil && !errors.Is(err, os.ErrNotExist) || err == nil && run.uid != uid {
		return 0, 0, ReasonRunOwner
	}
	return uid, gid, ""
}

// lookupUser finds the first line of a passwd file whose name is name and gives its uid and
// gid; false when there is none or its numbers are no numbers of 32 bits.
func lookupUser(passwd []byte, name string) (uid, gid uint32, ok bool) {
	for _, line := range bytes.Split(passwd, []byte{'\n'}) {
		f := bytes.Split(line, []byte{':'})
		if len(f) < passwdFields || string(f[0]) != name {
			continue
		}
		u, err1 := strconv.ParseUint(string(f[2]), 10, 32)
		g, err2 := strconv.ParseUint(string(f[3]), 10, 32)
		if err1 != nil || err2 != nil {
			return 0, 0, false
		}
		return uint32(u), uint32(g), true
	}
	return 0, 0, false
}

// readBounded reads a whole file of at most limit bytes; a longer one is an error.
func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- the one fixed path of the user file
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, errors.New("fulld: user file over its read limit")
	}
	return data, nil
}

// lookAtFolder opens path as a folder without following a link and gives what fstat says of it.
func lookAtFolder(path string) (folderFacts, error) {
	fd, err := syscall.Open(path, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW|syscall.O_CLOEXEC, 0)
	if err != nil {
		return folderFacts{}, err
	}
	defer func() { _ = syscall.Close(fd) }()
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return folderFacts{}, err
	}
	return folderFacts{uid: st.Uid, gid: st.Gid, perm: st.Mode & permBits}, nil
}

// permBits are the permission bits of a mode, with setuid, setgid and sticky.
const permBits = 0o7777
