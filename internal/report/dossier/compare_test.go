package dossier

import (
	"context"
	"html"
	"strings"
	"testing"

	"nmb/internal/speedstore"
)

// B5: the comparison groups completed line tests by engine and server against the offered
// speed, leaves failed tests out, and says there is no country comparison.
func TestComparison(t *testing.T) {
	c, err := LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	d := fixture()
	d.Speed = append(d.Speed, speedstore.Row{ID: 3, TS: t0 + 10_000_000, Status: "ok", Engine: "iperf",
		DownBps: i64(50_000_000), UpBps: i64(20_000_000), ServerName: str("srv-b")})
	b, err := Render(context.Background(), c, "en", d)
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{c["en"]["report.compare.title"], html.EscapeString(c["en"]["report.compare.country"]),
		"<td>iperf</td><td>srv-b</td><td>1</td><td>50.00\u00a0Mbit/s</td><td>50.0\u00a0%</td><td>20.00\u00a0Mbit/s</td><td>–</td>",
		"<td>librespeed</td><td>&#34;&gt;&lt;img src=x&gt;</td><td>1</td><td>94.00\u00a0Mbit/s</td><td>94.0\u00a0%</td>"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing %q", want)
		}
	}
	d.Speed = nil
	b, _ = Render(context.Background(), c, "hu", d)
	if !strings.Contains(string(b), c["hu"]["report.compare.none"]) {
		t.Error("no-test line missing")
	}
}

// B4: the footer names the signing key, or says the file is not signed; nothing is faked.
func TestFooterSignature(t *testing.T) {
	c, err := LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range Langs {
		d := fixture()
		b, _ := Render(context.Background(), c, l, d)
		if !strings.Contains(string(b), c[l]["report.unsigned"]) {
			t.Errorf("%s: unsigned line missing", l)
		}
		d.KeyFingerprint = "SHA256:testfingerprint"
		b, _ = Render(context.Background(), c, l, d)
		if strings.Contains(string(b), c[l]["report.unsigned"]) || !strings.Contains(string(b), "SHA256:testfingerprint") {
			t.Errorf("%s: signed footer wrong", l)
		}
	}
}
