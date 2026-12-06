package export

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

type outagePages struct {
	rows []Outage
	at   int
}

func (p *outagePages) Next(_ context.Context, _ Key, limit int) ([]Outage, Key, error) {
	if p.at >= len(p.rows) {
		return nil, Key{}, nil
	}
	end := min(len(p.rows), p.at+limit)
	page := p.rows[p.at:end]
	p.at = end
	last := page[len(page)-1]
	return page, Key{TS: last.StartTS, ID: last.ID, Valid: true}, nil
}

// T-COLS-OUTAGE: the 17 columns (the local times appended), ONGOING for an open outage, cause_kind isp/own, the split
// seconds and the setup codes; no rows gives the header only.
func TestOutageRows(t *testing.T) {
	end := int64(1_796_000_090_500)
	src := &outagePages{rows: []Outage{
		{ID: 7, StartTS: 1_796_000_000_000, EndTS: &end, Cause: "all_targets_lost", CountedMs: 90_500,
			Setup: SetupCodes{Mode: "standalone", Uplink: "ethernet"}},
		{ID: 9, StartTS: 1_796_000_200_000, Cause: "all_targets_lost", Own: true, OwnMs: 12_340},
	}}
	var b bytes.Buffer
	if err := WriteOutages(context.Background(), &b, src); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(b.String(), "\r\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("%q", b.String())
	}
	for i, l := range lines {
		if n := strings.Count(strings.TrimRight(l, "\r"), ",") + 1; n != 17 {
			t.Fatalf("line %d has %d cells: %q", i, n, l)
		}
	}
	if !strings.HasPrefix(lines[0], "outage_id,start_time_iso,end_time_iso") {
		t.Fatalf("header %q", lines[0])
	}
	for _, want := range []string{"7,", ",90.5,all_targets_lost,isp,90.5,0.0,standalone,ethernet,,"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("row 1 %q lacks %q", lines[1], want)
		}
	}
	if !strings.HasSuffix(strings.TrimRight(lines[1], "\r"), ",2026-11-30 00:53:20,2026-11-30 00:54:50,UTC") ||
		!strings.HasSuffix(strings.TrimRight(lines[2], "\r"), ",2026-11-30 00:56:40,,UTC") {
		t.Errorf("local times %q %q", lines[1], lines[2])
	}
	for _, want := range []string{",ONGOING,", ",own,0.0,12.3,"} {
		if !strings.Contains(lines[2], want) {
			t.Errorf("row 2 %q lacks %q", lines[2], want)
		}
	}
	var empty bytes.Buffer
	if err := WriteOutages(context.Background(), &empty, &outagePages{}); err != nil || strings.Count(empty.String(), "\n") != 1 {
		t.Fatalf("%q %v", empty.String(), err)
	}
}

// SETUPCOL: the local columns are written in the box's zone, named; a bad zone name is refused.
func TestLocalColumnsInZone(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Budapest")
	if err != nil {
		t.Skip("no zone data")
	}
	UseZone(Zone{Loc: loc, Name: "Europe/Budapest"})
	defer UseZone(Zone{Loc: time.UTC, Name: "UTC"})
	ms := int64(1_796_000_000_000)
	if n := localTime(ms); string(n.buf[:n.n]) != "2026-11-30 01:53:20" || zoneName(ms) != "Europe/Budapest" {
		t.Errorf("local %q zone %q", n.buf[:n.n], zoneName(ms))
	}
	UseZone(Zone{Loc: loc})
	if zoneName(ms) != "CET" {
		t.Errorf("abbreviation %q", zoneName(ms))
	}
	for name, ok := range map[string]bool{"Europe/Budapest": true, "UTC": true, "../etc/passwd": false, "/x": false, "a b": false, "": false} {
		if ValidZoneName(name) != ok {
			t.Errorf("ValidZoneName(%q) != %v", name, ok)
		}
	}
}
