//go:build !router

package general

import (
	"bytes"
	"encoding/json"
	"strconv"
	"time"
)

// The flood alert (package SEC-FLOOD): nmbd's record carries nmb-netd's netd_flood_alert (true
// while the firewall drops packets much faster than before) and netd_flood_per_min. The bot
// sends one message when the alert rises and one when it ends, at most floodPerHour rises in
// any hour, and only while telegram.alert_on_flood is on.

const (
	keyOnFlood   = "telegram.alert_on_flood"
	floodPerHour = 2
)

// floodWatch follows the record's flood alert.
type floodWatch struct {
	on     bool
	raised []time.Duration // the rises of the last hour
}

// observe gives the messages for this record (empty when nothing changed).
func (w *floodWatch) observe(details []byte, now time.Duration) []qualityNote {
	var m struct {
		Alert  *bool  `json:"netd_flood_alert"`
		PerMin *int64 `json:"netd_flood_per_min"`
	}
	dec := json.NewDecoder(bytes.NewReader(details))
	if dec.Decode(&m) != nil || m.Alert == nil {
		return nil
	}
	per := int64(0)
	if m.PerMin != nil && *m.PerMin >= 0 && *m.PerMin <= maxCount {
		per = *m.PerMin
	}
	switch {
	case *m.Alert && !w.on:
		w.on = true
		kept := w.raised[:0]
		for _, at := range w.raised {
			if now-at < hour {
				kept = append(kept, at)
			}
		}
		w.raised = kept
		if len(w.raised) >= floodPerHour {
			return nil
		}
		w.raised = append(w.raised, now)
		return []qualityNote{{key: "flood_high", value: strconv.FormatInt(per, 10)}}
	case !*m.Alert && w.on:
		w.on = false
		return []qualityNote{{key: "flood_ok"}}
	}
	return nil
}
