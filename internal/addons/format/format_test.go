package format

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// valid is a theme that passes (the official navy file's values, in file order).
const valid = `{"format": "nmb-theme/1", "id": "navy", "name": "Navy", "version": "1.0.0", "licence": "MIT", "tokens": 1,
"colors": {"bg": "#0b101b", "surface": "#0b101b", "surface_alt": "#111827", "border": "#1f2a3d", "field_border": "#566f9c",
"text": "#f1f5f9", "text_muted": "#8fa0ba", "accent": "#38bdf8", "on_accent": "#0b101b", "focus": "#38bdf8",
"ok": "#34d399", "warn": "#fbbf24", "fail": "#f87171", "info": "#93c5fd", "skeleton": "#1a2233"}}`

func with(old, repl string) string { return strings.Replace(valid, old, repl, 1) }

func codes(r Result) string {
	var b []string
	for _, is := range r.Issues {
		b = append(b, fmt.Sprintf("%s@%d", CodeWord(is.Code), is.At))
	}
	return strings.Join(b, " ")
}

func TestLinTable(t *testing.T) {
	var sum uint64
	var text strings.Builder
	for _, v := range lin {
		sum += v
		fmt.Fprintf(&text, "%d\n", v)
	}
	h := sha256.Sum256([]byte(text.String()))
	if sum != 5217863 || hex.EncodeToString(h[:]) != "b2e82b12d305c195aca7a67fe9d7e2f379ffd9256fe86dba900261cedbc55172" {
		t.Fatalf("LIN table differs from brief P-09 4.6: sum %d", sum)
	}
}

func TestContrastInteger(t *testing.T) {
	g := func(v uint8) RGB { return RGB{v, v, v} }
	if Text45(g(0x77), g(0x07)) {
		t.Error("#777777 on #070707 (4.4983) must be refused")
	}
	if !Text45(g(255), g(0)) || !Line3(g(0x75), g(0)) || Line3(g(0x22), g(0)) {
		t.Error("threshold cases")
	}
	if !DarkScheme(g(0)) || DarkScheme(g(255)) {
		t.Error("colour scheme of black and white")
	}
}

func TestVectors(t *testing.T) {
	big := strings.Repeat(" ", ThemeLimit+1)
	cases := []struct{ in, want string }{
		{"", "empty@0"},
		{big, fmt.Sprintf("too_large@%d", ThemeLimit)},
		{"\xef\xbb\xbf" + valid, "not_ascii@0"},
		{with(`"Navy"`, "\"Na\x1b[2Jvy\""), "control_char@" + fmt.Sprint(strings.Index(valid, `"Navy"`)+3)},
		{with(`"#0b101b"`, "\"\\u0023000000\""), "backslash@" + fmt.Sprint(strings.Index(valid, `"#0b101b"`)+1)},
		{"  \n ", "syntax@4"},
		{"[]", "syntax@0"},
		{with(`"tokens": 1`, `"tokens": 007`), "syntax@" + fmt.Sprint(strings.Index(valid, `"tokens": 1`)+11)},
		{with(`"tokens": 1`, `"tokens": 1.5`), "syntax@" + fmt.Sprint(strings.Index(valid, `"tokens": 1`)+11)},
		{with(`"tokens": 1`, `"tokens": null`), "syntax@" + fmt.Sprint(strings.Index(valid, `"tokens": 1`)+10)},
		{valid + "x", "syntax@" + fmt.Sprint(len(valid))},
		{`{"a":{"b":{"c":{}}}}`, "depth@15"},
		{with(`"name"`, `"`+strings.Repeat("n", 65)+`"`), "string_length@" + fmt.Sprint(strings.Index(valid, `"name"`)+65)},
		{with(`"id": "navy"`, `"id": "navy", "id": "x"`), "duplicate_member@" + fmt.Sprint(strings.Index(valid, `"id"`)+14)},
		{with(`"licence": "MIT", `, `"licence": "MIT", "<img src=x onerror=alert(1)>": 1, `), "unknown_member@" + fmt.Sprint(strings.Index(valid, `"tokens"`))},
		{with(`"id": "navy"`, `"id": "amoled"`), "id_reserved@" + fmt.Sprint(strings.Index(valid, `"navy"`))},
		{with(`"id": "navy"`, `"id": "../x"`), "id_grammar@" + fmt.Sprint(strings.Index(valid, `"navy"`))},
		{with(`"Navy"`, `"<b>x</b>"`), "name@" + fmt.Sprint(strings.Index(valid, `"Navy"`))},
		{with(`"1.0.0"`, `"1.0.0.0"`), "version@" + fmt.Sprint(strings.Index(valid, `"1.0.0"`))},
		{with(`"MIT"`, `"mit"`), "licence_id@" + fmt.Sprint(strings.Index(valid, `"MIT"`))},
		{with(`"tokens": 1`, `"tokens": 2`), "other_version@" + fmt.Sprint(strings.Index(valid, `"tokens": 1`)+10)},
		{with(`"tokens": 1`, `"tokens": "1"`), "type@" + fmt.Sprint(strings.Index(valid, `"tokens": 1`)+10)},
		{with(`nmb-theme/1`, `nmb-colors/1`), "kind_mismatch@" + fmt.Sprint(strings.Index(valid, `"nmb-theme/1"`))},
		{with(`nmb-theme/1`, `nmb-theme/9`), "format@" + fmt.Sprint(strings.Index(valid, `"nmb-theme/1"`))},
		{with(`"#0b101b"`, `"url(//x)"`), "color@" + fmt.Sprint(strings.Index(valid, `"#0b101b"`))},
		{with(`"#0b101b"`, `"var(--a)"`), "color@" + fmt.Sprint(strings.Index(valid, `"#0b101b"`))},
		{with(`"#f1f5f9"`, `"#111111"`), "contrast@" + fmt.Sprint(strings.Index(valid, `"#f1f5f9"`))},
		{with(`"#566f9c"`, `"#0b101b"`), "contrast@" + fmt.Sprint(strings.Index(valid, `"#566f9c"`))},
	}
	for _, c := range cases {
		if got := codes(CheckTheme([]byte(c.in))); got != c.want {
			t.Errorf("%.40q: got %q want %q", c.in, got, c.want)
		}
	}
}

func TestMissingMemberAndOrder(t *testing.T) {
	in := `{"format": "nmb-theme/1", "name": "x", "version": "1", "tokens": 1, "css": "a", "colors": {"bg": "red"}}`
	r := CheckTheme([]byte(in))
	if len(r.Issues) != 8 || CodeWord(r.Issues[0].Code) != "missing_member" || r.Issues[0].At != uint16(len(in)-1) { // #nosec G115 -- small test values; a Linux uid fits uint32
		t.Fatalf("got %s", codes(r))
	}
	if CodeWord(r.Issues[1].Code) != "color" {
		t.Fatalf("table order: got %s", codes(r))
	}
}

func TestIssuesCarryNoFileBytes(t *testing.T) {
	r := CheckTheme([]byte(with(`"tokens": 1`, `"tokens": 1, "<img src=x onerror=alert(1)>": 1`)))
	v := WriteVerdict(KindTheme, &r)
	if bytes.Contains(v, []byte("img")) || !strings.HasPrefix(string(v), "nmb-verdict/1\ntheme\nrefused\n") {
		t.Fatalf("verdict %q", v)
	}
}

func TestCanonicalFixedPoint(t *testing.T) {
	r := CheckTheme([]byte(strings.ToUpper(valid[:0]) + strings.ReplaceAll(valid, "\n", "\r\n\t")))
	if !r.Accepted() {
		t.Fatal(codes(r))
	}
	c := Canonical(&r.Theme)
	r2 := CheckTheme(c)
	if !r2.Accepted() || !bytes.Equal(Canonical(&r2.Theme), c) || r2.Theme != r.Theme {
		t.Fatal("canonical form is not a fixed point")
	}
}

func TestVerdictRoundTrip(t *testing.T) {
	r := CheckTheme([]byte(valid))
	got, err := ReadVerdict(KindTheme, WriteVerdict(KindTheme, &r))
	if err != nil || got.Theme != r.Theme {
		t.Fatalf("accepted: %v", err)
	}
	bad := CheckTheme([]byte("x"))
	got, err = ReadVerdict(KindTheme, WriteVerdict(KindTheme, &bad))
	if err != nil || codes(got) != "syntax@0" {
		t.Fatalf("refused: %v %s", err, codes(got))
	}
}

func TestVerdictHostile(t *testing.T) {
	good := string(WriteVerdict(KindTheme, func() *Result { r := CheckTheme([]byte(valid)); return &r }()))
	lines := strings.Split(good, "\n")
	set := func(i int, s string) string {
		l := append([]string{}, lines...)
		l[i] = s
		return strings.Join(l, "\n")
	}
	nums := strings.Split(lines[7], " ")
	hostile := []string{
		"", good[:len(good)-1], good + "x\n", strings.Replace(good, "theme", "colors", 1),
		set(3, "../../x"), set(3, "amoled"), set(4, strings.Repeat("a", 49)), set(4, "a<b"), set(4, "+x"), set(4, "..."),
		set(7, strings.Join(nums[1:], " ")), set(7, lines[7]+" 1"), set(7, "256"+lines[7][strings.Index(lines[7], " "):]),
		set(7, "011"+lines[7][strings.Index(lines[7], " "):]), set(6, "99"), set(6, "01"),
		set(7, strings.Repeat("0 ", 3*NumTokens-1)+"0"), // fails the contrast rules
		"nmb-verdict/1\ntheme\nrefused\n999 0\n", "nmb-verdict/1\ntheme\nrefused\n0 0\n",
		"nmb-verdict/1\ntheme\nrefused\n" + strings.Repeat("6 0\n", 9), "nmb-verdict/1\ntheme\nrefused\n6 " + strconv.Itoa(PackageLimit+1) + "\n",
		"nmb-verdict/1\ntheme\nrefused\n007 0\n", "nmb-verdict/1\ntheme\nrefused\n6 00012\n",
		strings.Repeat("x", VerdictMax+1),
	}
	for _, h := range hostile {
		if _, err := ReadVerdict(KindTheme, []byte(h)); err == nil {
			t.Errorf("hostile verdict taken: %.60q", h)
		}
	}
}

// RFC 8032 section 7.1, test 1 (the primitive), then NMB's domain.
func TestSignatureVectors(t *testing.T) {
	seed, _ := hex.DecodeString("9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60")
	pub, _ := hex.DecodeString("d75a980182b10ab7d54bfed3c964073a0ee172f3daa62325af021a68f707511a")
	sig, _ := hex.DecodeString("e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e065224901555fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b")
	key := ed25519.NewKeyFromSeed(seed)
	if !bytes.Equal(key.Public().(ed25519.PublicKey), pub) || !ed25519.Verify(pub, nil, sig) {
		t.Fatal("RFC 8032 test 1")
	}
	file := []byte(valid)
	s := ed25519.Sign(key, SignedMessage(KindTheme, file))
	keys := []ed25519.PublicKey{pub}
	if !VerifySignature(keys, KindTheme, file, s) {
		t.Error("TestSignatureValid")
	}
	if VerifySignature(keys, Kind("colors"), file, s) {
		t.Error("TestSignatureWrongKind: a theme signature passed as colours")
	}
	if VerifySignature(keys, KindTheme, file, ed25519.Sign(key, file)) {
		t.Error("TestSignatureUpdateKeyRefused: a signature without the domain passed")
	}
	tampered := append([]byte{}, file...)
	tampered[10] ^= 1
	if VerifySignature(keys, KindTheme, tampered, s) || VerifySignature(keys, KindTheme, file, s[:63]) {
		t.Error("TestSignatureTampered")
	}
}

func TestKindRegistryClosed(t *testing.T) {
	if !KnownKind("theme") || KnownKind("colors") || KnownKind("lang") || KnownKind("") || len(Kinds()) != 1 {
		t.Fatal("the kind registry is not the closed list")
	}
}

func TestThemeFilesPass(t *testing.T) {
	files, _ := filepath.Glob("../../../addons/theme/*.json")
	if len(files) != 7 {
		t.Fatalf("official theme files: %d", len(files))
	}
	for _, f := range files {
		b, _ := os.ReadFile(f) // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
		r := CheckTheme(b)
		if !r.Accepted() || !bytes.Equal(Canonical(&r.Theme), b) || r.Theme.Licence == 0 ||
			filepath.Base(f) != r.Theme.ID+".json" {
			t.Errorf("%s: %s (canonical, licence and name must hold)", f, codes(r))
		}
	}
}

// ADDONS-FIX: the two theme packages that were built into the binary (P-09t) are shipped add-on
// files now, checked as any upload (their ids are no longer reserved), and stay style only.
func TestThemePackagesPass(t *testing.T) {
	files, _ := filepath.Glob("../../../addons/theme/*.nmbtheme")
	want := map[string]string{"classic-router": "side", "gaming-router": "top"}
	if len(files) != len(want) {
		t.Fatalf("theme packages: %d", len(files))
	}
	for _, f := range files {
		b, _ := os.ReadFile(f) // #nosec G304 -- a test fixture path (the test's temp folder or a repository file)
		r := CheckTheme(b)
		x := r.Theme
		if !r.Accepted() || !x.Package || x.CSS == "" || filepath.Base(f) != x.ID+".nmbtheme" || Word(Layouts(), x.Layout) != want[x.ID] {
			t.Errorf("%s: %s", f, codes(r))
		}
		low := strings.ToLower(string(b))
		for _, w := range []string{"tp-link", "tplink", "asus", "rog", "republic", "netgear", "linksys", "archer", "deco", "omada"} {
			if strings.Contains(low, w) {
				t.Errorf("%s holds %q", f, w)
			}
		}
	}
}

// The built-in look (app.css :root, dark and light) passes the same rules.
func TestBuiltInPassesRules(t *testing.T) {
	css, err := os.ReadFile("../../../web/general/styles/app.css")
	if err != nil {
		t.Fatal(err)
	}
	blocks := strings.SplitN(string(css), "--nmb-bg:", 3)
	if len(blocks) != 3 {
		t.Fatal("two :root blocks expected")
	}
	for i, blk := range blocks[1:] {
		var c [NumTokens]RGB
		for k, name := range TokenNames() {
			at := strings.Index("--nmb-bg:"+blk, "--nmb-"+name+":")
			v := strings.TrimSpace(strings.SplitN(("--nmb-bg:" + blk)[at+len(name)+7:], ";", 2)[0])
			rgb, ok := parseColour(v)
			if at < 0 || !ok {
				t.Fatalf("block %d: token %s not a colour", i, name)
			}
			c[k] = rgb
		}
		if f := RuleFailures(&c); len(f) != 0 {
			t.Errorf("built-in block %d fails tokens %v", i, f)
		}
	}
}

func FuzzTheme(f *testing.F) {
	f.Add([]byte(valid))
	f.Add([]byte(`{"a":{"b":{"c":{}}}}`))
	f.Add([]byte(`{"id":"x","id":"y"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		r := CheckTheme(b)
		if r.Accepted() {
			c := Canonical(&r.Theme)
			if r2 := CheckTheme(c); !r2.Accepted() || r2.Theme != r.Theme || !CheckValues(&r.Theme) {
				t.Fatal("accepted but not a fixed point")
			}
			return
		}
		if len(r.Issues) < 1 || len(r.Issues) > maxIssues {
			t.Fatalf("%d issues", len(r.Issues))
		}
		for _, is := range r.Issues {
			if CodeWord(is.Code) == "" || int(is.At) > max(len(b), ThemeLimit) {
				t.Fatalf("issue %v", is)
			}
		}
		if _, err := ReadVerdict(KindTheme, WriteVerdict(KindTheme, &r)); err != nil {
			t.Fatal("own refused verdict not read")
		}
	})
}

func FuzzVerdict(f *testing.F) {
	r := CheckTheme([]byte(valid))
	f.Add(WriteVerdict(KindTheme, &r))
	f.Add([]byte("nmb-verdict/1\ntheme\nrefused\n6 0\n"))
	f.Fuzz(func(t *testing.T, b []byte) {
		got, err := ReadVerdict(KindTheme, b)
		if err == nil && got.Accepted() && !CheckValues(&got.Theme) {
			t.Fatal("a verdict that fails the re-check was taken")
		}
	})
}
