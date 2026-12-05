package dossier

import (
	"sort"
	"strconv"

	"nmb/internal/report/figures"
	"nmb/internal/report/statuscode"
)

// The comparison part (brief R-03 4.10, B5). The country file of C-10 (official tool, complaint
// path, national statistics) is not in this build, so the dossier compares only what the box
// itself has: each engine and server's completed line tests against the contract speeds the
// owner entered and against each other. It names no regulator, no national figure and claims no
// official standing; a line says the country comparison is not there.

// maxCompareRows bounds the table (one row per engine and server).
const maxCompareRows = 50

type compareKey struct{ engine, server string }

type compareSum struct {
	n, nDown, nUp int64
	down, up      int64 // sums, bit/s
}

func (r renderer) comparison(v *view, d *Data, rep *figures.Report) {
	v.CompareTitle = r.t("report.compare.title")
	v.CompareIntro = r.t("report.compare.intro")
	v.CompareCountry = r.t("report.compare.country")
	sums, order := compareSums(d, rep)
	if len(order) == 0 {
		v.CompareNone = r.t("report.compare.none")
		return
	}
	v.Compare.Head = []string{r.t("report.tests.engine"), r.t("report.tests.server"), r.t("report.compare.tests"),
		r.t("report.compare.down"), r.t("report.compare.down_share"), r.t("report.compare.up"), r.t("report.compare.up_share")}
	for i, k := range order {
		if i == maxCompareRows {
			break
		}
		s := sums[k]
		server := k.server
		if server == "" {
			server = "–"
		}
		down, up := meanOf(s.down, s.nDown), meanOf(s.up, s.nUp)
		v.Compare.Rows = append(v.Compare.Rows, []cell{{Text: k.engine}, {Text: server}, {Text: strconv.FormatInt(s.n, 10)},
			{Text: r.mbps(down)}, {Text: r.shareOf(down, d.Contract.OfferedDown)}, {Text: r.mbps(up)},
			{Text: r.shareOf(up, d.Contract.OfferedUp)}})
	}
}

// compareSums groups the completed line tests (no LAN test) by engine and server, ordered by
// engine, then server.
func compareSums(d *Data, rep *figures.Report) (map[compareKey]*compareSum, []compareKey) {
	line := map[int64]bool{}
	for _, t := range rep.Tests {
		line[t.ID] = t.Scope != statuscode.ScopeLAN && t.Status == "ok"
	}
	sums := map[compareKey]*compareSum{}
	var order []compareKey
	for i := range d.Speed {
		row := &d.Speed[i]
		if !line[row.ID] {
			continue
		}
		k := compareKey{engine: row.Engine}
		if row.ServerName != nil {
			k.server = *row.ServerName
		}
		s := sums[k]
		if s == nil {
			s = &compareSum{}
			sums[k] = s
			order = append(order, k)
		}
		s.n++
		if row.DownBps != nil && *row.DownBps >= 0 {
			s.nDown, s.down = s.nDown+1, s.down+*row.DownBps
		}
		if row.UpBps != nil && *row.UpBps >= 0 {
			s.nUp, s.up = s.nUp+1, s.up+*row.UpBps
		}
	}
	sort.Slice(order, func(i, j int) bool {
		if order[i].engine != order[j].engine {
			return order[i].engine < order[j].engine
		}
		return order[i].server < order[j].server
	})
	return sums, order
}

// meanOf is sum/n rounded down, nil when nothing was measured.
func meanOf(sum, n int64) *int64 {
	if n == 0 {
		return nil
	}
	m := sum / n
	return &m
}

// shareOf is v as a percent of the contract speed, "–" when either is unknown.
func (r renderer) shareOf(v *int64, contract int64) string {
	if v == nil || contract <= 0 {
		return "–"
	}
	return r.scaled(*v*1000/contract, 10, 1, "%")
}
