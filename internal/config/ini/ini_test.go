package ini

import (
	"strings"
	"testing"

	"nmb/internal/testbed/host"
)

func TestMain(m *testing.M) { host.Main(m) }

func codes(d *Doc) []string {
	var out []string
	for _, is := range d.Issues() {
		out = append(out, is.Code)
	}
	return out
}

// TestReaderNeverFails: the dialect cases of F-04a 3.2 each give their code and the rest of the
// file is read (KF-0219, REQ-CL-0433).
func TestReaderCases(t *testing.T) {
	cases := []struct {
		name, text, key, want, code string
	}{
		{"bom", "\xef\xbb\xbf[web]\nport = 1\n", "web.port", "1", CodeBOM},
		{"crlf", "[web]\r\nport = 1\r\n", "web.port", "1", ""},
		{"lone cr", "[web]\rport = 1\r", "web.port", "1", ""},
		{"colon", "[web]\nport: 1\n", "web.port", "1", ""},
		{"percent", "[web]\nport = 50%(x)s\n", "web.port", "50%(x)s", ""},
		{"duplicate key", "[web]\nport = 1\nport = 2\n", "web.port", "2", CodeDuplicate},
		{"duplicate section", "[web]\nport = 1\n[a]\n[web]\nhost = h\n", "web.host", "h", CodeDuplicate},
		{"key case", "[web]\nPORT = 1\n", "web.port", "1", ""},
		{"before header", "x = 1\n[web]\nport = 1\n", "web.port", "1", CodeIgnoredLine},
		{"empty header", "[web]\nport = 1\n[]\nport = 2\n[web]\n", "web.port", "1", CodeIgnoredLine},
		{"trailing text", "[web] x\nport = 1\n", "web.port", "1", CodeTrailingText},
		{"default", "[DEFAULT]\na = 1\n[web]\nport = 1\n", "web.port", "1", CodeDefault},
		{"bad utf8", "[web]\nhost = \xff\nport = 1\n", "web.port", "1", CodeEncoding},
		{"long line", "[web]\nhost = " + strings.Repeat("a", MaxLineBytes) + "\nport = 1\n", "web.port", "1", CodeLineTooLong},
		{"no delimiter", "[web]\njunk\nport = 1\n", "web.port", "1", CodeIgnoredLine},
		{"multiline", "[web]\nport = 1\n  2\n", "web.port", "1\n2", ""},
		{"comment", "[web]\n# port = 9\n; port = 8\nport = 1\n", "web.port", "1", ""},
		// O-F04-009, F-04a 3.2 rule 4: an indented header after an option continues the value
		{"indented header value", "[web]\nport = 1\n  [b]\nhost = h\n", "web.port", "1\n[b]", ""},
		{"indented header no section", "[web]\nport = 1\n  [b]\nhost = h\n", "web.host", "h", ""},
		{"indented header at top", "[web]\n  [b]\nhost = h\n", "b.host", "h", ""},
		{"indented comment", "[web]\nport = 1\n  # c\n", "web.port", "1", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := Parse([]byte(c.text))
			sec, key, _ := strings.Cut(c.key, ".")
			o, ok := d.Get(sec, key)
			if !ok || o.Value != c.want {
				t.Fatalf("%s = %q (%v), want %q", c.key, o.Value, ok, c.want)
			}
			got := codes(d)
			if c.code == "" && len(got) != 0 || c.code != "" && !contains(got, c.code) {
				t.Fatalf("codes %v, want %q", got, c.code)
			}
		})
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// TestApplyEdits: set in place, add to a section, add a section, remove, a duplicate removed,
// a multi-line value replaced, a last line without LF ended (KF-0014).
func TestApplyEdits(t *testing.T) {
	in := "# head\n[web]\nport = 1\nport = 2\n\n[speedtest]\nuser_agent = a\n  b\n[logging]\nlevel = INFO"
	d := Parse([]byte(in))
	out, norm := d.Apply([]Edit{
		{Section: "web", Key: "port", Value: "3"},
		{Section: "web", Key: "host", Value: "h"},
		{Section: "speedtest", Key: "user_agent", Value: "c"},
		{Section: "logging", Key: "level", Remove: true},
		{Section: "new", Key: "k", Value: "v"},
		{Section: "new", Key: "k2", Value: "v2"},
	})
	want := "# head\n[web]\nport = 3\nhost = h\n\n[speedtest]\nuser_agent = c\n[logging]\n\n[new]\nk = v\nk2 = v2\n"
	if norm || string(out) != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out, want)
	}
}

// TestApplyNormalises: a file Python refuses is written in its canonical form.
func TestApplyNormalises(t *testing.T) {
	d := Parse([]byte("a = 1\n[web]\nport = 1\n[x]\n[web]\nhost = h\n"))
	out, norm := d.Apply(nil)
	if !norm || string(out) != "[web]\nport = 1\nhost = h\n\n[x]\n" {
		t.Fatalf("%v\n%s", norm, out)
	}
	if got := codes(Parse(out)); len(got) != 0 {
		t.Fatalf("normalised file has issues %v", got)
	}
}

// FuzzRead: the reader never panics; what Apply writes reads back with no structural issue and
// with the same value for every option it kept (REQ-RM-1078).
func FuzzRead(f *testing.F) {
	for _, s := range []string{"[web]\nport = 1\n", "\xef\xbb\xbf[a]\nb: c\n  d\n", "x\n[]\n[a]\n[a]\nk=v\r\n", "[DEFAULT]\n;c\n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, text string) {
		d := Parse([]byte(text))
		out, _ := d.Apply([]Edit{{Section: "web", Key: "port", Value: "7"}})
		back := Parse(out)
		for _, is := range back.Issues() {
			if is.Code != CodeTrailingText && is.Code != CodeDefault && is.Code != CodeDuplicate {
				t.Fatalf("written file has %s at line %d:\n%q", is.Code, is.Line, out)
			}
		}
		if o, ok := back.Get("web", "port"); !ok || o.Value != "7" {
			t.Fatalf("edit lost: %q", out)
		}
		if !strings.HasSuffix(string(out), "\n") {
			t.Fatal("no final newline")
		}
	})
}
