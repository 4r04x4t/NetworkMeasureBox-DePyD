//go:build !router

package main

import (
	"testing"
	"time"
)

func TestParseVersion(t *testing.T) {
	in, err := parseVersion([]byte("version: (devel)\nrevision: 0123456789abcdef0123456789abcdef01234567\ncommit-time: 2026-12-04T09:00:00Z\nmodified: false\n"))
	if err != nil || in.Commit != "0123456789abcdef0123456789abcdef01234567" || !in.Time.Equal(time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("%+v %v", in, err)
	}
	if _, err := parseVersion([]byte("revision: not recorded\n")); err == nil {
		t.Fatal("no commit time taken")
	}
}

func TestExecPath(t *testing.T) {
	for out, want := range map[string]string{
		"{ path=/usr/bin/nmbd ; argv[]=/usr/bin/nmbd --daemon ; ignore_errors=no ; start_time=[n/a] }":               "/usr/bin/nmbd",
		"{ path=/usr/local/bin/nmbd ; argv[]=/usr/local/bin/nmbd --daemon ; ignore_errors=no ; start_time=[n/a] }\n": "/usr/local/bin/nmbd",
		"{ path=/tmp/nmbd ; argv[]=/tmp/nmbd --daemon }":                                                             "",
		"{ path=/usr/bin/nmbd2 ; argv[]=/usr/bin/nmbd2 }":                                                            "",
		"": "",
	} {
		if got := execPath([]byte(out)); got != want {
			t.Errorf("%q: %q, want %q", out, got, want)
		}
	}
}
