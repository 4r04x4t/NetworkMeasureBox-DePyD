//go:build !router

package fulld

import (
	"errors"
	"fmt"
	"io"
	"os"

	"nmb/internal/report/sign"
)

// nmbd --verify-report FILE [SIG] (brief R-03 4.13, B4): checks a dossier or CSV file the box
// signed, with the signature inside the file or in a separate file. It needs no privilege and
// reads nothing but the files named; it prints the key's fingerprint, which the reader compares
// with the one the box shows.

// maxVerifyBytes bounds a file read for the check (a 120-day dossier is about 60 MiB).
const maxVerifyBytes = 256 << 20

// Exit codes of the check (cmd/nmbd's).
const (
	verifyGood  = 0
	verifyBad   = 1
	verifyUsage = 2
)

// VerifyReport checks args (FILE, or FILE SIG) and writes one line of outcome.
func VerifyReport(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 || len(args) > 2 || args[0] == "" {
		_, _ = fmt.Fprintln(stderr, "nmbd: --verify-report takes FILE and, for a separate signature, SIG")
		return verifyUsage
	}
	file, err := readReportFile(args[0])
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "nmbd: --verify-report: %v\n", err)
		return verifyBad
	}
	var sig []byte
	if len(args) == 2 {
		if sig, err = readReportFile(args[1]); err != nil {
			_, _ = fmt.Fprintf(stderr, "nmbd: --verify-report: %v\n", err)
			return verifyBad
		}
	}
	res, err := sign.Verify(file, sig)
	if err != nil {
		_, _ = fmt.Fprintf(stdout, "BAD: %v\n", err)
		return verifyBad
	}
	_, _ = fmt.Fprintf(stdout, "GOOD: signed with key %s; compare it with the key your box shows.\n", res.Fingerprint)
	return verifyGood
}

// readReportFile reads a regular file of at most maxVerifyBytes.
func readReportFile(path string) ([]byte, error) {
	f, err := os.Open(path) // #nosec G304 -- the caller's own file, read as the caller
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxVerifyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxVerifyBytes {
		return nil, errors.New("file larger than 256 MiB")
	}
	return b, nil
}
