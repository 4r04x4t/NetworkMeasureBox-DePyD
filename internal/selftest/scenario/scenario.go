// Package scenario is the guided self test (brief P-17, GAPS6 item 4; Python's
// nmb/selftest/scenario_pppoe.py, scenario_router.py and scenario_auto.py): a runner inside nmbd
// tells the person each step (move a cable, join the box's Wi-Fi), waits for the answer, checks
// what nmb-netd reports and records pass or fail.
//
// Safety (the Python scenario's 45-minute restore service): the one network change of a scenario
// is a timed change of nmb-netd (net.set with a "selftest-" change id and a 45-minute confirm
// time) that is never confirmed. nmb-netd, which runs as root apart from nmbd, the web session
// and SSH, puts the old values and mode back when the time runs out or when it restarts; the
// runner reverts it itself at the end, on an error or on abort (net.revert).
package scenario

import (
	"slices"
	"time"
)

// Verdicts of a check.
const (
	Pass = "pass"
	Fail = "fail"
	Warn = "warn"
	Skip = "skip"
)

// Watchdog is the restore time of every scenario (Python: sleep 2700).
const Watchdog = 45 * time.Minute

// Look is what nmb-netd reports, as the checks read it.
type Look struct {
	Mode    string `json:"mode"`     // standalone, router, bridge
	Choice  string `json:"choice"`   // network.mode: auto, standalone, router
	Online  bool   `json:"online"`   // the measuring link has a route and an address
	PPP     bool   `json:"ppp"`      // the PPPoE session is up
	Clients int    `json:"clients"`  // DHCP leases on the box's LAN
	Pending string `json:"pending"`  // the change id nmb-netd waits a confirm for
	PPPUser bool   `json:"ppp_user"` // a PPPoE login is saved
	WiFiKey bool   `json:"wifi_key"` // a Wi-Fi password for the access point is set
}

// Check is one condition over a look.
type Check struct {
	Name string
	Key  string // the page's text key of a preflight check
	OK   func(Look) bool
	Else string // the verdict when not OK (Fail when "")
}

// Step is one step: an instruction (a text key the page translates; the CLI prints English),
// the person's answer when Person, then a condition waited for and checks.
type Step struct {
	ID     string `json:"id"`
	Person bool   `json:"person"` // the person acts and answers (done, failed, skip)
	// Until is waited for up to Limit; Hold: it must stay true that long instead.
	Until  *Check        `json:"-"`
	Limit  time.Duration `json:"-"`
	Hold   bool          `json:"-"`
	Checks []Check       `json:"-"`
	Say    string        `json:"say"` // English instruction (CLI, log)
	Key    string        `json:"key"` // the page's text key
}

// Scenario is a named list of steps behind one timed network change.
type Scenario struct {
	ID        string            `json:"id"`
	Change    map[string]string `json:"change"` // the net.set values
	Preflight []Check           `json:"-"`
	Steps     []Step            `json:"steps"`
}

func is(mode string) func(Look) bool { return func(l Look) bool { return l.Mode == mode } }

var (
	standalone = Check{Name: "standalone mode", Key: "selftest.pf_standalone", OK: is("standalone")}
	routerUp   = Check{Name: "router mode", OK: is("router")}
	online     = Check{Name: "box's own internet", Key: "selftest.pf_online", OK: func(l Look) bool { return l.Online }}
	wifiKey    = Check{Name: "Wi-Fi password for the access point", Key: "selftest.pf_wifi_key", OK: func(l Look) bool { return l.WiFiKey }}
	idle       = Check{Name: "no other change waits for a confirm", Key: "selftest.pf_idle", OK: func(l Look) bool { return l.Pending == "" }}
	client     = &Check{Name: "a device got an address from the box", OK: func(l Look) bool { return l.Clients > 0 }}
)

func both(name string, a, b func(Look) bool) *Check {
	return &Check{Name: name, OK: func(l Look) bool { return a(l) && b(l) }}
}

// wifiSteps: a device joins the box's Wi-Fi, then opens the Web UI (the person's verdict).
func wifiSteps() []Step {
	return []Step{
		{ID: "wifi-client", Person: true, Until: client, Limit: 3 * time.Minute, Key: "selftest.say_wifi",
			Say: "Connect a phone or PC to the box's Wi-Fi network, then answer done."},
		{ID: "web-ui", Person: true, Key: "selftest.say_webui",
			Say: "On that device open the box's Web UI (the address shown on this page) and answer done when it opened."},
	}
}

// All are the scenarios in the order the page lists them.
func All() []Scenario {
	return []Scenario{
		{ID: "router", Change: map[string]string{"mode": "router"},
			Preflight: []Check{idle, standalone, online, wifiKey},
			Steps: slices.Concat([]Step{
				{ID: "router-up", Until: both("router mode with internet", is("router"), func(l Look) bool { return l.Online }),
					Limit: 90 * time.Second, Key: "selftest.say_router_up", Say: "Switching to router mode; the box's Wi-Fi network appears."},
			}, wifiSteps(), []Step{
				{ID: "wan-loss", Person: true, Until: &Check{Name: "WAN lost", OK: func(l Look) bool { return !l.Online }},
					Limit: 2 * time.Minute, Checks: []Check{routerUp}, Key: "selftest.say_unplug",
					Say: "Pull the box's cable out of the home router, then answer done."},
				{ID: "wan-back", Person: true, Until: both("WAN back in router mode", is("router"), func(l Look) bool { return l.Online }),
					Limit: 3 * time.Minute, Key: "selftest.say_replug", Say: "Plug the cable back into the home router, then answer done."},
			})},
		{ID: "pppoe", Change: map[string]string{"mode": "auto"},
			Preflight: []Check{idle, standalone, {Name: "PPPoE login saved", Key: "selftest.pf_ppp_user", OK: func(l Look) bool { return l.PPPUser }}, wifiKey},
			Steps: slices.Concat([]Step{
				{ID: "pppoe-up", Person: true, Until: both("router mode dials PPPoE", is("router"), func(l Look) bool { return l.PPP }),
					Limit: 5 * time.Minute, Checks: []Check{online}, Key: "selftest.say_ont",
					Say: "Move the box's cable from the home router to the ONT or modem (the PPPoE line), then answer done."},
			}, wifiSteps(), []Step{
				{ID: "pppoe-back", Person: true, Until: both("standalone behind the router again", is("standalone"), func(l Look) bool { return l.Online }),
					Limit: 3 * time.Minute, Key: "selftest.say_back", Say: "Move the cable back to the home router, then answer done."},
			})},
		{ID: "auto", Change: map[string]string{"mode": "auto"},
			Preflight: []Check{idle, standalone, online},
			Steps: []Step{
				{ID: "auto-on", Until: &Check{Name: "stays standalone behind the router", OK: is("standalone")}, Hold: true,
					Limit: time.Minute, Key: "selftest.say_auto_on", Say: "Automatic mode is on; the box must stay standalone (one minute)."},
				{ID: "auto-router", Person: true, Until: &Check{Name: "router mode after the grace time", OK: is("router")},
					Limit: 5 * time.Minute, Key: "selftest.say_unplug", Say: "Pull the box's cable out of the home router, then answer done."},
				{ID: "auto-back", Person: true, Until: both("standalone after the router answers", is("standalone"), func(l Look) bool { return l.Online }),
					Limit: 3 * time.Minute, Key: "selftest.say_replug", Say: "Plug the cable back into the home router, then answer done."},
			}},
	}
}

// Find is the scenario named id.
func Find(id string) (Scenario, bool) {
	for _, s := range All() {
		if s.ID == id {
			return s, true
		}
	}
	return Scenario{}, false
}
