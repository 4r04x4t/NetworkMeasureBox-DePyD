package netns

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Variables between a test and the processes of its bed (brief F-06 5.4.1, 5.4.7). The marker
// is never trusted alone: a child that finds it checks its namespaces and its uid_map first.
const (
	envMarker     = "NMB_TESTBED_NETNS"
	envRole       = "NMB_TESTBED_NETNS_ROLE"
	envModuleLoad = "NMB_TESTBED_ALLOW_MODULE_LOAD"
	envTmpdir     = "TMPDIR"
)

// testNamePattern is the form of a top-level test name the bed accepts.
const testNamePattern = `^(Test|Fuzz)[A-Za-z0-9_]{0,120}$`

// rolePattern is the form of a role name.
const rolePattern = `^[a-z][a-z0-9-]{0,40}$`

// nsID names a namespace by the device and inode of its /proc/<pid>/ns file (namespaces(7)).
type nsID struct{ Dev, Ino uint64 }

func (n nsID) String() string {
	return strconv.FormatUint(n.Dev, 10) + ":" + strconv.FormatUint(n.Ino, 10)
}

func parseNSID(s string) (nsID, error) {
	d, i, ok := strings.Cut(s, ":")
	if !ok {
		return nsID{}, fmt.Errorf("namespace id %q is not dev:inode", s)
	}
	dev, err := strconv.ParseUint(d, 10, 64)
	if err != nil {
		return nsID{}, fmt.Errorf("namespace id %q: %w", s, err)
	}
	ino, err := strconv.ParseUint(i, 10, 64)
	if err != nil {
		return nsID{}, fmt.Errorf("namespace id %q: %w", s, err)
	}
	return nsID{dev, ino}, nil
}

// idRange is a range of subordinate ids (subuid(5)).
type idRange struct{ Start, Count uint32 }

// marker is what the parent tells the re-executed child of its bed.
type marker struct {
	Test     string
	Stage    int // 1: started unmapped (Users), 2: after the second execve, 0: one user
	Users    bool
	UID, GID uint32 // the parent's real ids
	PID      int    // the parent's pid, in the parent's PID namespace (the bed has none for it)
	UserNS   nsID   // the parent's namespaces
	NetNS    nsID
	SubUID   idRange
	SubGID   idRange
	Tmp      string   // the TMPDIR the parent gave, restored for the second execve
	Parent   []string // what the child-side check found in the parent itself (5.4.1)
	Cap1     string   // CapEff before the second execve (Users)
	Opts     string   // the bed options the parent was given
}

func (m marker) encode() string {
	kv := []string{
		"test=" + m.Test, "stage=" + strconv.Itoa(m.Stage), "users=" + strconv.FormatBool(m.Users),
		"uid=" + u32(m.UID), "gid=" + u32(m.GID), "pid=" + strconv.Itoa(m.PID), "userns=" + m.UserNS.String(), "netns=" + m.NetNS.String(),
		"subuid=" + u32(m.SubUID.Start) + ":" + u32(m.SubUID.Count),
		"subgid=" + u32(m.SubGID.Start) + ":" + u32(m.SubGID.Count),
		"tmp=" + m.Tmp, "parent=" + strings.Join(m.Parent, ","), "cap1=" + m.Cap1, "opts=" + m.Opts,
	}
	return strings.Join(kv, ";")
}

func u32(v uint32) string { return strconv.FormatUint(uint64(v), 10) }

// markerFields are the keys a marker must have, each once.
func markerFields() []string {
	return []string{"test", "stage", "users", "uid", "gid", "pid", "userns", "netns", "subuid", "subgid", "tmp", "parent", "cap1", "opts"}
}

// parseMarker reads a marker strictly: every key once, known keys only, each value checked.
func parseMarker(s string) (marker, error) {
	f := map[string]string{}
	for _, part := range strings.Split(s, ";") {
		k, v, ok := strings.Cut(part, "=")
		if _, dup := f[k]; !ok || dup {
			return marker{}, fmt.Errorf("netns: marker field %q is malformed or repeated", part)
		}
		f[k] = v
	}
	if len(f) != len(markerFields()) {
		return marker{}, fmt.Errorf("netns: marker has %d fields, want %d", len(f), len(markerFields()))
	}
	for _, k := range markerFields() {
		if _, ok := f[k]; !ok {
			return marker{}, fmt.Errorf("netns: marker lacks %s", k)
		}
	}
	return markerValues(f)
}

func markerValues(f map[string]string) (marker, error) {
	m := marker{Test: f["test"], Tmp: f["tmp"], Cap1: f["cap1"], Opts: f["opts"]}
	if !regexp.MustCompile(testNamePattern).MatchString(m.Test) {
		return marker{}, fmt.Errorf("netns: marker test %q", m.Test)
	}
	if !filepath.IsAbs(m.Tmp) || filepath.Clean(m.Tmp) != m.Tmp {
		return marker{}, fmt.Errorf("netns: marker tmp %q is not a clean absolute path", m.Tmp)
	}
	if !regexp.MustCompile(`^[0-9a-f]{0,16}$`).MatchString(m.Cap1) || !regexp.MustCompile(`^[a-z0-9,]*$`).MatchString(m.Opts) {
		return marker{}, fmt.Errorf("netns: marker cap1 %q or opts %q", m.Cap1, m.Opts)
	}
	var err error
	if m.Stage, err = strconv.Atoi(f["stage"]); err != nil || m.Stage < 0 || m.Stage > 2 {
		return marker{}, fmt.Errorf("netns: marker stage %q", f["stage"])
	}
	if m.Users, err = strconv.ParseBool(f["users"]); err != nil {
		return marker{}, fmt.Errorf("netns: marker users %q", f["users"])
	}
	if m.PID, err = strconv.Atoi(f["pid"]); err != nil || m.PID < 0 {
		return marker{}, fmt.Errorf("netns: marker pid %q", f["pid"])
	}
	if err := parseIDs(f, &m); err != nil {
		return marker{}, err
	}
	if f["parent"] != "" {
		m.Parent = strings.Split(f["parent"], ",")
	}
	return m, nil
}

func parseIDs(f map[string]string, m *marker) error {
	for _, p := range []struct {
		key string
		dst *uint32
	}{{"uid", &m.UID}, {"gid", &m.GID}} {
		v, err := strconv.ParseUint(f[p.key], 10, 32)
		if err != nil {
			return fmt.Errorf("netns: marker %s %q", p.key, f[p.key])
		}
		*p.dst = uint32(v)
	}
	var err error
	if m.UserNS, err = parseNSID(f["userns"]); err != nil {
		return err
	}
	if m.NetNS, err = parseNSID(f["netns"]); err != nil {
		return err
	}
	if m.SubUID, err = parseRange(f["subuid"]); err != nil {
		return err
	}
	m.SubGID, err = parseRange(f["subgid"])
	return err
}

func parseRange(s string) (idRange, error) {
	a, b, ok := strings.Cut(s, ":")
	start, err1 := strconv.ParseUint(a, 10, 32)
	count, err2 := strconv.ParseUint(b, 10, 32)
	if !ok || err1 != nil || err2 != nil {
		return idRange{}, fmt.Errorf("netns: id range %q", s)
	}
	return idRange{uint32(start), uint32(count)}, nil
}

// roleMarker tells a role child which role of which test it runs, and the bed's identity.
// Nested is set for a role started in a user namespace nested inside the bed and mapped back
// (the shape of F-00's offline wrapper): its own map and the ownership of its network namespace
// then differ from the bed's by design, and only the checks that keep it off the host apply.
type roleMarker struct {
	Test, Role string
	Nested     bool
	Bed        marker // the bed's own marker: its parent's namespaces and the expected map
}

func (r roleMarker) encode() string {
	return r.Test + "|" + r.Role + "|" + strconv.FormatBool(r.Nested) + "|" + r.Bed.encode()
}

func parseRoleMarker(s string) (roleMarker, error) {
	parts := strings.SplitN(s, "|", 4)
	if len(parts) != 4 {
		return roleMarker{}, fmt.Errorf("netns: role marker is malformed")
	}
	nested, err := strconv.ParseBool(parts[2])
	if err != nil {
		return roleMarker{}, fmt.Errorf("netns: role marker nested %q", parts[2])
	}
	r := roleMarker{Test: parts[0], Role: parts[1], Nested: nested}
	if !regexp.MustCompile(testNamePattern).MatchString(r.Test) || !regexp.MustCompile(rolePattern).MatchString(r.Role) {
		return roleMarker{}, fmt.Errorf("netns: role marker test %q role %q", r.Test, r.Role)
	}
	bed, err := parseMarker(parts[3])
	if err != nil {
		return roleMarker{}, err
	}
	r.Bed = bed
	return r, nil
}
