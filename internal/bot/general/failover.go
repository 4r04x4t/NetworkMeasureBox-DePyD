//go:build !router

package general

import (
	"bytes"
	"encoding/json"
)

// The WAN failover alert (package G5b; Python's bot/alerts.py check_wan_failover and its texts
// wan_failover_firing and wan_failover_resolved): nmbd's record carries nmb-netd's
// netd_failover_state with the primary WAN and the link in use. The bot sends one message when
// the traffic moves to the backup and one when it is back on the primary. As in Python there is
// no setting: a failover is always told.

const failoverOnBackup = "on_backup"

// failoverWatch follows the record's failover state.
type failoverWatch struct {
	onBackup bool
}

// observe gives the messages for this record (empty when nothing changed). A link name that is
// not a kernel link name's form is not shown.
func (w *failoverWatch) observe(details []byte) []qualityNote {
	var m struct {
		State   *string `json:"netd_failover_state"`
		Primary string  `json:"netd_failover_primary"`
		Active  string  `json:"netd_failover_active"`
	}
	if json.NewDecoder(bytes.NewReader(details)).Decode(&m) != nil || m.State == nil {
		return nil
	}
	on := *m.State == failoverOnBackup
	primary, active := linkName(m.Primary), linkName(m.Active)
	switch {
	case on && !w.onBackup:
		w.onBackup = true
		return []qualityNote{{key: "wan_failover_firing", primary: primary, active: active}}
	case !on && w.onBackup:
		w.onBackup = false
		return []qualityNote{{key: "wan_failover_resolved", primary: primary}}
	}
	return nil
}

// linkName is s when it has a kernel link name's form (1-15 of a-z A-Z 0-9 . _ -), else "-".
func linkName(s string) string {
	if s == "" || len(s) > 15 {
		return "-"
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return "-"
		}
	}
	return s
}
