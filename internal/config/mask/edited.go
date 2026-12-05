package mask

import (
	"crypto/sha256"
	"crypto/subtle"
	"strings"
)

// DriveBody is Python's _drive_body (config.py@ad3758c:114-116): the lines that are not blank
// and do not start with "#" after leading whitespace, each with trailing whitespace removed.
func DriveBody(text string) string {
	var out []string
	for _, ln := range pySplitLines(text) {
		if pyStrip(ln) == "" || strings.HasPrefix(strings.TrimLeftFunc(ln, pyIsSpace), "#") {
			continue
		}
		out = append(out, strings.TrimRightFunc(ln, pyIsSpace))
	}
	return strings.Join(out, "\n")
}

// EditedByRecord is the edited test with a record (F-04a 3.8.2, 3.7 point 4): the copy's
// SHA-256 differs from the one the box recorded when it last wrote the copy.
func EditedByRecord(copyText []byte, recorded [sha256.Size]byte) bool {
	sum := sha256.Sum256(copyText)
	return subtle.ConstantTimeCompare(sum[:], recorded[:]) != 1
}

// EditedWithoutRecord is the edited test without a record (F-04a 3.8.2; the first native start
// on a box that ran Python): the copy's setting lines differ from those of the current file
// masked by the native rule and from those masked by Python's rule, so a copy Python wrote is
// never taken for a person's edit (F-04b 3.15 point 9).
func EditedWithoutRecord(copyText, current []byte) bool {
	body := DriveBody(string(copyText))
	return body != DriveBody(string(Mask(current))) && body != DriveBody(PythonMask(string(current)))
}
