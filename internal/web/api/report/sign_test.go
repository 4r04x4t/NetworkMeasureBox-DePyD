//go:build !router

package report

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"nmb/internal/clock"
	"nmb/internal/report/dossier"
	"nmb/internal/report/sign"
	"nmb/internal/web/server"
)

func csvArea(t *testing.T, signer func() (*sign.Signer, error)) *Area {
	t.Helper()
	a, err := New(Deps{Clock: clock.New(nil, nil), Catalogue: dossier.Catalogue{"en": {}},
		Load: func(context.Context, int64, int64) (*dossier.Data, error) { return nil, errors.New("unused") },
		CSV: func(_ context.Context, _ string, _, _ int64, out *bytes.Buffer) error {
			out.WriteString("ts,down\n1,2\n") // made-up rows
			return nil
		}, Signer: signer})
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// B4: a CSV download carries the box's signature as its last line; without a key it is sent
// as made.
func TestCSVSigned(t *testing.T) {
	s, err := sign.NewSigner(bytes.Repeat([]byte{9}, 32)) // made-up seed
	if err != nil {
		t.Fatal(err)
	}
	req := &server.Request{Ctx: context.Background(), Path: map[string]string{"kind": KindSpeed}}
	ans := csvArea(t, func() (*sign.Signer, error) { return s, nil }).serveCSV(req)
	doc, ok := ans.Body.(server.Document)
	if !ok {
		t.Fatalf("answer %+v", ans)
	}
	if r, err := sign.Verify(doc.Bytes, nil); err != nil || r.Fingerprint != s.Fingerprint() {
		t.Fatalf("verify: %v", err)
	}
	ans = csvArea(t, func() (*sign.Signer, error) { return nil, errors.New("no key") }).serveCSV(req)
	if doc := ans.Body.(server.Document); string(doc.Bytes) != "ts,down\n1,2\n" {
		t.Fatalf("unsigned %q", doc.Bytes)
	}
}

// EXPORTS: the speed log needs a language, is signed like the dossier, names the detailed CSV
// and goes as an attachment with ?download=1; the new CSV kinds are served, others are not.
func TestSpeedLogRoute(t *testing.T) {
	cat, err := dossier.LoadCatalogue()
	if err != nil {
		t.Fatal(err)
	}
	s, err := sign.NewSigner(bytes.Repeat([]byte{7}, 32)) // made-up seed
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(Deps{Clock: clock.New(nil, nil), Catalogue: cat,
		Load: func(_ context.Context, start, end int64) (*dossier.Data, error) {
			return &dossier.Data{Start: start, End: end, Generated: end, BoxID: "box-1"}, nil
		},
		CSV:    func(context.Context, string, int64, int64, *bytes.Buffer) error { return nil },
		Signer: func() (*sign.Signer, error) { return s, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if ans := a.speedLog(context.Background(), "7d", "", false); ans.Err == nil {
		t.Error("a log without a language")
	}
	if ans := a.speedLog(context.Background(), "90d", "hu", false); ans.Err == nil {
		t.Error("a window past 31 days")
	}
	ans := a.speedLog(context.Background(), "7d", "hu", true)
	doc, ok := ans.Body.(server.Document)
	if !ok || doc.Inline || !strings.HasPrefix(doc.FileName, "nmb-speedlog_box-1_") {
		t.Fatalf("answer %+v", ans)
	}
	if r, err := sign.Verify(doc.Bytes, nil); err != nil || r.Fingerprint != s.Fingerprint() {
		t.Fatalf("verify: %v", err)
	}
	if !strings.Contains(string(doc.Bytes), "/api/report/csv/speed_detailed?window=7d") {
		t.Error("no link to the detailed CSV")
	}
	for kind, ok := range map[string]bool{KindSpeedDetailed: true, KindEvents: true, "secrets": false} {
		ans := a.serveCSV(&server.Request{Ctx: context.Background(), Path: map[string]string{"kind": kind}})
		if (ans.Err == nil) != ok {
			t.Errorf("csv %s: %+v", kind, ans.Err)
		}
	}
}
