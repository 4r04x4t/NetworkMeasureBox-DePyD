package main

import (
	"bytes"
	"html"
	"strings"
	"testing"

	"nmb/internal/donate"
)

// The general build's UI (package U-01-1): its own sources (web/general) and output
// (internal/web/gui/dist), the same build and checks as the router's, the pc_pi budget.
const (
	generalWeb  = "../../web/general"
	generalDist = "../../internal/web/gui/dist"
)

// U01-1-R01 (REQ-RM-0038, -0039; brief 4.3.3): the real sources have no finding, are inside the
// pc_pi budget, the committed dist is what they build, and the build is the same twice.
func TestGeneralSourcesBuildCleanAndDistIsFresh(t *testing.T) {
	s, err := load(generalWeb)
	if err != nil {
		t.Fatal(err)
	}
	s.TrimCSS = true // as run -class pc_pi builds the shipped dist, so the budget is of what ships
	if f := Check(s); len(f) != 0 {
		t.Fatalf("findings in web/general:\n%s", strings.Join(f, "\n"))
	}
	out, err := Build(s)
	if err != nil {
		t.Fatal(err)
	}
	_, first, whole := Sizes(s, out)
	if f := CheckBudgets(s, "pc_pi", first, whole); len(f) != 0 {
		t.Fatalf("over the pc_pi budget: %v", f)
	}
	// printed, not enforced in step 1 (brief 4.3.3 router class, T-U01-21)
	t.Logf("pc_pi: shell with the largest first page %d B gzip (62000), whole UI %d B gzip (165000), all files %d B; router class within: %v",
		first, whole, total(out), len(CheckBudgets(s, "router", first, whole)) == 0)
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-web", generalWeb, "-out", generalDist, "-class", "pc_pi", "-testdata", "", "-check"}, &stdout, &stderr); code != 0 {
		t.Fatalf("internal/web/gui/dist is not what web/general builds: exit %d: %s", code, stderr.String())
	}
	if len(s.Tables.Languages) != 11 {
		t.Errorf("%d languages, want 11", len(s.Tables.Languages))
	}
	again, _ := Build(s)
	for i, f := range out.Files {
		if !bytes.Equal(f.Gzip, again.Files[i].Gzip) || f.Name != again.Files[i].Name {
			t.Fatalf("%s: the build is not the same twice", f.Name)
		}
	}
}

// U01-1-R02: the general UI has the pages the orchestrator named, at their addresses, and every
// visible text is in all 11 languages with the parameters of English (checkTexts, planted here).
func TestGeneralPagesAndTexts(t *testing.T) {
	s, err := load(generalWeb)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"dashboard": "/", "speed": "/speed", "settings": "/speed/settings", "automation": "/speed/automation", "outages": "/outages", "network": "/network", "lanwan": "/network/settings", "protect": "/network/protection", "adblock": "/network/adblock", "tailscale": "/network/tailscale", "vpn": "/vpn", "openvpn": "/vpn/openvpn", "devlog": "/devlog", "proxy": "/proxy", "shellsw": "/remote-shell", "system": "/system", "backup": "/backup", "update": "/update", "remote": "/remote", "account": "/account", "appearance": "/appearance", "maint": "/maintenance", "devices": "/network/devices", "traceroute": "/network/traceroute", "ports": "/network/ports", "iperf": "/speed/iperf", "engines": "/speed/engines", "storage": "/system/storage", "components": "/system/components", "telegram": "/system/telegram", "capture": "/network/capture", "guestwifi": "/network/guest-wifi", "mail": "/system/mail", "selftest": "/maintenance/selftest"}
	for _, p := range s.Tables.Pages {
		if want[p.ID] != p.Path {
			t.Errorf("page %s at %s, want %q", p.ID, p.Path, want[p.ID])
		}
		delete(want, p.ID)
	}
	if len(want) != 0 {
		t.Errorf("pages missing: %v", want)
	}
	for _, key := range []string{"password.title", "password.intro_initial", "login.username", "shell.polling", "error.bad_credentials"} {
		for _, l := range s.Tables.Languages {
			if s.Texts[l.ID][key] == "" {
				t.Errorf("%s: no text for %s", l.ID, key)
			}
		}
	}
	c := clone(s)
	delete(c.Texts["zh"], "password.rule")
	c.Texts["hu"]["password.too_short"] = "rövid"
	f := strings.Join(Check(c), "\n")
	if !strings.Contains(f, "i18n/zh.json: key_missing: password.rule") || !strings.Contains(f, "i18n/hu.json: parameters_differ: password.too_short") {
		t.Errorf("a missing translation or a lost parameter was not found:\n%s", f)
	}
}

// U-01-1 M8: the manifest attribute escapes & and the quote, whatever json.Marshal left in it.
func TestManifestAttributeEscaped(t *testing.T) {
	if got, want := attrJSON(`{"a":"x&y'z"}`), `{"a":"x&amp;y&#39;z"}`; got != want {
		t.Errorf("attrJSON = %s, want %s", got, want)
	}
}

// SETTINGS-ALL: the settings page's config.* descriptions are its own bundle's (not the shell's,
// so the first page stays small), count as used without a literal key, and a missing translation
// of one is still found.
func TestTextPrefixesGoToTheirPage(t *testing.T) {
	s, err := load(generalWeb)
	if err != nil {
		t.Fatal(err)
	}
	if got := moduleOf("config.iperf.duration.label", s.Tables.Pages); got != "settings" {
		t.Fatalf("config.* text in bundle %q", got)
	}
	if got := moduleOf("configx.a", s.Tables.Pages); got != shellModule {
		t.Fatalf("a key that only starts like the prefix went to %q", got)
	}
	if f := Check(s); len(f) != 0 {
		t.Fatalf("findings: %v", f)
	}
	c := clone(s)
	delete(c.Texts["uk"], "config.iperf.duration.help")
	c.Texts["en"]["configx.unused"] = "x"
	f := strings.Join(Check(c), "\n")
	if !strings.Contains(f, "i18n/uk.json: key_missing: config.iperf.duration.help") || !strings.Contains(f, "text_not_used: configx.unused") {
		t.Fatalf("not found:\n%s", f)
	}
}

// UX: the shell is shell/ui.js and then shell/shell.js in one module; the rules and the size
// limit apply to ui.js on its own; a tree without ui.js (the router UI) gets shell.js alone.
func TestShellScriptJoinsUIFirst(t *testing.T) {
	s, err := load(generalWeb)
	if err != nil {
		t.Fatal(err)
	}
	ui, ok := s.Files["shell/ui.js"]
	if !ok || !strings.HasPrefix(shellScript(s), ui+"\n") || !strings.HasSuffix(shellScript(s), s.Files["shell/shell.js"]) {
		t.Fatal("the shell module is not ui.js followed by shell.js")
	}
	s.Files["shell/ui.js"] += "function x(e, v) { e.innerHTML = v; }\n" + strings.Repeat("\n", maxSourceLines)
	f := strings.Join(Check(s), "\n")
	if !strings.Contains(f, "shell/ui.js: html_sink") || !strings.Contains(f, "shell/ui.js: file_size") {
		t.Fatalf("ui.js is not checked: %s", f)
	}
	delete(s.Files, "shell/ui.js")
	if shellScript(s) != s.Files["shell/shell.js"] {
		t.Fatal("without ui.js the shell module changed")
	}
	r, err := load("../../web")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Files["shell/ui.js"]; ok {
		t.Fatal("the router UI has a ui.js; its shell would change")
	}
}

// SUPPORT: the general shell of every language shows the 4 donation addresses of internal/donate,
// each with a copy button in the language's text; nothing is fetched from outside for it.
func TestGeneralShellShowsDonationAddresses(t *testing.T) {
	s, err := load(generalWeb)
	if err != nil {
		t.Fatal(err)
	}
	fixed := map[string]File{"app.css": {URL: "/a.css"}, "shell.js": {URL: "/s.js"}, "icon.svg": {URL: "/i.svg"}}
	for _, l := range s.Tables.Languages {
		doc, err := shellDoc(s, l, fixed, map[string]File{}, map[string]File{})
		if err != nil {
			t.Fatal(err)
		}
		text := string(doc)
		for _, a := range donate.Addresses() {
			want := `<code>` + a.Address + `</code><button type="button" data-copy="` + a.Address + `">` + html.EscapeString(s.Texts[l.ID]["donate.copy"]) + `</button>`
			if !strings.Contains(text, want) {
				t.Errorf("%s: no %s with its copy button", l.ID, a.Key)
			}
		}
		if !strings.Contains(text, html.EscapeString(s.Texts[l.ID]["donate.title"])) || strings.Contains(text, "<img") {
			t.Errorf("%s: no donation title, or an image", l.ID)
		}
	}
}

// ADB-LISTS: a page marked shell_texts has no bundle of its own; its texts are in the shell's
// bundle and its manifest entry names that bundle; other pages keep theirs.
func TestShellTextsRideInTheShellBundle(t *testing.T) {
	s, err := load(generalWeb)
	if err != nil {
		t.Fatal(err)
	}
	if got := moduleOf("ports.title_x", s.Tables.Pages); got != shellModule {
		t.Fatalf("a shell_texts page's key went to %q", got)
	}
	if got := moduleOf("config.x", s.Tables.Pages); got != "settings" {
		t.Fatalf("an own bundle's key went to %q", got)
	}
	// LEFTOVERS-1: a text_prefixes page marked shell_texts sends its prefixed keys to the shell.
	if got := moduleOf("network.adblock_title", s.Tables.Pages); got != shellModule {
		t.Fatalf("a shell_texts page's prefixed key went to %q", got)
	}
	out, err := Build(s)
	if err != nil {
		t.Fatal(err)
	}
	shell := ""
	for _, f := range out.Files {
		if strings.HasPrefix(f.Name, "assets/t.uk.ports.") {
			t.Fatalf("a bundle of its own: %s", f.Name)
		}
		if strings.HasPrefix(f.Name, "assets/t.uk.shell.") {
			shell = f.URL
		}
	}
	man, _ := shellManifest(s, map[string]File{}, textBundles(s, s.Tables.Languages[4]))
	if shell == "" || !strings.Contains(string(man), `"id":"ports","path":"/network/ports"`) || !strings.Contains(string(man), `"texts":"`+shell+`"}`) {
		t.Fatalf("manifest: %s", man)
	}
}
