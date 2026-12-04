//go:build !router

package boxinfo

import (
	"bufio"
	"bytes"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// Files says where the facts are read: /proc, /sys and /etc in the product, folders of their
// own in tests.
type Files struct {
	Proc, Sys, Etc string
}

// System is the product's places.
func System() Files { return Files{Proc: "/proc", Sys: "/sys", Etc: "/etc"} }

// The bounds of the readers.
const (
	maxFile      = 16 << 10 // one small text file of /proc, /sys or /etc
	maxText      = 128      // one shown text
	maxZones     = 32       // thermal zones looked at
	maxWalk      = 20000    // entries of the data folder counted
	maxWalkDepth = 8
)

// readSmall is at most maxFile bytes of a file, or nil.
func readSmall(path string) []byte {
	f, err := os.Open(path) // #nosec G304 -- fixed places under /proc, /sys and /etc
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxFile))
	if err != nil {
		return nil
	}
	return b
}

// clean is a text fit to show: printable, single spaces, at most maxText runes; NULs (the
// device tree's end) cut it.
func clean(b []byte) string {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		b = b[:i]
	}
	var sb strings.Builder
	n := 0
	space := false
	for _, r := range strings.TrimSpace(string(b)) {
		if n >= maxText {
			break
		}
		switch {
		case unicode.IsSpace(r):
			space = true
			continue
		case !unicode.IsPrint(r):
			continue
		}
		if space && sb.Len() > 0 {
			sb.WriteByte(' ')
			n++
		}
		space = false
		sb.WriteRune(r)
		n++
	}
	return sb.String()
}

// Hostname is the kernel's host name.
func (f Files) Hostname() string {
	return clean(readSmall(filepath.Join(f.Proc, "sys/kernel/hostname")))
}

// Kernel is the kernel's release.
func (f Files) Kernel() string {
	return clean(readSmall(filepath.Join(f.Proc, "sys/kernel/osrelease")))
}

// placeholders are DMI texts that name no model.
var placeholders = []string{"to be filled by o.e.m.", "default string", "system product name", "not applicable", "none"}

// Model is the device tree's model (a Raspberry Pi, an ARM board), else the DMI vendor and
// product name (a PC).
func (f Files) Model() string {
	if m := clean(readSmall(filepath.Join(f.Proc, "device-tree/model"))); m != "" {
		return m
	}
	dmi := func(name string) string {
		s := clean(readSmall(filepath.Join(f.Sys, "class/dmi/id", name)))
		for _, p := range placeholders {
			if strings.EqualFold(s, p) {
				return ""
			}
		}
		return s
	}
	vendor, product := dmi("sys_vendor"), dmi("product_name")
	switch {
	case product == "":
		return vendor
	case vendor == "" || strings.HasPrefix(strings.ToLower(product), strings.ToLower(vendor)):
		return product
	}
	return clean([]byte(vendor + " " + product))
}

// OS is os-release's PRETTY_NAME (/etc/os-release, else /usr/lib/os-release beside /etc).
func (f Files) OS() string {
	b := readSmall(filepath.Join(f.Etc, "os-release"))
	if b == nil {
		b = readSmall(filepath.Join(filepath.Dir(f.Etc), "usr/lib/os-release"))
	}
	for line := range strings.Lines(string(b)) {
		v, ok := strings.CutPrefix(strings.TrimSpace(line), "PRETTY_NAME=")
		if !ok {
			continue
		}
		if u, err := strconv.Unquote(v); err == nil {
			v = u
		} else {
			v = strings.Trim(v, `"'`)
		}
		return clean([]byte(v))
	}
	return ""
}

// Memory is MemTotal and MemAvailable of /proc/meminfo in bytes (nil: not known).
func (f Files) Memory() (total, avail *int64) {
	sc := bufio.NewScanner(bytes.NewReader(readSmall(filepath.Join(f.Proc, "meminfo"))))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != 3 || fields[2] != "kB" {
			continue
		}
		kb, err := strconv.ParseInt(fields[1], 10, 64)
		if err != nil || kb < 0 || kb > math.MaxInt64/1024 {
			continue
		}
		v := kb * 1024
		switch fields[0] {
		case "MemTotal:":
			total = &v
		case "MemAvailable:":
			avail = &v
		}
	}
	return total, avail
}

// Uptime is the box's uptime in whole seconds (nil: not known).
func (f Files) Uptime() *int64 {
	fields := strings.Fields(string(readSmall(filepath.Join(f.Proc, "uptime"))))
	if len(fields) == 0 {
		return nil
	}
	s, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || s < 0 || s > 1e12 || math.IsNaN(s) {
		return nil
	}
	v := int64(s)
	return &v
}

// cpuZones are the thermal zone types that are the CPU's, best first.
var cpuZones = []string{"cpu-thermal", "cpu_thermal", "x86_pkg_temp", "soc_thermal", "cpu", "acpitz"}

// CPUTemp is the CPU's temperature in °C, one decimal (nil: no such sensor). The zone whose type
// is first in cpuZones wins; without one, none is guessed.
func (f Files) CPUTemp() *float64 {
	dir := filepath.Join(f.Sys, "class/thermal")
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	best, rank := -1.0, len(cpuZones)
	for i, e := range ents {
		if i >= maxZones*4 {
			break
		}
		if !strings.HasPrefix(e.Name(), "thermal_zone") {
			continue
		}
		typ := strings.ToLower(clean(readSmall(filepath.Join(dir, e.Name(), "type"))))
		r := len(cpuZones)
		for j, z := range cpuZones {
			if typ == z {
				r = j
				break
			}
		}
		if r >= rank {
			continue
		}
		milli, err := strconv.ParseInt(clean(readSmall(filepath.Join(dir, e.Name(), "temp"))), 10, 64)
		if err != nil || milli <= -40000 || milli >= 150000 {
			continue
		}
		best, rank = math.Round(float64(milli)/100)/10, r
	}
	if rank == len(cpuZones) {
		return nil
	}
	return &best
}

// FolderSize is the bytes of the regular files below dir (links not followed), nil when the
// folder cannot be read or holds more than maxWalk entries or deeper than maxWalkDepth.
func FolderSize(dir string) *int64 {
	var total int64
	n := 0
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n++; n > maxWalk {
			return fs.ErrInvalid
		}
		if d.IsDir() {
			if rel, _ := filepath.Rel(dir, path); strings.Count(rel, string(filepath.Separator)) >= maxWalkDepth {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil // removed meanwhile
		}
		total += info.Size()
		return nil
	})
	if err != nil {
		return nil
	}
	return &total
}
