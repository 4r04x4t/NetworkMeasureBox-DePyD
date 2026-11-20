package routerd

import (
	"encoding/json"

	"nmb/internal/statefile"
	"nmb/internal/statefile/strictjson"
)

// The markers of the run folder (brief 3.4). Both are RAM files: nothing persistent is written.
const (
	runName      = "run.json"
	startsName   = "starts.json"
	runFormat    = "nmb-run/1"
	startsFormat = "nmb-starts/1"
	stopClean    = "clean"
	bootIDLen    = 8
)

// Restart reasons this package can tell (a subset of F-04c 3.7.4): without a persistent marker
// and supervisor facts, everything that is not a clean stop in this boot is unknown.
const (
	reasonClean   = "clean"
	reasonUnknown = "unknown"
)

// runMarker is run.json (F-04c 3.7.4). Times are ms UTC. A boot id that is not known is absent.
type runMarker struct {
	Format    string `json:"format"`
	Boot      string `json:"boot,omitempty"`
	Pid       int64  `json:"pid"`
	StartedTS int64  `json:"started_ts"`
	StoppedTS int64  `json:"stopped_ts,omitempty"`
	Stop      string `json:"stop,omitempty"`
}

// startCounts is starts.json: the starts of the daemon in this boot, how many of the earlier
// runs did not stop cleanly (brief RT-1043a3 14 point 5), and which start counted last (the pid
// and started_ts of its run marker). The file is written before run.json, so a start that dies
// between the two writes is counted, and the next start sees that the run marker is not the
// counted start's and takes that start as not cleanly stopped.
// While the boot is not known nothing can be counted (an unknown boot is never "the same
// boot"): the file then holds its format only, and no count is logged. Absent, not invented.
type startCounts struct {
	Format    string `json:"format"`
	Boot      string `json:"boot,omitempty"`
	Starts    int64  `json:"starts"`
	Unclean   int64  `json:"unclean"`
	Pid       int64  `json:"pid"`
	StartedTS int64  `json:"started_ts"`
}

// uncounted is starts.json while the boot is unknown.
type uncounted struct {
	Format string `json:"format"`
}

// file is what is written as starts.json.
func (c startCounts) file() any {
	if c.Boot == "" {
		return uncounted{Format: startsFormat}
	}
	return c
}

// decodeRun reads a run marker; anything but a marker of this format with sane members is absent.
func decodeRun(data []byte) (runMarker, bool) {
	var m runMarker
	if strictjson.Decode(data, &m, strictjson.IgnoreUnknown) != nil {
		return runMarker{}, false
	}
	ok := m.Format == runFormat && m.Pid > 0 && m.StartedTS > 0 && m.StoppedTS >= 0 &&
		(m.Boot == "" || validBoot(m.Boot)) && (m.Stop == "" || m.Stop == stopClean)
	if !ok {
		return runMarker{}, false
	}
	return m, true
}

// decodeStarts reads the counters; a damaged file is absent.
func decodeStarts(data []byte) (startCounts, bool) {
	var c startCounts
	if strictjson.Decode(data, &c, strictjson.IgnoreUnknown) != nil {
		return startCounts{}, false
	}
	ok := c.Format == startsFormat && c.Starts >= 1 && c.Unclean >= 0 && c.Unclean < c.Starts &&
		c.Starts <= strictjson.MaxSafeInt && validBoot(c.Boot) && c.Pid >= 0 && c.StartedTS >= 0
	if !ok {
		return startCounts{}, false
	}
	return c, true
}

// validBoot: the boot id part of a BootStamp, 8 lower-case hex digits.
func validBoot(s string) bool {
	if len(s) != bootIDLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		if !(s[i] >= '0' && s[i] <= '9' || s[i] >= 'a' && s[i] <= 'f') {
			return false
		}
	}
	return true
}

func readRun(dir *statefile.Dir, rule statefile.FileRule) (runMarker, bool) {
	data, err := dir.Read(runName, rule)
	if err != nil {
		return runMarker{}, false
	}
	return decodeRun(data)
}

func readStarts(dir *statefile.Dir, rule statefile.FileRule) (startCounts, bool) {
	data, err := dir.Read(startsName, rule)
	if err != nil {
		return startCounts{}, false
	}
	return decodeStarts(data)
}

// sameBoot: both ids are known and equal. An unknown boot is never "the same boot".
func sameBoot(a, b string) bool { return a != "" && a == b }

// lastRunClean reports whether the run before this start stopped cleanly, as far as the RAM
// markers can show: the run marker is of this boot and says clean, and, when the counters of
// this boot are there, it is the marker of the start that counted last. A clean marker of an
// older run (left because a later start died before it wrote its own, or could not write it)
// proves nothing about the last run.
func lastRunClean(prev runMarker, prevOK bool, old startCounts, oldOK bool, boot string) bool {
	if !prevOK || !sameBoot(prev.Boot, boot) || prev.Stop != stopClean {
		return false
	}
	if oldOK && sameBoot(old.Boot, boot) {
		return old.Pid == prev.Pid && old.StartedTS == prev.StartedTS
	}
	return true
}

// restartReason is clean when the previous run of the same boot stopped cleanly, else unknown
// (brief 3.4): first start, power loss, kill, out-of-memory kill and crash cannot be told apart
// from RAM markers, and naming one would be a guess.
func restartReason(prev runMarker, prevOK bool, old startCounts, oldOK bool, boot string) string {
	if lastRunClean(prev, prevOK, old, oldOK, boot) {
		return reasonClean
	}
	return reasonUnknown
}

// nextStarts counts the start whose run marker is self. The counters go on only inside one
// known boot; the earlier run counts as unclean unless lastRunClean. known is false while the
// boot is unknown: there is then no count at all.
func nextStarts(old startCounts, oldOK bool, prev runMarker, prevOK bool, self runMarker) (next startCounts, known bool) {
	next = startCounts{Format: startsFormat, Boot: self.Boot, Starts: 1, Pid: self.Pid, StartedTS: self.StartedTS}
	if self.Boot == "" {
		return startCounts{Format: startsFormat}, false
	}
	if !oldOK || !sameBoot(old.Boot, self.Boot) {
		return next, true
	}
	next.Starts, next.Unclean = old.Starts, old.Unclean
	if next.Starts < strictjson.MaxSafeInt {
		next.Starts++
	}
	if !lastRunClean(prev, prevOK, old, oldOK, self.Boot) && next.Unclean < next.Starts-1 {
		next.Unclean++
	}
	return next, true
}

// writeJSON replaces name with the JSON text of v through the checked folder handle.
func writeJSON(dir *statefile.Dir, name string, v any, rule statefile.FileRule) error {
	data, err := json.Marshal(v)
	if err != nil {
		return &statefile.Error{Op: "write", File: name, Reason: statefile.ReasonBadJSON, Err: err}
	}
	return dir.WriteAtomic(name, append(data, '\n'), rule)
}
