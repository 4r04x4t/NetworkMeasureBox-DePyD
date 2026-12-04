// Command ouigen turns the IEEE MA-L public listing (oui.txt, http://standards-oui.ieee.org/oui.txt)
// into the compact table internal/landev/oui.txt.gz: one "HHHHHH<TAB>Vendor" line per assignment,
// sorted, the name cleaned to printable ASCII and at most 48 bytes. Run it by hand when the table
// is refreshed: go run ./tools/ouigen -in oui.txt -out internal/landev/oui.txt.gz
package main

import (
	"bufio"
	"compress/gzip"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
)

const maxName = 48

func main() {
	in := flag.String("in", "", "the IEEE oui.txt")
	out := flag.String("out", "", "the compressed table to write")
	flag.Parse()
	if err := run(*in, *out); err != nil {
		fmt.Fprintln(os.Stderr, "ouigen:", err)
		os.Exit(1)
	}
}

func run(in, out string) error {
	f, err := os.Open(in) // #nosec G304 -- a path given by the developer
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	seen := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		hex, name, ok := strings.Cut(sc.Text(), "(base 16)")
		hex = strings.TrimSpace(hex)
		if !ok || len(hex) != 6 {
			continue
		}
		if n := clean(name); n != "" {
			seen[strings.ToUpper(hex)] = n
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	o, err := os.Create(out) // #nosec G304 -- a path given by the developer
	if err != nil {
		return err
	}
	z, _ := gzip.NewWriterLevel(o, gzip.BestCompression)
	w := bufio.NewWriter(z)
	for _, k := range keys {
		_, _ = fmt.Fprintf(w, "%s\t%s\n", k, seen[k])
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if err := z.Close(); err != nil {
		return err
	}
	return o.Close()
}

// clean keeps printable ASCII, folds runs of space, clips to maxName bytes.
func clean(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if r < 0x20 || r > 0x7e {
			r = ' '
		}
		b.WriteRune(r)
	}
	n := strings.Join(strings.Fields(b.String()), " ")
	if len(n) > maxName {
		n = strings.TrimSpace(n[:maxName])
	}
	return n
}
