package keysgen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func specFile(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "..", "spec", "config", name)) // #nosec G304 -- a spec file of this repository
	if err != nil {
		t.Fatalf("reading spec/config/%s: %v", name, err)
	}
	return b
}

func realFiles(t testing.TB) (keys, rules, codes []byte) {
	return specFile(t, "keys.json"), specFile(t, "rules.json"), specFile(t, "codes.json")
}

func TestParseRealFiles(t *testing.T) {
	k, r, c := realFiles(t)
	spec, err := Parse(k, r, c)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(spec.Keys) != 264 || len(spec.Rules) != 17 {
		t.Errorf("%d keys %d rules", len(spec.Keys), len(spec.Rules))
	}
	a, err := Generate(spec)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := Generate(spec)
	if !bytes.Equal(a, b) || !bytes.HasPrefix(a, []byte(Header(spec)+"\n")) {
		t.Errorf("Generate is not deterministic or lacks the generated-code header")
	}
	// the form go generate recognises, naming each input with its SHA-256 (F-04.md 1.3 point 5)
	first, _, _ := bytes.Cut(a, []byte("\n"))
	if !regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`).Match(first) {
		t.Errorf("header %q is not Go's generated-code form", first)
	}
	for _, in := range [][]byte{k, r, c} {
		if sum := sha256.Sum256(in); !bytes.Contains(first, []byte(hex.EncodeToString(sum[:]))) {
			t.Errorf("the header does not name an input's SHA-256: %s", first)
		}
	}
}

// mutateKey decodes keys.json, applies f to one key row and encodes it again.
func mutateKey(t *testing.T, keys []byte, name string, f func(map[string]any)) []byte {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(keys, &doc); err != nil {
		t.Fatal(err)
	}
	row, ok := doc["keys"].(map[string]any)[name].(map[string]any)
	if !ok {
		t.Fatalf("no key %s", name)
	}
	f(row)
	out, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type refuseCase struct {
	name, key, want string
	f               func(map[string]any)
}

// refuseCases are the faults of TestParseRefuses, one per check of the generator.
func refuseCases() []refuseCase {
	set := func(member string, v any) func(map[string]any) {
		return func(m map[string]any) { m[member] = v }
	}
	return []refuseCase{
		{"access key written by the bot", "web.auth_enabled", "access key with writer", set("writers", []string{"api", "bot", "cli"})},
		{"collector writes", "isp.name", "writer \"collector\"", set("writers", []string{"api", "collector"})},
		{"unsorted writers", "isp.name", "not sorted", set("writers", []string{"cli", "api"})},
		{"enum default not allowed", "network.mode", "not an allowed word", set("default", "router")},
		{"unknown type", "isp.name", "type", set("type", "text")},
		{"unknown member", "isp.name", "unknown field", set("colour", "red")},
		{"both default and rule", "isp.name", "both default", set("default_rule", "generated")},
		{"no default", "isp.name", "no default", func(m map[string]any) { delete(m, "default") }},
		{"alias to nothing", "speedtest.idle_threshold_mode", "alias_of", set("alias_of", "traffic_gate.nothing")},
		{"bad doc key", "isp.name", "doc", set("doc", "config.isp.other")},
		{"min above max", "iperf.duration", "min", set("min", 99)},
		{"unknown check", "system.box_id", "check", set("checks", []string{"looks_fine"})},
		{"compat-ignored key with a writer", "system.data_dir", "writers but no write_rule", set("writers", []string{"api"})},
		{"removed key written by usb", "system.sqm_algorithm", "only by Remove", set("writers", []string{"api", "cli", "usb"})},
		// review round 1: a write_rule names its writers exactly; no value text holds a control
		// character or a line break (F-04a 3.3)
		{"write_rule with other writers", "web.admin_password", "write_rule", set("writers", []string{"api", "migration"})},
		{"write_rule on an active key", "isp.name", "write_rule", set("write_rule", "migration_only")},
		{"compat key with writers and a rule", "web.terminal_enabled", "write_rule", func(m map[string]any) {
			m["writers"], m["write_rule"] = []string{"api", "cli", "usb"}, "migration_only"
		}},
		{"line break in a default", "isp.name", "control character", set("default", "a\nb")},
		{"control character in a default", "isp.name", "control character", set("default", "a\x01b")},
		{"line separator in a failsafe", "usb_import.enabled", "control character", set("failsafe", "fal\u2028se")},
		{"control character in an enum word", "network.mode", "control character", func(m map[string]any) {
			m["allowed"] = append(m["allowed"].([]any), "x\ty")
		}},
		{"control character in an alias", "logging.level", "control character", set("aliases", map[string]string{"CR\nIT": "CRITICAL"})},
		{"control character in an alternative", "data_cap.lag_mb", "control character",
			set("alternatives", []map[string]string{{"word": "0\x7f", "means": ""}})},
		{"detect on a non-interface key", "isp.name", "detect", func(m map[string]any) {
			delete(m, "default")
			m["default_rule"] = "detect"
		}},
	}
}

// TestParseRefuses: every check of the generator refuses its fault (each case plants one).
func TestParseRefuses(t *testing.T) {
	k, r, c := realFiles(t)
	for _, tc := range refuseCases() {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(mutateKey(t, k, tc.key, tc.f), r, c)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err %v, want one with %q", err, tc.want)
			}
		})
	}
}

func TestParseRefusesFileFaults(t *testing.T) {
	k, r, c := realFiles(t)
	dup := bytes.Replace(k, []byte(`"format": 1,`), []byte(`"format": 1, "format": 1,`), 1)
	deep := []byte(strings.Repeat("[", maxDepth+2) + strings.Repeat("]", maxDepth+2))
	cases := []struct {
		name          string
		keys, rules   []byte
		codes, wanted []byte
	}{
		{"duplicate member", dup, r, c, []byte("twice")},
		// encoding/json matches member names in any case: a case variant is a duplicate
		{"case-variant member", bytes.Replace(k, []byte(`"access_key": true,`), []byte(`"ACCESS_KEY": false, "access_key": true,`), 1),
			r, c, []byte("twice")},
		{"trailing data", append(bytes.Clone(k), []byte(" {}")...), r, c, []byte("after the JSON value")},
		{"too large", make([]byte, MaxFileBytes+1), r, c, []byte("more than")},
		{"nested too deep", deep, r, c, []byte("deeper")},
		{"wrong schema", bytes.Replace(k, []byte(KeysSchema), []byte("meta/x.json"), 1), r, c, []byte("$schema")},
		{"rule names an unknown key", k, bytes.Replace(r, []byte(`"proxy.username"`), []byte(`"proxy.nobody"`), 1), c,
			[]byte("rules.json")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse(tc.keys, tc.rules, tc.codes)
			if err == nil || !strings.Contains(err.Error(), string(tc.wanted)) {
				t.Errorf("err %v, want one with %q", err, tc.wanted)
			}
		})
	}
}

func TestGoName(t *testing.T) {
	for in, want := range map[string]string{"guest_wifi": "GuestWifi", "wan2_ip": "WAN2IP", "802.3ad": "8023ad",
		"allowed_chat_ids": "AllowedChatIDs", "subnet_ipv6": "SubnetIPv6", "upnp": "UPnP", "share_wireguard_qr": "ShareWireguardQR"} {
		if got := GoName(in); got != want {
			t.Errorf("GoName(%q) = %q, want %q", in, got, want)
		}
	}
}

// smallKeys is a valid keys.json of two keys, the seed of FuzzParseKeys.
func smallKeys() []byte {
	return []byte(`{"$schema":"meta/config-keys.schema.json","format":1,"keys":{` +
		`"isp.name":{"type":"str","maxlen":128,"default":"","class":"plain","status":"active","owner":"R-01",` +
		`"doc":"config.isp.name","python":"none","writers":["api","cli"],"apply":"live","confirm":"none"},` +
		`"isp.kind":{"type":"enum","allowed":["a","b"],"aliases":{"x":"a"},"default":"a","class":"plain",` +
		`"status":"active","owner":"R-01","doc":"config.isp.kind","python":"none","writers":["api"],` +
		`"apply":"live","confirm":"none"}},"sections":{"isp":{"status":"known","owner":"R-01","doc":"config.isp"}}}`)
}

func noRules() []byte {
	return []byte(`{"$schema":"meta/config-rules.schema.json","format":1,"rules":[]}`)
}

// FuzzParseKeys fuzzes the generator's reader of keys.json (REQ-RM-1078): any input is refused
// with an error or parsed into a spec that generates the same source twice, and that source is
// a Go file of package schema with exactly the generator's functions, no import and no directive
// (a hostile text cannot add code: every text is a quoted literal, every name a sanitised
// identifier). It never panics. The seeds are small documents so that each run is fast;
// TestParseRealFiles covers the table.
func FuzzParseKeys(f *testing.F) {
	codes := specFile(f, "codes.json")
	f.Add(smallKeys())
	f.Add([]byte(`{"$schema":"meta/config-keys.schema.json","format":1,"keys":{},"sections":{}}`))
	f.Add([]byte(`{"keys":{"a.b":{"type":"list<enum>","allowed":[]}}}`))
	f.Add(bytes.Replace(smallKeys(), []byte(`"default":""`), []byte(`"default":"*/ //go:generate x \" `+"`"+`"`), 1))
	f.Fuzz(func(t *testing.T, keys []byte) {
		spec, err := Parse(keys, noRules(), codes)
		if err != nil || len(spec.Keys) > 8 {
			return
		}
		a, errA := Generate(spec)
		b, errB := Generate(spec)
		if (errA == nil) != (errB == nil) || !bytes.Equal(a, b) {
			t.Fatalf("Generate is not deterministic")
		}
		if errA == nil {
			checkGenerated(t, a)
		}
	})
}

// generatedFuncs are the functions the generator writes.
func generatedFuncs() []string {
	return []string{"keyRows", "sectionRows", "ruleRows", "codeRows", "codeLists", "Defaults"}
}

func checkGenerated(t *testing.T, src []byte) {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "spec_gen.go", src, parser.ParseComments)
	if err != nil || file.Name.Name != "schema" || len(file.Imports) != 0 {
		t.Fatalf("not a Go file of package schema without imports: %v", err)
	}
	for _, d := range file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && (fn.Recv != nil || !slices.Contains(generatedFuncs(), fn.Name.Name)) {
			t.Fatalf("a function the generator does not write: %s", fn.Name.Name)
		}
	}
	for _, g := range file.Comments {
		for _, c := range g.List {
			if strings.HasPrefix(c.Text, "//go:") || strings.HasPrefix(c.Text, "//line ") || strings.HasPrefix(c.Text, "/*") {
				t.Fatalf("a directive or block comment in the output: %q", c.Text)
			}
		}
	}
}

func TestSmallSeedIsValid(t *testing.T) {
	spec, err := Parse(smallKeys(), noRules(), specFile(t, "codes.json"))
	if err != nil || len(spec.Keys) != 2 {
		t.Fatalf("the fuzz seed must parse: %v", err)
	}
	if _, err := Generate(spec); err != nil {
		t.Fatal(err)
	}
}
