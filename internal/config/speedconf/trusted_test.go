//go:build !router

package speedconf

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Package S-02w (verify B2): [web] trusted_interfaces is taken only as a plain list of valid
// interface names; anything else gives no list and a code that says why.

func TestParseTrustedNames(t *testing.T) {
	for _, c := range []struct {
		value string
		want  []string
		code  string
	}{
		{"eth0", []string{"eth0"}, ""},
		{"eth0, wlan0 tailscale0", []string{"eth0", "wlan0", "tailscale0"}, ""},
		{"br-lan,enp3s0.10", []string{"br-lan", "enp3s0.10"}, ""},
		{"eth0 # the LAN", nil, TrustedInlineComment},
		{"eth0 ; the LAN", nil, TrustedInlineComment},
		{"", nil, TrustedEmpty},
		{" , ", nil, TrustedEmpty},
		{"eth/0", nil, TrustedBadName},
		{"eth:0", nil, TrustedBadName},
		{"..", nil, TrustedBadName},
		{"a234567890123456", nil, TrustedBadName}, // 16 bytes: over IFNAMSIZ-1
		{"a23456789012345", []string{"a23456789012345"}, ""},
		{"eth0 é", nil, TrustedBadName},
	} {
		got, code := ParseTrusted(c.value)
		if !slices.Equal(got, c.want) || code != c.code {
			t.Errorf("ParseTrusted(%q) = %v, %q; want %v, %q", c.value, got, code, c.want, c.code)
		}
	}
}

func TestParseTrustedBound(t *testing.T) {
	names := make([]string, maxTrusted)
	for i := range names {
		names[i] = "if" + string(rune('a'+i))
	}
	if got, code := ParseTrusted(strings.Join(names, ",")); len(got) != maxTrusted || code != "" {
		t.Fatalf("%d names: %v %q", maxTrusted, got, code)
	}
	if got, code := ParseTrusted(strings.Join(append(names, "ifz"), ",")); got != nil || code != TrustedTooMany {
		t.Fatalf("%d names: %v %q, want too_many", maxTrusted+1, got, code)
	}
}

// trustedFile writes nmb.conf in a folder of the test's own and reads the key from it.
func trustedFile(t *testing.T, text string) ([]string, string) {
	t.Helper()
	return TrustedInterfaces(confDir(t, text)) // (t.TempDir's folder may be group-writable under umask 002)
}

func TestTrustedInterfacesFile(t *testing.T) {
	for _, c := range []struct {
		text string
		want []string
		code string
	}{
		{"[web]\nenabled = true\ntrusted_interfaces = eth0, wlan0\n", []string{"eth0", "wlan0"}, ""},
		{"[web]\nTrusted_Interfaces: eth0\n", []string{"eth0"}, ""},
		{"[web]\ntrusted_interfaces = eth0\ntrusted_interfaces = wlan0\n", []string{"wlan0"}, ""}, // the last counts
		{"[web]\ntrusted_interfaces = eth0\n  wlan0\n", nil, TrustedContinued},
		{"[web]\ntrusted_interfaces = eth0 # mine\n", nil, TrustedInlineComment},
		{"[iperf]\ntrusted_interfaces = eth0\n", nil, ""}, // another section's key
		{"[web]\nenabled = true\n", nil, ""},
		{"[web]\n# trusted_interfaces = eth0\n", nil, ""},
	} {
		got, code := trustedFile(t, c.text)
		if !slices.Equal(got, c.want) || code != c.code {
			t.Errorf("%q: %v, %q; want %v, %q", c.text, got, code, c.want, c.code)
		}
	}
	if got, code := TrustedInterfaces(Source{Folder: filepath.Join(t.TempDir(), "none"), Owner: 0}); got != nil || code != "" {
		t.Errorf("no file: %v %q", got, code)
	}
}

func TestTrustedInterfacesWrongOwnerRefused(t *testing.T) {
	src := confDir(t, "[web]\ntrusted_interfaces = eth0\n")
	if got, code := TrustedInterfaces(Source{Folder: src.Folder, Owner: src.Owner + 1}); got != nil || code != TrustedUnreadable { // #nosec G115
		t.Fatalf("a file of another owner: %v %q, want unreadable", got, code)
	}
}

func FuzzParseTrusted(f *testing.F) {
	for _, s := range []string{"eth0", "eth0, wlan0", "eth0 # x", "", "a/b", strings.Repeat("e,", 20)} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, value string) {
		names, code := ParseTrusted(value)
		if (names == nil) == (code == "") {
			t.Fatalf("%q: names %v with code %q", value, names, code)
		}
		if len(names) > maxTrusted {
			t.Fatalf("%q: %d names", value, len(names))
		}
		for _, n := range names {
			if !ifName(n) || strings.ContainsAny(n, ",#; \t") {
				t.Fatalf("%q: name %q", value, n)
			}
		}
	})
}
