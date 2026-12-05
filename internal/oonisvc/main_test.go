//go:build !router

package oonisvc

import (
	"os"
	"strings"
	"testing"

	"nmb/internal/ooni"
	"nmb/internal/testbed/host"
)

// TestMain is also the fake miniooni of TestRunThroughFD: started (through its open file) with
// miniooni's arguments, it writes one measurement line to -o and its argument list beside it,
// and exits 0, or 3 for the experiment "signal".
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "--yes" {
		os.Exit(fakeMiniooni(os.Args[1:]))
	}
	host.Main(m)
}

const fakeLine = `{"test_name":"%s","input":null,"measurement_start_time":"2026-12-04 10:00:00","probe_asn":"AS64500","probe_cc":"ZZ","test_keys":{"blocking":"dns","telegram_tcp_blocking":true}}` + "\n"

func fakeMiniooni(args []string) int {
	out, exp := "", ""
	for i, a := range args {
		if a == "-o" && i+1 < len(args) {
			out = args[i+1]
		}
		if ooni.KnownExperiment(a) {
			exp = a
		}
	}
	if out == "" || exp == "" {
		return 2
	}
	_ = os.WriteFile(out+".args", []byte(strings.Join(args, " ")), 0o600)                             // #nosec G703 -- a path inside the test's temp folder
	if err := os.WriteFile(out, []byte(strings.Replace(fakeLine, "%s", exp, 1)), 0o600); err != nil { // #nosec G703 -- a path inside the test's temp folder
		return 2
	}
	if exp == "signal" {
		return 3
	}
	return 0
}
