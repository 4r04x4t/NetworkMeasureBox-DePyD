// Package mask writes settings text with every secret and personal value replaced by the mark
// (F-04a 3.7.3; brief C-01 3.3, 5.1): Mask and BootCopyText use the reader's own tokenizer and the
// class column of keys.json; PythonMask reproduces Python's mask_secrets (config.py@ad3758c:87-105)
// for the no-record edited test of 3.8.2 and the bridge switch (O-F04-171). The package is pure.
package mask

import (
	"strings"
	"sync"

	"nmb/internal/config/ini"
	"nmb/internal/config/schema"
)

// Mark keeps the current value when the text is read back (F-04a 3.6).
const Mark = "__KEEP_CURRENT__"

var (
	tableOnce sync.Once
	table     *schema.Table
)

func keys() *schema.Table {
	tableOnce.Do(func() { table = schema.Load() })
	return table
}

// Plain reports whether section.key is a known key of class plain. Unknown keys count as secret
// (F-04a 3.7.3).
func Plain(section, key string) bool {
	k, ok := keys().Lookup(section + "." + key)
	return ok && k.Class == schema.ClassPlain
}

// Mask returns every header and key line of text, in its order, as "[section]" and
// "key = value", each ending with LF. A key that is not a known plain key and has a non-empty
// value, and every multi-line value, is written as the mark. Comments, ignored lines and
// continuation lines are never copied (F-04a 3.7.3; KF-0005, KF-0085, REQ-RM-1124).
func Mask(text []byte) []byte {
	var b strings.Builder
	entries := ini.Parse(text).Entries()
	for i, e := range entries {
		switch e.Kind {
		case ini.KindHeader:
			b.WriteString("[" + e.Section + "]\n")
		case ini.KindOption:
			b.WriteString(e.Key + " = " + maskedValue(e, continued(entries, i)) + "\n")
		}
	}
	return []byte(b.String())
}

// maskedValue is the value written for one key line.
func maskedValue(e ini.Entry, multiline bool) string {
	switch {
	case multiline:
		return Mark
	case e.Value == "" || Plain(e.Section, e.Key):
		return e.Value
	default:
		return Mark
	}
}

// continued reports whether the option at i has continuation lines (comments may come between).
func continued(entries []ini.Entry, i int) bool {
	for _, e := range entries[i+1:] {
		switch e.Kind {
		case ini.KindComment:
			continue
		case ini.KindContinuation:
			return true
		}
		return false
	}
	return false
}

// BootCopyText is the boot-partition copy of text (F-04a 3.7 point 3): the header lines, already
// in the box's language (translation keys HeaderKeys, C-06), each as a comment, then Mask(text).
func BootCopyText(text []byte, header []string) []byte {
	var b strings.Builder
	for _, h := range header {
		for _, ln := range strings.Split(strings.ReplaceAll(h, "\r", "\n"), "\n") {
			b.WriteString(strings.TrimRight("# "+ln, " ") + "\n")
		}
	}
	b.Write(Mask(text))
	return []byte(b.String())
}

// HeaderKeys are the translation keys of the copy's header (F-04f 4.2.2).
var HeaderKeys = []string{"config.bootcopy.header.1", "config.bootcopy.header.2", "config.bootcopy.header.3"}
