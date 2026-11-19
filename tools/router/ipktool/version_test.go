package main

import (
	"regexp"
	"strings"
	"testing"
	"time"
)

// The shape that makes opkg (Debian order: '~' before everything, digit runs as numbers) order
// two builds by commit time: the same prefix, then 14 digits of UTC time of fixed width, so a
// later time is a larger number. The image's own opkg checks the same pairs under qemu-mips in
// build.sh step router:version.
var orderedRE = regexp.MustCompile(`^0\.0\.0~([0-9]{14})\.g[0-9a-f]{12}$`)

// timePart is the 14-digit time of a version, or "" when the version has not the ordered shape.
func timePart(v string) string {
	m := orderedRE.FindStringSubmatch(v)
	if m == nil {
		return ""
	}
	return m[1]
}

// RT-1043a3 A3-R19 (S3): the version is 0.0.0~<UTC time>.g<hash>; a later commit has a larger
// time part, the same time with another hash differs, and every build is a pre-release of 0.0.0
// ('~'), so the release 0.1.0 is newer than all of them.
func TestBuildVersionOrders(t *testing.T) {
	t0 := time.Date(2026, 11, 19, 8, 30, 0, 0, time.FixedZone("CET", 3600))
	early, err := buildVersion(t0, "6c21c6fc4bc7")
	if err != nil {
		t.Fatal(err)
	}
	if early != "0.0.0~20261119073000.g6c21c6fc4bc7" {
		t.Fatalf("version %q", early)
	}
	late, _ := buildVersion(t0.Add(time.Second), "000000000000")
	other, _ := buildVersion(t0, "fffffffffff0")
	te, tl := timePart(early), timePart(late)
	if te == "" || tl == "" || timePart(other) == "" || te >= tl {
		t.Errorf("%s does not order before %s", early, late)
	}
	if early == other {
		t.Errorf("%s equals %s", early, other)
	}
	if !strings.HasPrefix(late, "0.0.0~") {
		t.Errorf("%s is not a pre-release of 0.0.0", late)
	}
	for _, h := range []string{"6C21C6FC4BC7", "6c21c6f", "6c21c6fc4bc7a", "zzzzzzzzzzzz"} {
		if _, err := buildVersion(t0, h); err == nil {
			t.Errorf("hash %q accepted", h)
		}
	}
	if _, err := buildVersion(time.Unix(-1, 0), "6c21c6fc4bc7"); err == nil {
		t.Error("time before 1970 accepted")
	}
}

func TestVersionCLI(t *testing.T) {
	var out, errb strings.Builder
	if rc := run([]string{"version", "-time", "0", "-hash", "abcdef012345"}, &out, &errb); rc != exitOK || out.String() != "0.0.0~19700101000000.gabcdef012345\n" {
		t.Fatalf("rc %d out %q err %q", rc, out.String(), errb.String())
	}
	if rc := run([]string{"version", "-hash", "abcdef012345"}, &out, &errb); rc != exitUsage {
		t.Fatalf("missing -time: rc %d", rc)
	}
}
