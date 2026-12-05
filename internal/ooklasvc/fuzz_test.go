//go:build !router

package ooklasvc

import (
	"testing"

	"nmb/internal/obs/svclog"
	"nmb/internal/speed/ookla"
)

func FuzzParseRequest(f *testing.F) {
	f.Add([]byte(`{"op":"run","iface":"eth0","server_id":7}`))
	f.Add([]byte(`{"op":"log.tail","level":"warn","limit":5}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		r, err := ParseRequest(b)
		if err != nil {
			return
		}
		if svclog.IsVerb(r.Op) || r.Op == opServers {
			if r.Iface != "" || r.ServerID != 0 || (r.Op == opServers && r.hasLog()) {
				t.Fatalf("accepted %+v", r)
			}
			return
		}
		if r.Op != opRun || r.hasLog() || (r.Iface != "" && !ookla.ValidIface(r.Iface)) || r.ServerID > maxServerID {
			t.Fatalf("accepted %+v", r)
		}
	})
}
