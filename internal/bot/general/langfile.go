//go:build !router

package general

import (
	"bytes"
	"slices"
	"strconv"
	"strings"
	"sync"

	"nmb/internal/bot/secret"
	"nmb/internal/statefile"
)

// LangFile keeps each listed chat's own language (/lang; package S-11h) in one small file of the
// service's state folder (systemd StateDirectory=nmb-bot: /var/lib/nmb-bot, the service user's,
// 0700). Only listed chats are kept, so the file holds at most four lines "<chat id> <code>".
// It is read once at the start and written atomically through statefile on every change; a
// file that is missing or not of its form is an empty table (the box's language applies).
type LangFile struct {
	// Root is the folder above the state folder (/var/lib, root's); Name the state folder.
	Root     string
	RootRule statefile.DirRule
	Name     string
	Rule     statefile.DirRule
	// File is the file's rule (the service user's, 0600).
	File statefile.FileRule
	// Owners are the listed chats: no other chat is kept.
	Owners []int64

	mu    sync.Mutex
	langs map[int64]string
}

// LangFileName is the file's name in the state folder.
const LangFileName = "languages"

// langFileMax bounds the file (four lines of an id and a code).
const langFileMax = 512

// Load reads the file; a missing or broken one leaves the table empty.
func (f *LangFile) Load() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.langs = map[int64]string{}
	dir, err := f.open()
	if err != nil {
		return
	}
	defer func() { _ = dir.Close() }()
	data, err := dir.Read(LangFileName, f.rule())
	if err != nil {
		return
	}
	f.langs = parseLangs(data, f.Owners)
}

// Get is the chat's language.
func (f *LangFile) Get(chat int64) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	l, ok := f.langs[chat]
	return l, ok
}

// Set keeps the chat's language and writes the file.
func (f *LangFile) Set(chat int64, lang string) error {
	if !slices.Contains(f.Owners, chat) || !slices.Contains(secret.Languages(), lang) {
		return errNotKept
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.langs == nil {
		f.langs = map[int64]string{}
	}
	next := map[int64]string{chat: lang}
	for id, l := range f.langs {
		if id != chat {
			next[id] = l
		}
	}
	dir, err := f.open()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	if err := dir.WriteAtomic(LangFileName, formatLangs(next), f.rule()); err != nil {
		return err
	}
	f.langs = next
	return nil
}

func (f *LangFile) open() (*statefile.Dir, error) {
	root, err := statefile.OpenRoot("STATE", f.Root, f.RootRule)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	return root.Sub(f.Name, f.Rule)
}

func (f *LangFile) rule() statefile.FileRule {
	r := f.File
	r.MaxBytes = langFileMax
	r.AbsentNormal = true
	return r
}

type langError string

func (e langError) Error() string { return string(e) }

// errNotKept: a chat that is not listed or a language the bot has not.
const errNotKept = langError("general: language not kept")

// parseLangs reads "<id> <code>" lines; a line not of the form, a chat not listed or a code the
// bot has not is left out.
func parseLangs(data []byte, owners []int64) map[int64]string {
	out := map[int64]string{}
	for _, line := range bytes.Split(data, []byte("\n")) {
		f := strings.Fields(string(line))
		if len(f) != 2 {
			continue
		}
		id, err := strconv.ParseInt(f[0], 10, 64)
		if err != nil || !slices.Contains(owners, id) || !slices.Contains(secret.Languages(), f[1]) {
			continue
		}
		out[id] = f[1]
	}
	return out
}

// formatLangs writes the table, ids in order.
func formatLangs(m map[int64]string) []byte {
	ids := make([]int64, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var b []byte
	for _, id := range ids {
		b = strconv.AppendInt(b, id, 10)
		b = append(b, ' ')
		b = append(b, m[id]...)
		b = append(b, '\n')
	}
	return b
}
