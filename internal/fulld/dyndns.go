//go:build !router

package fulld

import (
	"bytes"
	"context"
	"sort"
	"strings"

	"nmb/internal/clock"
	"nmb/internal/config/ini"
	"nmb/internal/dyndns"
	"nmb/internal/routerd"
	"nmb/internal/statefile"
	"nmb/internal/web/api/ddns"
	"nmb/internal/web/server"
)

// The dynamic DNS updater (brief GAPS 2): root's [duckdns] keys are read from nmb.conf, the page's
// values are kept in one file of the daemon's state folder (0600, the bot-settings pattern) and
// win key by key; root's file is never written. The updater runs in nmbd while the web page is
// served (it is started with the page's areas).

const (
	dyndnsFile    = "dyndns.conf"
	dyndnsBytes   = 1024
	dyndnsSection = "duckdns"
)

type dyndnsStore struct{ p Places }

func (d dyndnsStore) rule() statefile.FileRule {
	r := d.p.fileRule()
	r.MaxBytes = dyndnsBytes
	return r
}

// root is the [duckdns] section of root's file over the defaults; a file that cannot be read
// gives the defaults.
func (d dyndnsStore) root() dyndns.Settings {
	s := dyndns.Defaults()
	text, err := rootText(d.p.speedconfSource())
	if err != nil {
		return s
	}
	m := map[string]string{}
	for _, o := range ini.Parse([]byte(text)).Options(dyndnsSection) {
		m[o.Key] = o.Value
	}
	return dyndns.Apply(s, m)
}

// Load is the effective settings.
func (d dyndnsStore) Load() (dyndns.Settings, error) {
	s := d.root()
	dir, err := d.p.openState()
	if err != nil {
		return s, err
	}
	defer func() { _ = dir.Close() }()
	data, err := dir.Read(dyndnsFile, d.rule())
	if statefile.ReasonOf(err) == statefile.ReasonMissing {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	m := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, " = "); ok {
			m[k] = v
		}
	}
	return dyndns.Apply(s, m), nil
}

// Save writes every value of s to the file.
func (d dyndnsStore) Save(s dyndns.Settings) error {
	vals := s.Values()
	keys := make([]string, 0, len(vals))
	for k := range vals {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var buf bytes.Buffer
	for _, k := range keys {
		buf.WriteString(k + " = " + vals[k] + "\n")
	}
	dir, err := d.p.openState()
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	return dir.WriteAtomic(dyndnsFile, buf.Bytes(), d.rule())
}

// Remove removes the page's values (factory reset).
func (d dyndnsStore) Remove() error {
	return storedFiles(d).Remove(dyndnsFile)
}

// dyndnsArea starts the updater and registers dyndns.*.
func (p Places) dyndnsArea(clk clock.Clock) area {
	st := dyndnsStore{p}
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		u, err := dyndns.New(dyndns.Deps{Clock: clk, Settings: func() dyndns.Settings { s, _ := st.Load(); return s }})
		if err != nil {
			return err
		}
		a, err := ddns.New(ddns.Deps{Load: st.Load, Save: st.Save, Updater: u, Audit: gp.Audit})
		if err != nil {
			return err
		}
		if err := a.Register(srv); err != nil {
			return err
		}
		if p.dyn != nil {
			p.dyn.u.Store(u) // the bot's dyndns.status (package BOTP)
		}
		go u.Run(context.Background()) // for the daemon's life, as the page's other workers
		return nil
	}
}
