package routerd

import (
	"nmb/internal/speedstore"
	"nmb/internal/status"
)

// The durable place of a profile (package P-10a, verifier finding F10 of the round on 6ba80a7).
//
// The daemon keeps its minute files, its outages and its speed test rows on a durable place the
// profile names: on the router the USB data stick, which may be absent (the rows then stay in
// RAM or memory, and that is a normal state of the router: the record stays ok and says
// "ram" or "memory"); on a PC or Pi the state folder on the machine's disk, which is always
// there unless something is wrong with it. Durable says which of the two the profile has. Its
// zero value is the router's: every member, line and state of the router build is as it was
// before this type existed.

// Durable describes the profile's durable place.
type Durable struct {
	// Code is the status code of the place where the daemon's own code says "usb": in
	// probe_store, outage_store, results_store and usage_store, in the probe_store line, in the
	// store of the outage list and in the name of the probe's write-error counter
	// (probe_<code>_write_errors). "": "usb".
	Code string
	// Required: the place must be there. While minutes, outages or rows that belong on it are
	// kept elsewhere (it cannot be opened: missing, of another owner or mode, a link), the
	// record is degraded and its errors name the store: probe_store_unavailable,
	// outage_store_unavailable, results_store_unavailable. false: an absent place is normal.
	Required bool
}

// The errors of a required durable place that is not there.
const (
	errProbeStore   = "probe_store_unavailable"
	errOutageStore  = "outage_store_unavailable"
	errResultsStore = "results_store_unavailable"
	// durableParts is the number of stores that use the place.
	durableParts = 3
)

// placeCode is the status code of a place: the profile's code for the durable place, every
// other code as it is.
func (d Durable) placeCode(code string) string {
	if code == speedstore.PlaceUSB && d.Code != "" {
		return d.Code
	}
	return code
}

// durableErrors are the record's errors for a required durable place that is not used: one per
// store, since the loop first saw it. Without Required there is none.
func (dm *daemon) durableErrors() []status.ErrorItem {
	if !dm.durable.Required {
		return nil
	}
	missing := [durableParts]bool{dm.probeStoreMissing(), dm.outageStoreMissing(), dm.resultsStoreMissing()}
	codes := [durableParts]string{errProbeStore, errOutageStore, errResultsStore}
	var out []status.ErrorItem
	for i, gone := range missing {
		if !gone {
			dm.durableSince[i] = 0
			continue
		}
		if dm.durableSince[i] == 0 {
			dm.durableSince[i] = dm.clock.Wall().UnixMilli()
		}
		out = append(out, status.ErrorItem{Code: codes[i], SinceTS: dm.durableSince[i]})
	}
	return out
}

// probeStoreMissing: the probe has a durable place and its last minutes went to RAM only.
func (dm *daemon) probeStoreMissing() bool {
	ms := dm.measure
	return ms != nil && dm.probe != nil && dm.probe.Data.Path != "" && ms.rec.snapshot().store == storeRAM
}

// outageStoreMissing: the outage engine has a durable place, has looked for it, and keeps its
// list in memory.
func (dm *daemon) outageStoreMissing() bool {
	ow := dm.outage
	if ow == nil || ow.cfg.Stick == nil {
		return false
	}
	ow.mu.Lock()
	defer ow.mu.Unlock()
	return ow.looked && ow.store == outageMemory
}

// resultsStoreMissing: the speed store is on, has a durable place, and could not be opened or
// keeps its rows in memory.
func (dm *daemon) resultsStoreMissing() bool {
	if !dm.speedDeps.Enabled || dm.speedDeps.Stick == nil {
		return false
	}
	if dm.speed.failed {
		return true
	}
	f, _, ok := dm.storeSnapshot()
	return ok && f.ResultsStore != speedstore.PlaceUSB
}
