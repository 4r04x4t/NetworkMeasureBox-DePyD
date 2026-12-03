//go:build !router

package routerd

import "nmb/internal/probe/outage"

// The general build's outage hand-off (brief S-02 P4): the events area of the web API pages
// the outage list through an OutageReader. Not in the router build (outageweb_router.go), so
// the router binary links none of it.

// OutageReader gives the closed outage rows with an id above after (limit at most, oldest
// first) and, on the last page, the open outage with the id it will keep when it closes.
type OutageReader func(after int64, limit int) OutagePage

// outageHook is embedded in WebDeps.
type outageHook struct {
	// Outages, when set, is handed the outage list's reader once the outage engine has started;
	// nil: not handed out.
	Outages func(OutageReader)
}

// outageStarted is the end of startOutage: the log of what the start found, then the reader
// to the hook, when one is set.
func (dm *daemon) outageStarted(ow *outageWatch) {
	dm.outageLog()
	if hand := dm.webDeps.Outages; hand != nil {
		hand(ow.readPage)
	}
}

// readPage is page with the open outage's id filled in (the id it gets when it closes), for
// readers outside the daemon; arguments out of range give an empty page.
func (ow *outageWatch) readPage(after int64, limit int) OutagePage {
	if after < 0 || limit < 1 || limit > MaxOutageRows {
		return OutagePage{Rows: []outage.Row{}}
	}
	ow.mu.Lock()
	defer ow.mu.Unlock()
	p := OutagePage{Store: ow.store, Rows: []outage.Row{}}
	for _, row := range ow.rows { // as page (outage.go), under the same lock as the open id
		if row.ID <= after {
			continue
		}
		if len(p.Rows) == limit {
			p.More = true
			return p
		}
		p.Rows = append(p.Rows, row)
	}
	if row, open := ow.det.Open(); open {
		row.ID = ow.nextID
		p.Open = &row
	}
	return p
}
