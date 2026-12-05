//go:build !router

package fulld

import (
	"bytes"
	"context"
	"crypto/rand"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"

	"nmb/internal/clock"
	"nmb/internal/collector/client"
	"nmb/internal/config/ini"
	"nmb/internal/identity"
	"nmb/internal/redact"
	"nmb/internal/routerd"
	"nmb/internal/speedstore"
	"nmb/internal/statefile"
	"nmb/internal/web/api/upload"
	"nmb/internal/web/server"
)

// The collector upload client (package S-12a; brief S-13 section 8): root's [collector] keys are
// read from nmb.conf, the page's values are kept in collector.conf of the daemon's state folder
// (0600) and win key by key; the cursor is collector-cursor (the settings' digest and the last
// speed row id; never the token). The box id is box_uid in the same folder: identity.Resolve
// with the native box's facts (a native box with a native collector may make its id once,
// C-01 K2); Python's file is not read here (P-13 hands it over).

const (
	collectorFile    = "collector.conf"
	collectorBytes   = 2048
	collectorSection = "collector"
	cursorFile       = "collector-cursor"
	cursorBytes      = 128
	boxUIDFile       = "box_uid"
	boxUIDBytes      = 64
	systemSection    = "system"
)

type collectorStore struct{ p Places }

func (c collectorStore) rule(n int64) statefile.FileRule {
	r := c.p.fileRule()
	r.MaxBytes = n
	return r
}

// read is one file of the state folder; missing: nil, nil.
func (c collectorStore) read(name string, n int64) ([]byte, error) {
	var out []byte
	err := storedFiles(c).with(func(d *statefile.Dir) error {
		b, err := d.Read(name, c.rule(n))
		if statefile.ReasonOf(err) == statefile.ReasonMissing {
			return nil
		}
		out = b
		return err
	})
	return out, err
}

func (c collectorStore) write(name string, data []byte, n int64) error {
	return storedFiles(c).with(func(d *statefile.Dir) error { return d.WriteAtomic(name, data, c.rule(n)) })
}

// rootSection is one section of root's file ("" values for a file that cannot be read).
func (c collectorStore) rootSection(name string) map[string]string {
	m := map[string]string{}
	text, err := rootText(c.p.speedconfSource())
	if err != nil {
		return m
	}
	for _, o := range ini.Parse([]byte(text)).Options(name) {
		m[o.Key] = o.Value
	}
	return m
}

// Load is the effective settings.
func (c collectorStore) Load() (client.Settings, error) {
	s := client.Apply(client.Defaults(), c.rootSection(collectorSection))
	data, err := c.read(collectorFile, collectorBytes)
	if err != nil {
		return s, err
	}
	return client.Apply(s, keyLines(data)), nil
}

func keyLines(data []byte) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		if k, v, ok := strings.Cut(line, " = "); ok {
			m[k] = v
		}
	}
	return m
}

// Save writes every value of s.
func (c collectorStore) Save(s client.Settings) error {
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
	return c.write(collectorFile, buf.Bytes(), collectorBytes)
}

// Remove removes the page's values and the cursor (factory reset).
func (c collectorStore) Remove() error {
	if err := storedFiles(c).Remove(collectorFile); err != nil {
		return err
	}
	return storedFiles(c).Remove(cursorFile)
}

// cursors is client.Cursors over collector-cursor: "<key> <id>".
type cursors struct{ c collectorStore }

func (k cursors) Load() (client.Cursor, error) {
	data, err := k.c.read(cursorFile, cursorBytes)
	if err != nil || data == nil {
		return client.Cursor{}, err
	}
	key, id, ok := strings.Cut(strings.TrimSpace(string(data)), " ")
	n, perr := strconv.ParseInt(id, 10, 64)
	if !ok || perr != nil || n < 0 || len(key) != 64 {
		return client.Cursor{}, nil // a bad file starts again: the collector ignores known rows
	}
	return client.Cursor{Key: key, SpeedID: n}, nil
}

func (k cursors) Save(c client.Cursor) error {
	return k.c.write(cursorFile, []byte(c.Key+" "+strconv.FormatInt(c.SpeedID, 10)+"\n"), cursorBytes)
}

// boxFiles is identity.Files over the state folder.
type boxFiles struct{ c collectorStore }

func (b boxFiles) ReadNative() identity.Read {
	var r identity.Read
	err := storedFiles(b.c).with(func(d *statefile.Dir) error {
		data, err := d.Read(boxUIDFile, b.c.rule(boxUIDBytes))
		if err == nil {
			r = identity.Read{State: identity.Present, Data: data}
		}
		return err
	})
	switch {
	case err == nil:
	case statefile.ReasonOf(err) == statefile.ReasonMissing:
		r = identity.Read{State: identity.Absent}
	default:
		r = identity.Read{State: identity.Unreadable, Reason: "io"}
	}
	return r
}

func (b boxFiles) ReadPython() identity.Read { return identity.Read{State: identity.Absent} }

func (b boxFiles) WriteNative(id string) error {
	return b.c.write(boxUIDFile, []byte(id+"\n"), boxUIDBytes)
}

// boxUID is the box id in effect ("" none), made once when missing.
func (c collectorStore) boxUID() string {
	return identity.Resolve(boxFiles{c}, identity.Facts{Writes: true, CollectorNative: true}, rand.Reader).ID
}

// boxName is the box's own name: the owner's (box group), else root's [system] box_id.
func (c collectorStore) boxName() string { return c.p.boxName() }

// scrubber masks the token in every free text that leaves (support profile).
func (c collectorStore) scrub(s string) string {
	set, _ := c.Load()
	var needles redact.Needles
	if set.Token != "" {
		needles = redact.Needles{{Key: "collector.token", Value: set.Token, Kind: redact.KindSecret}}
	}
	sc, err := redact.BuildScrubber(redact.ProfileSupport, needles)
	if err != nil {
		return ""
	}
	return string(sc.Scrub(nil, []byte(s)))
}

// collectorLog puts the upload's state changes in the journal as warnings (the page shows the state).
func collectorLog(warn func(event, msg, reason string)) func(state, line string) {
	return func(state, line string) {
		if warn != nil {
			warn("collector_upload", line, state)
		}
	}
}

// speedSource is client.Source over the speed result store.
func speedSource(st *speedstore.Store) client.Source {
	return func(after int64, limit int) ([]speedstore.Row, bool, error) {
		if st == nil {
			return nil, false, nil
		}
		p, err := st.Rows(after, limit)
		return p.Rows, p.More, err
	}
}

// collectorArea starts the client and registers collector.*.
func (p Places) collectorArea(clk clock.Clock) area {
	c := collectorStore{p}
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		uid := func() string { return c.boxUID() }
		w, err := client.New(client.Deps{Clock: clk, Settings: func() client.Settings { s, _ := c.Load(); return s },
			BoxUID: uid, BoxName: c.boxName, Version: revision(debug.ReadBuildInfo), Rows: speedSource(gp.Store), Cursors: cursors{c},
			Post: client.NewHTTPS(nil, revision(debug.ReadBuildInfo)), Scrub: c.scrub, Log: collectorLog(gp.Warn)})
		if err != nil {
			return err
		}
		ud := upload.Deps{Load: c.Load, Save: c.Save, Worker: w, BoxUID: uid, Audit: gp.Audit}
		if p.rl != nil {
			p.rl.start(p, clk, gp.Warn)
			ud.LogSink = p.rl.state
		}
		a, err := upload.New(ud)
		if err != nil {
			return err
		}
		if err := a.Register(srv); err != nil {
			return err
		}
		go w.Run(context.Background()) // for the daemon's life, as the page's other workers
		return nil
	}
}
