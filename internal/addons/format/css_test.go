package format

import (
	"encoding/base64"
	"strconv"
	"strings"
	"testing"
)

// png1 is the 8-byte PNG signature and four bytes: enough for the magic-number check.
var png1 = base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nabcd"))

func TestCanonCSSRefuses(t *testing.T) {
	cases := []struct{ in, code string }{
		{`@import "x.css";`, "css_at_rule"},
		{`@IMPORT url("data:image/png;base64,` + png1 + `");`, "css_at_rule"},
		{`@font-face{font-family:x;src:url("data:image/png;base64,` + png1 + `")}`, "css_at_rule"},
		{`@charset "utf-8";`, "css_at_rule"},
		{`@namespace x;`, "css_at_rule"},
		{`a{background:url(https://evil.example/x.png)}`, "css_url"},
		{`a{background:url("https://evil.example/x.png")}`, "css_url"},
		{`a{background:URL('//evil.example/x')}`, "css_url"},
		{`a{background:url("data:image/svg+xml;base64,PHN2Zz4=")}`, "css_url"},
		{`a{background:url("data:image/png;base64,` + base64.StdEncoding.EncodeToString([]byte("GIF89a")) + `")}`, "css_url"},
		{`a{background:url("data:text/html;base64,` + png1 + `")}`, "css_url"},
		{`a{background:url("data:image/png;base64,` + strings.Repeat("A", 20000) + `")}`, "css_url"},
		{`a{width:expression(alert(1))}`, "css_word"},
		{`a{width:EXPRESSION(1)}`, "css_word"},
		{`a{-moz-binding:x}`, "css_word"},
		{`a{behavior:x}`, "css_word"},
		{`a{background:javascript}`, "css_word"},
		{`a{background:image-set("x.png" 1x)}`, "css_function"},
		{`a{content:attr(title)}`, "css_function"},
		{`a{padding:env(safe-area-inset-top)}`, "css_function"},
		{`a{color:red}\75rl(x)`, "backslash"},
		{`</style><script>`, "css_char"},
		{"a{color:réd}", "not_ascii"},
		{"a{color:red}\x00", "control_char"},
		{`a{color:red`, "syntax"},
		{`a{color:red}}`, "syntax"},
		{`a{content:"x}`, "syntax"},
		{`a{content:"@import"}`, "css_char"},
		{`a{content:"(x)"}`, "css_char"},
		{`/* open`, "syntax"},
		{`a{b{c{d{color:red}}}}`, "depth"},
		{strings.Repeat("a", CSSLimit+1), "too_large"},
	}
	for _, c := range cases {
		_, is, ok := CanonCSS([]byte(c.in))
		if ok || CodeWord(is.Code) != c.code {
			t.Errorf("%q: got ok=%v %s, want %s", c.in, ok, CodeWord(is.Code), c.code)
		}
	}
}

func TestCanonCSSWrites(t *testing.T) {
	cases := []struct{ in, out string }{
		{"a  >  b { color : red ; }", "a > b{color : red;}\n"},
		{"/* c */ .x/**/.y{ }", ".x .y{}\n"},
		{"@MEDIA (max-width: 40rem) { .menu { display:none } }", "@media (max-width: 40rem){.menu{display:none}\n}\n"},
		{"a{width:CALC(1px + 2px)}", "a{width:calc(1px + 2px)}\n"},
		{"a{background:url( 'data:image/png;base64," + png1 + "' )}", `a{background:url("data:image/png;base64,` + png1 + `")}` + "\n"},
		{".p{clip-path:polygon(0 0,100% 0,95% 100%,0 100%)}", ".p{clip-path:polygon(0 0,100% 0,95% 100%,0 100%)}\n"},
		{"", ""},
	}
	for _, c := range cases {
		got, is, ok := CanonCSS([]byte(c.in))
		if !ok || got != c.out {
			t.Errorf("%q: got %q ok=%v %s, want %q", c.in, got, ok, CodeWord(is.Code), c.out)
		}
		if again, _, _ := CanonCSS([]byte(got)); again != got {
			t.Errorf("%q: canonical form is not a fixed point: %q", got, again)
		}
	}
}

func TestImagesLimitInAll(t *testing.T) {
	img := base64.StdEncoding.EncodeToString(append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, ImageLimit-8)...))
	one := `.a{background:url("data:image/png;base64,` + img + `")}`
	if _, _, ok := CanonCSS([]byte(one)); !ok {
		t.Fatal("one image at the limit must pass")
	}
	if _, is, ok := CanonCSS([]byte(one + one + `.b{background:url("data:image/png;base64,` + png1 + `")}`)); ok || CodeWord(is.Code) != "css_url" {
		t.Fatalf("three images over ImagesLimit: ok=%v %s", ok, CodeWord(is.Code))
	}
}

const pkgManifest = `{"format": "nmb-theme/2", "id": "slate", "name": "Slate", "version": "1.0.0", "tokens": 1, "layout": "top",
"density": "compact", "icons": "line",
"colors": {"bg": "#0b101b", "surface": "#0b101b", "surface_alt": "#111827", "border": "#1f2a3d", "field_border": "#566f9c",
"text": "#f1f5f9", "text_muted": "#8fa0ba", "accent": "#38bdf8", "on_accent": "#0b101b", "focus": "#38bdf8",
"ok": "#34d399", "warn": "#fbbf24", "fail": "#f87171", "info": "#93c5fd", "skeleton": "#1a2233"}}`

func TestPackage(t *testing.T) {
	r := CheckTheme([]byte(pkgManifest + CSSSeparator + ".top { border-radius: 0 }"))
	if !r.Accepted() || !r.Theme.Package || Word(Layouts(), r.Theme.Layout) != "top" || Word(Densities(), r.Theme.Density) != "compact" ||
		Word(IconSets(), r.Theme.Icons) != "line" || r.Theme.CSS != ".top{border-radius: 0}\n" {
		t.Fatalf("package: %s %+v", codes(r), r.Theme)
	}
	canon := Canonical(&r.Theme)
	again := CheckTheme(canon)
	if !again.Accepted() || string(Canonical(&again.Theme)) != string(canon) {
		t.Fatalf("canonical package is not a fixed point: %s\n%s", codes(again), canon)
	}
	v, err := ReadVerdict(KindTheme, WriteVerdict(KindTheme, &r))
	if err != nil || v.Theme != r.Theme {
		t.Fatalf("verdict round trip: %v", err)
	}
	bad := []struct{ in, want string }{
		{strings.Replace(pkgManifest, `"top"`, `"floating"`, 1), "layout"},
		{strings.Replace(pkgManifest, `"layout": "top",`, ``, 1), "missing_member"},
		{valid + CSSSeparator + "a{}", "format"},
		{strings.Replace(pkgManifest, `"slate"`, `"classic-router"`, 1), "id_reserved"},
	}
	for _, b := range bad {
		if got := codes(CheckTheme([]byte(b.in))); !strings.HasPrefix(got, b.want+"@") {
			t.Errorf("got %s, want %s", got, b.want)
		}
	}
	sheetAt := len(pkgManifest) + len(CSSSeparator)
	if got := codes(CheckTheme([]byte(pkgManifest + CSSSeparator + "a{}@import 'x';"))); got != "css_at_rule@"+strconv.Itoa(sheetAt+3) {
		t.Errorf("a sheet issue's offset counts from the file's start: %s", got)
	}
}

func TestVerdictRefusesUncanonicalSheet(t *testing.T) {
	r := CheckTheme([]byte(pkgManifest + CSSSeparator + "a{color:red}"))
	out := string(WriteVerdict(KindTheme, &r))
	for _, sheet := range []string{"a { color:red }", "@import 'x';", "a{color:red"} {
		forged := strings.Replace(out, base64.StdEncoding.EncodeToString([]byte(r.Theme.CSS)), base64.StdEncoding.EncodeToString([]byte(sheet)), 1)
		if _, err := ReadVerdict(KindTheme, []byte(forged)); err == nil {
			t.Errorf("a verdict with sheet %q must be refused", sheet)
		}
	}
	if _, err := ReadVerdict(KindTheme, []byte(strings.Replace(out, "\n1 1 1\n", "\n2 1 1\n", 1))); err == nil {
		t.Error("a layout index outside the list must be refused")
	}
}

// FuzzCanonCSS: never a panic; an accepted sheet's canonical form is a fixed point and carries
// nothing that can fetch, run or close a tag.
func FuzzCanonCSS(f *testing.F) {
	for _, s := range []string{"a{color:red}", "@media (x){.a{b:c}}", `a{background:url("data:image/png;base64,` + png1 + `")}`,
		"/*x*/a  b{}", `@import "x";`, "a{b:expression(1)}", `a{font-family:"Segoe UI",sans-serif}`} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		out, _, ok := CanonCSS(b)
		if !ok {
			return
		}
		if again, _, ok2 := CanonCSS([]byte(out)); !ok2 || again != out {
			t.Fatalf("not a fixed point: %q -> %q", out, again)
		}
		low := strings.ToLower(out)
		for _, bad := range []string{"@import", "@font-face", "expression", "javascript", "<", "\\", "binding", "behavior"} {
			if strings.Contains(low, bad) {
				t.Fatalf("%q survived in %q", bad, out)
			}
		}
	})
}

func TestSeparatorLength(t *testing.T) {
	if len(CSSSeparator) != sepLen {
		t.Fatal("sepLen must be len(CSSSeparator)")
	}
}
