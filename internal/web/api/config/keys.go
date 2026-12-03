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
	ErrOff         = errors.New("root's nmb.conf does not allow settings outside the file ([web] actions)")
)

// SetResult is what SetOne did: the F-04a key, whether the value changed, and the check's code
// of a refused value ("" when it was taken).
type SetResult struct {
	Key     string
	Changed bool
	Code    string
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
