//go:build !router

package fulld

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"math/big"
	"runtime/debug"
	"slices"
	"sort"
	"strings"
	"time"

	"nmb/internal/config/speedconf"
	"nmb/internal/export"
	"nmb/internal/probe/outage"
	"nmb/internal/report/dossier"
	"nmb/internal/report/statuscode"
	"nmb/internal/routerd"
	"nmb/internal/speedstore"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
	"nmb/internal/web/api/report"
	"nmb/internal/web/server"
)

// The SLA dossier on the history database (package R-03b): the web area's reads. Every read is
// of the store's read pool; nothing is written.

const gatewayRole = "Local Gateway"

// reportArea registers the report routes when the history database is open.
func (p Places) reportArea() area {
	return func(srv *server.Server, gp routerd.GeneralParts) error {
		h, ok := gp.History.(*History)
		if !ok || h == nil || h.db == nil {
			return nil
		}
		cat, err := dossier.LoadCatalogue()
		if err != nil {
			return err
		}
		src := ispConf{src: p.speedconfSource(), box: boxConf{p}}
		a, err := report.New(report.Deps{Clock: gp.Clock, Catalogue: cat,
			Load: func(ctx context.Context, start, end int64) (*dossier.Data, error) {
				return loadDossier(ctx, h.db, src, start, end, gp.Clock.Wall().UnixMilli())
			},
			CSV: func(ctx context.Context, kind string, start, end int64, out *bytes.Buffer) error {
				return writeCSV(ctx, h.db, src, kind, start, end, out)
			}, Signer: h.key.Signer})
		if err != nil {
			return err
		}
		return a.Register(srv)
	}
}

// ispFacts are the [isp] and [system] keys the dossier shows.
type ispFacts struct {
	box, provider string
	contract      statuscode.Contract
}

// ispConf is where the report's [isp] facts come from: root's nmb.conf, and the box settings
// file over it (package SETWEB; the contract set from the web page or nmbd --config-set).
type ispConf struct {
	src speedconf.Source
	box boxConf
}

// ispKeys are the [isp] keys the report reads.
func ispKeys() []string {
	return []string{"name", "contract_down_mbps", "contract_up_mbps", "guaranteed_down_mbps", "guaranteed_up_mbps"}
}

func readISP(c ispConf) ispFacts {
	var f ispFacts
	v, code := speedconf.SectionValues(c.src, "isp", ispKeys())
	if code != "" {
		v = map[string]string{}
	}
	for key, text := range c.box.stored() {
		if name, ok := strings.CutPrefix(key, "isp."); ok && slices.Contains(ispKeys(), name) {
			v[name] = text
		}
	}
	if len(v) > 0 {
		f.provider = cleanText(v["name"], 128)
		f.contract = statuscode.Contract{OfferedDown: mbpsToBps(v["contract_down_mbps"]), OfferedUp: mbpsToBps(v["contract_up_mbps"]),
			GuaranteedDown: mbpsToBps(v["guaranteed_down_mbps"]), GuaranteedUp: mbpsToBps(v["guaranteed_up_mbps"])}
	}
	if v, code := speedconf.SectionValues(c.src, "system", []string{"box_id"}); code == "" {
		f.box = cleanText(v["box_id"], 64)
	}
	if name := c.box.stored()[boxNameKey]; name != "" { // the owner's name (box group) wins
		f.box = cleanText(name, 64)
	}
	return f
}

// mbpsToBps reads a non-negative Mb/s value with at most 2 decimals; anything else is 0 (not set).
func mbpsToBps(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 12 || strings.Trim(s, "0123456789.") != "" || strings.Count(s, ".") > 1 {
		return 0
	}
	if i := strings.IndexByte(s, '.'); i >= 0 && (i == 0 || len(s)-i-1 > 2 || i == len(s)-1) {
		return 0
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok || r.Sign() <= 0 {
		return 0
	}
	r.Mul(r, big.NewRat(1_000_000, 1))
	if !r.IsInt() || r.Num().BitLen() > 52 {
		return 0
	}
	return r.Num().Int64()
}

// cleanText keeps printable characters (no control or bidi marks) and cuts to n bytes.
func cleanText(s string, n int) string {
	var b strings.Builder
	for _, c := range s {
		if c < 0x20 || c == 0x7f || (c >= 0x200e && c <= 0x200f) || (c >= 0x202a && c <= 0x202e) || (c >= 0x2066 && c <= 0x2069) {
			continue
		}
		if b.Len()+len(string(c)) > n {
			break
		}
		b.WriteRune(c)
	}
	return b.String()
}

func loadTargets(ctx context.Context, st *sqlite.Store) ([]store.Target, error) {
	var out []store.Target
	var cur store.Cursor
	for range 64 {
		p, err := st.Targets(ctx, false, cur, store.MaxPage)
		if err != nil {
			return nil, err
		}
		out = append(out, p.Rows...)
		if p.Next == "" {
			return out, nil
		}
		cur = p.Next
	}
	return out, nil
}

// pingRows reads the window's minutes oldest first by (minute, target).
func pingRows(ctx context.Context, st *sqlite.Store, ts []store.Target, start, end int64) ([]export.PingMinute, error) {
	byID := map[int64]store.Target{}
	for _, t := range ts {
		byID[t.ID] = t
	}
	var out []export.PingMinute
	var cur store.Cursor
	for {
		p, err := st.Minutes(ctx, time.UnixMilli(start), time.UnixMilli(end), store.None[int64](), cur, store.MaxPage)
		if err != nil {
			return nil, err
		}
		for _, m := range p.Rows {
			id := m.TargetID
			t := byID[id]
			out = append(out, export.PingMinute{TS: store.MS(m.TS), TargetID: &id, Addr: t.Addr, Label: t.Label, Role: t.Role,
				Sent: m.Sent, Lost: m.Lost, RTTMin: ptrOf(m.RTTMin), RTTAvg: ptrOf(m.RTTAvg), RTTP95: ptrOf(m.RTTP95),
				RTTMax: ptrOf(m.RTTMax), Jitter: ptrOf(m.JitterUs)})
		}
		if p.Next == "" || len(out) > 4_000_000 {
			break
		}
		cur = p.Next
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].TS < out[j].TS || out[i].TS == out[j].TS && *out[i].TargetID < *out[j].TargetID
	})
	return out, nil
}

// speedRows reads the window's runs oldest first.
func speedRows(ctx context.Context, st *sqlite.Store, start, end int64) ([]speedstore.Row, error) {
	var out []speedstore.Row
	var cur store.Cursor
	for {
		p, err := st.Speedtests(ctx, time.UnixMilli(start), time.UnixMilli(end), cur, store.MaxPage)
		if err != nil {
			return nil, err
		}
		for _, x := range p.Rows {
			out = append(out, rowOf(x))
		}
		if p.Next == "" || len(out) > 1_000_000 {
			return out, nil
		}
		cur = p.Next
	}
}

func loadDossier(ctx context.Context, st *sqlite.Store, src ispConf, start, end, now int64) (*dossier.Data, error) {
	ts, err := loadTargets(ctx, st)
	if err != nil {
		return nil, err
	}
	f := readISP(src)
	d := &dossier.Data{Start: start, End: end, Zone: time.Local, Generated: now, BoxID: f.box,
		Version: revision(debug.ReadBuildInfo), Provider: f.provider, Contract: f.contract}
	for _, t := range ts {
		d.Targets = append(d.Targets, dossier.Target{ID: t.ID, Addr: t.Addr, Label: t.Label, Gateway: t.Role == gatewayRole})
	}
	if d.Minutes, err = pingRows(ctx, st, ts, start, end); err != nil {
		return nil, err
	}
	if d.Speed, err = speedRows(ctx, st, start, end); err != nil {
		return nil, err
	}
	all, err := outageRowsOf(st)(ctx)
	if err != nil {
		return nil, err
	}
	for _, o := range all {
		r := outage.Row{ID: o.ID, StartTS: store.MS(o.Start), Cause: o.CauseCode.Or(""), DurationMs: o.DurationMS.Or(0),
			DurationSrc: o.DurationSource.Or("")}
		if e, ok := o.End.Get(); ok {
			r.EndTS = store.MS(e)
		}
		if r.StartTS < end && (r.EndTS == 0 || r.EndTS > start) {
			d.Outages = append(d.Outages, r)
		}
	}
	return d, nil
}

// slicePager pages rows already read (each export page is cut from them).
type slicePager[T any] struct {
	rows []T
	key  func(*T) export.Key
	i    int
}

func (p *slicePager[T]) Next(_ context.Context, _ export.Key, limit int) ([]T, export.Key, error) {
	if p.i >= len(p.rows) {
		return nil, export.Key{}, nil
	}
	j := min(p.i+limit, len(p.rows))
	out := p.rows[p.i:j]
	p.i = j
	return out, p.key(&out[len(out)-1]), nil
}

func writeCSV(ctx context.Context, st *sqlite.Store, src ispConf, kind string, start, end int64, out *bytes.Buffer) error {
	f := readISP(src)
	o := export.Options{Contract: f.contract, ISPName: f.provider, BoxID: f.box}
	switch kind {
	case report.KindPing:
		ts, err := loadTargets(ctx, st)
		if err != nil {
			return err
		}
		rows, err := pingRows(ctx, st, ts, start, end)
		if err != nil {
			return err
		}
		return export.WritePing(ctx, out, &slicePager[export.PingMinute]{rows: rows,
			key: func(m *export.PingMinute) export.Key { return export.Key{TS: m.TS, ID: *m.TargetID, Valid: true} }}, o)
	case report.KindSpeed:
		rows, err := speedRows(ctx, st, start, end)
		if err != nil {
			return err
		}
		for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 { // newest first
			rows[i], rows[j] = rows[j], rows[i]
		}
		return export.WriteSpeed(ctx, out, &slicePager[speedstore.Row]{rows: rows,
			key: func(r *speedstore.Row) export.Key { return export.Key{TS: r.TS, ID: r.ID, Valid: true} }}, o)
	case report.KindSpeedDetailed:
		rows, err := speedRows(ctx, st, start, end)
		if err != nil {
			return err
		}
		slices.Reverse(rows) // newest first, as the speed CSV
		return export.WriteSpeedDetailed(ctx, out, rows)
	case report.KindEvents:
		rows, err := eventRows(ctx, st, start, end)
		if err != nil {
			return err
		}
		return export.WriteEvents(ctx, out, &slicePager[export.Event]{rows: rows,
			key: func(e *export.Event) export.Key { return export.Key{TS: e.TS, ID: e.ID, Valid: true} }})
	case report.KindOutages:
		rows, err := outageCSVRows(ctx, st, src, start, end)
		if err != nil {
			return err
		}
		return export.WriteOutages(ctx, out, &slicePager[export.Outage]{rows: rows,
			key: func(o *export.Outage) export.Key { return export.Key{TS: o.StartTS, ID: o.ID, Valid: true} }})
	}
	return errors.New("fulld: unknown CSV kind")
}

// eventRows are the stored events of the window, newest first (at most 100 000).
func eventRows(ctx context.Context, st *sqlite.Store, start, end int64) ([]export.Event, error) {
	var out []export.Event
	var cur store.Cursor
	for {
		p, err := st.Events(ctx, time.UnixMilli(start), time.UnixMilli(end), cur, store.MaxPage)
		if err != nil {
			return nil, err
		}
		for _, e := range p.Rows {
			out = append(out, export.Event{ID: e.ID, TS: store.MS(e.TS), Severity: e.Severity, Source: e.Source, Kind: e.Kind,
				Detail: e.Detail.Or("")})
		}
		if p.Next == "" || len(out) >= 100_000 {
			break
		}
		cur = p.Next
	}
	slices.SortFunc(out, func(a, b export.Event) int { // newest first: the pager's order
		if a.TS != b.TS {
			return cmp.Compare(b.TS, a.TS)
		}
		return cmp.Compare(b.ID, a.ID)
	})
	return out, nil
}

// outageCSVRows are the outage CSV's rows: R-01's outages of the window (the dossier's figures),
// joined by start time to the stored rows for the id and the setup at the start.
func outageCSVRows(ctx context.Context, st *sqlite.Store, src ispConf, start, end int64) ([]export.Outage, error) {
	d, err := loadDossier(ctx, st, src, start, end, end)
	if err != nil {
		return nil, err
	}
	all, err := outageRowsOf(st)(ctx)
	if err != nil {
		return nil, err
	}
	byStart := make(map[int64]store.Outage, len(all))
	for _, o := range all {
		byStart[store.MS(o.Start)] = o
	}
	var out []export.Outage
	for _, f := range dossier.Outages(d) {
		s, ok := byStart[f.StartTS]
		if !ok {
			continue
		}
		r := export.Outage{ID: s.ID, StartTS: f.StartTS, Cause: f.Cause, Own: f.Own, CountedMs: f.CountedMs, OwnMs: f.OwnMs,
			Setup: export.SetupCodes{Mode: s.Setup.BoxMode.Or(""), Uplink: s.Setup.UplinkKind.Or(""),
				ISPPath: s.Setup.ISPPath.Or(""), Source: s.Setup.SetupSource.Or("")}}
		if e, ok := s.End.Get(); ok {
			ms := store.MS(e)
			r.EndTS = &ms
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b export.Outage) int {
		if a.StartTS != b.StartTS {
			return cmp.Compare(a.StartTS, b.StartTS)
		}
		return cmp.Compare(a.ID, b.ID)
	})
	return out, nil
}
