//go:build !router

package config

import (
	"errors"

	"nmb/internal/config/speedconf"
	"nmb/internal/web/server"
)

// keysAnswer is the body of config.keys: the settings list and the override's state.
type keysAnswer struct {
	Keys        []Entry `json:"keys"`
	WebSettings string  `json:"web_settings"`
}

// serveKeys is config.keys (SETTINGS-ALL): every active key, its spec and its state; values of
// the build's keys, never a secret's.
func (a *Area) serveKeys(*server.Request) server.Answer {
	conf := a.d.Settings.Read()
	return server.Answer{Body: keysAnswer{Keys: a.Catalog(&conf), WebSettings: conf.Override.State}}
}

// The refusals of SetOne; Code is a value code of speedconf or one of these.
var (
	ErrNotEditable = errors.New("not settable on this build")
	ErrUnknownKey  = errors.New("no such key")
	ErrOff         = errors.New("root's settings file does not allow settings outside it ([web] actions)")
)

// SetResult is what SetOne did: the F-04a key, whether the value changed, and the check's code
// of a refused value ("" when it was taken).
type SetResult struct {
	Key     string
	Changed bool
	Code    string
	Bot     bool // a bot key: nmb-bot restarts itself to apply it
}

// SetOne is nmbd --config-set (root, on the box; SETTINGS-ALL): one key by its F-04a or API
// name, checked by the same web table and written to the same override file as config.set, with
// the same one-save-at-a-time lock. Root needs no password re-check; the area's rate is not
// counted (the person is root on the box). No value is returned or logged.
func (a *Area) SetOne(name, text string) (SetResult, error) {
	a.save.Lock()
	defer a.save.Unlock()
	at := -1
	for i, e := range a.names.web {
		if e.key == name || e.api == name {
			at = i
		}
	}
	if g, ge := a.groupOf(name, true); at < 0 && g != nil {
		return a.setGroup(g, *ge, text)
	}
	if at < 0 {
		if _, ok := a.keys.Lookup(name); ok {
			return SetResult{Key: name}, ErrNotEditable
		}
		if key, ok := a.names.forbidden[name]; ok {
			return SetResult{Key: key}, ErrNotEditable
		}
		return SetResult{}, ErrUnknownKey
	}
	n := a.names.web[at]
	conf := a.d.Settings.Read()
	if conf.Override.State == speedconf.OverrideOff {
		return SetResult{Key: n.key}, ErrOff
	}
	view := a.d.Table.View(&conf)
	canon, code := a.d.Table.Check(n.form, text)
	switch {
	case code != "":
		return SetResult{Key: n.key, Code: code}, nil
	case canon == view[at].Value:
		return SetResult{Key: n.key}, nil
	case a.d.Table.Locked(n.form, &conf):
		return SetResult{Key: n.key, Code: speedconf.CodeLockedByFile}, nil
	}
	view[at].Value, view[at].Source = canon, speedconf.SourceWeb
	if e := a.write(plan{view: view, changed: []string{n.api}}); e != nil {
		return SetResult{Key: n.key}, errors.New(e.Detail)
	}
	return SetResult{Key: n.key, Changed: true}, nil
}

// setGroup is SetOne for a key of nmbd's own files: checked, then the file written.
func (a *Area) setGroup(g *group, n entry, text string) (SetResult, error) {
	conf := a.d.Settings.Read()
	if conf.Override.State == speedconf.OverrideOff {
		return SetResult{Key: n.key}, ErrOff
	}
	canon, code := g.check(a.keys, n.key, text)
	if code != "" {
		return SetResult{Key: n.key, Code: code}, nil
	}
	stored, err := g.read()
	if err != nil {
		return SetResult{Key: n.key}, err
	}
	if cur, src := g.value(a.keys, stored, n.key); cur == canon && src == sourceWeb {
		return SetResult{Key: n.key}, nil
	}
	stored[n.key] = canon
	p := plan{}
	gp := p.group(g.name)
	gp.values, gp.changed, gp.keys = stored, []string{n.api}, []string{n.key}
	if e := a.write(p); e != nil {
		return SetResult{Key: n.key}, errors.New(e.Detail)
	}
	return SetResult{Key: n.key, Changed: true, Bot: g.name == componentBot}, nil
}
