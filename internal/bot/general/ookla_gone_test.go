//go:build !router

package general

import (
	"testing"
	"time"
)

func TestOoklaGone(t *testing.T) {
	if goneID([]byte(`{"speed_ookla_server_gone":2265}`)) != 2265 || goneID([]byte(`{"speed_ookla_server_gone":"x"}`)) != 0 ||
		goneID([]byte(`{"speed_ookla_server_gone":2147483648}`)) != 0 || goneID([]byte(`{}`)) != 0 {
		t.Fatal("goneID")
	}
	w := &goneWatch{}
	if !w.observe(1, 0) || w.observe(1, time.Minute) {
		t.Fatal("once per server")
	}
	if !w.observe(2, 2*time.Minute) || w.observe(3, 3*time.Minute) {
		t.Fatal("at most two a day")
	}
	if !w.observe(3, 25*time.Hour) {
		t.Fatal("after a day")
	}
	w.observe(0, 26*time.Hour)
	if w.told != 0 {
		t.Fatal("cleared")
	}
	if txt := qualityText(qualityTextsOf("hu"), "box", qualityNote{key: "ookla_gone", value: "7"}); txt == "" || txt[:4] != "box:" {
		t.Fatalf("%q", txt)
	}
}
