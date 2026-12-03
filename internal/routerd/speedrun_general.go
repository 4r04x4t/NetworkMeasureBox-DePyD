//go:build !router

package routerd

import (
	"strings"

	"nmb/internal/speed/runner"
	"nmb/internal/status"
)

// The general build's engine set in the daemon (package M-04c, brief M-04c R9, R10).

// hasEngine: the runner is made with iPerf3 or an engine of the set.
func (rd RunDeps) hasEngine() bool { return rd.Engine != nil || len(rd.General.Engines) > 0 }

// engineDetails are the record's members of the engine set (R9): the codes in run order and
// the engine of the newest row; nothing for a runner without a set.
func engineDetails(st runner.Status) []status.Member {
	if len(st.Engines) == 0 {
		return nil
	}
	m := []status.Member{{Name: "speed_engines", Value: strings.Join(st.Engines, ",")}}
	if st.LastEngine != "" {
		m = append(m, status.Member{Name: "speed_last_engine", Value: st.LastEngine})
	}
	return m
}
