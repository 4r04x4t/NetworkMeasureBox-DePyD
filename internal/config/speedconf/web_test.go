package speedconf

import (
	"testing"

	"nmb/internal/config/schema"
)

// RTWEB-R13 (RT-WEB-1 round 2, owner decision A): the web port is off unless the file itself
// says enabled; the schema's default (true, the full build's) is never applied, and a file that
// cannot be read or a value that is not a bool keeps it off.
func TestWebEnabledOnlyFromTheFile(t *testing.T) {
	cases := []struct {
		name, text string
		want       bool
		issue      string
	}{
		{"no file", "", false, ""},
		{"no section", "[iperf]\nenabled = yes\n", false, ""},
		{"section without the key", "[web]\nport = 80\n", false, ""},
		{"another key of [web] is not reported", "[web]\nport = 80\nport = 81\nbogus = 1\n", false, ""},
		{"[Web] is another section", "[Web]\nenabled = true\n", false, ""},
		{"true", "[web]\nenabled = true\n", true, ""},
		{"yes", "[web]\nEnabled: yes\n", true, ""},
		{"false", "[web]\nenabled = false\n", false, ""},
		{"not a bool", "[web]\nenabled = maybe\n", false, string(codeType)},
		{"multiline", "[web]\nenabled = true\n  more\n", false, CodeMultiline},
		{"the last counts", "[web]\nenabled = true\nenabled = no\n", false, CodeDuplicateKey},
	}
	for _, c := range cases {
		s := Read(confDir(t, c.text))
		if s.Web.Enabled != c.want {
			t.Errorf("%s: enabled %v, want %v", c.name, s.Web.Enabled, c.want)
		}
		got := ""
		for _, i := range s.Issues {
			if i.Section == "web" {
				got = i.Code
			}
		}
		if got != c.issue {
			t.Errorf("%s: issue %q, want %q (%v)", c.name, got, c.issue, s.Issues)
		}
	}
	if s := defaultsOf(t); s.Web.Enabled {
		t.Error("missing folder: enabled")
	}
	src := confDir(t, "")
	writeConf(t, src.Folder, "[web]\nenabled = true\n", 0o666) // writable by others: unreadable
	if s := Read(src); s.State != StateUnreadable || s.Web.Enabled {
		t.Errorf("unreadable file: state %s enabled %v", s.State, s.Web.Enabled)
	}
}

// The key this reader takes without its generated row is the schema's web.enabled, a bool.
func TestWebKeyIsTheSchemas(t *testing.T) {
	k, ok := schema.Load().Lookup(webSection + "." + webKey)
	if !ok || k.Type != "bool" || k.Section != webSection || k.Key != webKey {
		t.Fatalf("schema row %+v %v", k, ok)
	}
}
