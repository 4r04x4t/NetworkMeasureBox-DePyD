//go:build !router

package sysact

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io/fs"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// userHZ is the kernel's fixed clock-tick unit of /proc/<pid>/stat (USER_HZ, 100 on Linux).
const userHZ = 100

// PackagesMax bounds the package names published.
const PackagesMax = 200

// TasksFrom reads the processes of a /proc tree: user processes only (a kernel thread has no
// VmRSS), the largest first, at most TasksMax. users maps a uid to its name.
func TasksFrom(proc fs.FS, users map[int]string) []Task {
	ents, err := fs.ReadDir(proc, ".")
	if err != nil {
		return nil
	}
	out := []Task{}
	for _, e := range ents {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid <= 0 {
			continue
		}
		st, err1 := fs.ReadFile(proc, e.Name()+"/stat")
		sa, err2 := fs.ReadFile(proc, e.Name()+"/status")
		if err1 != nil || err2 != nil {
			continue // gone meanwhile
		}
		t, ok := ParseStat(st)
		uid, rss, ok2 := ParseStatus(sa)
		if !ok || !ok2 {
			continue
		}
		t.PID, t.UID, t.RSSKB, t.User = pid, uid, rss, users[uid]
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RSSKB != out[j].RSSKB {
			return out[i].RSSKB > out[j].RSSKB
		}
		return out[i].PID < out[j].PID
	})
	if len(out) > TasksMax {
		out = out[:TasksMax]
	}
	return out
}

// ParseStat reads name, state and CPU seconds of a /proc/<pid>/stat line. The name sits in
// parentheses and may hold spaces and parentheses itself: the last ')' ends it.
func ParseStat(b []byte) (Task, bool) {
	s := string(b)
	i, j := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if i < 0 || j < i {
		return Task{}, false
	}
	f := strings.Fields(s[j+1:])
	if len(f) < 13 { // state is f[0], utime f[11], stime f[12]
		return Task{}, false
	}
	ut, e1 := strconv.ParseInt(f[11], 10, 64)
	st, e2 := strconv.ParseInt(f[12], 10, 64)
	if e1 != nil || e2 != nil || ut < 0 || st < 0 || len(f[0]) != 1 {
		return Task{}, false
	}
	return Task{Name: clean(s[i+1:j], 32), State: f[0], CPUS: (ut + st) / userHZ}, true
}

// ParseStatus reads the real uid and VmRSS (kB) of /proc/<pid>/status; no VmRSS is a kernel thread.
func ParseStatus(b []byte) (uid int, rssKB int64, ok bool) {
	uid, haveUID, haveRSS := -1, false, false
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		k, v, found := strings.Cut(sc.Text(), ":")
		if !found {
			continue
		}
		f := strings.Fields(v)
		switch {
		case k == "Uid" && len(f) >= 1:
			n, err := strconv.Atoi(f[0])
			haveUID = err == nil && n >= 0
			uid = n
		case k == "VmRSS" && len(f) >= 1:
			n, err := strconv.ParseInt(f[0], 10, 64)
			haveRSS = err == nil && n >= 0
			rssKB = n
		}
	}
	return uid, rssKB, haveUID && haveRSS
}

// ParsePasswd maps the uids of a passwd file to their names.
func ParsePasswd(b []byte) map[int]string {
	m := map[int]string{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Split(line, ":")
		if len(f) != 7 {
			continue
		}
		if n, err := strconv.Atoi(f[2]); err == nil && n >= 0 && f[0] != "" {
			m[n] = clean(f[0], 32)
		}
	}
	return m
}

// ParseJournal reads journalctl's JSON lines (one object per line); MESSAGE may be text or an
// array of bytes. Fields the box does not show are not kept. Bad lines are skipped.
func ParseJournal(b []byte, max int) []Line {
	out := []Line{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() && len(out) < max {
		var m map[string]json.RawMessage
		if json.Unmarshal(sc.Bytes(), &m) != nil {
			continue
		}
		ts, err := strconv.ParseInt(jsonStr(m["__REALTIME_TIMESTAMP"]), 10, 64)
		if err != nil || ts <= 0 {
			continue
		}
		pr, err := strconv.Atoi(jsonStr(m["PRIORITY"]))
		if err != nil || pr < 0 || pr > 7 {
			pr = 6
		}
		out = append(out, Line{TimeUS: ts, Unit: clean(jsonStr(m["_SYSTEMD_UNIT"]), 64), Priority: pr, Message: clean(message(m["MESSAGE"]), MsgMax)})
	}
	return out
}

func jsonStr(r json.RawMessage) string {
	var s string
	if json.Unmarshal(r, &s) != nil {
		return ""
	}
	return s
}

func message(r json.RawMessage) string {
	if s := jsonStr(r); s != "" {
		return s
	}
	var bs []byte
	var arr []int
	if json.Unmarshal(r, &arr) == nil {
		for _, v := range arr {
			if v >= 0 && v < 256 {
				bs = append(bs, byte(v))
			}
		}
	}
	return string(bs)
}

// clean keeps valid printable text: control characters become spaces, at most n bytes.
func clean(s string, n int) string {
	var b strings.Builder
	for _, r := range s {
		if r == utf8.RuneError || r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) {
			r = ' '
		}
		if b.Len()+utf8.RuneLen(r) > n {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ParseApt reads `apt-get -s upgrade`: one "Inst <name> ..." line per package to update.
func ParseApt(b []byte) Updates {
	u := Updates{Manager: "apt"}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == "Inst" {
			n++
			u.Packages = addPkg(u.Packages, f[1])
		}
	}
	u.Count = &n
	return u
}

// ParseDnf reads `dnf -q --cacheonly check-update` (exit 100): "<name.arch> <version> <repo>"
// lines; the "Obsoleting" block and anything else is skipped.
func ParseDnf(b []byte) Updates {
	u := Updates{Manager: "dnf"}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(line, "Obsoleting") {
			break
		}
		f := strings.Fields(line)
		if len(f) == 3 && strings.Contains(f[0], ".") && !strings.HasPrefix(line, " ") {
			n++
			u.Packages = addPkg(u.Packages, f[0])
		}
	}
	u.Count = &n
	return u
}

func addPkg(l []string, name string) []string {
	if len(l) >= PackagesMax {
		return l
	}
	return append(l, clean(name, 128))
}

// ParseOstree reads `rpm-ostree status --json`: the booted version, whether a deployment is
// staged or pending for the next boot, and the version of a cached update check.
func ParseOstree(b []byte) (Updates, bool) {
	var s struct {
		Deployments []struct {
			Booted  bool   `json:"booted"`
			Staged  bool   `json:"staged"`
			Version string `json:"version"`
		} `json:"deployments"`
		Cached *struct {
			Version string `json:"version"`
		} `json:"cached-update"`
	}
	if json.Unmarshal(b, &s) != nil || len(s.Deployments) == 0 {
		return Updates{}, false
	}
	u := Updates{Manager: "rpm-ostree"}
	staged := s.Deployments[0].Staged || !s.Deployments[0].Booted // index 0 is the next boot
	u.Staged = &staged
	for _, d := range s.Deployments {
		if d.Booted {
			u.Version = clean(d.Version, 64)
		}
	}
	if s.Cached != nil {
		u.Cached = clean(s.Cached.Version, 64)
	}
	return u, true
}
