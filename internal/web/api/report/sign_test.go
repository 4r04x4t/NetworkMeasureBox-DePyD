//go:build !router

package report

import (
	"bytes"
	"context"
	"errors"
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
