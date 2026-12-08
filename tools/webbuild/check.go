package main

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// The build checks of the Web UI (roadmap 4.4A points 2, 5, 6; brief U-01 6.5, the rules the
// router subset needs). Each finding is "file: rule: detail"; any finding fails the build.

const maxSourceLines = 500

// rule is one refused construct of a source file.
type rule struct {
	name string
	re   *regexp.Regexp
	// pages: the rule holds for page modules only (they reach the box through ctx alone).
	pages bool
}

func jsRules() []rule {
	return []rule{
		{name: "html_sink", re: regexp.MustCompile(`\b(innerHTML|outerHTML|insertAdjacentHTML|DOMParser|createContextualFragment|srcdoc)\b|document\.write`)},
		{name: "dyn_code", re: regexp.MustCompile(`\beval\s*\(|\bFunction\s*\(|\bsetTimeout\b|\bsetInterval\b`)},
		{name: "style_write", re: regexp.MustCompile(`\.style\b|cssText|insertRule|CSSStyleSheet|setAttribute\(\s*['"](style|on)`)},
		{name: "storage", re: regexp.MustCompile(`\b(localStorage|sessionStorage|indexedDB)\b|document\.cookie`)},
		{name: "remote_url", re: regexp.MustCompile(`https?:|['"]//`)},
		{name: "text_compared", re: regexp.MustCompile(`(textContent|innerText)\s*(===|!==|==|!=)\s*['"]|\bt\([^)]*\)\s*(===|!==)`)},
		{name: "unkeyed_text", re: regexp.MustCompile(`['"][^'"\n]*[A-Za-z]{2,} [A-Za-z]{2,}[^'"\n]*['"]`)},
		{name: "page_reach", re: regexp.MustCompile(`\bfetch\s*\(|\bEventSource\b|\bimport\b|\bXMLHttpRequest\b|\bhistory\.|\blocation\.`), pages: true},
		{name: "key_not_literal", re: regexp.MustCompile(`\.t\(\s*[^'\s]`), pages: true},
	}
}

func htmlRules() []rule {
	return []rule{
		{name: "csp_inline", re: regexp.MustCompile(`(?i)<style|\sstyle\s*=|\son[a-z]+\s*=|javascript:`)},
		{name: "remote_url", re: regexp.MustCompile(`https?:|['"]//`)},
		{name: "unkeyed_text", re: regexp.MustCompile(`>[^<{]*[A-Za-z]{2,} [A-Za-z]{2,}[^<{]*<|(?:aria-label|title|alt|placeholder)="[^{"][^"]*"`)},
	}
}

func cssRules() []rule {
	return []rule{
		{name: "remote_url", re: regexp.MustCompile(`https?:|url\(|@import`)},
		{name: "outline_none", re: regexp.MustCompile(`outline:\s*(none|0)\s*;?\s*}`)},
	}
}

var (
	// svgNS is the one URL a script may name: the SVG namespace of createElementNS, which nothing
	// fetches. Text keys ('history.day') are taken out before the rules too: a key is no code.
	svgNS      = regexp.MustCompile(`'http://www\.w3\.org/2000/svg'`)
	jsComment  = regexp.MustCompile(`(?m)^\s*//.*$|/\*[\s\S]*?\*/`)
	cssComment = regexp.MustCompile(`/\*[\s\S]*?\*/`)
	cssRoot    = regexp.MustCompile(`(?s):root\s*\{.*?\}`)
	cssColour  = regexp.MustCompile(`#[0-9a-fA-F]{3,8}\b|\brgba?\(|\bhsla?\(`)
	textKey    = regexp.MustCompile(`'([a-z_]+(?:\.[a-z0-9_]+)+)'`)
	codeGroup  = regexp.MustCompile(`\bcode\('([a-z]+)'`)
	scriptTag  = regexp.MustCompile(`(?is)<script([^>]*)>(.*?)</script>`)
	textParam  = regexp.MustCompile(`\{[a-z_]+\}`)
)

// jsCode: the script as the rules read it: comments, the SVG namespace and text keys taken out.
func jsCode(text string) string {
	code := jsComment.ReplaceAllString(text, "")
	return textKey.ReplaceAllString(svgNS.ReplaceAllString(code, "''"), "'k'")
}

// Check returns every finding of the sources.
func Check(s Source) []string {
	var out []string
	for _, name := range sortedKeys(s.Files) {
		text := s.Files[name]
		if n := strings.Count(text, "\n"); n > maxSourceLines {
			out = append(out, fmt.Sprintf("%s: file_size: %d lines, at most %d", name, n, maxSourceLines))
		}
		switch {
		case strings.HasSuffix(name, ".js"):
			if strings.ContainsAny(text, "`") || strings.Contains(text, "/*") {
				out = append(out, name+": js_trim_unsafe: a template literal or a block comment (trimJS would change it)")
			}
			out = append(out, scan(name, jsCode(text), jsRules(), strings.HasPrefix(name, "pages/"))...)
		case strings.HasSuffix(name, ".css"):
			css := cssComment.ReplaceAllString(text, "")
			if strings.Join(strings.Fields(string(trimCSS(text))), "") != strings.Join(strings.Fields(css), "") {
				out = append(out, name+": css_trim_unsafe: a comment mark inside a string (trimCSS would change it)")
			}
			out = append(out, scan(name, css, cssRules(), false)...)
			if m := cssColour.FindString(cssRoot.ReplaceAllString(css, "")); m != "" {
				out = append(out, name+": colour_literal: "+m+" outside the :root variables")
			}
		}
	}
	out = append(out, scan("shell/index.html", s.Shell, htmlRules(), false)...)
	for _, m := range scriptTag.FindAllStringSubmatch(s.Shell, -1) {
		if strings.TrimSpace(m[2]) != "" || !strings.Contains(m[1], " src=") {
			out = append(out, "shell/index.html: csp_inline: a script element with content or without src")
		}
	}
	out = append(out, checkTables(s)...)
	return append(out, checkTexts(s)...)
}

// scan applies the rules to one text.
func scan(name, text string, rules []rule, isPage bool) []string {
	var out []string
	for _, r := range rules {
		if r.pages && !isPage {
			continue
		}
		if m := r.re.FindString(text); m != "" {
			out = append(out, fmt.Sprintf("%s: %s: %s", name, r.name, strings.TrimSpace(m)))
		}
	}
	return out
}

var (
	pagePath = regexp.MustCompile(`^/$|^(/[a-z0-9]+(-[a-z0-9]+)*)+$`)
	wordID   = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
)

// pageFault says what is wrong with one row of the page table, or "".
func pageFault(p Page, seen map[string]bool) string {
	switch {
	case !wordID.MatchString(p.ID) || p.ID == shellModule:
		return "page_id: " + p.ID
	case !pagePath.MatchString(p.Path) || strings.HasPrefix(p.Path, "/api") || strings.HasPrefix(p.Path, "/assets"):
		return "page_path: " + p.Path
	case seen[p.Path] || seen[p.ID]:
		return "page_twice: " + p.ID + " " + p.Path
	case p.TitleKey == "" || p.LabelKey == "" || len(p.Topics) == 0:
		return "page_incomplete: " + p.ID
	}
	return ""
}

// checkTables checks web/pages.json: ids, paths (never below /api/, /assets/), keys, languages.
func checkTables(s Source) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range s.Tables.Pages {
		if why := pageFault(p, seen); why != "" {
			out = append(out, "pages.json: "+why)
		}
		seen[p.Path], seen[p.ID] = true, true
	}
	if len(s.Tables.Languages) == 0 || s.Tables.Languages[0].ID != "en" {
		out = append(out, "pages.json: languages: en must be the first language")
	}
	for _, l := range s.Tables.Languages {
		if !wordID.MatchString(l.ID) || l.Tag == "" || l.Name == "" {
			out = append(out, "pages.json: language: "+l.ID)
		}
	}
	return out
}

// usedKeys are the text keys the sources name, and where: literal keys of the scripts, the keys
// of the page table and of the shell document, and the code groups.
func usedKeys(s Source) (keys map[string][]string, groups map[string]bool) {
	keys, groups = map[string][]string{}, map[string]bool{}
	for _, name := range sortedKeys(s.Files) {
		text := s.Files[name]
		if !strings.HasSuffix(name, ".js") {
			continue
		}
		for _, m := range textKey.FindAllStringSubmatch(text, -1) {
			keys[m[1]] = append(keys[m[1]], name)
		}
		for _, m := range codeGroup.FindAllStringSubmatch(text, -1) {
			groups[m[1]] = true
		}
	}
	for _, m := range placeholder.FindAllStringSubmatch(s.Shell, -1) {
		if (m[1] == "t" || m[1] == "donate") && m[2] != "" {
			keys[m[2]] = append(keys[m[2]], "shell/index.html")
		}
	}
	for _, p := range s.Tables.Pages {
		keys[p.TitleKey] = append(keys[p.TitleKey], "pages.json")
		keys[p.LabelKey] = append(keys[p.LabelKey], "pages.json")
	}
	return keys, groups
}

// checkTexts: every key a source names has a text; a page module names only keys of its own
// bundle or the shell's; every text is used; every language has exactly the keys of English with
// the same parameters and no empty text (roadmap 4.4A point 6).
func checkTexts(s Source) []string {
	var out []string
	en := s.Texts["en"]
	keys, groups := usedKeys(s)
	for _, key := range sortedKeys(keys) {
		module := moduleOf(key, s.Tables.Pages)
		_, ok := en[key]
		for _, from := range keys[key] {
			switch {
			case !ok && isTextKey(key, s):
				out = append(out, from+": key_without_text: "+key)
			case ok && module != shellModule && from != "pages/"+module+"/page.js":
				out = append(out, from+": key_of_another_module: "+key)
			}
		}
	}
	for _, key := range sortedKeys(en) {
		parts := strings.SplitN(key, ".", 3)
		_, named := keys[key]
		if !named && !(parts[0] == "code" && groups[parts[1]]) && parts[0] != "error" && prefixPage(key, s.Tables.Pages) == "" {
			out = append(out, "i18n/en.json: text_not_used: "+key)
		}
	}
	for _, l := range s.Tables.Languages {
		out = append(out, checkLanguage(l.ID, en, s.Texts[l.ID])...)
	}
	return out
}

// isTextKey: a dotted literal of a script is taken for a text key when its first part is one of
// the catalog's.
func isTextKey(key string, s Source) bool {
	first := strings.SplitN(key, ".", 2)[0]
	for k := range s.Texts["en"] {
		if strings.HasPrefix(k, first+".") {
			return true
		}
	}
	return false
}

func checkLanguage(id string, en, texts map[string]string) []string {
	var out []string
	file := "i18n/" + id + ".json"
	for _, key := range sortedKeys(en) {
		text, ok := texts[key]
		switch {
		case !ok:
			out = append(out, file+": key_missing: "+key)
		case strings.TrimSpace(text) == "":
			out = append(out, file+": text_empty: "+key)
		case params(text) != params(en[key]):
			out = append(out, file+": parameters_differ: "+key)
		}
	}
	for _, key := range sortedKeys(texts) {
		if _, ok := en[key]; !ok {
			out = append(out, file+": key_unknown: "+key)
		}
	}
	return out
}

func params(text string) string {
	p := textParam.FindAllString(text, -1)
	sort.Strings(p)
	return strings.Join(p, "")
}

// Size is one line of the size table.
type Size struct {
	Name      string
	Raw, Gzip int
}

// Sizes gives the size table and the two budget figures (bytes, gzip): the shell with the
// largest first page in the largest language, and the whole UI in the largest language.
func Sizes(s Source, out Output) (table []Size, first, whole int) {
	for _, f := range out.Files {
		table = append(table, Size{Name: f.Name, Raw: f.Raw, Gzip: len(f.Gzip)})
	}
	size := func(name string) int {
		for _, f := range out.Files {
			if f.Name == name || strings.HasPrefix(f.Name, name) {
				return len(f.Gzip)
			}
		}
		return 0
	}
	common := size("assets/app.") + size("assets/shell.") + size("assets/icon.")
	pages := 0
	for _, p := range s.Tables.Pages {
		pages += size("assets/p." + p.ID + ".")
	}
	for _, l := range s.Tables.Languages {
		base := common + size("shell/"+l.ID+".html") + size("assets/t."+l.ID+"."+shellModule+".")
		all := base + pages
		for _, p := range s.Tables.Pages {
			texts := size("assets/t." + l.ID + "." + p.ID + ".")
			first = max(first, base+size("assets/p."+p.ID+".")+texts)
			all += texts
		}
		whole = max(whole, all)
	}
	return table, first, whole
}

// CheckBudgets compares the two figures with the class's budget of web/budgets.json.
func CheckBudgets(s Source, class string, first, whole int) []string {
	b, ok := s.Budgets[class]
	if !ok {
		return []string{"budgets.json: no class " + class}
	}
	var out []string
	if first > b["shell_first_page"] {
		out = append(out, fmt.Sprintf("budget %s: shell with first page %d B gzip, at most %d", class, first, b["shell_first_page"]))
	}
	if whole > b["whole_ui"] {
		out = append(out, fmt.Sprintf("budget %s: whole UI %d B gzip, at most %d", class, whole, b["whole_ui"]))
	}
	return out
}
