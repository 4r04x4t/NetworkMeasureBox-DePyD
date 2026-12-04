//go:build !router

package main

import (
	"io"
	"strings"
	"testing"
)

func FuzzParseIDs(f *testing.F) {
	f.Add("1,2,3")
	f.Add("-1,,9223372036854775808")
	f.Fuzz(func(t *testing.T, s string) {
		ids, ok := parseIDs(s)
		if !ok {
			return
		}
		if len(ids) == 0 || len(ids) > 1000 {
			t.Fatalf("%d ids taken", len(ids))
		}
		for _, id := range ids {
			if id <= 0 {
				t.Fatalf("id %d taken", id)
			}
		}
	})
}

func FuzzPositional(f *testing.F) {
	f.Add("nmb-abcd-efgh-jkmn shop-1 --yes", 2)
	f.Add("--yes -- a b c", 1)
	f.Fuzz(func(t *testing.T, line string, n int) {
		n = n & 3
		fs := newFlags(env{stderr: io.Discard})
		_ = fs.Bool("yes", false, "")
		names, ok := positional(fs, strings.Fields(line), n)
		if ok && len(names) != n {
			t.Fatalf("%d names for %d", len(names), n)
		}
	})
}
