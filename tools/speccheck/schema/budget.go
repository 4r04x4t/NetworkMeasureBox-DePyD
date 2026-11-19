package schema

import (
	"fmt"
	"unicode/utf8"
)

// Bounds of the findings (review round 2, N1): a hostile file can hold millions of faults, each
// under a long member name, so the number kept and the text each keeps are bounded; the rest
// are counted, never silently dropped.
const (
	// MaxPerFileCode bounds the findings of one code in one file.
	MaxPerFileCode = 100
	// MaxPerCode bounds the findings of one code over the whole tree.
	MaxPerCode = 2000
	// MaxText bounds the bytes a finding keeps of its pointer and of its message.
	MaxText = 512
)

// Clip cuts s to about MaxText bytes on character boundaries, keeping its head and its tail (the
// end of a pointer tells two places apart), and says how long it was.
func Clip(s string) string {
	if len(s) <= MaxText {
		return s
	}
	head, tail := MaxText/2, len(s)-MaxText/2
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	for tail < len(s) && !utf8.RuneStart(s[tail]) {
		tail++
	}
	return fmt.Sprintf("%s...(%d bytes)...%s", s[:head], len(s), s[tail:])
}

// Collector keeps findings within the bounds: each clipped, at most MaxPerFileCode per file and
// code and MaxPerCode per code; Findings adds one counting finding for every file and code cut
// short, and one for the whole tree (File "") once a code reaches MaxPerCode.
type Collector struct {
	out     []Finding
	perFile map[[2]string]int
	perCode map[string]int
	more    map[[2]string]int
	order   [][2]string
}

// NewCollector returns an empty collector.
func NewCollector() *Collector {
	return &Collector{perFile: map[[2]string]int{}, perCode: map[string]int{}, more: map[[2]string]int{}}
}

// Full reports whether a finding of code in file would be counted only (the caller may skip
// building it).
func (c *Collector) Full(code, file string) bool {
	return c.perFile[[2]string{file, code}] >= MaxPerFileCode || c.perCode[code] >= MaxPerCode
}

// Add keeps f, clipped, or counts it when its bounds are reached.
// A counting finding of another collector (More > 0) is merged into this one's count.
func (c *Collector) Add(f Finding) {
	key := [2]string{f.File, f.Code}
	if c.perCode[f.Code] >= MaxPerCode {
		key[0] = "" // past the tree bound, one count for the whole tree
	}
	if f.More > 0 || c.Full(f.Code, f.File) {
		if c.more[key] == 0 {
			c.order = append(c.order, key)
		}
		c.more[key] += max(f.More, 1)
		return
	}
	c.perFile[key]++
	c.perCode[f.Code]++
	f.Pointer, f.Msg = Clip(f.Pointer), Clip(f.Msg)
	c.out = append(c.out, f)
}

// AddAll adds every finding of fs.
func (c *Collector) AddAll(fs []Finding) {
	for _, f := range fs {
		c.Add(f)
	}
}

// Len is the number of findings kept.
func (c *Collector) Len() int { return len(c.out) }

// Findings returns the kept findings and one counting finding per group cut short.
func (c *Collector) Findings() []Finding {
	out := c.out
	for _, key := range c.order {
		where := "of this code"
		if key[0] == "" {
			where = "of this code in the tree"
		}
		out = append(out, Finding{Code: key[1], File: key[0], More: c.more[key],
			Msg: fmt.Sprintf("and %d more findings %s (at most %d per file, %d per tree are listed)", c.more[key], where, MaxPerFileCode, MaxPerCode)})
	}
	return out
}
