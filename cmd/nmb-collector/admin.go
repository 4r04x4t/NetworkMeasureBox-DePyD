//go:build !router

package main

import (
	"errors"
	"flag"
	"fmt"
	"strconv"
	"strings"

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
	names, ok := positional(fs, args, 1)
	ids, idsOK := parseIDs(*list)
	if !ok || !idsOK || !wire.BoxUIDValid([]byte(names[0])) {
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
	r, err := st.RemoveUploads(names[0], ids, *dry)
	if err != nil {
		return fail(e, "%v", err)
	}
	verb := "removed"
	if *dry {
		verb = "would remove"
	}
	_, _ = fmt.Fprintf(e.stdout, "uploads %v: %s %d speed tests, %d ping hours, %d events, %d reports\n",
		r.Uploads, verb, r.Rows[0], r.Rows[1], r.Rows[2], r.Rows[3])
	return exitOK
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
