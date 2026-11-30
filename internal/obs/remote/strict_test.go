package remote

import (
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"
)

// A strict reader of what this package sends, written from the grammars of RFC 5424 section 6
// and RFC 6587 3.4.1 (RFC 5425 4.3), not from the encoder: the fuzz targets check the encoder's
// output against it (brief C-03 6.2: "encoder output parses with a strict reader").

// parsed is one SYSLOG-MSG split into its parts.
type parsed struct {
	pri                              int
	ts, host, app, procID, msgID, sd string
	msg                              []byte
	hasBOM                           bool
}

var (
	errGrammar = errors.New("not RFC 5424")
	// TIMESTAMP = FULL-DATE "T" FULL-TIME; TIME-SECFRAC "." 1*6DIGIT; TIME-OFFSET "Z" / +-hh:mm.
	stampGrammar = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(\.[0-9]{1,6})?(Z|[+-][0-9]{2}:[0-9]{2})$`)
)

// headerField is NILVALUE or 1*n PRINTUSASCII (33-126).
func headerField(s []byte, n int) bool {
	if len(s) == 0 || len(s) > n {
		return false
	}
	for _, c := range s {
		if c < 33 || c > 126 {
			return false
		}
	}
	return true
}

// priOK: "<" PRIVAL ">" VERSION with PRIVAL 1*3DIGIT in 0..191 (no leading zero) and VERSION 1.
func priOK(f []byte) (int, bool) {
	if len(f) < 5 || f[0] != '<' || !bytes.HasSuffix(f, []byte(">1")) {
		return 0, false
	}
	digits := f[1 : len(f)-2]
	if len(digits) < 1 || len(digits) > 3 || len(digits) > 1 && digits[0] == '0' {
		return 0, false
	}
	n, err := strconv.Atoi(string(digits))
	if err != nil || n < 0 || n > 191 || strconv.Itoa(n) != string(digits) {
		return 0, false
	}
	return n, true
}

func stampOK(s []byte) bool {
	if string(s) == nilValue {
		return true
	}
	if !stampGrammar.Match(s) {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, string(s))
	return err == nil
}

// parse5424 reads HEADER SP STRUCTURED-DATA [SP MSG]. This package writes no SD-ELEMENT, so
// STRUCTURED-DATA must be the NILVALUE; MSG after a BOM must be UTF-8 (MSG-UTF8).
func parse5424(m []byte) (parsed, error) {
	f := bytes.SplitN(m, []byte(" "), 8)
	if len(f) < 7 {
		return parsed{}, errGrammar
	}
	var p parsed
	var ok bool
	if p.pri, ok = priOK(f[0]); !ok || !stampOK(f[1]) {
		return parsed{}, errGrammar
	}
	limits := []int{hostMax, appMax, 128, msgIDMax}
	for i, n := range limits {
		if !headerField(f[2+i], n) {
			return parsed{}, errGrammar
		}
	}
	p.ts, p.host, p.app, p.procID, p.msgID, p.sd = string(f[1]), string(f[2]), string(f[3]), string(f[4]), string(f[5]), string(f[6])
	if p.sd != nilValue {
		return parsed{}, errGrammar
	}
	if len(f) == 8 {
		p.msg = f[7]
		if rest, found := bytes.CutPrefix(p.msg, []byte(bom)); found {
			p.msg, p.hasBOM = rest, true
			if !utf8.Valid(rest) {
				return parsed{}, errGrammar
			}
		}
	}
	return p, nil
}

// readFrames reads SYSLOG-FRAME = MSG-LEN SP SYSLOG-MSG, MSG-LEN = NONZERO-DIGIT *DIGIT, back to
// back, to the end of the stream.
func readFrames(stream []byte) ([][]byte, error) {
	var out [][]byte
	for len(stream) > 0 {
		sp := bytes.IndexByte(stream, ' ')
		if sp < 1 || sp > 9 || stream[0] < '1' || stream[0] > '9' {
			return out, errors.New("bad MSG-LEN")
		}
		n, err := strconv.Atoi(string(stream[:sp]))
		if err != nil || n < 1 || strconv.Itoa(n) != string(stream[:sp]) || len(stream)-sp-1 < n {
			return out, errors.New("bad MSG-LEN")
		}
		out = append(out, stream[sp+1:sp+1+n])
		stream = stream[sp+1+n:]
	}
	return out, nil
}
