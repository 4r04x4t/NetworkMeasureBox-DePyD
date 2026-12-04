//go:build !router

package main

import (
	"bytes"
	"strings"
	"testing"

	"nmb/internal/fulld"
	"nmb/internal/sandbox"
)

func TestConfigArgs(t *testing.T) {
	for _, c := range []struct {
		args []string
		op   fulld.ConfigOp
		arg  string
		bad  bool
	}{
		{[]string{"--config-list"}, fulld.ConfigList, "", false},
		{[]string{"--config-list", "iperf"}, fulld.ConfigList, "iperf", false},
		{[]string{"--config-get", "iperf.duration"}, fulld.ConfigGet, "iperf.duration", false},
		{[]string{"--config-set=iperf.duration=20"}, fulld.ConfigSet, "iperf.duration=20", false},
		{[]string{"--config-set", "a=b", "--status"}, 0, "", true},
		{[]string{"--config-list", "a", "b"}, 0, "", true},
		{[]string{"--config-get", "a", "--config-list"}, 0, "", true},
		{[]string{"--config-get="}, 0, "", true},
	} {
		op, arg, err := parseConfig(c.args)
		if (err != nil) != c.bad || (!c.bad && (op != c.op || arg != c.arg)) {
			t.Errorf("%v: %v %q %v", c.args, op, arg, err)
		}
	}
	if namesConfig([]string{"--status"}) || !namesConfig([]string{"-config-list"}) || namesConfig([]string{"config-list"}) {
		t.Fatal("namesConfig")
	}
}

// A usage error never repeats --config-set's value; without the filter nothing runs.
func TestConfigNoEcho(t *testing.T) {
	var out, errOut bytes.Buffer
	code, ok := configEntry(sandbox.Outcome{}, []string{"--config-set", "telegram.token=SECRETVALUE", "--json"}, &out, &errOut)
	if !ok || code != exitUsage || strings.Contains(errOut.String(), "SECRETVALUE") {
		t.Fatalf("%d %q", code, errOut.String())
	}
	out.Reset()
	errOut.Reset()
	code, ok = configEntry(sandbox.Outcome{}, []string{"--config-list"}, &out, &errOut)
	if !ok || code != exitFailure || out.Len() != 0 {
		t.Fatalf("without the filter: %d %q", code, out.String())
	}
}

func TestParseUpdate(t *testing.T) {
	for args, ok := range map[string]bool{"--update-check": true, "--update-apply": true, "--update-apply --yes": true,
		"--update-check --yes": false, "--update-apply --yes x": false, "--update-apply --json": false} {
		_, _, err := parseUpdate(strings.Fields(args))
		if (err == nil) != ok {
			t.Errorf("%q: %v", args, err)
		}
	}
}
