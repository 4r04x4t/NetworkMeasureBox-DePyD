//go:build !router

package rtr

import (
	"bytes"
	"compress/flate"
	"strings"
	"testing"
)

// T-08-01, T-08-09, T-08-14, T-08-24 (REQ-RM-0030, REQ-RE-0083, REQ-CL-0011, REQ-CL-0007,
// REQ-RM-1157, KF-0038, F-M08-02, F-M08-08): a full run against the fakes: both directions
// measured, the phases in the order of brief 4.1, the row's fields, the link after the 200.
func TestFullRun(t *testing.T) {
	b := newBed(t)
	b.accept()
	res := b.run(b.request())
	if res.Reason != "" || res.DownBps == nil || res.UpBps == nil || *res.DownBps <= 0 || *res.UpBps <= 0 {
		t.Fatalf("result %+v raw %s", res, res.RawJSON)
	}
	m := rec(t, res)
	if m["server_name"] != "Fake (Vienna)" || m["server_host"] != "rmbt.test:443" || res.ServerIP != "127.0.0.1" ||
		res.ServerPort != 443 || m["result_url"] != "https://share.test/share/Offffffff-1111-2222-3333-444444444444" ||
		m["submitted"] != true || m["engine"] != "rtr-native" || m["duration_s"] != 1.0 {
		t.Fatalf("record %v", m)
	}
	order := phaseOrder(b.srv.cmds)
	if order != "GETCHUNKS,PING,GETTIME,PUTNORESULT,PUT,QUIT" {
		t.Fatalf("phase order %s", order)
	}
	if b.srv.violation != "" {
		t.Fatal(b.srv.violation)
	}
	if res.Usage.BytesDown == 0 || res.Usage.BytesUp == 0 {
		t.Fatalf("usage %+v", res.Usage)
	}
	if len(b.ctl.got("result")) != 1 || len(b.ctl.got("testRequest")) != 1 {
		t.Fatal("one testRequest and one result expected")
	}
}

// phaseOrder is the first appearance of each command.
func phaseOrder(cmds []string) string {
	var out []string
	seen := map[string]bool{}
	for _, c := range cmds {
		w := strings.Fields(c)[0]
		if !seen[w] {
			seen[w] = true
			out = append(out, w)
		}
	}
	return strings.Join(out, ",")
}

// T-08-20 (F-M08-05): the upload stream does not compress.
func TestUploadIncompressible(t *testing.T) {
	b := newBed(t)
	b.accept()
	b.run(b.request())
	var buf bytes.Buffer
	w, _ := flate.NewWriter(&buf, flate.BestCompression)
	_, _ = w.Write(b.srv.upSample)
	_ = w.Close()
	if len(b.srv.upSample) < 64<<10 || float64(buf.Len()) < 0.99*float64(len(b.srv.upSample)) {
		t.Fatalf("upload sample %d compressed to %d", len(b.srv.upSample), buf.Len())
	}
}
