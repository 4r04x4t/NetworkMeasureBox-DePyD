package routerd

import (
	"bytes"
	"fmt"
)

// The text of a recovered panic value (second check of RT-1043b1, finding 3). The scrubber
// takes memory in proportion to its input (measured: about 17 bytes for each byte of a 1 MiB
// text), and a panic can carry any value, so the whole text must not be scrubbed on a router
// with 32 MiB under a 5 MiB limit.
//
// What is read of the text is its first panicScanBytes. A text cut there may end inside a
// secret, whose first half no longer has the shape the scrubber knows. So the cut text is
// scrubbed, and then everything after the last line feed of the result is thrown away: the
// scrubber finds every secret within one line (internal/redact scans line by line; only a
// key block runs over lines, and a block without its end withholds the rest), so nothing
// before the last line feed can depend on what the cut removed, and the line the cut ended
// in, which holds whatever touched the cut, is gone whole. A long text of one line therefore
// gives no text at all, only the fixed words below and its length (values.text_bytes).
//
// Memory: what this path takes itself is bounded by panicScanBytes (the copy, and the
// scrubber's working memory for that much text), whatever the value is. What the value's own
// Error or String method allocates to make its text is the value's, and cannot be bounded here.

// Fixed texts of the panic line; none carries anything of the value.
const (
	panicTextWithheld = "panic text withheld: its first line is longer than the bound"
	panicTextBroken   = "panic text withheld: the value's own text method panicked"
)

// panicText is the scrubbed text of a panic value, and the length of the unscrubbed text.
func (l *logger) panicText(v any) (text string, total int) {
	raw := rawPanicText(v)
	if len(raw) <= panicScanBytes {
		return l.scrubText(raw), len(raw)
	}
	out := l.scrub.Scrub(nil, []byte(raw[:panicScanBytes]))
	end := bytes.LastIndexByte(out, '\n')
	if end <= 0 {
		return panicTextWithheld, len(raw)
	}
	return string(out[:end]), len(raw)
}

// rawPanicText is the value's text without a copy of it: a string as it is, an error or a
// Stringer by its method, a number or a truth value printed, and of anything else only the
// type. fmt.Sprint is not used on values of unknown size: it formats the whole value into
// memory before a bound could be applied.
func rawPanicText(v any) (text string) {
	defer func() {
		if recover() != nil {
			text = panicTextBroken
		}
	}()
	switch x := v.(type) {
	case nil:
		return "nil"
	case string:
		return x
	case error:
		return x.Error()
	case fmt.Stringer:
		return x.String()
	case bool, int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, uintptr, float32, float64:
		return fmt.Sprint(x)
	}
	return fmt.Sprintf("panic value of type %T", v)
}
