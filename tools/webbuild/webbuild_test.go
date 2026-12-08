package main

import (
	"bytes"
	"strings"
	"testing"
)

const (
	webDir  = "../../web"
	distDir = "../../internal/web/ui/dist"
	testDir = "../../internal/web/lite/testdata"
)

func source(t *testing.T) Source {
	t.Helper()
	s, err := load(webDir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// clone copies the maps a test changes.
func clone(s Source) Source {
	c := s
	c.Files = map[string]string{}
	for k, v := range s.Files {
		c.Files[k] = v
	}
	c.Texts = map[string]map[string]string{}
	for lang, texts := range s.Texts {
		c.Texts[lang] = map[string]string{}
		for k, v := range texts {
			c.Texts[lang][k] = v
		}
	}
	c.Tables.Pages = append([]Page(nil), s.Tables.Pages...)
	return c
}

// RTWEB-R2, R5, R6: the real sources have no finding, are inside the router budget, and the
// committed dist is what they build (the gate fails on a stale or hand-edited file).
func TestRealSourcesBuildCleanAndDistIsFresh(t *testing.T) {
	s := source(t)
	if f := Check(s); len(f) != 0 {
		t.Fatalf("findings in web/:\n%s", strings.Join(f, "\n"))
	}
	out, err := Build(s)
	if err != nil {
		t.Fatal(err)
	}
	_, first, whole := Sizes(s, out)
	if f := CheckBudgets(s, "router", first, whole); len(f) != 0 {
		t.Fatalf("over the router budget: %v", f)
	}
	t.Logf("shell with the largest first page %d B gzip, whole UI %d B gzip, all files %d B", first, whole, total(out))
	var stderr bytes.Buffer
	if code := compare(distDir, out, &stderr); code != 0 {
		t.Fatalf("internal/web/ui/dist is not what web/ builds: %s", stderr.String())
	}
	if code := mirror(webDir, testDir, true, &stderr); code != 0 {
		t.Fatalf("the server tests' copies differ from web/: %s", stderr.String())
	}
	if len(s.Tables.Languages) != 11 {
		t.Errorf("%d languages, the project's translation files have 11", len(s.Tables.Languages))
	}
	again, _ := Build(s)
	for i, f := range out.Files {
		if !bytes.Equal(f.Gzip, again.Files[i].Gzip) || f.Name != again.Files[i].Name {
			t.Fatalf("%s: the build is not the same twice", f.Name)
		}
	}
}

// Every rule is shown what it must find: one planted fault each, and the finding that names it.
//
//nmb:allow-long one line per planted fault
func TestRulesCatchPlantedFaults(t *testing.T) {
	base := source(t)
	js := func(file, add string) func(*Source) { return func(s *Source) { s.Files[file] += "\n" + add + "\n" } }
	plants := map[string]struct {
		change func(*Source)
		want   string
	}{
		"innerHTML":             {js("pages/speed/page.js", "function x(e, v) { e.innerHTML = v; }"), "pages/speed/page.js: html_sink"},
		"insertAdjacentHTML":    {js("shell/shell.js", "function x(e, v) { e.insertAdjacentHTML('beforeend', v); }"), "shell/shell.js: html_sink"},
		"eval":                  {js("shell/shell.js", "function x(v) { return eval(v); }"), "shell/shell.js: dyn_code"},
		"timer":                 {js("pages/dashboard/page.js", "setInterval(() => 1, 1000);"), "pages/dashboard/page.js: dyn_code"},
		"style write":           {js("pages/dashboard/page.js", "function x(e) { e.style.color = 'red'; }"), "pages/dashboard/page.js: style_write"},
		"storage":               {js("shell/shell.js", "function x() { return localStorage.getItem('a'); }"), "shell/shell.js: storage"},
		"remote script":         {js("shell/shell.js", "function x() { return import('https://cdn.example/x.js'); }"), "shell/shell.js: remote_url"},
		"protocol-relative":     {js("shell/shell.js", "const cdn = '//cdn.example/x.js';"), "shell/shell.js: remote_url"},
		"text in a script":      {js("pages/outages/page.js", "function x(c, n) { c.bind(n, 'No outage yet'); }"), "pages/outages/page.js: unkeyed_text"},
		"text compared":         {js("pages/outages/page.js", "function x(n) { return n.textContent === 'up'; }"), "pages/outages/page.js: text_compared"},
		"page fetches":          {js("pages/speed/page.js", "function x() { return fetch('/api/status'); }"), "pages/speed/page.js: page_reach"},
		"page moves in history": {js("pages/speed/page.js", "function x() { history.back(); }"), "pages/speed/page.js: page_reach"},
		"page reads location":   {js("pages/speed/page.js", "function x() { return window.location.href; }"), "pages/speed/page.js: page_reach"},
		"other url beside svg":  {js("pages/speed/page.js", "const a = 'http://www.w3.org/2000/svg', b = 'http://www.w3.org/1999/xlink';"), "pages/speed/page.js: remote_url"},
		"page opens a stream":   {js("pages/speed/page.js", "function x() { return new EventSource('/api/stream'); }"), "pages/speed/page.js: page_reach"},
		"key not literal":       {js("pages/speed/page.js", "function x(c, k) { return c.t(k); }"), "pages/speed/page.js: key_not_literal"},
		"key without text":      {js("pages/speed/page.js", "function x(c) { return c.t('speed.nothing_here'); }"), "key_without_text: speed.nothing_here"},
		"key of another module": {js("pages/speed/page.js", "function x(c) { return c.t('outages.none'); }"), "key_of_another_module: outages.none"},
		"inline style":          {func(s *Source) { s.Shell = strings.Replace(s.Shell, "<main ", `<main style="color:red" `, 1) }, "shell/index.html: csp_inline"},
		"inline handler":        {func(s *Source) { s.Shell = strings.Replace(s.Shell, "<main ", `<main onclick="x()" `, 1) }, "shell/index.html: csp_inline"},
		"inline script":         {func(s *Source) { s.Shell = strings.Replace(s.Shell, "</body>", "<script>x()</script></body>", 1) }, "shell/index.html: csp_inline"},
		"style element":         {func(s *Source) { s.Shell = strings.Replace(s.Shell, "</head>", "<style>p{}</style></head>", 1) }, "shell/index.html: csp_inline"},
		"text in the shell":     {func(s *Source) { s.Shell = strings.Replace(s.Shell, "<footer>", "<footer><p>Made with care</p>", 1) }, "shell/index.html: unkeyed_text"},
		"label in the shell": {func(s *Source) {
			s.Shell = strings.Replace(s.Shell, `aria-label="{{t shell.menu}}"`, `aria-label="Pages"`, 1)
		}, "shell/index.html: unkeyed_text"},
		"remote font":           {func(s *Source) { s.Files["styles/app.css"] += "@import 'fonts.css';\n" }, "styles/app.css: remote_url"},
		"colour outside tokens": {func(s *Source) { s.Files["styles/app.css"] += ".x { color: #123456; }\n" }, "styles/app.css: colour_literal"},
		"outline none":          {func(s *Source) { s.Files["styles/app.css"] += "a:focus { outline: none; }\n" }, "styles/app.css: outline_none"},
		"file too long":         {func(s *Source) { s.Files["shell/shell.js"] += strings.Repeat("\n", maxSourceLines) }, "shell/shell.js: file_size"},
		"key missing in hu":     {func(s *Source) { delete(s.Texts["hu"], "speed.older") }, "i18n/hu.json: key_missing: speed.older"},
		"key only in de":        {func(s *Source) { s.Texts["de"]["speed.extra"] = "x" }, "i18n/de.json: key_unknown: speed.extra"},
		"empty text":            {func(s *Source) { s.Texts["zh"]["speed.older"] = " " }, "i18n/zh.json: text_empty: speed.older"},
		"parameter lost":        {func(s *Source) { s.Texts["fr"]["dashboard.since"] = "depuis" }, "i18n/fr.json: parameters_differ: dashboard.since"},
		"text not used":         {func(s *Source) { s.Texts["en"]["speed.unused"] = "x" }, "i18n/en.json: text_not_used: speed.unused"},
		"page below /api":       {func(s *Source) { s.Tables.Pages[1].Path = "/api/speed" }, "pages.json: page_path: /api/speed"},
		"page path twice":       {func(s *Source) { s.Tables.Pages[2].Path = "/speed" }, "pages.json: page_twice"},
		"page path with a dot":  {func(s *Source) { s.Tables.Pages[2].Path = "/out.ages" }, "pages.json: page_path"},
	}
	for name, p := range plants {
		s := clone(base)
		p.change(&s)
		found := false
		for _, f := range Check(s) {
			found = found || strings.Contains(f, p.want)
		}
		if !found {
			t.Errorf("%s: no finding with %q; findings: %v", name, p.want, Check(s))
		}
	}
}

// RTWEB-R2: a build over its budget fails, with the figure.
func TestBudgetIsEnforced(t *testing.T) {
	s := source(t)
	out, err := Build(s)
	if err != nil {
		t.Fatal(err)
	}
	_, first, whole := Sizes(s, out)
	if first <= 0 || whole < first || whole > total(out) {
		t.Fatalf("sizes: first %d whole %d all %d", first, whole, total(out))
	}
	s.Budgets["router"] = map[string]int{"shell_first_page": first - 1, "whole_ui": whole - 1}
	if f := CheckBudgets(s, "router", first, whole); len(f) != 2 {
		t.Errorf("one byte over both budgets gave %v", f)
	}
	s.Budgets["router"] = map[string]int{"shell_first_page": first, "whole_ui": whole}
	if f := CheckBudgets(s, "router", first, whole); len(f) != 0 {
		t.Errorf("exactly at the budget gave %v", f)
	}
	if f := CheckBudgets(s, "none", first, whole); len(f) != 1 {
		t.Errorf("an unknown class gave %v", f)
	}
	var stdout, stderr bytes.Buffer
	if code := run([]string{"-web", webDir, "-out", distDir, "-testdata", testDir, "-check"}, &stdout, &stderr); code != 0 {
		t.Errorf("webbuild -check: exit %d: %s", code, stderr.String())
	}
	if code := run([]string{"-web", webDir, "-out", t.TempDir(), "-testdata", testDir, "-check"}, &stdout, &stderr); code != 1 {
		t.Errorf("webbuild -check against an empty folder: exit %d, want 1", code)
	}
	if code := run([]string{"-web", webDir, "-out", distDir, "-testdata", t.TempDir(), "-check"}, &stdout, &stderr); code != 1 {
		t.Errorf("webbuild -check without the server tests' copies: exit %d, want 1", code)
	}
}

// Round 2: trimJS drops comment-only and blank lines and indentation, and nothing else; a source
// it could change (a template literal, a block comment) is a finding.
func TestTrimJS(t *testing.T) {
	src := "// head\n\nexport function f(a) {\n  // inner\n\tconst u = 'http://example.test/'; // tail kept\n  return a;\n}\n"
	want := "export function f(a) {\nconst u = 'http://example.test/'; // tail kept\nreturn a;\n}\n"
	if got := string(trimJS(src)); got != want {
		t.Errorf("trimJS:\n%q\nwant\n%q", got, want)
	}
	for _, bad := range []string{"const s = `a\n  b`;\n", "/* x\n  y */\n"} {
		s := source(t)
		s = clone(s)
		s.Files["shell/shell.js"] += bad
		found := false
		for _, f := range Check(s) {
			found = found || strings.Contains(f, "js_trim_unsafe")
		}
		if !found {
			t.Errorf("%q: no js_trim_unsafe finding", bad)
		}
	}
}

// The shell document of every language carries its texts, its language tag, hashed asset names
// and no placeholder.
func TestShellDocuments(t *testing.T) {
	s := source(t)
	fixed := map[string]File{"app.css": {URL: "/assets/app.h.css"}, "shell.js": {URL: "/assets/shell.h.js"}, "icon.svg": {URL: "/assets/icon.h.svg"}}
	for _, l := range s.Tables.Languages {
		doc, err := shellDoc(s, l, fixed, map[string]File{}, map[string]File{})
		if err != nil {
			t.Fatal(err)
		}
		text := string(doc)
		for _, want := range []string{`<html lang="` + l.Tag + `"`, `aria-current="true">` + l.Name + `</a>`, `href="/speed">`,
			`src="/assets/shell.h.js"`, `data-manifest='{"langs":[`, `<a href="?lang=zh" hreflang="zh" lang="zh"`, `>中文</a>`} {
			if !strings.Contains(text, want) {
				t.Errorf("%s: the shell lacks %s", l.ID, want)
			}
		}
		if strings.Contains(text, "{{") {
			t.Errorf("%s: a placeholder is left", l.ID)
		}
	}
	broken := s
	broken.Shell += "{{t no.such.key}}"
	if _, err := shellDoc(broken, s.Tables.Languages[0], fixed, map[string]File{}, map[string]File{}); err == nil {
		t.Error("a placeholder without a text built")
	}
}
