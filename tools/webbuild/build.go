package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"nmb/internal/donate"
)

// The build of the Web UI (roadmap 4.4A; package RT-WEB-1, the router subset): from the shared
// sources under web/ it makes the files nmbd carries (internal/web/ui/dist): every asset with a
// content hash in its name, stored gzip-compressed (level 9, no time stamp: the same input gives
// the same bytes), one shell document and one text bundle per language and module, and the
// manifest the server reads. No Brotli copy: browsers ask for it over TLS only, and the router
// has none (docs/briefs/RT-WEB-1.md, parity table).

const (
	hashLen     = 12
	shellModule = "shell"
	typeJS      = "text/javascript; charset=utf-8"
	typeCSS     = "text/css; charset=utf-8"
	typeJSON    = "application/json"
	typeSVG     = "image/svg+xml"
	typeHTML    = "text/html; charset=utf-8"
)

// Page is one row of web/pages.json.
type Page struct {
	ID       string   `json:"id"`
	Path     string   `json:"path"`
	TitleKey string   `json:"title_key"`
	LabelKey string   `json:"label_key"`
	Topics   []string `json:"topics"`
	Params   []string `json:"params,omitempty"`
	// TextPrefixes are further key prefixes whose texts are the page's own (package
	// SETTINGS-ALL: the settings page's config.* descriptions, generated from keys.json and named
	// by the page through the keys the box sends, not as literals).
	TextPrefixes []string `json:"text_prefixes,omitempty"`
	// ShellTexts: the page's few texts ride in the shell's bundle instead of one of their own
	// (package ADB-LISTS: a small bundle costs its own gzip header and dictionary in the budget).
	ShellTexts bool `json:"shell_texts,omitempty"`
}

// Language is one built-in language: its id (the catalog's file name), its BCP 47 tag and its
// own name for the language menu.
type Language struct {
	ID   string `json:"id"`
	Tag  string `json:"tag"`
	Name string `json:"name"`
}

// Tables is web/pages.json.
type Tables struct {
	Pages     []Page     `json:"pages"`
	Languages []Language `json:"languages"`
}

// Source is everything read from web/.
type Source struct {
	Tables  Tables
	Shell   string            // shell/index.html
	Files   map[string]string // the other sources by their path below web/
	Texts   map[string]map[string]string
	Budgets map[string]map[string]int
	TrimCSS bool // drop the style sheet's comments and indentation (not the router class: its image keeps its size)
}

// File is one file of dist.
type File struct {
	Name string // below dist, with .gz
	URL  string // the address it is served at ("" for a shell document)
	Type string
	ETag string
	Gzip []byte
	Raw  int
}

// Manifest is dist/manifest.json, read by internal/web/ui.
type Manifest struct {
	Assets map[string]Entry `json:"assets"`
	Shells map[string]Entry `json:"shells"`
	Pages  []string         `json:"pages"`
	Langs  []Language       `json:"langs"`
}

// Entry is one served file of the manifest.
type Entry struct {
	File string `json:"file"`
	Type string `json:"type"`
	ETag string `json:"etag"`
}

// Output is one build.
type Output struct {
	Files    []File
	Manifest Manifest
}

// load reads the sources below dir.
func load(dir string) (Source, error) {
	s := Source{Files: map[string]string{}, Texts: map[string]map[string]string{}}
	if err := readJSON(filepath.Join(dir, "pages.json"), &s.Tables); err != nil {
		return s, err
	}
	var budgets map[string]json.RawMessage
	if err := readJSON(filepath.Join(dir, "budgets.json"), &budgets); err != nil {
		return s, err
	}
	s.Budgets = map[string]map[string]int{}
	for class, raw := range budgets {
		var b map[string]int
		if json.Unmarshal(raw, &b) == nil {
			s.Budgets[class] = b
		}
	}
	names := []string{"shell/shell.js", "shell/icon.svg", "styles/app.css"}
	for _, p := range s.Tables.Pages {
		names = append(names, "pages/"+p.ID+"/page.js")
	}
	if b, err := os.ReadFile(filepath.Join(dir, "shell", "ui.js")); err == nil { // #nosec G304 -- the same; optional (the router UI has none)
		s.Files["shell/ui.js"] = string(b)
	}
	for _, name := range names {
		b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name))) // #nosec G304 -- a build tool reading its source tree
		if err != nil {
			return s, err
		}
		s.Files[name] = string(b)
	}
	shell, err := os.ReadFile(filepath.Join(dir, "shell", "index.html")) // #nosec G304 -- the same
	if err != nil {
		return s, err
	}
	s.Shell = string(shell)
	for _, l := range s.Tables.Languages {
		texts := map[string]string{}
		if err := readJSON(filepath.Join(dir, "i18n", l.ID+".json"), &texts); err != nil {
			return s, err
		}
		s.Texts[l.ID] = texts
	}
	return s, nil
}

func readJSON(path string, v any) error {
	b, err := os.ReadFile(path) // #nosec G304 -- a build tool reading its source tree
	if err != nil {
		return err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// moduleOf is the text bundle a key belongs to: a page's when the key starts with its id.
func moduleOf(key string, pages []Page) string {
	if p := prefixPage(key, pages); p != "" {
		return p
	}
	for _, p := range pages {
		if strings.HasPrefix(key, p.ID+".") && !p.ShellTexts {
			return p.ID
		}
	}
	return shellModule
}

// textsOf is the module whose bundle holds the page's texts.
func textsOf(p Page) string {
	if p.ShellTexts {
		return shellModule
	}
	return p.ID
}

// prefixPage is the page that declares one of key's prefixes in text_prefixes, or "".
func prefixPage(key string, pages []Page) string {
	for _, p := range pages {
		for _, pre := range p.TextPrefixes {
			if pre != "" && strings.HasPrefix(key, pre) {
				return textsOf(p)
			}
		}
	}
	return ""
}

func hashOf(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])[:hashLen]
}

func gz(b []byte) []byte {
	var buf bytes.Buffer
	w, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = w.Write(b)
	_ = w.Close()
	return buf.Bytes()
}

// trimJS drops the lines that are only a comment or blank and the indentation of the others
// (package RT-WEB-1 round 2: about 1.3 KB of the image, which nmbd's xz budget needed). Nothing
// else changes: no line is joined, no token touched. It is safe only for sources without
// template literals and block comments, which Check refuses (js_trim_unsafe).
func trimJS(src string) []byte {
	var b strings.Builder
	for _, line := range strings.Split(src, "\n") {
		t := strings.TrimLeft(line, " \t")
		if t == "" || strings.HasPrefix(t, "//") {
			continue
		}
		b.WriteString(t)
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// trimCSS drops the block comments, the blank lines and the indentation of the style sheet; no
// rule, selector or value changes. It is safe only for a sheet without "/*" inside a string,
// which Check refuses (css_trim_unsafe).
func trimCSS(src string) []byte {
	var b strings.Builder
	for {
		i := strings.Index(src, "/*")
		if i < 0 {
			break
		}
		j := strings.Index(src[i+2:], "*/")
		if j < 0 {
			break
		}
		b.WriteString(src[:i])
		src = src[i+2+j+2:]
	}
	b.WriteString(src)
	return trimJS(b.String())
}

// styleSheet is app.css as the build ships it.
func styleSheet(s Source) []byte {
	if s.TrimCSS {
		return trimCSS(s.Files["styles/app.css"])
	}
	return []byte(s.Files["styles/app.css"])
}

// asset makes the hashed file of one source: base.<hash>.ext, served below /assets/.
func asset(base, ext, typ string, raw []byte) File {
	h := hashOf(raw)
	name := base + "." + h + "." + ext
	return File{Name: "assets/" + name + ".gz", URL: "/assets/" + name, Type: typ, ETag: `"` + h + `"`, Gzip: gz(raw), Raw: len(raw)}
}

// shellScript is the shell's one module: shell/ui.js (helpers and feedback, package UX) and then
// shell/shell.js, joined so that both share one scope; each file keeps its own size limit. A source
// tree without shell/ui.js (the router UI) builds exactly as before.
func shellScript(s Source) string {
	if ui, ok := s.Files["shell/ui.js"]; ok {
		return ui + "\n" + s.Files["shell/shell.js"]
	}
	return s.Files["shell/shell.js"]
}

// Build makes dist from the sources.
func Build(s Source) (Output, error) {
	var out Output
	fixed := map[string]File{
		"app.css":  asset("app", "css", typeCSS, styleSheet(s)),
		"shell.js": asset("shell", "js", typeJS, trimJS(shellScript(s))),
		"icon.svg": asset("icon", "svg", typeSVG, []byte(s.Files["shell/icon.svg"])),
	}
	modules := map[string]File{}
	for _, p := range s.Tables.Pages {
		modules[p.ID] = asset("p."+p.ID, "js", typeJS, trimJS(s.Files["pages/"+p.ID+"/page.js"]))
	}
	for _, name := range []string{"app.css", "shell.js", "icon.svg"} {
		out.Files = append(out.Files, fixed[name])
	}
	for _, p := range s.Tables.Pages {
		out.Files = append(out.Files, modules[p.ID])
	}
	out.Manifest = Manifest{Assets: map[string]Entry{}, Shells: map[string]Entry{}, Langs: s.Tables.Languages}
	for _, p := range s.Tables.Pages {
		out.Manifest.Pages = append(out.Manifest.Pages, p.Path)
	}
	for _, l := range s.Tables.Languages {
		bundles := textBundles(s, l)
		for _, m := range sortedKeys(bundles) {
			out.Files = append(out.Files, bundles[m])
		}
		doc, err := shellDoc(s, l, fixed, modules, bundles)
		if err != nil {
			return out, err
		}
		h := hashOf(doc)
		shell := File{Name: "shell/" + l.ID + ".html.gz", Type: typeHTML, ETag: `"` + h + `"`, Gzip: gz(doc), Raw: len(doc)}
		out.Files = append(out.Files, shell)
		out.Manifest.Shells[l.ID] = Entry{File: shell.Name, Type: shell.Type, ETag: shell.ETag}
	}
	for _, f := range out.Files {
		if f.URL != "" {
			out.Manifest.Assets[f.URL] = Entry{File: f.Name, Type: f.Type, ETag: f.ETag}
		}
	}
	return out, nil
}

// textBundles are one language's text bundles, one per module.
func textBundles(s Source, l Language) map[string]File {
	parts := map[string]map[string]string{shellModule: {}}
	for _, p := range s.Tables.Pages {
		parts[textsOf(p)] = map[string]string{}
	}
	for key, text := range s.Texts[l.ID] {
		parts[moduleOf(key, s.Tables.Pages)][key] = text
	}
	out := map[string]File{}
	for module, texts := range parts {
		raw, _ := json.Marshal(texts) // a map of strings: sorted by key, cannot fail
		out[module] = asset("t."+l.ID+"."+module, "json", typeJSON, raw)
	}
	return out
}

// pageEntry is a page in the shell's manifest.
type pageEntry struct {
	ID     string   `json:"id"`
	Path   string   `json:"path"`
	Title  string   `json:"title"`
	Topics []string `json:"topics"`
	Params []string `json:"params,omitempty"`
	Module string   `json:"module"`
	Texts  string   `json:"texts"`
}

var placeholder = regexp.MustCompile(`\{\{([a-z]+)(?: ([A-Za-z0-9_.]+))?\}\}`)

// shellDoc renders the shell document of one language.
func shellDoc(s Source, l Language, fixed, modules, bundles map[string]File) ([]byte, error) {
	texts := s.Texts[l.ID]
	manJSON, err := shellManifest(s, modules, bundles)
	if err != nil {
		return nil, err
	}
	menu, langs := shellMenus(s, l, texts)
	var bad []string
	doc := placeholder.ReplaceAllStringFunc(s.Shell, func(m string) string {
		parts := placeholder.FindStringSubmatch(m)
		switch verb, arg := parts[1], parts[2]; {
		case verb == "tag":
			return html.EscapeString(l.Tag)
		case verb == "manifest":
			// in a single-quoted attribute (round 2: 260 B of the image): json.Marshal already
			// writes <, > and & as \u escapes; & and the quote are escaped all the same (U-01-1 M8)
			return attrJSON(string(manJSON))
		case verb == "menu":
			return menu
		case verb == "langs":
			return langs
		case verb == "asset" && fixed[arg].URL != "":
			return fixed[arg].URL
		case verb == "donate" && texts[arg] != "":
			return donateList(texts[arg])
		case verb == "t" && texts[arg] != "":
			return html.EscapeString(texts[arg])
		}
		bad = append(bad, m)
		return m
	})
	if len(bad) > 0 {
		return nil, fmt.Errorf("shell/index.html (%s): placeholders without a value: %s", l.ID, strings.Join(bad, " "))
	}
	return []byte(doc), nil
}

// donateList is the shell's list of the project's donation addresses (package SUPPORT, from
// internal/donate, the one list), each with a copy button labelled copy (ui.js copyAddress).
func donateList(copy string) string {
	var b strings.Builder
	b.WriteString("<ul>")
	for _, a := range donate.Addresses() {
		fmt.Fprintf(&b, `<li><span>%s</span><code>%s</code><button type="button" data-copy="%s">%s</button></li>`,
			html.EscapeString(a.Network), html.EscapeString(a.Address), html.EscapeString(a.Address), html.EscapeString(copy))
	}
	return b.String() + "</ul>"
}

// attrJSON escapes JSON for a single-quoted HTML attribute: & and the quote (U-01-1 M8).
func attrJSON(s string) string { return strings.NewReplacer("&", "&amp;", "'", "&#39;").Replace(s) }

// shellManifest is the shell's manifest: the languages, the shell's texts and every page.
func shellManifest(s Source, modules, bundles map[string]File) ([]byte, error) {
	man := struct {
		Langs []string    `json:"langs"`
		Texts string      `json:"texts"`
		Pages []pageEntry `json:"pages"`
	}{Texts: bundles[shellModule].URL}
	for _, x := range s.Tables.Languages {
		man.Langs = append(man.Langs, x.ID)
	}
	for _, p := range s.Tables.Pages {
		man.Pages = append(man.Pages, pageEntry{ID: p.ID, Path: p.Path, Title: p.TitleKey, Topics: p.Topics, Params: p.Params,
			Module: modules[p.ID].URL, Texts: bundles[textsOf(p)].URL})
	}
	return json.Marshal(man)
}

// shellMenus are the page menu and the language menu of the shell in language l.
func shellMenus(s Source, l Language, texts map[string]string) (string, string) {
	var menu, langs strings.Builder
	for _, p := range s.Tables.Pages {
		fmt.Fprintf(&menu, `<a href="%s">%s</a>`, html.EscapeString(p.Path), html.EscapeString(texts[p.LabelKey]))
	}
	for _, x := range s.Tables.Languages {
		cur := ""
		if x.ID == l.ID {
			cur = ` aria-current="true"`
		}
		fmt.Fprintf(&langs, `<a href="?lang=%s" hreflang="%s" lang="%s"%s>%s</a>`, x.ID, x.Tag, x.Tag, cur, html.EscapeString(x.Name))
	}
	return menu.String(), langs.String()
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// write puts the output below dir, which is emptied first.
func write(dir string, out Output) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	for _, f := range out.Files {
		p := filepath.Join(dir, filepath.FromSlash(f.Name))
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(p, f.Gzip, 0o600); err != nil {
			return err
		}
	}
	man, err := json.MarshalIndent(out.Manifest, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "manifest.json"), append(man, '\n'), 0o600)
}
