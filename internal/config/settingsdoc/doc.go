//go:build !router

// Package settingsdoc holds the English descriptions of the settings of nmb.conf (package
// SETTINGS-ALL): a label and a help text per active key of spec/config/keys.json and a heading
// per section. They are generated (catalog_gen.go, by ./gen) from keys.json and the general web
// UI's English texts, which carry the same texts in all 11 languages (doc keys
// config.<section>.<key>.label and .help, F-04f 4.2.2); TestCatalogCurrent fails when the file
// is stale. The command line (nmbd --config-list) prints these; the web page shows the texts of
// its language.
package settingsdoc

//go:generate go run ./gen

import "sort"

// Doc is the description of one key ("section.key") or one section ("section"; Help empty).
type Doc struct {
	Name, Label, Help string
}

// Key is the description of a key, false when the key has none (not an active key).
func Key(name string) (Doc, bool) { return find(keyDocs[:], name) }

// Section is the heading of a section.
func Section(name string) (Doc, bool) { return find(sectionDocs[:], name) }

// Keys is the number of described keys.
func Keys() int { return len(keyDocs) }

func find(docs []Doc, name string) (Doc, bool) {
	i := sort.Search(len(docs), func(i int) bool { return docs[i].Name >= name })
	if i < len(docs) && docs[i].Name == name {
		return docs[i], true
	}
	return Doc{}, false
}
