//go:build !router

package config

import (
	"errors"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strings"

	"nmb/internal/bot/secret"
	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/config/value"
	"nmb/internal/speed/cron"
)

// The keys kept in nmbd's own small files (packages BOTCONF and SETWEB), set from this page and
// nmbd --config-set like the web table's keys, never in root's nmb.conf:
//   - the bot's keys: the telegram.* keys nmb-bot applies at its start (BotSettings), which nmb-bot
//     asks for over nmbd's socket (bot.settings) and watches; it restarts itself when they change.
//     Never a secret: the token and the chat ids stay in bot-secret.
//   - the box's keys (SETWEB): the contract, the automatic engine choice, the default Ookla
//     server and the data cap, read fresh by nmbd at every test and every report (BoxKeys).

// BotKeys are the keys of the bot settings file, in the list's order.
func BotKeys() []string {
	return []string{"telegram.daily_report", "telegram.language", "telegram.name", "telegram.notify_speed", "telegram.summary_hour",
		"telegram.alert_on_loss", "telegram.alert_on_latency", "telegram.alert_loss_threshold_pct", "telegram.alert_latency_threshold_ms", "telegram.alert_jitter_threshold_ms",
		"telegram.alert_on_flood"}
}

// BoxKeys are the keys of the box settings file (package SETWEB), in the list's order. Each is
// read by nmbd: the speed reader's keys through speedconf.ApplyStored at every settings read, the
// [isp] contract keys by the report and the dossier, speedtest.server_id by the Ookla engine,
// the [storage] keys by the database's prune, web.language by the page route.
func BoxKeys() []string {
	return []string{
		"isp.name", "isp.connection_type", "isp.account_id", "isp.circuit_id",
		"isp.contract_down_mbps", "isp.contract_up_mbps", "isp.guaranteed_down_mbps", "isp.guaranteed_up_mbps",
		"speedtest.automated_engine", "speedtest.mixed_engines", "speedtest.schedule_mode", "speedtest.server_id",
		"data_cap.period", "data_cap.reset_day", "data_cap.wired_mb", "data_cap.wifi_mb", "data_cap.usb_mb", "data_cap.lag_mb",
		"data_cap.decision_wired", "data_cap.decision_wifi", "data_cap.decision_usb", "data_cap.decision_lag", "data_cap.by_type",
		"storage.keep_days", "storage.min_free_mb", "storage.auto_cleanup",
		"web.language", "system.box_id",
		// the measurement automation (package AUTO): read by nmbd's runner (fulld.autoConf) and,
		// for the fleet, by the speed reader
		"speedtest.schedule_cron", "traffic_gate.mode", "traffic_gate.threshold_percent", "traffic_gate.threshold_kbps",
		"iperf.extra_servers",
		// the measuring uplink (package G5c): read by nmbd's runner at every run (fulld.uplinkConf)
		"network.measurement_link",
		// OONI's weekly run (package M-13): read by nmbd's schedule at every check (fulld.ooniConf)
		"ooni.schedule_cron",
	}
}

// uiLanguages are the language tags of the general web UI (web/general/pages.json); web.language
// takes one of them or "" (not chosen).
func uiLanguages() []string {
	return []string{"en", "hu", "de", "fr", "uk", "es", "it", "pt", "pt-BR", "ro", "zh"}
}

// maxBoxText is the longest free text of a box key (a provider's name, an account or circuit id).
const maxBoxText = 128

// BotSettings is the store of one file's keys: the values set here by key, read fresh.
type BotSettings interface {
	Read() (map[string]string, error)
	// Write replaces the file with values (an empty map removes it).
	Write(values map[string]string) error
}

// ErrBotStore means a settings file of nmbd cannot be read or written.
var ErrBotStore = errors.New("web/api/config: the bot settings cannot be read or written")

// The apply list's names: nmb-bot restarts itself; nmbd reads the speed keys and the report's
// keys fresh (reload). componentBox is the box group's name.
const (
	componentBot    = "bot"
	componentBox    = "box"
	componentReport = "report"
	componentStore  = "store" // the database's next prune (every 5 minutes)
	componentWeb    = "web"   // the next page load
)

// group is one file's keys: its store, its entries and its check.
type group struct {
	name  string
	store BotSettings
	keys  []entry
	check func(keys *schema.Table, name, text string) (string, string)
	// rootFirst: a key not set here shows root's nmb.conf value (the reader reads it there).
	rootFirst func(name string) bool
}

// groupEntries are the keys as entries of the name map (their api_name, else the F-04a name).
func groupEntries(keys *schema.Table, list []string) ([]entry, error) {
	var out []entry
	for _, name := range list {
		k, ok := keys.Lookup(name)
		if !ok {
			return nil, errors.New("web/api/config: no key row for " + name)
		}
		if err := webWritable(k); err != nil {
			return nil, err
		}
		e := entry{key: name, api: k.APIName, typ: k.Type, allowed: slices.Clone(k.Allowed), personal: k.Class != schema.ClassPlain}
		if e.api == "" {
			e.api = name
		}
		out = append(out, e)
	}
	return out, nil
}

// typeCheck is value.Check's canonical text of name's value, or its refusal code.
func typeCheck(keys *schema.Table, list []string, name, text string) (schema.Key, string, string) {
	k, ok := keys.Lookup(name)
	if !ok || !slices.Contains(list, name) {
		return k, "", "unknown_field"
	}
	res := value.Check(k, strings.TrimSpace(text))
	if !res.OK {
		if len(res.Problems) > 0 && res.Problems[0].Code != "" {
			return k, "", res.Problems[0].Code
		}
		return k, "", "invalid"
	}
	return k, res.Text, ""
}

// CheckBotValue is the canonical text of a bot key's value, or the refusal code: the key's type
// check, and for the name the bot's own rule.
func CheckBotValue(keys *schema.Table, name, text string) (string, string) {
	_, canon, code := typeCheck(keys, BotKeys(), name, text)
	if code == "" && name == "telegram.name" && !secret.ValidName(canon) {
		return "", "bad_name"
	}
	return canon, code
}

// CheckBoxValue is the canonical text of a box key's value, or the refusal code: the key's type
// check, a free text at most maxBoxText bytes, then the speed reader's own check of the keys it
// types (the value nmbd will take).
func CheckBoxValue(keys *schema.Table, name, text string) (string, string) {
	k, canon, code := typeCheck(keys, BoxKeys(), name, text)
	switch {
	case code != "":
		return "", code
	case k.Type == "str" && len(canon) > maxBoxText:
		return "", "too_long"
	case name == "web.language" && canon != "" && !slices.Contains(uiLanguages(), canon):
		return "", "not_allowed"
	case name == "speedtest.schedule_cron" || name == "ooni.schedule_cron":
		if _, err := cron.Parse(canon); err != nil {
			return "", "type"
		}
	case name == "iperf.extra_servers":
		if code = checkFleet(strings.TrimSpace(text)); code != "" { // the text sent: no item dropped unseen
			return "", code
		}
	case speedconf.ReadsStored(name):
		if code = speedconf.CheckStored(name, canon); code != "" {
			return "", code
		}
	}
	return canon, ""
}

// checkFleet is the page's rule of the iPerf3 server fleet (package AUTO): every item an IP
// literal with a port, as the web table takes target_host (speedconf.webHost: a name could
// resolve to the box itself or to another address at every test), never loopback, unspecified,
// link-local or multicast.
func checkFleet(list string) string {
	if list == "" {
		return ""
	}
	items := strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ';' })
	if len(items) == 0 {
		return "type"
	}
	for _, item := range items {
		ap, err := netip.ParseAddrPort(strings.TrimSpace(item))
		if err != nil {
			if _, _, e := net.SplitHostPort(strings.TrimSpace(item)); e == nil {
				return "name_not_resolved"
			}
			return "type"
		}
		ip := ap.Addr().Unmap()
		switch {
		case ap.Port() == 0, ip.Zone() != "":
			return "type"
		case ip.IsLoopback(), ip.IsUnspecified(), ip.IsLinkLocalUnicast(), ip.IsMulticast():
			return "address_refused"
		}
	}
	return ""
}

// value is a key's value and source: the stored one ("web"), else the default.
func (g *group) value(keys *schema.Table, stored map[string]string, name string) (string, string) {
	if v, ok := stored[name]; ok {
		if canon, code := g.check(keys, name, v); code == "" {
			return canon, sourceWeb
		}
	}
	k, _ := keys.Lookup(name)
	def, _ := k.Effective()
	return def, sourceDefault
}

const (
	sourceWeb     = "web"
	sourceDefault = "default"
)

// read is the stored map, empty without a store or file.
func (g *group) read() (map[string]string, error) {
	if g.store == nil {
		return map[string]string{}, nil
	}
	m, err := g.store.Read()
	if err != nil {
		return nil, ErrBotStore
	}
	if m == nil {
		m = map[string]string{}
	}
	return maps.Clone(m), nil
}

// newGroups are the area's groups of d's stores.
func newGroups(d Deps, keys *schema.Table) ([]group, error) {
	var out []group
	reads := map[string]bool{}
	for _, k := range speedconf.GeneralReadKeys() {
		reads[k] = true
	}
	if d.Bot != nil {
		e, err := groupEntries(keys, BotKeys())
		if err != nil {
			return nil, err
		}
		out = append(out, group{name: componentBot, store: d.Bot, keys: e, check: CheckBotValue,
			rootFirst: func(n string) bool { return reads[n] }})
	}
	if d.Box != nil {
		e, err := groupEntries(keys, BoxKeys())
		if err != nil {
			return nil, err
		}
		out = append(out, group{name: componentBox, store: d.Box, keys: e, check: CheckBoxValue,
			rootFirst: func(string) bool { return true }})
	}
	return out, nil
}

// reloadOf is what applies a box key: the report's keys at the next report, the rest at the
// next settings read of the speed tests.
func reloadOf(key string) string {
	if strings.HasPrefix(key, "isp.") && key != "isp.connection_type" {
		return componentReport
	}
	if strings.HasPrefix(key, "storage.") {
		return componentStore
	}
	if key == "web.language" {
		return componentWeb
	}
	return componentSpeed
}

// groupOf is the group and entry of a member name (or of an F-04a name when byKey).
func (a *Area) groupOf(name string, byKey bool) (*group, *entry) {
	for gi := range a.groups {
		g := &a.groups[gi]
		for i := range g.keys {
			if g.keys[i].api == name || byKey && g.keys[i].key == name {
				return g, &g.keys[i]
			}
		}
	}
	return nil, nil
}
