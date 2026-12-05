package config

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"nmb/internal/ipc"
	"nmb/internal/testbed/host"
)

func verb(t *testing.T, s *Store, readers map[string][]string, name string) ipc.Verb {
	t.Helper()
	for _, v := range s.Verbs(readers) {
		if v.Name == name {
			return v
		}
	}
	t.Fatalf("no verb %s", name)
	return ipc.Verb{}
}

func call(t *testing.T, v ipc.Verb, peer ipc.Peer, args any) (any, error) {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return v.Handle(t.Context(), &ipc.Request{Verb: v.Name, Args: raw, Peer: peer})
}

// TestStatusNoSecretValue: the status and config.get give a secret as set or unset only, the
// details of an issue of a key that is not plain are left out (F-04a 3.14; brief 7); only a
// component the wiring names reads a secret in clear.
func TestStatusNoSecretValue(t *testing.T) {
	sec := host.Secrets(t)
	psk, pass := sec.New(), sec.New()
	b := newPendBed(t)
	b.write("[network]\nwifi_psk = " + psk + "\npppoe_password = " + pass + "\n[web]\nport = 8080\n")
	s := b.openWith(false)
	timed(t, s, "web.port", "8081", time.Minute)
	st, err := json.Marshal(s.Status())
	if err != nil {
		t.Fatal(err)
	}
	sec.Check("status", st)
	if !bytes.Contains(st, []byte(`"pending_keys":["web.port"]`)) || !bytes.Contains(st, []byte(`"state":"ok"`)) {
		t.Fatalf("status %s", st)
	}
	get := verb(t, s, map[string][]string{"netd": {"network.wifi_psk"}}, VerbGet)
	ans, err := call(t, get, ipc.Peer{Components: []string{"web"}}, struct{}{})
	if err != nil {
		t.Fatal(err)
	}
	web, _ := json.Marshal(ans)
	sec.Check("config.get for web", web)
	if ans.(GetAnswer).Values["network.wifi_psk"] != "set" || ans.(GetAnswer).Values["smtp.password"] != "unset" {
		t.Fatalf("secrets %s", web)
	}
	ans, _ = call(t, get, ipc.Peer{Components: []string{"netd"}}, struct{}{})
	if v := ans.(GetAnswer).Values; v["network.wifi_psk"] != psk || v["network.pppoe_password"] != "set" {
		t.Fatal("netd did not get exactly its secret")
	}
	out := s.issuesOut([]Issue{{Key: "network.wifi_psk", Code: "x", Details: map[string]any{"old": psk}},
		{Key: "web.port", Code: "y", Details: map[string]any{"old": "1"}}})
	if out[0].Details != nil || out[1].Details == nil {
		t.Fatalf("details %+v", out)
	}
}

// TestIPCImportLimits: config.import refuses a text over its mode's limit before decoding it
// (partial 256 KiB, whole 1 MiB, O-F04-128), bad base64, unknown members and invalid pairs;
// the verb is the root component's only and its frame is 1,536 KiB (F-04c 3.10.1).
func TestIPCImportLimits(t *testing.T) {
	b := newBed(t)
	b.write("[iperf]\nduration = 17\n")
	s := b.open()
	v := verb(t, s, nil, VerbImport)
	if v.MaxFrame != ImportFrame || len(v.Callers.Components) != 1 || v.Callers.Components[0] != "priv" || v.Callers.AnyComponent {
		t.Fatalf("spec %+v", v.Spec)
	}
	enc := func(n int) string { return base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("#"), n)) }
	priv := ipc.Peer{Components: []string{"priv"}}
	refused := []any{
		ImportArgs{Mode: ModePartial, Channel: ChannelUSB, TextB64: enc(MaxPartialBytes + 1)},
		ImportArgs{Mode: ModeWhole, Channel: ChannelRestore, TextB64: enc(MaxFileBytes + 1)},
	}
	for _, a := range refused {
		_, err := call(t, v, priv, a)
		var ie *ipc.Error
		if !errors.As(err, &ie) || ie.Params["reason"] != codeTooLarge {
			t.Errorf("over the limit: %v", err)
		}
	}
	invalid := []any{
		ImportArgs{Mode: ModePartial, Channel: ChannelUSB, TextB64: "!!"},
		ImportArgs{Mode: ModeWhole, Channel: ChannelUSB, TextB64: enc(4)},
		map[string]string{"mode": ModePartial, "channel": ChannelUSB, "text_b64": "", "extra": "1"},
	}
	for _, a := range invalid {
		_, err := call(t, v, priv, a)
		var ie *ipc.Error
		if !errors.As(err, &ie) || ie.Code != ipc.CodeInvalid {
			t.Errorf("%v: %v", a, err)
		}
	}
	ans, err := call(t, v, priv, ImportArgs{Mode: ModePartial, Channel: ChannelUSB,
		TextB64: base64.StdEncoding.EncodeToString([]byte("[iperf]\nduration = 20\n"))})
	if err != nil || get(t, s, "iperf.duration") != "20" || len(ans.(ImportAnswer).Changed) != 1 {
		t.Fatalf("import at the limit: %+v %v", ans, err)
	}
	if _, err := call(t, v, priv, ImportArgs{Mode: ModePartial, Channel: ChannelUSB, TextB64: enc(MaxPartialBytes)}); err != nil {
		t.Fatalf("exactly at the limit: %v", err)
	}
}

// TestSecretsNeverLeak: values from host.Secrets in secret keys, the legacy
// plain admin_password included, never appear in events, errors, logs of the snapshot, the
// status, config.get for an ordinary component, refused results or version names
// (T-11, O-F04-202, O-F04-203, C01-R04).
func TestSecretsNeverLeak(t *testing.T) {
	sec := host.Secrets(t)
	b := newPendBed(t)
	vals := map[string]string{"network.wifi_psk": sec.New(), "network.pppoe_password": sec.New(),
		"web.admin_password": sec.New(), "smtp.password": sec.New()}
	var text strings.Builder
	for _, sk := range []string{"network", "web", "smtp"} {
		text.WriteString("[" + sk + "]\n")
		for name, v := range vals {
			if strings.HasPrefix(name, sk+".") {
				text.WriteString(strings.TrimPrefix(name, sk+".") + " = " + v + "\n")
			}
		}
	}
	b.write(text.String())
	var events bytes.Buffer
	opts := b.options()
	opts.Events = func(e Event) { fmt.Fprintf(&events, "%+v\n", e) }
	s, err := Open(opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	var logs bytes.Buffer
	lg := slog.New(slog.NewJSONHandler(&logs, nil))
	lg.Info("snapshot", "psk", s.Snapshot().Secret("network.wifi_psk"), "status", s.Status())
	fmt.Fprintf(&logs, "%v %+v %#v\n", s.Snapshot().Secret("network.wifi_psk"), s.Status(), s.Snapshot().Secret("smtp.password"))
	_, err = update(s, "api", set("smtp.password", ""), set("network.wifi_psk", "short"), set("web.port", "8081"))
	sec.CheckError("update error", err)
	_, err = update(s, "api", set("web.port", "8082"))
	sec.CheckError("update", err)
	res, err := s.ImportPartial(context.Background(), []byte(text.String()+"[x]\ny = "+vals["smtp.password"]+"\n"), ChannelUSB)
	sec.CheckError("import", err)
	resJSON, _ := json.Marshal(res)
	sec.Check("import result", resJSON)
	vs, _ := s.Versions()
	sec.Check("version names", []byte(strings.Join(vs, "\n")))
	st, _ := json.Marshal(s.Status())
	sec.Check("status", st)
	ans, _ := call(t, verb(t, s, nil, VerbGet), ipc.Peer{Components: []string{"web"}}, struct{}{})
	got, _ := json.Marshal(ans)
	sec.Check("config.get", got)
	sec.Check("events", events.Bytes())
	sec.Check("logs", logs.Bytes())
	if events.Len() == 0 || logs.Len() == 0 {
		t.Fatal("nothing was checked")
	}
}
