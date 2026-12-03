//go:build !router

package ookla

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"testing"
)

type tarEntry struct {
	name string
	kind byte
	body []byte
	link string
}

func tgz(t testing.TB, es ...tarEntry) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range es {
		h := &tar.Header{Name: e.name, Typeflag: e.kind, Size: int64(len(e.body)), Mode: 0o755, Linkname: e.link}
		if e.kind != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.kind == tar.TypeReg {
			_, _ = tw.Write(e.body)
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestInstallOnlyWithPinnedHash(t *testing.T) {
	ok := tgz(t, tarEntry{name: "speedtest", kind: tar.TypeReg, body: []byte("ELF")},
		tarEntry{name: "speedtest.md", kind: tar.TypeReg, body: []byte("# manual")},
		tarEntry{name: "speedtest.5", kind: tar.TypeReg, body: []byte("man")})
	p, err := Extract(bytes.NewReader(ok))
	if err != nil || string(p.Binary) != "ELF" || string(p.Manual) != "# manual" {
		t.Fatalf("good archive: %v %q", err, p.Binary)
	}
	for name, a := range map[string][]byte{
		"none":    tgz(t, tarEntry{name: "other", kind: tar.TypeReg, body: []byte("x")}),
		"symlink": tgz(t, tarEntry{name: "speedtest", kind: tar.TypeSymlink, link: "/bin/sh"}),
		"path":    tgz(t, tarEntry{name: "../speedtest", kind: tar.TypeReg, body: []byte("x")}),
		"dup": tgz(t, tarEntry{name: "speedtest", kind: tar.TypeReg, body: []byte("a")},
			tarEntry{name: "speedtest", kind: tar.TypeReg, body: []byte("b")}),
		"hardlink": tgz(t, tarEntry{name: "x", kind: tar.TypeLink, link: "speedtest"}, tarEntry{name: "speedtest", kind: tar.TypeReg, body: []byte("a")}),
		"garbage":  []byte("not gzip"),
	} {
		if _, err := Extract(bytes.NewReader(a)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	big := make([]byte, archiveMax+10)
	if _, err := Extract(bytes.NewReader(big)); err == nil {
		t.Error("oversize accepted")
	}
}

func FuzzTarMember(f *testing.F) {
	f.Add(tgz(f, tarEntry{name: "speedtest", kind: tar.TypeReg, body: []byte("ELF")}))
	f.Add([]byte{0x1f, 0x8b})
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := Extract(bytes.NewReader(b))
		if err == nil && (p.Binary == nil || len(p.Binary) > programMax || len(p.Manual) > manualMax) {
			t.Fatal("limits broken")
		}
	})
}
