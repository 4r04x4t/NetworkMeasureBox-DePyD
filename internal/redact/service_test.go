package redact_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"nmb/internal/redact"
	"nmb/internal/redact/redacttest"
	"nmb/internal/testbed/host"
)

func holders() []string { return []string{"N-09", "N-13", "N-14", "S-01"} }

// T-39 and T-08 (secrets held outside the settings): exports are refused until every holder
// has registered; a holder sets only its own set and a new set replaces the old; keys
// registered by the holders are masked in foreign journal lines of a support and an llm bundle.
func TestServiceHolders(t *testing.T) {
	sec := host.Secrets(t)
	svc := redact.NewService(holders())
	svc.SetSettings(redact.Needles{{Key: "telegram.token", Value: sec.New(), Kind: redact.KindChat}})
	regs := map[string]*redact.Registrar{}
	for _, h := range holders() {
		r, err := svc.Registrar(h)
		if err != nil {
			t.Fatal(err)
		}
		regs[h] = r
	}
	if _, err := svc.Registrar("N-13"); err == nil {
		t.Errorf("a second registrar for one holder")
	}
	if _, err := svc.Registrar("X-99"); err == nil {
		t.Errorf("a registrar for a holder not on the list")
	}
	wgPriv, wgPSK, static, tls, login := wgKey(sec), wgKey(sec), sec.New(), sec.New(), sec.New()
	regs["N-13"].Register(redact.Needles{{Value: wgPriv, Kind: redact.KindSecret}, {Value: wgPSK, Kind: redact.KindSecret}})
	regs["N-14"].Register(redact.Needles{{Value: static, Kind: redact.KindSecret}})
	regs["S-01"].Register(redact.Needles{{Value: tls, Kind: redact.KindSecret}})
	if _, err := svc.Open(redact.ProfileSupport, nil, &bytes.Buffer{}); !isCode(err, redact.CodeNeedlesIncomplete) {
		t.Fatalf("export before N-09 registered: %v", err)
	}
	if regs["N-09"].Register(redact.Needles{{Value: login, Kind: redact.KindSecret}}) != 1 {
		t.Errorf("Register's answer is not the count")
	}
	<-svc.Ready()
	planted := redact.Needles{{Key: "wg", Value: wgPriv}, {Key: "psk", Value: wgPSK}, {Key: "static", Value: static},
		{Key: "tls", Value: tls}, {Key: "login", Value: login}}
	journal := "wg0\t" + wgPriv + "\t" + wgPSK + "\n" + "openvpn[12]: key line " + static + "\n" +
		"nginx: tls " + tls + "\n" + "portal: login " + login + " ok\n"
	for _, p := range []redact.Profile{redact.ProfileSupport, redact.ProfileLLM} {
		redacttest.NoLeak(t, export(t, svc, p, journal), planted, redacttest.MinPart)
	}
	regs["N-09"].Register(nil)
	if out := export(t, svc, redact.ProfileSupport, "portal: login "+login); !strings.Contains(string(out), login) {
		t.Errorf("a removed secret is still masked after the holder's new set")
	}
}

func export(t *testing.T, svc *redact.Service, p redact.Profile, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	sess, err := svc.Open(p, nil, &buf)
	if err != nil {
		t.Fatal(err)
	}
	half := len(text) / 2
	if _, err := sess.Write([]byte(text[:half])); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Write([]byte(text[half:])); err != nil {
		t.Fatal(err)
	}
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func isCode(err error, code string) bool {
	var e *redact.Error
	return errors.As(err, &e) && e.Code == code
}

// T-41: system log view entries with settings secrets, a holder's WireGuard key and a PPPoE user
// name in msg and raw, through the service with profile log: none appears; the box's public
// address and private addresses stay.
func TestSystemLogView(t *testing.T) {
	sec := host.Secrets(t)
	svc := redact.NewService([]string{"S-01"})
	settings := redact.Needles{{Key: "network.wifi_psk", Value: sec.New(), Kind: redact.KindSecret},
		{Key: "network.pppoe_username", Value: "dslq7xzk9w", Kind: redact.KindPersonal},
		{Key: "public", Value: "192.0.2.10", Kind: redact.KindPublicIP}}
	svc.SetSettings(settings)
	reg, err := svc.Registrar("S-01")
	if err != nil {
		t.Fatal(err)
	}
	key := sec.New() // a TLS key body line: no shape catches it, only the holder's needle
	reg.Register(redact.Needles{{Value: key, Kind: redact.KindSecret}})
	entry := `{"id":7,"host":"box","tag":"pppd","msg":"user dslq7xzk9w psk ` + settings[0].Value +
		` from 192.0.2.10 via ` + addr4(10, 0, 0, 1) + `","raw":"wg ` + key + ` dslq7xzk9w","category":"net","level":"info"}` + "\n"
	out := export(t, svc, redact.ProfileLog, entry)
	redacttest.NoLeak(t, out, append(settings[:2:2], redact.Needle{Key: "wg", Value: key}), redacttest.MinPart)
	if !strings.Contains(string(out), "192.0.2.10") || !strings.Contains(string(out), addr4(10, 0, 0, 1)) {
		t.Errorf("addresses dropped: %s", out)
	}
}

// T-23: an installer-log Writer (profile selftest) with the owner's typed password as a run-time
// needle: no value, flags only.
func TestInstallerLog(t *testing.T) {
	sec := host.Secrets(t)
	typed := redact.Needles{{Key: "run", Value: sec.New(), Kind: redact.KindSecret}}
	svc := redact.NewService(nil)
	out := exportRun(t, svc, typed, "typed: "+typed[0].Value+"\nadmin_password_set=true\n")
	redacttest.NoLeak(t, out, typed, redacttest.MinPart)
	if !strings.Contains(string(out), "admin_password_set=") {
		t.Errorf("flag line lost: %s", out)
	}
}

func exportRun(t *testing.T, svc *redact.Service, run redact.Needles, text string) []byte {
	t.Helper()
	var buf bytes.Buffer
	sess, err := svc.Open(redact.ProfileSelftest, run, &buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Write([]byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := sess.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
