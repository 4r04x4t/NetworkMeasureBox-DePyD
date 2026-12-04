//go:build !router

package fulld

import (
	"strconv"
	"strings"

	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/config/value"
	"nmb/internal/speed/runner"
)

// The measurement automation's settings (package AUTO): speedtest.schedule_cron and the
// traffic_gate.* keys (with their [speedtest] idle_threshold_* aliases, 3.11.2), which the speed
// reader does not type. Read at every evaluation of the schedule: root's nmb.conf, the box
// settings file over it (the page and nmbd --config-set write there), each value checked by its
// schema row; a refused value is the default, except a cron the runner must show as refused.

// autoConf reads runner.Auto.
type autoConf struct {
	src  speedconf.Source
	box  boxConf
	keys *schema.Table
}

// The keys of runner.Auto by their canonical names, and the aliases of root's file.
const (
	keyCron        = "speedtest.schedule_cron"
	keyGateMode    = "traffic_gate.mode"
	keyGatePercent = "traffic_gate.threshold_percent"
	keyGateKbps    = "traffic_gate.threshold_kbps"
)

// gateAliases are [speedtest]'s alias of each gate key (spec/config/keys.json alias_of).
func gateAliases() map[string]string {
	return map[string]string{"idle_threshold_mode": keyGateMode, "idle_threshold_percent": keyGatePercent,
		"idle_threshold_kbps": keyGateKbps}
}

// AutoKeys are the box settings file's keys of the automation (config.BoxKeys lists them).
func AutoKeys() []string { return []string{keyCron, keyGateMode, keyGatePercent, keyGateKbps} }

// rootValues are the automation keys root's file sets, aliases first so the canonical key wins.
func (a autoConf) rootValues() map[string]string {
	out := map[string]string{}
	aliases := gateAliases()
	names := []string{"schedule_cron"}
	for k := range aliases {
		names = append(names, k)
	}
	if v, code := speedconf.SectionValues(a.src, "speedtest", names); code == "" {
		for k, text := range v {
			if canon, ok := aliases[k]; ok {
				out[canon] = text
			} else if k == "schedule_cron" {
				out[keyCron] = text
			}
		}
	}
	if v, code := speedconf.SectionValues(a.src, "traffic_gate", []string{"mode", "threshold_percent", "threshold_kbps"}); code == "" {
		for k, text := range v {
			out["traffic_gate."+k] = text
		}
	}
	return out
}

// read is runner.Auto now.
func (a autoConf) read() runner.Auto {
	vals := a.rootValues()
	for k, v := range a.box.stored() {
		if strings.HasPrefix(k, "traffic_gate.") || k == keyCron {
			vals[k] = v
		}
	}
	var out runner.Auto
	if text, set := vals[keyCron]; set {
		out.Cron = strings.TrimSpace(text) // a refused cron reaches the runner, which refuses the schedule
	}
	out.Gate.Mode = a.checked(vals, keyGateMode)
	out.Gate.Percent, _ = strconv.ParseFloat(a.checked(vals, keyGatePercent), 64)
	out.Gate.Kbps, _ = strconv.ParseInt(a.checked(vals, keyGateKbps), 10, 64)
	out.Gate.ContractDownMbps = float64(readISP(ispConf{src: a.src, box: a.box}).contract.OfferedDown) / 1e6
	return out
}

// checked is the value of name when its row takes it, else the row's default.
func (a autoConf) checked(vals map[string]string, name string) string {
	k, ok := a.keys.Lookup(name)
	if !ok {
		return ""
	}
	if text, set := vals[name]; set {
		if r := value.Check(k, strings.TrimSpace(text)); r.OK {
			return r.Text
		}
	}
	def, _ := k.Effective()
	return def
}
