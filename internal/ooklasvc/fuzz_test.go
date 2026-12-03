//go:build !router

package ooklasvc

import (
	"testing"

	"nmb/internal/speed/ookla"
)

func FuzzParseRequest(f *testing.F) {
	f.Add([]byte(`{"op":"run","iface":"eth0","server_id":7}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := ParseRequest(b)
		if err == nil && (r.Op != opRun || (r.Iface != "" && !ookla.ValidIface(r.Iface)) || r.ServerID > maxServerID) {
			t.Fatalf("accepted %+v", r)
		}
	})
}
