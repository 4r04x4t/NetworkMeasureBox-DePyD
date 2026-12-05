//go:build !router

package fastcom

import (
	"encoding/binary"
	"math"
	"testing"
)

// Fuzz targets of brief 8.2: never a panic, bounded results.
func FuzzExtract(f *testing.F) {
	f.Add([]byte(`<script src="/app-0a.js">token:"abc"`))
	f.Fuzz(func(t *testing.T, b []byte) {
		if s, ok := findScript(b); ok && len(s) > 80 {
			t.Fatal("script path too long")
		}
		if tok, ok := extractToken(b); ok && (len(tok) == 0 || len(tok) > 128) {
			t.Fatal("token length")
		}
	})
}

func FuzzParseAPI(f *testing.F) {
	f.Add([]byte(targetsJSON(3)))
	f.Fuzz(func(t *testing.T, b []byte) {
		a, err := parseAPI(b)
		if err != nil {
			return
		}
		for _, tg := range a.Targets {
			if x, ok := validateTarget(tg.URL, true); ok && (x.ep.port != httpsPort || len(x.query) > queryMax) {
				t.Fatal("bad target accepted")
			}
		}
	})
}

func FuzzValidateTarget(f *testing.F) {
	f.Add("https://ipv4-c001-tst001-ix.oca.example.net/speedtest?c=1", "ipv4-c001-tst001-ix.x")
	f.Fuzz(func(t *testing.T, u, host string) {
		if x, ok := validateTarget(u, false); ok && x.ep.port != httpPort {
			t.Fatal("port")
		}
		_, _ = parseLabel(host)
	})
}

func FuzzStable(f *testing.F) {
	f.Add([]byte{1, 2, 3, 4, 5, 6, 7, 8})
	f.Fuzz(func(t *testing.T, b []byte) {
		var s []float64
		for len(b) >= 4 && len(s) < 64 {
			s = append(s, float64(binary.LittleEndian.Uint32(b)))
			b = b[4:]
		}
		v, ok := stableMbps(s)
		if ok != (len(s) > 0) || math.IsNaN(v) || v < 0 {
			t.Fatalf("stable %v %v", v, ok)
		}
	})
}
