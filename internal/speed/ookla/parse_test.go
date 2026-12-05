//go:build !router

package ookla

import (
	"encoding/json"
	"strings"
	"testing"
)

func mutate(t *testing.T, f func(m map[string]any)) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(golden), &m); err != nil {
		t.Fatal(err)
	}
	f(m)
	j, _ := json.Marshal(m)
	return string(j)
}

func TestLossAndLoadedLatency(t *testing.T) {
	p, err := parseResult([]byte(mutate(t, func(m map[string]any) {
		delete(m, "packetLoss")
		delete(m["upload"].(map[string]any), "latency")
		m["ping"].(map[string]any)["jitter"] = 0
	})))
	if err != nil {
		t.Fatal(err)
	}
	if p.lossPct != nil || p.up.loadedMs != nil || p.jitterUs == nil || *p.jitterUs != 0 {
		t.Fatalf("loss %v loadedUp %v jitter %v", p.lossPct, p.up.loadedMs, p.jitterUs)
	}
	if d, g := grade(p.pingUs, p.down.loadedMs, nil); d == nil || *g != "A" { // 21.5 - 8.25 = 13.25
		t.Errorf("grade from the sampled direction: %v %v", d, g)
	}
	if d, g := grade(p.pingUs, nil, nil); d != nil || g != nil {
		t.Error("grade without a loaded sample")
	}
}

func TestMoreThanOneServerRefused(t *testing.T) {
	for _, s := range []string{
		mutate(t, func(m map[string]any) { m["servers"] = []any{1, 2} }),
		mutate(t, func(m map[string]any) { m["server"] = []any{map[string]any{"id": 1}} }),
		golden + "\n" + golden,
	} {
		if c := Classify(0, []byte(s), nil); c != ClassBadOutput {
			t.Errorf("class %q", c)
		}
	}
}

func TestResultLinkRule(t *testing.T) {
	for url, persisted := range map[string]bool{resultURL + "c/1": false, "https://evil.example/result/1": true,
		"http" + strings.TrimPrefix(resultURL, "https") + "1": true} {
		if linkOf(&rawLink{URL: url, Persisted: persisted}) != "" {
			t.Errorf("%s %v kept", url, persisted)
		}
	}
	if linkOf(&rawLink{URL: resultURL + "c/1", Persisted: true}) == "" {
		t.Error("valid link dropped")
	}
}

func TestImpossibleValuesRefused(t *testing.T) {
	for _, v := range []any{-1, 0, 1e30, 12.5} {
		p, err := parseResult([]byte(mutate(t, func(m map[string]any) { m["download"].(map[string]any)["bandwidth"] = v })))
		if err != nil || p.down != nil {
			t.Errorf("bandwidth %v: down %v err %v", v, p, err)
		}
	}
	s := mutate(t, func(m map[string]any) { m["download"].(map[string]any)["bandwidth"] = "100" })
	if Classify(0, []byte(s), nil) != ClassBadOutput {
		t.Error("a string for a number passed")
	}
	p, _ := parseResult([]byte(mutate(t, func(m map[string]any) { m["packetLoss"] = 101; m["ping"].(map[string]any)["latency"] = -3 })))
	if p.lossPct != nil || p.pingUs != nil {
		t.Error("out-of-range loss or ping kept")
	}
}

func TestClassifyRefusal(t *testing.T) {
	for _, c := range []struct {
		exit    int
		out     string
		anomaly bool
	}{
		{173, limitPlain, false}, {1, limitPlain, true}, {173, "", true},
		{0, `{"type":"log","message":"Limit reached: too many","level":"error"}`, true},
	} {
		if Classify(c.exit, nil, []byte(c.out)) != ClassRefused || Anomaly(c.exit, nil, []byte(c.out)) != c.anomaly {
			t.Errorf("exit %d %q", c.exit, c.out)
		}
	}
	if Classify(1, nil, []byte("[error] Something about limits reached later")) == ClassRefused {
		t.Error("other text refused")
	}
}

func TestClassifyTotal(t *testing.T) {
	for _, c := range []struct {
		exit int
		err  string
		want Class
	}{
		{1, "[error] Error: [1] Latency test failed for HTTP", ClassEngineError},
		{1, "[error] Cannot open socket: Operation now in progress", ClassEngineError},
		{1, "[error] Host resolve failed: Exec format error", ClassEngineError},
		{1, "[error] Server Selection - Failed to find a working test server. (NoServers)", ClassEngineError},
		{2, "[error] Configuration - Couldn't connect to server (Network is unreachable)", ClassNetwork},
		{2, "[error] Timeout was reached", ClassNetwork},
		{2, "You may only use this Speedtest software ... Do you accept the license?", ClassTermsRequired},
		{2, "You may only use this Speedtest software\nLicense acceptance recorded. Continuing.\n[error] boom", ClassEngineError},
		{-1, "", ClassEngineError},
		{0, "", ClassBadOutput},
		{0, `{"type":"result"}`, ClassNoResult},
	} {
		out, errb := []byte(nil), []byte(c.err)
		if c.exit == 0 {
			out, errb = errb, nil
		}
		if got := Classify(c.exit, out, errb); got != c.want {
			t.Errorf("%d %q: %q, want %q", c.exit, c.err, got, c.want)
		}
	}
}

func TestOoklaMessageKept(t *testing.T) {
	m := mask("Cannot reach 198.51.100.4:8080 or (2001:db8::1)\x07 " + strings.Repeat("é", 400))
	if strings.Contains(m, "198.51") || strings.Contains(m, "2001:db8") || strings.ContainsRune(m, 7) || len(m) > messageMax {
		t.Fatalf("mask %q", m)
	}
}
