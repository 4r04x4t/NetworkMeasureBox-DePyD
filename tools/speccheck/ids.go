package main

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"

	"nmb/tools/speccheck/schema"
	"nmb/tools/speccheck/specjson"
	"nmb/tools/speccheck/speclimits"
)

const codeIDUnknown = "id_unknown"

// idFindings: every KF, REQ and local requirement id cited in a spec file exists in its register
// (T-CHK-6; F-04.md 1.5). Spec files are the JSON files (every string, member names included) and
// the Markdown files under the spec roots.
func idFindings(r *run) []schema.Finding {
	out := schema.NewCollector()
	for _, f := range r.tree.Spec() {
		eachString(f.Value, nil, func(s string, ptr *specjson.Path) {
			r.checkIDs(out, s, f.Path, ptr)
		})
	}
	for _, f := range r.tree.Files {
		if f.Raw || !strings.HasSuffix(f.Path, ".md") {
			continue
		}
		data, err := r.tree.Repo.ReadFile(f.Path, speclimits.SpecFileMax)
		if err != nil {
			out.Add(schema.Finding{Code: codeIDUnknown, File: f.Path, Msg: err.Error()})
			continue
		}
		for i, line := range bytes.Split(data, []byte("\n")) {
			r.checkIDs(out, string(line), f.Path, lineRef(i+1))
		}
	}
	return out.Findings()
}

// lineRef is the place of a finding in a Markdown file.
type lineRef int

func (l lineRef) String() string { return "line " + strconv.Itoa(int(l)) }

// checkIDs adds a finding for every id of s that is not in its register; the place is written
// only for a finding that is kept (review round 2, N1).

func (r *run) checkIDs(out *schema.Collector, s, file string, ptr fmt.Stringer) {
	miss := func(id string, set map[string]bool, err error, register string) {
		if err == nil && set[id] {
			return
		}
		if out.Full(codeIDUnknown, file) {
			out.Add(schema.Finding{Code: codeIDUnknown, File: file})
			return
		}
		msg := fmt.Sprintf("%s is not an id of %s", id, register)
		if err != nil {
			msg = fmt.Sprintf("%s is cited, and %s cannot be read: %v", id, register, err)
		}
		out.Add(schema.Finding{Code: codeIDUnknown, File: file, Pointer: ptr.String(), Msg: msg})
	}
	if !strings.Contains(s, "-") {
		return // every id form holds a hyphen; most strings are searched no further
	}
	pat := r.reg.pat
	for _, id := range pat.kf.FindAllString(s, -1) {
		set, err := r.reg.idSet("kf", readKF)
		miss(id, set, err, "KNOWN_PYTHON_FAULTS.md")
	}
	for _, id := range pat.req.FindAllString(s, -1) {
		set, err := r.reg.idSet("req", readREQ)
		miss(id, set, err, reqSources)
	}
	for _, m := range pat.local.FindAllStringSubmatch(s, -1) {
		brief := m[1] + "-" + m[2] + m[3]
		set, err := r.reg.idSet("local:"+brief, readLocal(brief))
		miss(m[0], set, err, "docs/briefs/"+brief+".md")
	}
}
