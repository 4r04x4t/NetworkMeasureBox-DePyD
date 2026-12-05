//go:build !router

package main

import (
	"errors"
	"flag"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"nmb/internal/collector/settings"
	"nmb/internal/collector/store"
	"nmb/internal/collector/wire"
)

// The admin verbs of slice 3 (brief S-13 9.4). Each that changes data needs --yes; each opens
// the database as a second connection beside a running serve.

var errYes = errors.New("this changes stored data: add --yes")

// positional parses NAME... [flags] or [flags] NAME...: exactly n names.
func positional(fs *flag.FlagSet, args []string, n int) ([]string, bool) {
	names, ok := upTo(fs, args, n)
	return names, ok && len(names) == n
}

// upTo parses at most n names before or after the flags.
func upTo(fs *flag.FlagSet, args []string, n int) ([]string, bool) {
	var names []string
	for len(args) > 0 && len(names) < n && !strings.HasPrefix(args[0], "-") {
		names, args = append(names, args[0]), args[1:]
	}
	if fs.Parse(args) != nil {
		return nil, false
	}
	names = append(names, fs.Args()...)
	return names, len(names) <= n
}

// openAdmin checks the caller and opens the store.
func openAdmin(e env) (*store.Store, error) {
	if err := checkAdmin(e.data); err != nil {
		return nil, err
	}
	return store.Open(e.data)
}

func runBackup(e env, args []string) int {
	if len(args) != 1 || strings.HasPrefix(args[0], "-") {
		return usage(e.stderr)
	}
	st, err := openAdmin(e)
	if err != nil {
		return fail(e, "%v", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Backup(args[0]); err != nil {
		return fail(e, "%v", err)
	}
	_, _ = fmt.Fprintln(e.stdout, "backup written and checked (mode 0600); it holds every box's data: keep it as safe as the folder")
	return exitOK
}

func runBoxRebind(e env, args []string) int {
	fs := newFlags(e)
	yes := fs.Bool("yes", false, "do it")
	names, ok := positional(fs, args, 2)
	if !ok || !wire.BoxUIDValid([]byte(names[0])) {
		return usage(e.stderr)
	}
	if !*yes {
		return fail(e, "%v", errYes)
	}
	s, err := settings.Load(e.data)
	if err != nil {
		return fail(e, "%v", err)
	}
	tok, found := s.Token(names[1])
	if !found || tok.Revoked {
		return fail(e, "%v", settings.ErrUnknown)
	}
	st, err := openAdmin(e)
	if err != nil {
		return fail(e, "%v", err)
	}
	defer func() { _ = st.Close() }()
	if err := st.Rebind(names[0], tok.Name, tok.MaxBoxes); err != nil {
		return fail(e, "%v", err)
	}
	_, _ = fmt.Fprintln(e.stdout, "bound; its next upload is taken")
	return exitOK
}

func runUploadRemove(e env, args []string) int {
	fs := newFlags(e)
	yes := fs.Bool("yes", false, "do it")
	dry := fs.Bool("dry-run", false, "only count what would go")
	list := fs.String("upload", "", "upload ids, comma-separated (see the upload record)")
	from := fs.String("from-address", "", "the uploads sent from this address")
	since := fs.String("since", "", "the uploads received at or after this time (RFC 3339 or Unix seconds)")
	until := fs.String("until", "", "the uploads received before this time (default: now)")
	names, ok := positional(fs, args, 1)
	if !ok || !wire.BoxUIDValid([]byte(names[0])) {
		return usage(e.stderr)
	}
	pick, pickOK := uploadPick(*list, *from, *since, *until, e.now())
	if !pickOK {
		return usage(e.stderr)
	}
	if !*yes && !*dry {
		return fail(e, "%v", errYes)
	}
	st, err := openAdmin(e)
	if err != nil {
		return fail(e, "%v", err)
	}
	defer func() { _ = st.Close() }()
	ids := pick.ids
	if ids == nil {
		if ids, err = st.UploadsMatching(names[0], pick.sel); err != nil {
			return fail(e, "%v", err)
		}
	}
	r, err := st.RemoveUploads(names[0], ids, *dry)
	if err != nil {
		return fail(e, "%v", err)
	}
	verb := "removed"
	if *dry {
		verb = "would remove"
	}
	_, _ = fmt.Fprintf(e.stdout, "uploads %v: %s %d speed tests, %d ping hours, %d events, %d reports, %d conflicting rows; %d waiting rows put into place\n",
		r.Uploads, verb, r.Rows[0], r.Rows[1], r.Rows[2], r.Rows[3], r.Conflicts, r.Restored)
	return exitOK
}

// runRowSwap exchanges a stored speed row or event with the oldest row that arrived under its
// id with other content (brief S-13 5.3, 9.4).
func runRowSwap(e env, args []string) int {
	fs := newFlags(e)
	yes := fs.Bool("yes", false, "do it")
	names, ok := positional(fs, args, 3)
	if !ok || !wire.BoxUIDValid([]byte(names[0])) || (names[1] != store.KindSpeedtest && names[1] != store.KindEvent) {
		return usage(e.stderr)
	}
	id, err := strconv.ParseInt(names[2], 10, 64)
	if err != nil || id < 0 {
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
	if err := st.SwapRow(names[0], names[1], id); err != nil {
		return fail(e, "%v", err)
	}
	_, _ = fmt.Fprintln(e.stdout, "swapped; the row stored before waits as a conflict")
	return exitOK
}

// pick is upload-remove's choice: listed ids, or a selection by address and receipt time.
type pick struct {
	ids []int64
	sel store.UploadSelect
}

// uploadPick reads either --upload or --from-address and/or --since [--until]; never both
// kinds, never neither.
func uploadPick(list, from, since, until string, now time.Time) (pick, bool) {
	bySel := from != "" || since != "" || until != ""
	if (list != "") == bySel {
		return pick{}, false
	}
	if list != "" {
		ids, ok := parseIDs(list)
		return pick{ids: ids}, ok
	}
	sel := store.UploadSelect{Until: now.UnixMilli() + 1}
	if from != "" {
		a, err := netip.ParseAddr(from)
		if err != nil || a.Zone() != "" {
			return pick{}, false
		}
		sel.Address = a.Unmap().String()
	}
	var ok bool
	if since != "" {
		if sel.Since, ok = parseWhen(since); !ok {
			return pick{}, false
		}
	}
	if until != "" {
		if since == "" {
			return pick{}, false
		}
		if sel.Until, ok = parseWhen(until); !ok {
			return pick{}, false
		}
	}
	return pick{sel: sel}, sel.Since < sel.Until
}

// parseWhen reads RFC 3339 or Unix seconds (after 2000, before 2200) as Unix milliseconds.
func parseWhen(s string) (int64, bool) {
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		s = strconv.FormatInt(t.Unix(), 10)
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n < 946684800 || n > 7258118400 {
		return 0, false
	}
	return n * 1000, true
}

// parseIDs reads 1 to 1000 positive ids, comma-separated.
func parseIDs(s string) ([]int64, bool) {
	parts := strings.Split(s, ",")
	if s == "" || len(parts) > 1000 {
		return nil, false
	}
	ids := make([]int64, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil || n <= 0 {
			return nil, false
		}
		ids = append(ids, n)
	}
	return ids, true
}

func runBoxDelete(e env, args []string) int {
	fs := newFlags(e)
	yes := fs.Bool("yes", false, "do it")
	noVacuum := fs.Bool("no-vacuum", false, "skip rebuilding the file (freed pages are still overwritten)")
	row := fs.Int64("row", 0, "the box table's row number, for a stored id outside the id rule")
	names, ok := upTo(fs, args, 1)
	if !ok || (*row > 0) == (len(names) == 1) || (len(names) == 1 && !wire.BoxUIDValid([]byte(names[0]))) {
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
	return deleteBox(e, st, names, *row, *noVacuum)
}

func deleteBox(e env, st *store.Store, names []string, row int64, noVacuum bool) int {
	uid := ""
	if len(names) == 1 {
		uid = names[0]
	} else if u, found, err := st.BoxUIDAtRow(row); err != nil || !found {
		return fail(e, "%v", store.ErrNoBox)
	} else {
		uid = u
	}
	n, err := st.DeleteBox(uid)
	if err != nil {
		return fail(e, "%v", err)
	}
	if err := deleteBoxLogs(e, uid); err != nil {
		return fail(e, "rows deleted, but the box's log lines were not: %v", err)
	}
	_, _ = fmt.Fprintf(e.stdout, "%d rows deleted\n", n)
	if noVacuum {
		_, _ = fmt.Fprintln(e.stdout, "freed pages are overwritten; the file keeps its size (--no-vacuum)")
		return exitOK
	}
	if err := st.Compact(); err != nil {
		return fail(e, "deleted, but the file could not be rebuilt now (the server is busy): run box-delete again later or restart the service; freed pages are already overwritten")
	}
	_, _ = fmt.Fprintln(e.stdout, "file rebuilt: the data is gone from it; older backups and import-* copies still hold it")
	return exitOK
}
