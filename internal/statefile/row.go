package statefile

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// OwnerKind says who owns a folder of the file register (brief 3.11.7; O-F04-348): a component's
// service user, root, or the init system (a folder made by tmpfiles.d, such as RUN/db-bridge/).
type OwnerKind string

// The owner kinds.
const (
	OwnerComponent OwnerKind = "component"
	OwnerRoot      OwnerKind = "root"
	OwnerInit      OwnerKind = "init"
)

// Row is one row of the file register (F-04c 3.9.3, spec/files/registry.json) as far as this
// library needs it: where the file is, who owns its folder, its group, mode and size limit, and
// whether its absence is normal. The generator of spec/ (F-07's specgen) refuses the same rows;
// Check is the library's own refusal, so no row can fall back to a wrong owner (the folder hole
// O-F04-114 closed).
type Row struct {
	ID             string
	Root           string   // RUN, STATE, PERSIST, CACHE, LOG, CONFIG, BOOT
	Folder         []string // the folder names below the root; a "<…>" part stands for a component, link or id
	Name           string   // the file name; a pattern ("*", "<…>") for rows that stand for several files
	OwnerKind      OwnerKind
	OwnerComponent string // required for OwnerComponent; for root rows the component whose service it is
	Group          string // the folder's group
	Mode           uint32 // the file's mode
	MaxBytes       int64
	AbsentNormal   bool
}

// Roots lists the roots a row may name (F-04c 3.9.1, F-04d 4.9.2).
func Roots() []string { return []string{"RUN", "STATE", "PERSIST", "CACHE", "LOG", "CONFIG", "BOOT"} }

// Check refuses a row that does not say who owns its folder, or whose group, mode, size or
// names are not safe.
func (r Row) Check() error {
	if r.ID == "" {
		return errors.New("register row without an id")
	}
	if problem := r.ownerProblem(); problem != "" {
		return fmt.Errorf("register row %q: %s", r.ID, problem)
	}
	if problem := r.fileProblem(); problem != "" {
		return fmt.Errorf("register row %q: %s", r.ID, problem)
	}
	return nil
}

// ownerProblem checks who owns the folder (O-F04-348).
func (r Row) ownerProblem() string {
	switch {
	case !slices.Contains([]OwnerKind{OwnerComponent, OwnerRoot, OwnerInit}, r.OwnerKind):
		return "owner_kind missing or unknown"
	case r.OwnerKind == OwnerComponent && !ComponentCode(r.OwnerComponent):
		return "owner_kind component needs owner_component, a component code"
	case r.OwnerComponent != "" && !ComponentCode(r.OwnerComponent):
		return "owner_component is not a component code"
	case !groupName(r.Group):
		return "group missing or not a group name"
	}
	return ""
}

// fileProblem checks the root, the names, the mode and the size limit.
func (r Row) fileProblem() string {
	switch {
	case !slices.Contains(Roots(), r.Root):
		return "root is not a root of the path table"
	case r.Mode == 0 || r.Mode&^0o777 != 0 || r.Mode&othersWrite != 0:
		return "mode: set, permission bits only, not writable by others"
	case r.MaxBytes <= 0 || r.MaxBytes > MaxFileBytes:
		return "max_bytes missing or over 16 GiB"
	case !pattern(r.Name) && !ValidName(r.Name):
		return "name is not a file name"
	}
	for _, f := range r.Folder {
		if !ValidName(f) && !placeholder(f) {
			return "a folder part is neither a name nor a placeholder"
		}
	}
	return ""
}

// FileRule is the rule of a row's file once P-10's wiring resolved the owner and the group.
func (r Row) FileRule(uid uint32, gid int64) FileRule {
	return FileRule{UID: uid, GID: gid, Mode: r.Mode, MaxBytes: r.MaxBytes, AbsentNormal: r.AbsentNormal}
}

// ComponentCode reports whether s is a component code of F-04c 3.2: [a-z][a-z0-9_]{1,31}.
func ComponentCode(s string) bool {
	if len(s) < 2 || len(s) > 32 || s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// groupName is a system group name: [a-z_][a-z0-9_-]{0,31}.
func groupName(s string) bool {
	if len(s) == 0 || len(s) > 32 || !(s[0] >= 'a' && s[0] <= 'z' || s[0] == '_') {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// placeholder is a folder part such as "<comp>".
func placeholder(s string) bool {
	return len(s) > 2 && s[0] == '<' && s[len(s)-1] == '>' && !strings.ContainsAny(s[1:len(s)-1], "/<>")
}

// pattern is a name that stands for several files; its exact form is checked by speccheck.
func pattern(s string) bool {
	return s != "" && !strings.Contains(s, "/") && strings.ContainsAny(s, "*<")
}
