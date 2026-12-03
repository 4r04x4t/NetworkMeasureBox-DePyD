//go:build !router

package rtr

import "testing"

func FuzzControlTestRequest(f *testing.F) {
	f.Add([]byte(`{"test_token":"a_1_b","test_uuid":"aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee","test_server_port":"443",` +
		`"test_server_encryption":true,"test_duration":"7","test_numthreads":3,"test_wait":"0","error":[]}`))
	f.Add([]byte(`{"test_server_port":1e400,"test_duration":"-","error":"x"}`))
	f.Fuzz(func(t *testing.T, in []byte) {
		var a testAnswer
		if decodeObject(in, &a) != nil {
			return
		}
		p, err := checkParams(a)
		if err == nil && (p.port < 1 || p.port > 65535 || p.threads < 1 || p.threads > maxThreads || p.duration <= 0) {
			t.Fatalf("accepted %+v", p)
		}
	})
}

func FuzzControlSettings(f *testing.F) {
	f.Add([]byte(`{"settings":[{"uuid":"U11111111-2222-3333-4444-555555555555","terms_and_conditions":{"version":"231018","url":"https://x.test/t"}}]}`))
	f.Fuzz(func(t *testing.T, in []byte) {
		var a settingsAnswer
		_ = decodeObject(in, &a)
		var p struct{}
		_ = decodeObject(in, &p)
	})
}
