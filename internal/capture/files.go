//go:build !router

package capture

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"time"
)

// The capture's folder: made by systemd for nmb-capture.service (StateDirectory, owner
// nmb-capture, group nmbd, 0770). nmbd writes WantName; the helper writes PcapName and
// StatusName (0640, group nmbd); nmbd reads both and deletes the .pcap.
const (
	Dir        = "/var/lib/nmb-capture"
	WantName   = "want"
	PcapName   = "capture.pcap"
	StatusName = "status.json"
	TakenName  = "capture.pcap.taken" // the .pcap while nmbd hands it out (claimed by a rename)
	StatusMax  = 4096
	fileMode   = 0o640
)

// Folder is the capture's folder as one side sees it; every name is fixed here and opened
// through os.Root, so nothing leaves it.
type Folder struct{ Path string }

func (f Folder) root() (*os.Root, error) { return os.OpenRoot(f.Path) }

// ReadSmall reads a fixed name of the folder, at most max bytes.
func (f Folder) ReadSmall(name string, max int64) ([]byte, error) {
	r, err := f.root()
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	h, err := r.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = h.Close() }()
	b, err := io.ReadAll(io.LimitReader(h, max+1))
	if err == nil && int64(len(b)) > max {
		err = errors.New("capture: file too large")
	}
	return b, err
}

// WriteAtomic writes a fixed name of the folder through a temporary file and a rename, mode
// 0640 (set after the umask), synced.
func (f Folder) WriteAtomic(name string, b []byte) error {
	r, err := f.root()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	tmp := name + ".tmp"
	_ = r.Remove(tmp)
	h, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return err
	}
	if err = h.Chmod(fileMode); err == nil {
		if _, err = h.Write(b); err == nil {
			err = h.Sync()
		}
	}
	if cerr := h.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = r.Remove(tmp)
		return err
	}
	return r.Rename(tmp, name)
}

// Create makes a new empty file of a fixed name (an old one is removed), mode 0640.
func (f Folder) Create(name string) (io.WriteCloser, error) {
	r, err := f.root()
	if err != nil {
		return nil, err
	}
	defer func() { _ = r.Close() }()
	_ = r.Remove(name)
	h, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return nil, err
	}
	if err := h.Chmod(fileMode); err != nil {
		_ = h.Close()
		return nil, err
	}
	return h, nil
}

// Remove removes a fixed name; a missing file is not an error.
func (f Folder) Remove(name string) error {
	r, err := f.root()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	if err := r.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Rename renames one fixed name to another (the claim of a file being handed out).
func (f Folder) Rename(from, to string) error {
	r, err := f.root()
	if err != nil {
		return err
	}
	defer func() { _ = r.Close() }()
	return r.Rename(from, to)
}

// ModTime is the change time of a fixed name (false: it is not there).
func (f Folder) ModTime(name string) (time.Time, bool) {
	r, err := f.root()
	if err != nil {
		return time.Time{}, false
	}
	defer func() { _ = r.Close() }()
	fi, err := r.Lstat(name)
	if err != nil || !fi.Mode().IsRegular() {
		return time.Time{}, false
	}
	return fi.ModTime(), true
}

// ReadStatus reads the helper's status strictly.
func (f Folder) ReadStatus() (Status, error) {
	b, err := f.ReadSmall(StatusName, StatusMax)
	if err != nil {
		return Status{}, err
	}
	var st Status
	if err := json.Unmarshal(b, &st); err != nil || st.ID != "" && !IDOK(st.ID) {
		return Status{}, errors.New("capture: bad status")
	}
	return st, nil
}

// OwnLinks is the kernel's list of links without loopback: the links a capture may use.
func OwnLinks() []string {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []string
	for _, i := range ifs {
		if i.Flags&net.FlagLoopback == 0 && IfnameOK(i.Name) {
			out = append(out, i.Name)
		}
	}
	return out
}

// Sweep removes a .pcap (and a left-over claimed one) older than Keep; it returns how long the
// newest file still has (0: none left).
func (f Folder) Sweep(now time.Time) time.Duration {
	var left time.Duration
	for _, n := range []string{PcapName, TakenName} {
		mt, ok := f.ModTime(n)
		if !ok {
			continue
		}
		if age := now.Sub(mt); age >= Keep {
			_ = f.Remove(n)
		} else {
			left = max(left, Keep-age)
		}
	}
	return left
}
