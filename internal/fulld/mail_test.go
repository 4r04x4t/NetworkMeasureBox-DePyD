//go:build !router

package fulld

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"nmb/internal/report/dossier"
	"nmb/internal/web/api/mailweb"
)

// The mail settings are kept in the state folder, the password in its own file: nil keeps it,
// empty clears it; a line the checks refuse is not read back.
func TestMailConf(t *testing.T) {
	m := mailConf{tempPlaces(t)}
	c := mailweb.Config{Host: "smtp.example.test", Port: 465, From: "box@example.test", To: []string{"a@example.test", "b@example.test"}, User: "u"}
	if err := m.save(c, []byte("s3cret")); err != nil {
		t.Fatal(err)
	}
	if err := m.save(c, nil); err != nil {
		t.Fatal(err)
	}
	got, err := m.load()
	if pw, _ := m.password(); err != nil || got.Host != c.Host || got.Port != 465 || len(got.To) != 2 || string(pw) != "s3cret" {
		t.Fatalf("%+v %v %q", got, err, pw)
	}
	if err := m.save(c, []byte{}); err != nil {
		t.Fatal(err)
	}
	if pw, err := m.password(); err != nil || len(pw) != 0 {
		t.Fatalf("not cleared: %q %v", pw, err)
	}
	if parseMailConf([]byte("to_addrs = a@example.test\r\nBcc: x@example.test\nhost = a b\n"))["to_addrs"] != "" {
		t.Fatal("a broken line was read")
	}
}

func TestMailReport(t *testing.T) {
	cat, err := dossier.LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	start, end := int64(1_796_000_000_000), int64(1_796_000_000_000+24*3_600_000)
	r, err := mailReport(context.Background(), cat, "de", start, end,
		func(context.Context, int64, int64) (*dossier.Data, error) {
			return &dossier.Data{Start: start, End: end, Generated: end, BoxID: "box-1"}, nil
		},
		func(_ context.Context, _, _ int64, b *bytes.Buffer) error { b.WriteString("ts\n"); return nil })
	if err != nil || !strings.Contains(r.Subject, "box-1") || !strings.HasSuffix(r.CSVName, ".csv") || !strings.HasPrefix(r.CSVName, "nmb-ping_") ||
		len(r.HTML) == 0 || strings.Contains(string(r.HTML), "/api/report/csv") {
		t.Fatalf("%+v %v", r.Subject, err)
	}
}
