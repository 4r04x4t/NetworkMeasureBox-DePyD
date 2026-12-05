//go:build !router

package main

import (
	"fmt"
	"strconv"
	"time"

	"nmb/internal/collector/auth"
	"nmb/internal/collector/server"
	"nmb/internal/collector/settings"
	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
)

// check's bounds.
const (
	checkBoxes   = 100_000
	checkQuiet   = 24 * time.Hour
	checkMaxList = 20 // lines per finding kind
)

// runCheck prints what needs the operator (brief S-13 9.4), one line each; it changes nothing.
// Exit 0 with no finding, 1 with one or more.
func runCheck(e env, args []string) int {
	if len(args) != 0 {
		return usage(e.stderr)
	}
	s, err := settings.Load(e.data)
	if err != nil {
		return fail(e, "collector.json: %v", err)
	}
	st, err := store.Open(e.data)
	if err != nil {
		return fail(e, "%v", err)
	}
	defer func() { _ = st.Close() }()
	boxes, err := st.AllBoxes(checkBoxes)
	if err != nil {
		return fail(e, "%v", err)
	}
	var out []string
	out = append(out, settingsFindings(s)...)
	out = append(out, boxFindings(s, boxes, e.now().Add(-checkQuiet).UnixMilli())...)
	audit, err := auditFindings(st, e.now())
	if err != nil {
		return fail(e, "%v", err)
	}
	out = append(out, audit...)
	out = append(out, spaceFinding(e.data)...)
	for _, l := range out {
		_, _ = fmt.Fprintln(e.stdout, l)
	}
	if len(out) > 0 {
		return exitRefused
	}
	_, _ = fmt.Fprintln(e.stdout, "ok: "+strconv.Itoa(len(boxes))+" boxes, nothing to do")
	return exitOK
}

func settingsFindings(s *settings.Snapshot) []string {
	var out []string
	if _, ok := auth.ParseStored(s.AdminPassword); !ok {
		out = append(out, "no admin password: the pages answer 503; run: nmb-collector set-password")
	}
	for _, t := range s.Tokens {
		if !t.Revoked && t.MaxBoxes == 0 {
			out = append(out, "key "+strconv.Quote(t.Name)+" has no box limit (made by a Python server): any number of boxes may upload with it")
		}
	}
	return out
}

// boxFindings: orphaned or unbound boxes (with the box-rebind line to run), stored ids outside
// the rule (with the box-delete --row line), boxes quiet since quietMs.
func boxFindings(s *settings.Snapshot, boxes []store.BoxEntry, quietMs int64) []string {
	var orphan, foreign, quiet []string
	for _, b := range boxes {
		if !wire.BoxUIDValid([]byte(b.UID)) {
			foreign = append(foreign, "box at row "+strconv.FormatInt(b.Row, 10)+" has an id outside the rule; "+
				"delete it with: nmb-collector box-delete --row "+strconv.FormatInt(b.Row, 10)+" --yes")
			continue
		}
		if t, ok := s.Token(b.Token); !ok || t.Revoked {
			orphan = append(orphan, "box "+b.UID+" has no current key: its uploads are refused; bind it with: "+
				"nmb-collector box-rebind "+b.UID+" KEY-NAME --yes")
		}
		if b.LastSeen < quietMs {
			quiet = append(quiet, "box "+b.UID+" has not uploaded for 24 hours or more")
		}
	}
	return append(append(capped(orphan), capped(foreign)...), capped(quiet)...)
}

func capped(lines []string) []string {
	if len(lines) <= checkMaxList {
		return lines
	}
	return append(lines[:checkMaxList], "... and "+strconv.Itoa(len(lines)-checkMaxList)+" more")
}

func spaceFinding(dir string) []string {
	free, total, err := server.StatSpace(dir)()
	if err != nil {
		return []string{"free space of the data folder could not be read"}
	}
	if free < 1<<30 || free < total/10 {
		return []string{"the data folder is short of free space (" + strconv.FormatUint(free>>20, 10) +
			" MiB free): uploads are refused with 503 until there is room"}
	}
	return nil
}
