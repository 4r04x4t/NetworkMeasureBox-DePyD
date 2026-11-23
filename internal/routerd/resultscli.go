package routerd

import (
	"context"
	"encoding/json"
	"io"
	"strconv"
	"unicode/utf8"

	"nmb/internal/clock"
	"nmb/internal/ipc"
	"nmb/internal/sandbox"
	"nmb/internal/speedstore"
)

// The client behind "nmbd --results" (package SPD-1, brief SPD-1 R19): it asks the daemon for its
// speed test rows page by page (speed.results) and prints each row as one JSON line, oldest
// first. It trusts the answer as little as --status does: the folder and the socket are checked
// the same way, every row is decoded into the row type (unknown members refused) and printed
// with every character outside printable ASCII escaped, the ids must grow, and the pages are
// bounded, so a daemon that was taken over can neither loop the client nor write an escape
// sequence into root's terminal.

// maxResultPages bounds the pages one run asks for (the stick's ring holds at most 1 MiB).
const maxResultPages = 4096

// Codes of the client's stderr line.
const (
	codeResultsUnreachable = "results_unreachable"
	codeResultsBadAnswer   = "results_bad_answer"
)

// ResultsDeps is everything the results client uses.
type ResultsDeps struct {
	Clock  clock.Clock
	Folder Folder
	Out    io.Writer
	Stderr io.Writer
}

// Results is "nmbd --results": the proof first, as Status. ExitOK when every row was printed
// (also none), ExitFailure when the daemon could not be asked or answered badly.
func Results(p sandbox.Proof, d ResultsDeps) int {
	if err := p.Check(); err != nil {
		return RefuseStart(d.Clock, d.Stderr, err)
	}
	return resultsBody(d)
}

func resultsBody(d ResultsDeps) (code int) {
	defer func() {
		if recover() != nil {
			panicCode(d.Clock, d.Stderr)
			code = ExitPanic
		}
	}()
	if d.Out == nil {
		refuse(d.Clock, d.Stderr, nil, codeBadDeps, "missing dependency")
		return ExitFailure
	}
	if d.Clock == nil {
		d.Clock = clock.New(nil, nil)
	}
	dir, err := d.Folder.handles()
	if err != nil {
		refuse(d.Clock, d.Stderr, nil, codeRunDirRefused, refusalDetail(err))
		return ExitFailure
	}
	defer func() { _ = dir.Close() }()
	ctx := context.Background()
	cl, err := ipc.Dial(ctx, d.Clock, ipc.ComponentTarget(dir, d.Folder.Rule.UID), []ipc.Spec{{Name: speedstore.VerbResults}})
	if err != nil {
		refuse(d.Clock, d.Stderr, nil, codeResultsUnreachable, dialCodes(err))
		return ExitFailure
	}
	defer func() { _ = cl.Close() }()
	if why := printPages(ctx, cl, d.Out); why != "" {
		refuse(d.Clock, d.Stderr, nil, why, "")
		return ExitFailure
	}
	return ExitOK
}

// printPages asks page after page and prints the rows; it returns a code when it had to stop.
func printPages(ctx context.Context, cl *ipc.Client, out io.Writer) string {
	after := int64(0)
	for range maxResultPages {
		var p speedstore.Page
		err := cl.Call(ctx, speedstore.VerbResults, speedstore.Args{AfterID: after, Limit: speedstore.MaxPageRows}, &p)
		if err != nil {
			return codeResultsUnreachable + ": " + dialCodes(err)
		}
		for _, row := range p.Rows {
			if row.ID <= after {
				return codeResultsBadAnswer
			}
			after = row.ID
			line, err := json.Marshal(row)
			if err != nil {
				return codeResultsBadAnswer
			}
			if _, err := out.Write(append(asciiJSON(line), '\n')); err != nil {
				return codeOutputFailed
			}
		}
		if !p.More || len(p.Rows) == 0 {
			return ""
		}
	}
	return codeResultsBadAnswer
}

// asciiJSON escapes every byte of a JSON text outside printable ASCII: a rune in a string as
// \uXXXX (a surrogate pair above U+FFFF), so that the line is printable ASCII and means the same.
// encoding/json has already escaped the C0 controls, and a raw byte >= 0x80 only occurs inside
// strings.
func asciiJSON(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		b = b[n:]
		switch {
		case r >= 0x20 && r < 0x7f:
			out = append(out, byte(r))
		case r > 0xffff:
			r -= 0x10000
			out = appendU(appendU(out, 0xd800+(r>>10)), 0xdc00+(r&0x3ff))
		default:
			out = appendU(out, r)
		}
	}
	return out
}

func appendU(out []byte, r rune) []byte {
	h := strconv.FormatInt(int64(r), 16)
	for len(h) < 4 {
		h = "0" + h
	}
	return append(append(out, '\\', 'u'), h...)
}
