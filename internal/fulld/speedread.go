//go:build !router

package fulld

import (
	"context"
	"encoding/json"
	"time"

	"nmb/internal/clock"
	"nmb/internal/probe/outage"
	"nmb/internal/report/figures"

	"nmb/internal/routerd"
	"nmb/internal/speedstore"
	"nmb/internal/store"
	"nmb/internal/store/sqlite"
	"nmb/internal/web/api/events"
)

// historyOf is the database behind the daemon's history sink; nil: none.
func historyOf(p routerd.GeneralParts) *sqlite.Store {
	if h, ok := p.History.(*History); ok && h != nil {
		return h.db
	}
	return nil
}

func ptrOf[T any](o store.Opt[T]) *T {
	if v, ok := o.Get(); ok {
		return &v
	}
	return nil
}

func msPtr(o store.Opt[time.Time]) *int64 {
	if v, ok := o.Get(); ok {
		ms := store.MS(v)
		return &ms
	}
	return nil
}

func boolPtr(o store.Opt[bool]) *int64 {
	if v, ok := o.Get(); ok {
		n := int64(0)
		if v {
			n = 1
		}
		return &n
	}
	return nil
}

// rowOf is speedRow backwards: the history's row in the result store's shape (the page's JSON).
func rowOf(x store.Speedtest) speedstore.Row {
	r := speedstore.Row{ID: x.ID, TS: store.MS(x.TS), Trigger: x.Trigger, Status: x.Status, Engine: x.Engine,
		ServerID: ptrOf(x.ServerID), ServerName: ptrOf(x.ServerName), ServerHost: ptrOf(x.ServerHost),
		ServerLocation: ptrOf(x.ServerLocation), ServerIP: ptrOf(x.ServerIP), Colo: ptrOf(x.Colo),
		DownBps: ptrOf(x.DownBps), UpBps: ptrOf(x.UpBps), PingUs: ptrOf(x.PingUs), JitterUs: ptrOf(x.JitterUs),
		LossPct: ptrOf(x.LossPct), DownLoadedLatMs: ptrOf(x.DownLoadedLatMS), UpLoadedLatMs: ptrOf(x.UpLoadedLatMS),
		BufferbloatGrade: ptrOf(x.BufferbloatGrade), BufferbloatDeltaMs: ptrOf(x.BufferbloatDeltaMS),
		ResultURL: ptrOf(x.ResultURL), Error: ptrOf(x.Error),
		ConnectionType: ptrOf(x.ConnectionType), ConnectionTypeSource: ptrOf(x.ConnectionTypeSource),
		ClientIP: ptrOf(x.ClientIP), ClientIPv6: ptrOf(x.ClientIPv6), ClientIPSource: ptrOf(x.ClientIPSource),
		ClientIPCheckedTS: msPtr(x.ClientIPCheckedTS), BoundIface: ptrOf(x.BoundIface), BoundIP: ptrOf(x.BoundIP),
		Retransmits: ptrOf(x.Retransmits), TCPWindow: ptrOf(x.TCPWindow), CycleTS: msPtr(x.CycleTS),
		DurationMs: ptrOf(x.DurationMS), NMBVersion: ptrOf(x.NMBVersion),
		BoxMode: ptrOf(x.Setup.BoxMode), UplinkKind: ptrOf(x.Setup.UplinkKind), ISPPath: ptrOf(x.Setup.ISPPath),
		SetupSource: ptrOf(x.Setup.SetupSource),
		ReasonCode:  ptrOf(x.ReasonCode), EngineVersion: ptrOf(x.EngineVersion), BytesDown: ptrOf(x.BytesDown),
		BytesUp: ptrOf(x.BytesUp), StreamsDown: ptrOf(x.StreamsDown), StreamsUp: ptrOf(x.StreamsUp),
		IPVersion: ptrOf(x.IPVersion), GateVisible: boolPtr(x.GateVisible), GatePeakKbps: ptrOf(x.GatePeakKbps),
		CPUPeakPct: ptrOf(x.CPUPeakPct), BoxUID: ptrOf(x.BoxUID), ISPName: ptrOf(x.ISPName),
		ISPNameSource: ptrOf(x.ISPNameSource), UserAgentCustom: boolPtr(x.UserAgentCustom)}
	if x.RawJSON != nil {
		s := string(x.RawJSON)
		r.RawJSON = &s
	}
	return r
}

// readTimeout bounds one web read of the database.
const readTimeout = 5 * time.Second

// resultsPageBytes bounds the rows of one speed.results answer (speedstore keeps 48 KiB too).
const resultsPageBytes = 48 << 10

// historyRows is the speed area's Rows over the history database (cursor v2).
type historyRows struct {
	st  *sqlite.Store
	clk clock.Clock
}

func (h historyRows) LastID() int64 {
	ctx, cancel := h.clk.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	id, _ := h.st.LastSpeedtestID(ctx)
	return id
}

func (h historyRows) Rows(after int64, limit int) (speedstore.Page, error) {
	ctx, cancel := h.clk.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	limit = max(1, min(limit, store.MaxPage))
	xs, err := h.st.SpeedtestsSince(ctx, after, limit+1)
	if err != nil {
		return speedstore.Page{}, err
	}
	p := speedstore.Page{Store: "history", More: len(xs) > limit}
	for i := range xs[:min(len(xs), limit)] {
		p.Rows = append(p.Rows, rowOf(xs[i]))
	}
	return p, nil
}

func readAllOutages(ctx context.Context, st *sqlite.Store) ([]store.Outage, bool, error) {
	var out []store.Outage
	var cur store.Cursor
	for {
		p, err := st.Outages(ctx, time.Time{}, time.UnixMilli(1<<53-1), cur, store.MaxPage)
		if err != nil {
			return nil, false, err
		}
		out = append(out, p.Rows...)
		if p.Next == "" {
			return out, true, nil
		}
		if len(out) > 1<<16 {
			return out, false, nil
		}
		cur = p.Next
	}
}

// outageRowsOf reads every outage of the database for the events list.
func outageRowsOf(st *sqlite.Store) events.OutageRows {
	return func(ctx context.Context) ([]store.Outage, error) {
		out, _, err := readAllOutages(ctx, st)
		return out, err
	}
}

// statusWindow is the status view's minutes and outages from the database (package S-02y):
// the store's target ids are given as the probe's index + 1, the view's ids.
func statusWindow(h *History) func(start, end int64) ([]figures.Minute, []outage.Row, bool) {
	idx := map[int64]int64{}
	for i, id := range h.ids {
		idx[id] = int64(i) + 1
	}
	return func(start, end int64) ([]figures.Minute, []outage.Row, bool) {
		ctx, cancel := h.clk.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		mins, err := windowMinutes(ctx, h.db, idx, start, end)
		if err != nil {
			return nil, nil, false
		}
		outs, ok := windowOutages(ctx, h.db, start)
		if !ok {
			return nil, nil, false
		}
		return mins, outs, true
	}
}

func windowOutages(ctx context.Context, st *sqlite.Store, start int64) ([]outage.Row, bool) {
	all, complete, err := readAllOutages(ctx, st)
	if err != nil || !complete {
		return nil, false
	}
	return viewOutages(all, start), true
}

const lineGapMax = 5 * time.Minute

func statusLineSince(h *History) func(state string, wall int64) (int64, bool) {
	return func(state string, wall int64) (int64, bool) {
		if h == nil || h.db == nil || wall <= 0 {
			return 0, false
		}
		ctx, cancel := h.clk.WithTimeout(context.Background(), readTimeout)
		defer cancel()
		switch state {
		case outage.LineDown:
			return lineDownSince(ctx, h.db, wall)
		case outage.LineUp:
			return lineUpSince(ctx, h.db, wall)
		default:
			return 0, false
		}
	}
}

func lineDownSince(ctx context.Context, st *sqlite.Store, wall int64) (int64, bool) {
	p, err := st.OpenOutages(ctx, "", 16)
	if err != nil || len(p.Rows) == 0 {
		return 0, false
	}
	var earliest int64
	for _, o := range p.Rows {
		ts := store.MS(o.Start)
		if ts > 0 && ts <= wall && (earliest == 0 || ts < earliest) {
			earliest = ts
		}
	}
	return earliest, earliest > 0
}

func lineUpSince(ctx context.Context, st *sqlite.Store, wall int64) (int64, bool) {
	open, err := st.OpenOutages(ctx, "", 1)
	if err != nil || len(open.Rows) > 0 {
		return 0, false
	}
	recent, err := st.Minutes(ctx, time.UnixMilli(wall-lineGapMax.Milliseconds()), time.UnixMilli(wall+60_000), store.None[int64](), "", 1)
	if err != nil || len(recent.Rows) == 0 {
		return 0, false
	}
	all, complete, err := readAllOutages(ctx, st)
	if err != nil || !complete {
		return 0, false
	}
	if end := latestClosedOutageEnd(all, wall); end > 0 {
		return end, true
	}
	first, err := st.Minutes(ctx, time.Time{}, time.UnixMilli(wall+1), store.None[int64](), "", 1)
	if err != nil || len(first.Rows) == 0 {
		return 0, false
	}
	ts := store.MS(first.Rows[0].TS)
	return ts, ts > 0 && ts <= wall
}

func latestClosedOutageEnd(all []store.Outage, wall int64) int64 {
	var latest int64
	for _, o := range all {
		end, ok := o.End.Get()
		if !ok {
			continue
		}
		ms := store.MS(end)
		if ms > 0 && ms <= wall && ms > latest {
			latest = ms
		}
	}
	return latest
}

// windowMinutes reads the minutes of [start, end] of the targets in idx, as the view's ids.
func windowMinutes(ctx context.Context, db *sqlite.Store, idx map[int64]int64, start, end int64) ([]figures.Minute, error) {
	var mins []figures.Minute
	var cur store.Cursor
	for range 1 << 10 {
		p, err := db.Minutes(ctx, time.UnixMilli(start), time.UnixMilli(end), store.None[int64](), cur, store.MaxPage)
		if err != nil {
			return nil, err
		}
		for _, m := range p.Rows {
			if id, ok := idx[m.TargetID]; ok {
				mins = append(mins, figures.Minute{Target: id, TS: store.MS(m.TS), Sent: m.Sent, Lost: m.Lost,
					RTTMin: fopt(m.RTTMin), RTTAvg: fopt(m.RTTAvg), RTTMax: fopt(m.RTTMax), Jitter: fopt(m.JitterUs)})
			}
		}
		if p.Next == "" {
			break
		}
		cur = p.Next
	}
	return mins, nil
}

// viewOutages turns the stored outages into the view's rows; ones that ended before start are
// left out.
func viewOutages(all []store.Outage, start int64) []outage.Row {
	var outs []outage.Row
	for _, o := range all {
		r := outage.Row{ID: o.ID, StartTS: store.MS(o.Start), Cause: o.CauseCode.Or(""),
			DurationMs: o.DurationMS.Or(0), DurationSrc: o.DurationSource.Or("")}
		if e, ok := o.End.Get(); ok {
			r.EndTS = store.MS(e)
			if r.EndTS < start {
				continue
			}
		}
		outs = append(outs, r)
	}
	return outs
}

func fopt(o store.Opt[int64]) figures.Opt[int64] {
	v, ok := o.Get()
	return figures.Opt[int64]{V: v, OK: ok}
}

// Rows is speed.results on the database (routerd.HistorySink): ids above after, oldest first.
func (h *History) Rows(after int64, limit int) ([]speedstore.Row, bool, bool) {
	if h.db == nil {
		return nil, false, false
	}
	p, err := historyRows{st: h.db, clk: h.clk}.Rows(after, limit)
	if err != nil {
		return nil, false, false
	}
	if p.Rows == nil {
		p.Rows = []speedstore.Row{}
	}
	// one answer is one IPC frame (64 KiB): imported Python rows carry up to 5 KB of raw_json,
	// so a page is cut by bytes as the file store's is (package C-02c follow-up)
	total := 0
	for i, r := range p.Rows {
		line, err := json.Marshal(r)
		if total += len(line); err != nil || total > resultsPageBytes && i > 0 {
			return p.Rows[:i], true, true
		}
	}
	return p.Rows, p.More, true
}

// OutageRows is probe.outages on the database (package C-02c follow-up): the closed outages,
// imported ones included, oldest first, numbered 1.. in that order for the verb's paging (a row's
// id is no stored id, outage.Row.ID). False: the database could not be read.
func (h *History) OutageRows(after int64, limit int) ([]outage.Row, bool, bool) {
	if h.db == nil {
		return nil, false, false
	}
	ctx, cancel := h.clk.WithTimeout(context.Background(), readTimeout)
	defer cancel()
	all, err := outageRowsOf(h.db)(ctx)
	if err != nil {
		return nil, false, false
	}
	out := []outage.Row{}
	n := int64(0)
	for _, o := range all {
		e, closed := o.End.Get()
		if !closed {
			continue
		}
		n++
		if n <= after {
			continue
		}
		if len(out) == limit {
			return out, true, true
		}
		out = append(out, outage.Row{ID: n, StartTS: store.MS(o.Start), EndTS: store.MS(e), Cause: o.CauseCode.Or(""),
			DurationMs: o.DurationMS.Or(0), DurationSrc: o.DurationSource.Or("")})
	}
	return out, false, true
}
