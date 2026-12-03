// Package ui holds the Web UI's files as tools/webbuild made them (roadmap 4.4A; brief U-01
// 6.3): compressed once at build time, with a content hash in every asset's name, embedded in
// the binary and never written to disk. It has no state and starts nothing: the data is
// read-only after Load.
package ui

import (
	"embed"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
)

//go:generate go run nmb/tools/webbuild -web ../../../web -out dist

//go:embed dist
var dist embed.FS

// DefaultLang is the language of a request that asks for none the build has.
const DefaultLang = "en"

// Asset is one file as it is served: its gzip form, its media type and its strong ETag.
type Asset struct {
	Type string
	ETag string
	Gzip []byte
}

// Lang is one built-in language.
type Lang struct {
	ID  string `json:"id"`
	Tag string `json:"tag"`
}

// UI is the loaded set: the manifest's tables. A file's bytes are read from the binary when it
// is asked for (embed gives a copy, so nothing of the set stays on the heap between requests).
type UI struct {
	files  embed.FS
	root   string
	assets map[string]entry
	shells map[string]entry
	pages  map[string]bool
	langs  []Lang
}

type entry struct {
	File string `json:"file"`
	Type string `json:"type"`
	ETag string `json:"etag"`
}

type manifest struct {
	Assets map[string]entry `json:"assets"`
	Shells map[string]entry `json:"shells"`
	Pages  []string         `json:"pages"`
	Langs  []Lang           `json:"langs"`
}

// Load reads the embedded manifest and checks that every file it names is there; an error means
// a broken build.
func Load() (*UI, error) { return LoadFS(dist, "dist") }

// LoadFS is Load for another embedded set of the same build (tools/webbuild): the folder root of
// files holds manifest.json and the files it names. The general build's UI (internal/web/gui) is
// loaded this way. The concrete embed.FS (not fs.FS) keeps the router binary as it was.
func LoadFS(files embed.FS, root string) (*UI, error) {
	raw, err := files.ReadFile(root + "/manifest.json")
	if err != nil {
		return nil, err
	}
	var m manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	u := &UI{files: files, root: root, assets: m.Assets, shells: m.Shells, pages: map[string]bool{}, langs: m.Langs}
	for _, set := range []map[string]entry{m.Assets, m.Shells} {
		for _, e := range set {
			f, err := files.Open(root + "/" + e.File)
			if err != nil {
				return nil, err
			}
			_ = f.Close()
		}
	}
	for _, p := range m.Pages {
		u.pages[p] = true
	}
	if _, ok := u.shells[DefaultLang]; !ok || len(u.pages) == 0 {
		return nil, errors.New("ui: the embedded set has no default shell or no page")
	}
	return u, nil
}

func (u *UI) read(e entry) (Asset, bool) {
	b, err := u.files.ReadFile(u.root + "/" + e.File)
	return Asset{Type: e.Type, ETag: e.ETag, Gzip: b}, err == nil
}

// Asset is the file served at path (an address below /assets/).
func (u *UI) Asset(path string) (Asset, bool) {
	e, ok := u.assets[path]
	if !ok {
		return Asset{}, false
	}
	return u.read(e)
}

// Shell is the shell document of a language id; the default language's for an unknown one.
func (u *UI) Shell(lang string) Asset {
	e, ok := u.shells[lang]
	if !ok {
		e = u.shells[DefaultLang]
	}
	a, _ := u.read(e) // Load saw the file
	return a
}

// Page reports whether path is a page address (an exact match; no pattern).
func (u *UI) Page(path string) bool { return u.pages[path] }

// Lang chooses the language of a request: a valid lang parameter, else the best match of the
// Accept-Language header, else the default. Nothing of the request is returned: only an id of
// the built-in list.
func (u *UI) Lang(param, acceptLanguage string) string {
	for _, l := range u.langs {
		if param == l.ID {
			return l.ID
		}
	}
	for _, tag := range acceptTags(acceptLanguage) {
		if id, ok := u.match(tag); ok {
			return id
		}
	}
	return DefaultLang
}

// match finds the language of a tag: the whole tag, else its primary subtag.
func (u *UI) match(tag string) (string, bool) {
	for _, want := range []string{tag, strings.SplitN(tag, "-", 2)[0]} {
		for _, l := range u.langs {
			if strings.EqualFold(l.Tag, want) {
				return l.ID, true
			}
		}
	}
	return "", false
}

const maxAcceptTags = 16

// acceptTags are the language tags of an Accept-Language value, best first (by q, then order);
// q=0 and malformed entries are left out, and no more than maxAcceptTags are looked at.
func acceptTags(header string) []string {
	type item struct {
		tag string
		q   float64
	}
	var items []item
	for i, part := range strings.Split(header, ",") {
		if i == maxAcceptTags {
			break
		}
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			f, err := strconv.ParseFloat(v, 64)
			if err != nil {
				continue
			}
			q = f
		}
		if tag = strings.TrimSpace(tag); tag != "" && tag != "*" && q > 0 {
			items = append(items, item{tag, q})
		}
	}
	sort.SliceStable(items, func(a, b int) bool { return items[a].q > items[b].q })
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = it.tag
	}
	return out
}
