//go:build !router

package ookla

import (
	"testing"
	"time"
)

func FuzzParse(f *testing.F) {
	f.Add([]byte(golden))
	f.Add([]byte(`{"type":"log","message":"x"}` + "\n" + golden))
	f.Add([]byte(`{"type":"result","download":{"bandwidth":1e400}}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := parseResult(b)
		if err != nil {
			return
		}
		for _, d := range []*direction{p.down, p.up} {
			if d != nil && (d.bps < 1 || d.bps > maxBps) {
				t.Fatalf("bps %d", d.bps)
			}
		}
		if p.lossPct != nil && (*p.lossPct < 0 || *p.lossPct > 100) {
			t.Fatal("loss")
		}
	})
}

func FuzzClassify(f *testing.F) {
	f.Add(173, []byte(""), []byte(limitPlain))
	f.Add(0, []byte(golden), []byte(""))
	f.Add(2, []byte(`{"type":"log","message":"Configuration - No servers defined"}`), []byte(""))
	known := map[Class]bool{ClassOK: true, ClassPartial: true, ClassNoResult: true, ClassRefused: true, ClassServerNotFound: true,
		ClassNetwork: true, ClassTermsRequired: true, ClassBadOutput: true, ClassEngineError: true}
	f.Fuzz(func(t *testing.T, exit int, out, errb []byte) {
		c := Classify(exit, out, errb)
		if !known[c] {
			t.Fatalf("class %q", c)
		}
		if exit != 0 && exit != exitRefused && (c == ClassOK || c == ClassPartial || c == ClassNoResult || c == ClassBadOutput) {
			t.Fatalf("non-zero exit %d gave %q", exit, c)
		}
		if len(mask(string(errb))) > messageMax {
			t.Fatal("mask bound")
		}
	})
}

func FuzzAcceptanceRecord(f *testing.F) {
	f.Add(true, true, true, int64(1), "1.2.0", 1, byte(1))
	f.Fuzz(func(t *testing.T, p, l, g bool, at int64, ver string, sv int, h byte) {
		in := Install{Path: "/x", Version: "1.2.0", Archive: [32]byte{1}}
		a := Acceptance{PersonalUse: p, Licence: l, Privacy: g, Version: ver, SummaryVersion: sv, Archive: [32]byte{h}}
		if at != 0 {
			a.At = time.Unix(at, 0)
		}
		if a.ValidFor(in) && !(p && l && g && ver == "1.2.0" && h == 1 && sv > 0 && at != 0) {
			t.Fatal("accepted an incomplete record")
		}
	})
}
