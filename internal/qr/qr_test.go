//go:build !router

package qr

import (
	"bytes"
	"encoding/xml"
	"image/png"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

// T-QR-1, T-QR-3: the symbol decodes to the exact bytes with an independent reader, at level M,
// for short and profile-sized inputs.
func TestRoundTrip(t *testing.T) {
	for _, n := range []int{1, 40, 200, 420, 600} {
		in := bytes.Repeat([]byte("Key = aB3+/="), n/12+1)[:n]
		m, err := Encode(in)
		if err != nil {
			t.Fatal(err)
		}
		out, v, level, err := decodeForTest(m)
		if err != nil || !bytes.Equal(out, in) || level != 0 {
			t.Fatalf("len %d (version %d, level %d): %v", n, v, level, err)
		}
	}
	if _, err := Encode(make([]byte, MaxInput+1)); err == nil {
		t.Fatal("over the bound accepted")
	}
}

// T-QR-2, T-QR-4: PNG at 6 pixels per module with the white quiet zone; SVG is plain XML with no
// script, reference or text.
func TestRenderings(t *testing.T) {
	m, _ := Encode([]byte("[Interface]\nPrivateKey = x\n"))
	p, err := m.PNG()
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(p))
	if err != nil || img.Bounds().Dx() != m.Size()*Scale {
		t.Fatalf("png %v %v", err, img.Bounds())
	}
	for i := range Quiet * Scale {
		if r, _, _, _ := img.At(i, i).RGBA(); r != 0xffff {
			t.Fatal("quiet zone not white")
		}
	}
	s, _ := m.SVG()
	if bytes.Contains(s, []byte("<script")) || bytes.Contains(s, []byte("href")) {
		t.Fatal("svg has a script or reference")
	}
	d := xml.NewDecoder(bytes.NewReader(s))
	for {
		tok, err := d.Token()
		if err != nil {
			break
		}
		if c, ok := tok.(xml.CharData); ok && strings.TrimSpace(string(c)) != "" {
			t.Fatal("svg has text")
		}
	}
	if rows := m.Rows(); len(rows) != m.Size() || strings.Trim(rows[0], "0") != "" {
		t.Fatal("rows")
	}
}
