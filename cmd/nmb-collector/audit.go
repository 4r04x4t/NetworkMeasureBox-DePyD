//go:build !router

package main

import (
	"fmt"
	"time"

	"nmb/internal/collector/logstore"
	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
)

// The operator's side of the audit intake (brief S-13 7.1, 9.4; B-1).

// checkNewChains is how long check names a newly opened audit chain.
const checkNewChains = 7 * 24 * time.Hour

// runAuditRotate closes every current audit stream of a box: after an audit conflict the
// operator has looked, and the box's next upload opens a new stream. Nothing is deleted.
func runAuditRotate(e env, args []string) int {
	fs := newFlags(e)
	yes := fs.Bool("yes", false, "do it")
	names, ok := positional(fs, args, 1)
	if !ok || !wire.BoxUIDValid([]byte(names[0])) {
		return usage(e.stderr)
	}
	if !*yes {
		return fail(e, "%v", errYes)
	}
	st, err := openAdmin(e)
	if err != nil {
		return fail(e, "%v", err)
	}
	defer func() { _ = st.Close() }()
	n, err := st.AuditRotate(names[0], e.now().UnixMilli())
	if err != nil {
		return fail(e, "%v", err)
	}
	_, _ = fmt.Fprintf(e.stdout, "%d audit streams closed; every record stays; the box's next audit upload opens a new stream\n", n)
	return exitOK
}

// auditFindings: chains opened lately (anyone with a box's key can open one) and chains in
// conflict, with the line to run.
func auditFindings(st *store.Store, now time.Time) ([]string, error) {
	notable, err := st.AuditNotables(now.Add(-checkNewChains).UnixMilli(), checkBoxes)
	if err != nil {
		return nil, err
	}
	var opened, conflict []string
	for _, a := range notable {
		uid := shownID(a.UID)
		if a.ConflictAt > 0 {
			conflict = append(conflict, "box "+uid+" has an audit conflict since "+whenText(a.ConflictAt)+
				": its maintenance mode stays refused; look at its page, then run: nmb-collector audit-rotate "+uid+" --yes")
			continue
		}
		opened = append(opened, "box "+uid+" opened audit chain "+a.Chain+" at "+whenText(a.Opened)+
			"; anyone with its key can open one: check that the box was reinstalled")
	}
	return append(capped(conflict), capped(opened)...), nil
}

func whenText(ms int64) string {
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04 MST")
}

// deleteBoxLogs removes the box's stored log lines with its rows (box-delete).
func deleteBoxLogs(e env, uid string) error {
	if !wire.BoxUIDValid([]byte(uid)) {
		return nil // an id outside the rule never had a log folder
	}
	logs, err := logstore.Open(e.data, logstore.DefaultCaps())
	if err != nil {
		return err
	}
	defer func() { _ = logs.Close() }()
	return logs.DeleteBox(uid)
}
