//go:build !router

package wan

import "testing"

func TestParseBackupWAN(t *testing.T) {
	if p, err := ParseBackup(map[string]string{}); err != nil || p.Interface != "" {
		t.Fatalf("empty: %+v err=%v", p, err)
	}
	st, err := ParseBackup(map[string]string{
		"wan2_interface": "eth2",
		"wan2_proto":     "static",
		"wan2_ip":        "198.51.100.10",
		"wan2_prefix":    "24",
		"wan2_gateway":   "198.51.100.1",
	})
	if err != nil || st.StaticIP.String() != "198.51.100.10/24" || st.Gateway.String() != "198.51.100.1" {
		t.Fatalf("static: %+v err=%v", st, err)
	}
	ppp, err := ParseBackup(map[string]string{
		"wan2_interface":      "eth2",
		"wan2_proto":          "pppoe",
		"wan2_pppoe_user":     "u@isp.test",
		"wan2_pppoe_password": "secret",
	})
	if err != nil || ppp.Proto != ProtoPPPoE || ppp.PPPoEUser != "u@isp.test" {
		t.Fatalf("pppoe: %+v err=%v", ppp, err)
	}
	if _, err := ParseBackup(map[string]string{"wan2_interface": "eth2", "wan2_proto": "pppoe"}); err == nil {
		t.Fatal("expected error for missing pppoe credentials")
	}
}
