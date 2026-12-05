package routerd

import (
	"encoding/json"
	"strings"
	"testing"

	"nmb/internal/redact"
)

// needleScrubber is a scrubber of profile log that also knows one registered secret.
func needleScrubber(t testing.TB, needle string) *redact.Scrubber {
	t.Helper()
	scrub, err := redact.BuildScrubber(redact.ProfileLog, redact.Needles{{Key: "run", Value: needle, Kind: redact.KindSecret}})
	if err != nil {
		t.Fatal(err)
	}
	return scrub
}

// hostileNeedle is a registered secret a hostile daemon sends back.
const hostileNeedle = "s3cr3t-registered-value"

// hostileDetails is the details object of a daemon that was taken over: escape sequences (ESC,
// the C1 CSI, DEL), line feeds that would forge a second "daemon: ok" line, a registered
// secret, a password, a token, a value of 10 KiB, nested values, a fraction, names that are no
// member names, text outside ASCII with a right-to-left override, and a thousand members more.
// (A name given twice or a number outside JSON's whole numbers makes the whole answer invalid
// in the strict decoder, before anything is printed: FuzzStatusAnswer.)
func hostileDetails() string {
	details := `{"profile":"router\u001b[2J\u001b]0;owned\u0007","note":"x\ndaemon: ok\nreason: none","csi":"a\u009b31mb\u007fc",` +
		`"password":"correct-horse-battery","key":"` + hostileNeedle + `","token":"` + tokenShape() + `","long":"` + strings.Repeat("A", 10000) + `",` +
		`"nested":{"a":{"b":[1,2,3]}},"list":[1,2],"float":1.5,"Bad Name":1,"x.y":2,` +
		`"pid":7,"ok":true,"neg":-5,"utf8":"Z\u00fcrich \u2603 \u202Egnp.exe"`
	for i := 0; i < 1000; i++ {
		details += `,"m` + itoa(i) + strings.Repeat("x", i%20) + `":1`
	}
	return details + `}`
}

// B-R24 (Quality Bar 7; brief section 7): the answer of a daemon that was taken over cannot
// harm root's terminal. All of hostileDetails ends as bounded printable ASCII in both forms:
// no control byte but the line ends, no secret, no forged line, at most maxDetailMembers members, each
// value at most 128 bytes, what was left out counted. Planted: the replacement of what is not
// printable removed; the scrubber removed; the bound removed.
func TestStatusHostileAnswer(t *testing.T) {
	b := newBed(t)
	b.scrub = needleScrubber(t, hostileNeedle)
	b.serveFake(func() json.RawMessage {
		rec := string(b.goodRecord(func(rec map[string]any) { rec["details"] = map[string]any{} }))
		return json.RawMessage(strings.Replace(rec, `"details":{}`, `"details":`+hostileDetails(), 1))
	})
	code, plain, errOut := b.ask(false)
	if code != ExitOK || errOut != "" {
		t.Fatalf("exit %d, stderr %q, stdout %q", code, errOut, plain)
	}
	_, asJSON, _ := b.ask(true)
	checkHostileBytes(t, "plain", plain)
	checkHostileBytes(t, "json", asJSON)
	checkHostilePlain(t, plain)
	var a answer
	if err := json.Unmarshal([]byte(asJSON), &a); err != nil || !a.Known || len(a.details()) != maxDetailMembers || float64(len(a.details()))+a.DetailsDropped < 1000 || len(asJSON) > 32<<10 {
		t.Fatalf("the JSON answer of %d bytes: %v, %d members, %v dropped", len(asJSON), err, len(a.details()), a.DetailsDropped)
	}
}

// checkHostileBytes: no secret, nothing but printable ASCII and line ends, no long value.
func checkHostileBytes(t *testing.T, name, out string) {
	t.Helper()
	for _, secret := range []string{hostileNeedle, "correct-horse-battery", tokenShape(), "ghp_"} {
		if strings.Contains(out, secret) {
			t.Errorf("%s: the secret %q is in the answer", name, secret)
		}
	}
	for i := 0; i < len(out); i++ {
		if c := out[i]; c != '\n' && (c < 0x20 || c > 0x7e) {
			t.Fatalf("%s: byte %#x at %d of the answer", name, c, i)
		}
	}
	if strings.Contains(out, strings.Repeat("A", 129)) {
		t.Errorf("%s: a value longer than 128 bytes", name)
	}
}

// checkHostilePlain: one daemon line, no forged line, maxDetailMembers members and the count of the rest,
// every line within its bound, the values as they are cleaned, the unprintable ones gone.
func checkHostilePlain(t *testing.T, plain string) {
	t.Helper()
	lines := strings.Split(strings.TrimSuffix(plain, "\n"), "\n")
	if lines[0] != "daemon: ok" || strings.Count(plain, "\ndaemon:") != 0 || strings.Count(plain, "\nreason:") != 0 {
		t.Errorf("a forged line: %q", lines[:6])
	}
	// daemon, age_ms, errors, last_restart, the members, details_dropped
	if len(lines) != 4+maxDetailMembers+1 || !strings.HasPrefix(lines[len(lines)-1], "details_dropped: ") {
		t.Errorf("%d lines; the last is %q", len(lines), lines[len(lines)-1])
	}
	for _, line := range lines {
		if len(line) > 32+2+128 {
			t.Errorf("a line of %d bytes: %q", len(line), line)
		}
	}
	for _, want := range []string{"profile: router?[2J?]0;owned?", "note: x?daemon: ok?reason: none", "csi: a?31mb?c", "pid: 7", "ok: true", "neg: -5",
		"utf8: Z?rich ? ?gnp.exe", "long: " + strings.Repeat("A", 123) + "[cut]"} {
		if !contains(lines, want) {
			t.Errorf("no line %q in %q", want, lines[:16])
		}
	}
	for _, gone := range []string{"nested", "list", "float", "Bad Name", "x.y"} {
		if strings.Contains(plain, gone) {
			t.Errorf("%q is in the answer", gone)
		}
	}
}

// A record's own texts go through the same cleaning, although their grammar lets no control
// character in: the version (printable ASCII, so it could hold a token) is masked.
func TestStatusRecordTextsAreCleaned(t *testing.T) {
	b := newBed(t)
	b.serveFake(func() json.RawMessage {
		return b.goodRecord(func(rec map[string]any) { rec["version"] = "token=" + tokenShape()[:34] })
	})
	_, out, _ := b.ask(true)
	if strings.Contains(out, "ghp_") || !strings.Contains(out, `"version":"`) {
		t.Fatalf("the version in the answer: %s", out)
	}
}

// The cleaner by itself: what is not printable ASCII becomes "?", a long value is cut with its
// mark inside the bound, and a value is scrubbed with its key.
func TestCleanerText(t *testing.T) {
	c := cleaner{scrub: sharedScrubber()}
	for in, want := range map[string]string{
		"plain":                  "plain",
		"":                       "",
		"a\x00b\x1bc\x7fd":       "a?b?c?d",
		"tab\there":              "tab?here",
		"é":                      "?",
		strings.Repeat("z", 128): strings.Repeat("z", 128),
		strings.Repeat("z", 129): strings.Repeat("z", 123) + "[cut]",
	} {
		if got := c.text("note", in); got != want {
			t.Errorf("text(%q) = %q, want %q", in, got, want)
		}
	}
	if got := c.text("password", "correct-horse-battery"); strings.Contains(got, "horse") {
		t.Errorf("a value of the key password: %q", got)
	}
}
